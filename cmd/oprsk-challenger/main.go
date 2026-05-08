// Command oprsk-challenger is a focused "game resolver" for permissioned
// dispute games on RSK. See the package doc on rsk/challenger for the design
// rationale (TL;DR: full upstream op-challenger is overkill for permissioned
// setups; this binary only does resolveClaim/resolve + claimCredit).
//
// It accepts the same TOML config file as oprsk-sequencer (--config). The
// [challenger] section is applied on top of CLI defaults; CLI flags still
// take precedence (CLI > TOML > derived defaults).
//
// The DGF address is auto-discovered from <workdir>/deployment_state.json
// when [challenger].dgf_address isn't set, mirroring oprsk-proposer.
//
// Signing key resolution (highest to lowest priority):
//  1. --private-key CLI flag / OPRSK_CHALLENGER_PRIVATE_KEY env
//  2. [challenger].private_key in TOML
//  3. Derived from master_private_key under the "challenger" role (same
//     keccak256 derivation as deploy-rollup).
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/urfave/cli/v2"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	opservice "github.com/ethereum-optimism/optimism/op-service"
	"github.com/ethereum-optimism/optimism/op-service/cliapp"
	"github.com/ethereum-optimism/optimism/op-service/ctxinterrupt"
	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	opmetrics "github.com/ethereum-optimism/optimism/op-service/metrics"
	"github.com/ethereum-optimism/optimism/op-service/oppprof"

	"github.com/jurajpiar/rollup/rsk/challenger"
	oprsknodecfg "github.com/jurajpiar/rollup/rsk/nodecfg"
	"github.com/jurajpiar/rollup/rsk/opdeployer/keyderive"
	"github.com/jurajpiar/rollup/rsk/oprsktoml"
)

var (
	Version   = "v0.0.0"
	GitCommit = ""
	GitDate   = ""
)

const envVarPrefix = "OPRSK_CHALLENGER"

func envVars(name string) []string {
	return opservice.PrefixEnvVar(envVarPrefix, name)
}

var (
	configFlag = &cli.StringFlag{
		Name:    "config",
		Usage:   "Path to a rollup-node.toml configuration file (same format as oprsk-sequencer)",
		EnvVars: []string{"OPRSK_CONFIG"},
	}
	l1RPCFlag = &cli.StringFlag{
		Name:    "l1-rpc",
		Usage:   "L1 RPC endpoint URL (matches oprsk-sequencer flag and l1_rpc TOML field)",
		EnvVars: append([]string{"L1_RPC"}, envVars("L1_RPC")...),
	}
	dgfAddrFlag = &cli.StringFlag{
		Name:    "dgf-address",
		Usage:   "DisputeGameFactory proxy address on L1 (auto-discovered from workdir's deployment_state.json when unset)",
		EnvVars: envVars("DGF_ADDRESS"),
	}
	privateKeyFlag = &cli.StringFlag{
		Name:    "private-key",
		Usage:   "Hex-encoded private key for signing resolve/resolveClaim/claimCredit txs (overrides TOML and master-key derivation)",
		EnvVars: envVars("PRIVATE_KEY"),
	}
	pollIntervalFlag = &cli.DurationFlag{
		Name:    "poll-interval",
		Usage:   "How often to sweep the DGF for games to resolve / bonds to claim",
		Value:   challenger.DefaultPollInterval,
		EnvVars: envVars("POLL_INTERVAL"),
	}
	maxGamesFlag = &cli.Uint64Flag{
		Name:    "max-games-to-check",
		Usage:   "Cap on the number of most-recent games inspected per sweep (0 = unlimited)",
		Value:   challenger.DefaultMaxGamesToCheck,
		EnvVars: envVars("MAX_GAMES_TO_CHECK"),
	}
	claimBondsFlag = &cli.BoolFlag{
		Name:    "claim-bonds",
		Usage:   "Call claimCredit on resolved games to release bonded WETH back to credit_recipients",
		Value:   true,
		EnvVars: envVars("CLAIM_BONDS"),
	}
	creditRecipientsFlag = &cli.StringSliceFlag{
		Name:    "credit-recipients",
		Usage:   "Comma-separated addresses to claim bond credit for (defaults to the proposer address derived from the master key)",
		EnvVars: envVars("CREDIT_RECIPIENTS"),
	}
)

