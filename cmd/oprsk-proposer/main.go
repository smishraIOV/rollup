// Command oprsk-proposer is a thin wrapper around the upstream op-proposer
// service that injects the RSK-specific runtime overrides (legacy tx, RSK
// gas estimator, RSK error matchers, RSK rate-limiting + retry pacing,
// AllowNonFinalized=true) on top of the operator-supplied CLI flags.
//
// It accepts the same TOML config file as oprsk-sequencer (--config). The
// [proposer] section is applied to the upstream CLIConfig after NewConfig
// and before Check, so TOML, env vars, and CLI flags can be mixed
// (CLI > TOML > env > defaults). The DGF address is auto-discovered from
// <workdir>/deployment_state.json when [proposer].dgf_address isn't set.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v2"

	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-proposer/flags"
	"github.com/ethereum-optimism/optimism/op-proposer/metrics"
	"github.com/ethereum-optimism/optimism/op-proposer/proposer"
	opservice "github.com/ethereum-optimism/optimism/op-service"
	"github.com/ethereum-optimism/optimism/op-service/cliapp"
	"github.com/ethereum-optimism/optimism/op-service/ctxinterrupt"
	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	"github.com/ethereum-optimism/optimism/op-service/metrics/doc"

	oprsknodecfg "github.com/jurajpiar/rollup/rsk/nodecfg"
	"github.com/jurajpiar/rollup/rsk/opdeployer/keyderive"
	"github.com/jurajpiar/rollup/rsk/oprsktoml"
)

var (
	Version   = "v0.0.0"
	GitCommit = ""
	GitDate   = ""
)

// configFlag mirrors oprsk-sequencer / oprsk-batcher's --config flag.
var configFlag = &cli.StringFlag{
	Name:    "config",
	Usage:   "Path to a rollup-node.toml configuration file (same format as oprsk-sequencer)",
	EnvVars: []string{"OPRSK_CONFIG"},
}

// l1RPCFlag exposes a --l1-rpc alias matching oprsk-sequencer's flag and the
// rollup-node.toml l1_rpc field. Upstream op-proposer's --l1-eth-rpc still
// works; --l1-rpc takes precedence when both are set.
var l1RPCFlag = &cli.StringFlag{
	Name:    "l1-rpc",
	Usage:   "L1 RPC endpoint URL (alias for --l1-eth-rpc; matches oprsk-sequencer flag and l1_rpc TOML field)",
	EnvVars: []string{"L1_RPC"},
}

func main() {
	oplog.SetupDefaults()

	app := cli.NewApp()
	app.Flags = append([]cli.Flag{configFlag, l1RPCFlag}, cliapp.ProtectFlags(flags.Flags)...)
	app.Version = opservice.FormatVersion(Version, GitCommit, GitDate, "")
	app.Name = "oprsk-proposer"
	app.Usage = "RSK L2 Output Submitter"
	app.Description = "op-proposer with RSK-specific runtime overrides applied"
	app.Action = cliapp.LifecycleCmd(rskProposerMain(Version))
	app.Commands = []*cli.Command{
		{
			Name:        "doc",
			Subcommands: doc.NewSubcommands(metrics.NewMetrics("default")),
		},
	}

	ctx := ctxinterrupt.WithSignalWaiterMain(context.Background())
	if err := app.RunContext(ctx, os.Args); err != nil {
		log.Crit("Application failed", "message", err)
	}
}

