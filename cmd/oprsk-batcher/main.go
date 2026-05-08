// Command oprsk-batcher is a thin wrapper around the upstream op-batcher
// service that injects the RSK-specific runtime overrides (legacy tx, RSK
// gas estimator, RSK error matchers, no throttling, calldata-only DA) on
// top of the operator-supplied CLI flags.
//
// It accepts the same TOML config file as oprsk-sequencer (--config). The
// [batcher] and [batcher.txmgr] sections are applied to the upstream
// CLIConfig after NewConfig and before Check, so TOML, env vars, and CLI
// flags can be mixed (CLI > TOML > env > defaults).
//
// Deployment-wise this is the production batcher binary; the in-process
// batcher inside cmd/oprsk-sequencer is dev-only.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v2"

	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-batcher/batcher"
	"github.com/ethereum-optimism/optimism/op-batcher/flags"
	"github.com/ethereum-optimism/optimism/op-batcher/metrics"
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

// configFlag mirrors the sequencer's --config flag so both binaries accept
// the same rollup-node.toml file.
var configFlag = &cli.StringFlag{
	Name:    "config",
	Usage:   "Path to a rollup-node.toml configuration file (same format as oprsk-sequencer)",
	EnvVars: []string{"OPRSK_CONFIG"},
}

// l1RPCFlag exposes a --l1-rpc alias matching oprsk-sequencer's flag and
// the rollup-node.toml l1_rpc field. Upstream op-batcher's --l1-eth-rpc
// still works for backwards compatibility; --l1-rpc takes precedence
// when both are set.
var l1RPCFlag = &cli.StringFlag{
	Name:    "l1-rpc",
	Usage:   "L1 RPC endpoint URL (alias for --l1-eth-rpc; matches oprsk-sequencer flag and l1_rpc TOML field)",
	EnvVars: []string{"L1_RPC"},
}