func main() {
	oplog.SetupDefaults()

	app := cli.NewApp()
	app.Flags = []cli.Flag{
		configFlag,
		l1RPCFlag,
		dgfAddrFlag,
		privateKeyFlag,
		pollIntervalFlag,
		maxGamesFlag,
		claimBondsFlag,
		creditRecipientsFlag,
	}
	app.Flags = append(app.Flags, oplog.CLIFlags(envVarPrefix)...)
	app.Flags = append(app.Flags, opmetrics.CLIFlags(envVarPrefix)...)
	app.Flags = append(app.Flags, oppprof.CLIFlags(envVarPrefix)...)

	app.Version = opservice.FormatVersion(Version, GitCommit, GitDate, "")
	app.Name = "oprsk-challenger"
	app.Usage = "RSK permissioned dispute game resolver"
	app.Description = "Resolves expired permissioned dispute games and claims bonded WETH credits."
	app.Action = cliapp.LifecycleCmd(rskChallengerMain(Version))

	ctx := ctxinterrupt.WithSignalWaiterMain(context.Background())
	if err := app.RunContext(ctx, os.Args); err != nil {
		log.Crit("Application failed", "message", err)
	}
}

// rskChallengerMain assembles the CLIConfig from CLI flags + optional TOML +
// RSK txmgr defaults, then constructs the lifecycle Service.
func rskChallengerMain(version string) cliapp.LifecycleAction {
	return func(cliCtx *cli.Context, _ context.CancelCauseFunc) (cliapp.Lifecycle, error) {
		tomlCfg, err := loadTOMLIfPresent(cliCtx)
		if err != nil {
			return nil, err
		}

		cfg, err := buildConfig(cliCtx, tomlCfg)
		if err != nil {
			return nil, err
		}

		l := oplog.NewLogger(oplog.AppOut(cliCtx), cfg.LogConfig)
		oplog.SetGlobalLogHandler(l.Handler())

		l.Info("Initializing RSK Challenger",
			"signer_addr", deriveAddr(cfg.TxMgrConfig.PrivateKey),
			"dgf", cfg.DGFAddress,
			"poll_interval", cfg.PollInterval,
			"claim_bonds", cfg.ClaimBonds,
			"credit_recipients", cfg.CreditRecipients,
		)

		return challenger.FromCLIConfig(cliCtx.Context, version, cfg, l)
	}
}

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