// rskProposerMain mirrors proposer.Main but optionally loads a TOML config
// (same shape as oprsk-sequencer's), applies its [proposer] section to the
// upstream CLIConfig, applies RSK runtime overrides, and then validates.
// Order: NewConfig -> --l1-rpc alias -> TOML overrides -> RSK overrides ->
// Check.
func rskProposerMain(version string) cliapp.LifecycleAction {
	return func(cliCtx *cli.Context, _ context.CancelCauseFunc) (cliapp.Lifecycle, error) {
		tomlCfg, err := loadTOMLIfPresent(cliCtx)
		if err != nil {
			return nil, err
		}

		if err := flags.CheckRequired(cliCtx); err != nil {
			if tomlCfg == nil {
				return nil, err
			}
		}

		cfg := proposer.NewConfig(cliCtx)
		// --l1-rpc (and L1_RPC env) take precedence over --l1-eth-rpc.
		// txmgr reads the same URL from a separately-keyed field, keep them
		// in sync.
		if cliCtx.IsSet("l1-rpc") || os.Getenv("L1_RPC") != "" {
			cfg.L1EthRpc = cliCtx.String("l1-rpc")
			cfg.TxMgrConfig.L1RPCURL = cliCtx.String("l1-rpc")
		}
		if tomlCfg != nil && tomlCfg.Proposer != nil {
			tomlCfg.Proposer.ApplyTo(cfg)
		}
		if tomlCfg != nil {
			applyTOMLDefaults(tomlCfg, cfg)
		}
		oprsknodecfg.ApplyProposerRSK(cfg)
		if err := cfg.Check(); err != nil {
			return nil, fmt.Errorf("invalid config (CLI + TOML + RSK overrides): %w", err)
		}

		l := oplog.NewLogger(oplog.AppOut(cliCtx), cfg.LogConfig)
		oplog.SetGlobalLogHandler(l.Handler())
		opservice.ValidateEnvVars(flags.EnvVarPrefix, flags.Flags, l)

		l.Info("Initializing RSK L2Output Submitter")
		return proposer.ProposerServiceFromCLIConfig(cliCtx.Context, version, cfg, l)
	}
}

// loadTOMLIfPresent reads the --config TOML file when set, returning nil
// when no path is provided.
func loadTOMLIfPresent(cliCtx *cli.Context) (*oprsktoml.RollupNodeConfig, error) {
	path := cliCtx.String("config")
	if path == "" {
		return nil, nil
	}
	cfg, err := oprsktoml.LoadConfig(path)
	if err != nil {
		return nil, fmt.Errorf("failed to load TOML config %q: %w", path, err)
	}
	return cfg, nil
}

// applyTOMLDefaults fills in the cross-section TOML fields the proposer
// cares about (root-level L1 RPC, op-node RPC URL from [node.rpc], master
// private key for key derivation) when they aren't already set on cfg via
// CLI flags or env vars. The DGF address comes from [proposer].dgf_address
// (handled by ProposerTOML.ApplyTo) with auto-discovery from
// deployment_state.json done by oprsktoml.LoadConfig.
func applyTOMLDefaults(tomlCfg *oprsktoml.RollupNodeConfig, cfg *proposer.CLIConfig) {
	if cfg.L1EthRpc == "" && tomlCfg.L1RPC != nil {
		cfg.L1EthRpc = *tomlCfg.L1RPC
	}
	if cfg.TxMgrConfig.L1RPCURL == "" {
		cfg.TxMgrConfig.L1RPCURL = cfg.L1EthRpc
	}
	if cfg.RollupRpc == "" {
		cfg.RollupRpc = nodeRPCURL(tomlCfg)
	}
	if cfg.TxMgrConfig.PrivateKey == "" {
		switch {
		case tomlCfg.Proposer != nil && tomlCfg.Proposer.PrivateKey != nil && *tomlCfg.Proposer.PrivateKey != "":
			cfg.TxMgrConfig.PrivateKey = *tomlCfg.Proposer.PrivateKey
		case tomlCfg.MasterPrivateKey != nil && *tomlCfg.MasterPrivateKey != "":
			derived, _, err := keyderive.DeriveKey(*tomlCfg.MasterPrivateKey, keyderive.RoleProposer)
			if err == nil {
				cfg.TxMgrConfig.PrivateKey = derived
			}
		}
	}
}

// nodeRPCURL returns the URL of the op-node RPC server, taking
// [node.rpc].listen_addr / listen_port from TOML when present and falling
// back to oprsk-sequencer's defaults otherwise.
func nodeRPCURL(tomlCfg *oprsktoml.RollupNodeConfig) string {
	addr := "127.0.0.1"
	port := 9545
	if tomlCfg != nil && tomlCfg.Node != nil && tomlCfg.Node.RPC != nil {
		if tomlCfg.Node.RPC.ListenAddr != nil && *tomlCfg.Node.RPC.ListenAddr != "" {
			addr = *tomlCfg.Node.RPC.ListenAddr
		}
		if tomlCfg.Node.RPC.ListenPort != nil && *tomlCfg.Node.RPC.ListenPort != 0 {
			port = *tomlCfg.Node.RPC.ListenPort
		}
	}
	return fmt.Sprintf("http://%s:%d", addr, port)
}