func main() {
	oplog.SetupDefaults()

	app := cli.NewApp()
	// --config is added in front of the upstream flags so its value is
	// available before NewConfig is called.
	app.Flags = append([]cli.Flag{configFlag, l1RPCFlag}, cliapp.ProtectFlags(flags.Flags)...)
	app.Version = opservice.FormatVersion(Version, GitCommit, GitDate, "")
	app.Name = "oprsk-batcher"
	app.Usage = "RSK Batch Submitter Service"
	app.Description = "op-batcher with RSK-specific runtime overrides applied"
	app.Action = cliapp.LifecycleCmd(rskBatcherMain(Version))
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

// rskBatcherMain mirrors batcher.Main but optionally loads a TOML config
// (same shape as oprsk-sequencer's), applies its [batcher] + [batcher.txmgr]
// sections to the upstream CLIConfig, applies RSK runtime overrides, and
// then validates. Order: NewConfig -> TOML overrides -> RSK overrides ->
// Check. CLI flags still take precedence: TOML.applyTo only writes a field
// if its TOML value is non-nil; explicit CLI flags will already have been
// captured by NewConfig before TOML runs.
func rskBatcherMain(version string) cliapp.LifecycleAction {
	return func(cliCtx *cli.Context, closeApp context.CancelCauseFunc) (cliapp.Lifecycle, error) {
		tomlCfg, err := loadTOMLIfPresent(cliCtx)
		if err != nil {
			return nil, err
		}

		if err := flags.CheckRequired(cliCtx); err != nil {
			// If a TOML was provided, it's normal for some required CLI
			// flags to be unset — the TOML supplies them. Re-check after
			// applying TOML below; for now, soft-fail only if TOML is nil.
			if tomlCfg == nil {
				return nil, err
			}
		}

		cfg := batcher.NewConfig(cliCtx)
		// --l1-rpc (and L1_RPC env) take precedence over --l1-eth-rpc when set
		// so operators can use the same flag name as oprsk-sequencer. The
		// txmgr reads the same URL from a separately-keyed field, so both
		// must be kept in sync.
		if cliCtx.IsSet("l1-rpc") || os.Getenv("L1_RPC") != "" {
			cfg.L1EthRpc = cliCtx.String("l1-rpc")
			cfg.TxMgrConfig.L1RPCURL = cliCtx.String("l1-rpc")
		}
		if tomlCfg != nil && tomlCfg.Batcher != nil {
			tomlCfg.Batcher.ApplyTo(cfg)
		}
		if tomlCfg != nil {
			applyTOMLDefaults(tomlCfg, cfg)
		}
		oprsknodecfg.ApplyBatcherRSK(cfg)
		if err := cfg.Check(); err != nil {
			return nil, fmt.Errorf("invalid config (CLI + TOML + RSK overrides): %w", err)
		}

		l := oplog.NewLogger(oplog.AppOut(cliCtx), cfg.LogConfig)
		oplog.SetGlobalLogHandler(l.Handler())
		opservice.ValidateEnvVars(flags.EnvVarPrefix, flags.Flags, l)

		l.Info("Initializing RSK Batch Submitter")
		return batcher.BatcherServiceFromCLIConfig(cliCtx.Context, closeApp, version, cfg, l)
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

// applyTOMLDefaults fills in the cross-section TOML fields the batcher
// cares about (root-level L1 RPC, op-node RPC URL from [node.rpc], master
// private key for key derivation) when they aren't already set on cfg via
// CLI flags or env vars.
func applyTOMLDefaults(tomlCfg *oprsktoml.RollupNodeConfig, cfg *batcher.CLIConfig) {
	if cfg.L1EthRpc == "" && tomlCfg.L1RPC != nil {
		cfg.L1EthRpc = *tomlCfg.L1RPC
	}
	if cfg.TxMgrConfig.L1RPCURL == "" {
		cfg.TxMgrConfig.L1RPCURL = cfg.L1EthRpc
	}
	if len(cfg.RollupRpc) == 0 {
		if url := nodeRPCURL(tomlCfg); url != "" {
			cfg.RollupRpc = []string{url}
		}
	}
	if len(cfg.L2EthRpc) == 0 {
		if url := executionRPCURL(tomlCfg); url != "" {
			cfg.L2EthRpc = []string{url}
		}
	}
	if cfg.TxMgrConfig.PrivateKey == "" {
		// Per-role explicit key wins; otherwise derive from the master key
		// using the same scheme as deploy-rollup so signing addresses match
		// what was configured at deploy time.
		switch {
		case tomlCfg.Batcher != nil && tomlCfg.Batcher.PrivateKey != nil && *tomlCfg.Batcher.PrivateKey != "":
			cfg.TxMgrConfig.PrivateKey = *tomlCfg.Batcher.PrivateKey
		case tomlCfg.MasterPrivateKey != nil && *tomlCfg.MasterPrivateKey != "":
			derived, _, err := keyderive.DeriveKey(*tomlCfg.MasterPrivateKey, keyderive.RoleBatcher)
			if err == nil {
				cfg.TxMgrConfig.PrivateKey = derived
			}
		}
	}
}

// nodeRPCURL returns the URL of the op-node RPC server, taking
// [node.rpc].listen_addr / listen_port from TOML when present and falling
// back to oprsk-sequencer's defaults otherwise. The defaults match a
// co-located sequencer + batcher on the same host, which is the common
// deployment shape; operators with a remote sequencer should set
// --rollup-rpc explicitly (CLI takes precedence).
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

// executionRPCURL returns the URL of op-geth's HTTP RPC server, taking
// [execution.rpc].listen_addr / listen_port from TOML when present and
// falling back to oprsk-sequencer's defaults otherwise. Same co-location
// rationale as nodeRPCURL.
func executionRPCURL(tomlCfg *oprsktoml.RollupNodeConfig) string {
	addr := "127.0.0.1"
	port := 8545
	if tomlCfg != nil && tomlCfg.Execution != nil && tomlCfg.Execution.RPC != nil {
		if tomlCfg.Execution.RPC.ListenAddr != nil && *tomlCfg.Execution.RPC.ListenAddr != "" {
			addr = *tomlCfg.Execution.RPC.ListenAddr
		}
		if tomlCfg.Execution.RPC.ListenPort != nil && *tomlCfg.Execution.RPC.ListenPort != 0 {
			port = *tomlCfg.Execution.RPC.ListenPort
		}
	}
	return fmt.Sprintf("http://%s:%d", addr, port)
}