// buildConfig assembles a fully-populated *challenger.CLIConfig with the
// CLI > TOML > derived-default precedence the rest of the oprsk-* binaries
// follow.
func buildConfig(cliCtx *cli.Context, tomlCfg *oprsktoml.RollupNodeConfig) (*challenger.CLIConfig, error) {
	cfg := &challenger.CLIConfig{
		PollInterval:    cliCtx.Duration("poll-interval"),
		MaxGamesToCheck: cliCtx.Uint64("max-games-to-check"),
		ClaimBonds:      cliCtx.Bool("claim-bonds"),
		LogConfig:       oplog.ReadCLIConfig(cliCtx),
		MetricsConfig:   opmetrics.ReadCLIConfig(cliCtx),
		PprofConfig:     oppprof.ReadCLIConfig(cliCtx),
	}

	// L1 RPC: CLI > TOML.l1_rpc.
	cfg.L1EthRpc = cliCtx.String("l1-rpc")
	if cfg.L1EthRpc == "" && tomlCfg != nil && tomlCfg.L1RPC != nil {
		cfg.L1EthRpc = *tomlCfg.L1RPC
	}

	// DGF address: CLI > [challenger].dgf_address > [proposer].dgf_address.
	// The proposer fallback handles the common case where the operator's TOML
	// has no [challenger] block: oprsktoml.LoadConfig's workdir auto-discovery
	// only writes to sections that exist, so on a TOML with [proposer] but no
	// [challenger] the DGF address ends up only on the proposer struct. Both
	// roles always target the same factory, so reusing it is safe.
	cfg.DGFAddress = cliCtx.String("dgf-address")
	if cfg.DGFAddress == "" && tomlCfg != nil && tomlCfg.Challenger != nil && tomlCfg.Challenger.DGFAddress != nil {
		cfg.DGFAddress = *tomlCfg.Challenger.DGFAddress
	}
	if cfg.DGFAddress == "" && tomlCfg != nil && tomlCfg.Proposer != nil && tomlCfg.Proposer.DGFAddress != nil {
		cfg.DGFAddress = *tomlCfg.Proposer.DGFAddress
	}

	// TOML-only fields that have CLI counterparts: only let TOML win when
	// the CLI flag is at its default *and* TOML has an explicit value.
	if !cliCtx.IsSet("poll-interval") && tomlCfg != nil && tomlCfg.Challenger != nil && tomlCfg.Challenger.PollInterval != nil {
		cfg.PollInterval = tomlCfg.Challenger.PollInterval.Duration
	}
	if !cliCtx.IsSet("max-games-to-check") && tomlCfg != nil && tomlCfg.Challenger != nil && tomlCfg.Challenger.MaxGamesToCheck != nil {
		cfg.MaxGamesToCheck = *tomlCfg.Challenger.MaxGamesToCheck
	}
	if !cliCtx.IsSet("claim-bonds") && tomlCfg != nil && tomlCfg.Challenger != nil && tomlCfg.Challenger.ClaimBonds != nil {
		cfg.ClaimBonds = *tomlCfg.Challenger.ClaimBonds
	}

	// Credit recipients: CLI > TOML > derived (proposer addr from master key).
	cfg.CreditRecipients = parseAddresses(cliCtx.StringSlice("credit-recipients"))
	if len(cfg.CreditRecipients) == 0 && tomlCfg != nil && tomlCfg.Challenger != nil {
		cfg.CreditRecipients = parseAddresses(tomlCfg.Challenger.CreditRecipients)
	}
	if len(cfg.CreditRecipients) == 0 && tomlCfg != nil && tomlCfg.MasterPrivateKey != nil && *tomlCfg.MasterPrivateKey != "" {
		// Default: claim bonds for the proposer (the only role that posts
		// bonds in a permissioned setup).
		_, addr, err := keyderive.DeriveKey(*tomlCfg.MasterPrivateKey, keyderive.RoleProposer)
		if err == nil {
			cfg.CreditRecipients = []common.Address{addr}
		}
	}

	// TxMgr CLIConfig — start from the RSK defaults; let TOML overlay; let
	// CLI flags win for the few we expose (none currently — operators using
	// the TxMgr should set them in TOML).
	cfg.TxMgrConfig = oprsknodecfg.ChallengerTxMgr(cfg.L1EthRpc, "")
	if tomlCfg != nil && tomlCfg.Challenger != nil {
		tomlCfg.Challenger.TxMgr.ApplyTo(&cfg.TxMgrConfig)
		tomlCfg.Challenger.Log.ApplyToLog(&cfg.LogConfig)
		tomlCfg.Challenger.Metrics.ApplyToMetrics(&cfg.MetricsConfig)
		tomlCfg.Challenger.Pprof.ApplyToPprof(&cfg.PprofConfig)
	}
	// Re-apply RSK txmgr overrides last so any TOML-provided value for the
	// function-typed fields (which the TOML can't carry) doesn't end up nil.
	oprsknodecfg.ApplyChallengerTxMgrRSK(&cfg.TxMgrConfig)
	cfg.TxMgrConfig.L1RPCURL = cfg.L1EthRpc

	// Private key resolution.
	switch {
	case cliCtx.String("private-key") != "":
		cfg.TxMgrConfig.PrivateKey = strings.TrimPrefix(cliCtx.String("private-key"), "0x")
	case tomlCfg != nil && tomlCfg.Challenger != nil && tomlCfg.Challenger.PrivateKey != nil && *tomlCfg.Challenger.PrivateKey != "":
		cfg.TxMgrConfig.PrivateKey = strings.TrimPrefix(*tomlCfg.Challenger.PrivateKey, "0x")
	case tomlCfg != nil && tomlCfg.MasterPrivateKey != nil && *tomlCfg.MasterPrivateKey != "":
		derived, _, err := keyderive.DeriveKey(*tomlCfg.MasterPrivateKey, keyderive.RoleChallenger)
		if err != nil {
			return nil, fmt.Errorf("failed to derive challenger key from master: %w", err)
		}
		cfg.TxMgrConfig.PrivateKey = derived
	default:
		return nil, fmt.Errorf("no signing key configured: set --private-key, [challenger].private_key, or master_private_key for derivation")
	}

	if err := cfg.Check(); err != nil {
		return nil, fmt.Errorf("invalid challenger config: %w", err)
	}
	return cfg, nil
}

// parseAddresses parses a slice of hex address strings (possibly comma-joined
// by the urfave/cli StringSlice flag) into []common.Address, skipping empty
// entries. Invalid addresses panic-free: they're logged and dropped at
// Service.Start via cfg.Check.
func parseAddresses(in []string) []common.Address {
	var out []common.Address
	for _, raw := range in {
		// urfave/cli StringSlice already splits on ',' but be defensive
		// against TOML-supplied entries that contain whitespace.
		for _, part := range strings.Split(raw, ",") {
			s := strings.TrimSpace(part)
			if s == "" {
				continue
			}
			if !common.IsHexAddress(s) {
				continue
			}
			out = append(out, common.HexToAddress(s))
		}
	}
	return out
}

// deriveAddr is a pure-logging helper: returns the address for a hex private
// key, or "<unknown>" if anything goes wrong. Never returns the key itself.
func deriveAddr(privKeyHex string) string {
	addr, err := keyderive.AddressFromKey(privKeyHex)
	if err != nil {
		return "<unknown>"
	}
	return addr.Hex()
}

