package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/eth"
	"github.com/ethereum/go-ethereum/eth/catalyst"
	"github.com/ethereum/go-ethereum/eth/ethconfig"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/miner"
	"github.com/ethereum/go-ethereum/node"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/ethereum/go-ethereum/triedb"
	"github.com/urfave/cli/v2"

	"github.com/jurajpiar/rollup/internal/keyderive"

	"github.com/ethereum-optimism/optimism/op-batcher/batcher"
	batcherconfig "github.com/ethereum-optimism/optimism/op-batcher/config"
	"github.com/ethereum-optimism/optimism/op-batcher/flags"
	"github.com/ethereum-optimism/optimism/op-node/config"
	"github.com/ethereum-optimism/optimism/op-node/metrics"
	opnode "github.com/ethereum-optimism/optimism/op-node/node"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-node/rollup/driver"
	"github.com/ethereum-optimism/optimism/op-node/rollup/interop"
	opsync "github.com/ethereum-optimism/optimism/op-node/rollup/sync"
	ps "github.com/ethereum-optimism/optimism/op-proposer/proposer"
	"github.com/ethereum-optimism/optimism/op-service/clock"
	opeth "github.com/ethereum-optimism/optimism/op-service/eth"
	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	opmetrics "github.com/ethereum-optimism/optimism/op-service/metrics"
	"github.com/ethereum-optimism/optimism/op-service/oppprof"
	oprpc "github.com/ethereum-optimism/optimism/op-service/rpc"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum-optimism/optimism/op-service/txmgr"
)

func main() {
	app := &cli.App{
		Name:  "rollup-node",
		Usage: "Run op-geth execution layer and op-node consensus layer as a single rollup node",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "l1-rpc",
				Usage:   "L1 RPC endpoint URL (can also be set in TOML config)",
				EnvVars: []string{"L1_RPC"},
			},
			&cli.StringFlag{
				Name:     "l1-beacon",
				Usage:    "L1 Beacon API endpoint URL",
				Required: false,
				EnvVars:  []string{"L1_BEACON"},
			},
			&cli.StringFlag{
				Name:    "rollup-config",
				Usage:   "Path to rollup config JSON file (can also be set in TOML config or auto-discovered from workdir)",
				EnvVars: []string{"ROLLUP_CONFIG"},
			},
			&cli.StringFlag{
				Name:    "genesis",
				Usage:   "Path to genesis JSON file (can also be set in TOML config or auto-discovered from workdir)",
				EnvVars: []string{"GENESIS"},
			},
			&cli.StringFlag{
				Name:    "datadir",
				Usage:   "Data directory for op-geth (can also be set in TOML config or auto-discovered from workdir)",
				EnvVars: []string{"DATADIR"},
			},
			&cli.StringFlag{
				Name:     "jwt-secret",
				Usage:    "Path to JWT secret file (will be created if doesn't exist)",
				Required: false,
				Value:    "jwt.txt",
				EnvVars:  []string{"JWT_SECRET"},
			},
			&cli.StringFlag{
				Name:    "l2-http-addr",
				Usage:   "L2 HTTP RPC address",
				Value:   "127.0.0.1",
				EnvVars: []string{"L2_HTTP_ADDR"},
			},
			&cli.IntFlag{
				Name:    "l2-http-port",
				Usage:   "L2 HTTP RPC port",
				Value:   8545,
				EnvVars: []string{"L2_HTTP_PORT"},
			},
			&cli.StringFlag{
				Name:    "l2-ws-addr",
				Usage:   "L2 WebSocket RPC address",
				Value:   "127.0.0.1",
				EnvVars: []string{"L2_WS_ADDR"},
			},
			&cli.IntFlag{
				Name:    "l2-ws-port",
				Usage:   "L2 WebSocket RPC port",
				Value:   8546,
				EnvVars: []string{"L2_WS_PORT"},
			},
			&cli.StringFlag{
				Name:    "l2-auth-addr",
				Usage:   "L2 Engine API (auth) address",
				Value:   "127.0.0.1",
				EnvVars: []string{"L2_AUTH_ADDR"},
			},
			&cli.IntFlag{
				Name:    "l2-auth-port",
				Usage:   "L2 Engine API (auth) port",
				Value:   8551,
				EnvVars: []string{"L2_AUTH_PORT"},
			},
			&cli.StringFlag{
				Name:    "op-node-rpc-addr",
				Usage:   "op-node RPC address",
				Value:   "127.0.0.1",
				EnvVars: []string{"OP_NODE_RPC_ADDR"},
			},
			&cli.IntFlag{
				Name:    "op-node-rpc-port",
				Usage:   "op-node RPC port",
				Value:   9545,
				EnvVars: []string{"OP_NODE_RPC_PORT"},
			},
			&cli.BoolFlag{
				Name:    "sequencer",
				Usage:   "Enable sequencer mode",
				Value:   false,
				EnvVars: []string{"SEQUENCER"},
			},
			&cli.StringFlag{
				Name:     "l1-chain-config",
				Usage:    "Path to L1 chain config JSON file (optional, will try known chains if not provided)",
				Required: false,
				EnvVars:  []string{"L1_CHAIN_CONFIG"},
			},
			&cli.StringFlag{
				Name:    "workdir",
				Usage:   "Path to deployment output directory for auto-discovering rollup.json, genesis.json, l1-chainconfig.json, op-geth-data, and deployment_state.json",
				EnvVars: []string{"WORKDIR"},
			},
			&cli.BoolFlag{
				Name:    "log-to-file",
				Usage:   "Write logs to <workdir>/logs/node.log in addition to stdout (requires workdir)",
				Value:   false,
				EnvVars: []string{"LOG_TO_FILE"},
			},
			// Batcher flags
			&cli.BoolFlag{
				Name:    "with-batcher",
				Usage:   "Enable batcher (batch submitter) in the same process",
				Value:   false,
				EnvVars: []string{"WITH_BATCHER"},
			},
			&cli.StringFlag{
				Name:    "batcher-private-key",
				Usage:   "Private key for batcher to sign batch transactions (required if --with-batcher is enabled)",
				EnvVars: []string{"BATCHER_PRIVATE_KEY"},
			},
			&cli.DurationFlag{
				Name:    "batcher-poll-interval",
				Usage:   "How often the batcher polls L2 for new blocks",
				Value:   2 * time.Second,
				EnvVars: []string{"BATCHER_POLL_INTERVAL"},
			},
			&cli.Uint64Flag{
				Name:    "batcher-max-channel-duration",
				Usage:   "Maximum L1 blocks to keep a channel open (0 = disabled)",
				Value:   0,
				EnvVars: []string{"BATCHER_MAX_CHANNEL_DURATION"},
			},
			// Proposer flags
			&cli.BoolFlag{
				Name:    "with-proposer",
				Usage:   "Enable proposer (L2 output submitter) in the same process",
				Value:   false,
				EnvVars: []string{"WITH_PROPOSER"},
			},
			&cli.StringFlag{
				Name:    "proposer-private-key",
				Usage:   "Private key for proposer to sign proposals (required if --with-proposer is enabled)",
				EnvVars: []string{"PROPOSER_PRIVATE_KEY"},
			},
			&cli.StringFlag{
				Name:    "dispute-game-factory-address",
				Usage:   "DisputeGameFactory contract address on L1 (required if --with-proposer is enabled)",
				EnvVars: []string{"DISPUTE_GAME_FACTORY_ADDRESS"},
			},
			&cli.DurationFlag{
				Name:    "proposer-proposal-interval",
				Usage:   "Delay between submitting L2 output proposals",
				Value:   2 * time.Minute,
				EnvVars: []string{"PROPOSER_PROPOSAL_INTERVAL"},
			},
			&cli.UintFlag{
				Name:    "proposer-game-type",
				Usage:   "Dispute game type (1 = permissioned)",
				Value:   1,
				EnvVars: []string{"PROPOSER_GAME_TYPE"},
			},
			// Master key for deriving batcher/proposer keys
			&cli.StringFlag{
				Name:    "master-private-key",
				Usage:   "Master private key from which batcher and proposer keys are derived (used when individual keys are not set)",
				EnvVars: []string{"MASTER_PRIVATE_KEY"},
			},
			// Config file
			&cli.StringFlag{
				Name:    "config",
				Usage:   "Path to TOML config file for overriding subsystem defaults (batcher, proposer, op-node)",
				EnvVars: []string{"ROLLUP_NODE_CONFIG"},
			},
			// Consensus health watchdog flags
			&cli.DurationFlag{
				Name:    "consensus-monitor-window",
				Usage:   "Time window for counting consensus engine errors before triggering a restart",
				Value:   2 * time.Minute,
				EnvVars: []string{"CONSENSUS_MONITOR_WINDOW"},
			},
			&cli.IntFlag{
				Name:    "consensus-monitor-threshold",
				Usage:   "Number of 'Engine failed temporarily' errors within the window to trigger a restart",
				Value:   10,
				EnvVars: []string{"CONSENSUS_MONITOR_THRESHOLD"},
			},
			&cli.IntFlag{
				Name:    "consensus-max-restarts",
				Usage:   "Maximum number of consensus layer restarts within the restart window before shutting down",
				Value:   3,
				EnvVars: []string{"CONSENSUS_MAX_RESTARTS"},
			},
			&cli.DurationFlag{
				Name:    "consensus-restart-window",
				Usage:   "Time window for counting consensus layer restarts (circuit breaker window)",
				Value:   30 * time.Minute,
				EnvVars: []string{"CONSENSUS_RESTART_WINDOW"},
			},
			&cli.DurationFlag{
				Name:    "consensus-restart-cooldown",
				Usage:   "Delay between stopping and restarting the consensus layer",
				Value:   5 * time.Second,
				EnvVars: []string{"CONSENSUS_RESTART_COOLDOWN"},
			},
		},
		Action: runRollupNode,
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func runRollupNode(cliCtx *cli.Context) error {
	// Setup logging — logWriter is used for both the default logger and the
	// consensus layer logger; it starts as stdout and may be upgraded to a
	// multi-writer if --log-to-file is enabled.
	logWriter := io.Writer(os.Stdout)
	log.SetDefault(log.NewLogger(log.NewTerminalHandler(logWriter, true)))

	// Create context with cancellation
	mainCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Setup signal handling
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigChan
		log.Info("Received signal, shutting down...", "signal", sig)
		cancel()
	}()

	// Load optional TOML config file
	var tomlCfg *RollupNodeConfig
	if configPath := cliCtx.String("config"); configPath != "" {
		var err error
		tomlCfg, err = loadConfig(configPath)
		if err != nil {
			return fmt.Errorf("failed to load config file: %w", err)
		}
		log.Info("Loaded TOML config file", "path", configPath)
	}

	// CLI --workdir overrides TOML workdir and triggers auto-discovery.
	if cliCtx.IsSet("workdir") {
		cliWorkdir := cliCtx.String("workdir")
		if tomlCfg == nil {
			tomlCfg = &RollupNodeConfig{configDir: "."}
		}
		tomlCfg.Workdir = &cliWorkdir
		if err := tomlCfg.resolveWorkdir(); err != nil {
			return fmt.Errorf("failed to resolve --workdir: %w", err)
		}
		log.Info("Using workdir from CLI flag", "workdir", cliWorkdir)
	}

	// Setup log-to-file if requested.
	logToFile := CoreBool(cliCtx.IsSet("log-to-file"), cliCtx.Bool("log-to-file"),
		func() *bool {
			if tomlCfg != nil {
				return tomlCfg.LogToFile
			}
			return nil
		}(), false)

	if logToFile {
		// Determine the resolved workdir path for the log directory.
		var resolvedWorkdir string
		if tomlCfg != nil && tomlCfg.Workdir != nil {
			resolvedWorkdir = tomlCfg.resolvePath(*tomlCfg.Workdir)
		}
		if resolvedWorkdir == "" {
			return fmt.Errorf("--log-to-file requires a workdir (set via --workdir flag or workdir in config file)")
		}

		logDir := filepath.Join(resolvedWorkdir, "logs")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			return fmt.Errorf("failed to create log directory %s: %w", logDir, err)
		}

		logPath := filepath.Join(logDir, "node.log")
		logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return fmt.Errorf("failed to open log file %s: %w", logPath, err)
		}
		defer logFile.Close()

		logWriter = io.MultiWriter(os.Stdout, logFile)
		log.SetDefault(log.NewLogger(log.NewTerminalHandler(logWriter, true)))
		log.Info("Logging to file", "path", logPath)
	}

	// Resolve global log level from config and reconfigure the default logger.
	// Per-component levels (execution, consensus, batcher, proposer) fall back
	// to this when not explicitly set.
	globalLogLevel := slog.LevelInfo
	if tomlCfg != nil && tomlCfg.LogLevel != nil {
		globalLogLevel = parseLogLevel(*tomlCfg.LogLevel)
	}
	log.SetDefault(log.NewLogger(log.NewTerminalHandlerWithLevel(logWriter, globalLogLevel, true)))

	// Resolve core settings with precedence: CLI > TOML (incl. workdir auto-discovery) > defaults
	var tomlL1RPC, tomlL1Beacon, tomlL1ChainConfig, tomlRollupConfig, tomlGenesis, tomlDatadir, tomlJWTSecret *string
	var tomlSequencer *bool
	if tomlCfg != nil {
		tomlL1RPC = tomlCfg.L1RPC
		tomlL1Beacon = tomlCfg.L1Beacon
		tomlL1ChainConfig = tomlCfg.L1ChainConfig
		tomlRollupConfig = tomlCfg.RollupConfig
		tomlGenesis = tomlCfg.Genesis
		tomlDatadir = tomlCfg.Datadir
		tomlJWTSecret = tomlCfg.JWTSecret
		tomlSequencer = tomlCfg.Sequencer
	}

	resolvedL1RPC := CoreSetting(cliCtx.IsSet("l1-rpc"), cliCtx.String("l1-rpc"), tomlL1RPC, "")
	resolvedL1Beacon := CoreSetting(cliCtx.IsSet("l1-beacon"), cliCtx.String("l1-beacon"), tomlL1Beacon, "")
	resolvedL1ChainConfig := CoreSetting(cliCtx.IsSet("l1-chain-config"), cliCtx.String("l1-chain-config"), tomlL1ChainConfig, "")
	resolvedRollupConfig := CoreSetting(cliCtx.IsSet("rollup-config"), cliCtx.String("rollup-config"), tomlRollupConfig, "")
	resolvedGenesis := CoreSetting(cliCtx.IsSet("genesis"), cliCtx.String("genesis"), tomlGenesis, "")
	resolvedDatadir := CoreSetting(cliCtx.IsSet("datadir"), cliCtx.String("datadir"), tomlDatadir, "")
	resolvedJWTSecret := CoreSetting(cliCtx.IsSet("jwt-secret"), cliCtx.String("jwt-secret"), tomlJWTSecret, "jwt.txt")
	resolvedSequencer := CoreBool(cliCtx.IsSet("sequencer"), cliCtx.Bool("sequencer"), tomlSequencer, false)

	// Validate required core settings
	if resolvedL1RPC == "" {
		return fmt.Errorf("l1-rpc is required (set via --l1-rpc flag or l1_rpc in config file)")
	}
	if resolvedRollupConfig == "" {
		return fmt.Errorf("rollup-config is required (set via --rollup-config flag, rollup_config in config file, or workdir auto-discovery)")
	}
	if resolvedGenesis == "" {
		return fmt.Errorf("genesis is required (set via --genesis flag, genesis in config file, or workdir auto-discovery)")
	}
	if resolvedDatadir == "" {
		return fmt.Errorf("datadir is required (set via --datadir flag, datadir in config file, or workdir auto-discovery)")
	}

	// Resolve batcher/proposer enable flags and private keys
	withBatcher := CoreBool(cliCtx.IsSet("with-batcher"), cliCtx.Bool("with-batcher"),
		func() *bool {
			if tomlCfg != nil && tomlCfg.Batcher != nil {
				return tomlCfg.Batcher.Enabled
			}
			return nil
		}(), false)

	batcherPrivateKey := CoreSetting(cliCtx.IsSet("batcher-private-key"), cliCtx.String("batcher-private-key"),
		func() *string {
			if tomlCfg != nil && tomlCfg.Batcher != nil {
				return tomlCfg.Batcher.PrivateKey
			}
			return nil
		}(), "")

	withProposer := CoreBool(cliCtx.IsSet("with-proposer"), cliCtx.Bool("with-proposer"),
		func() *bool {
			if tomlCfg != nil && tomlCfg.Proposer != nil {
				return tomlCfg.Proposer.Enabled
			}
			return nil
		}(), false)

	proposerPrivateKey := CoreSetting(cliCtx.IsSet("proposer-private-key"), cliCtx.String("proposer-private-key"),
		func() *string {
			if tomlCfg != nil && tomlCfg.Proposer != nil {
				return tomlCfg.Proposer.PrivateKey
			}
			return nil
		}(), "")

	proposerDGFAddress := CoreSetting(cliCtx.IsSet("dispute-game-factory-address"), cliCtx.String("dispute-game-factory-address"),
		func() *string {
			if tomlCfg != nil && tomlCfg.Proposer != nil {
				return tomlCfg.Proposer.DGFAddress
			}
			return nil
		}(), "")

	// Derive batcher/proposer keys from master key when not explicitly set
	masterPrivateKey := CoreSetting(cliCtx.IsSet("master-private-key"), cliCtx.String("master-private-key"),
		func() *string {
			if tomlCfg != nil {
				return tomlCfg.MasterPrivateKey
			}
			return nil
		}(), "")

	if masterPrivateKey != "" {
		if batcherPrivateKey == "" && withBatcher {
			derivedKey, derivedAddr, err := keyderive.DeriveKey(masterPrivateKey, keyderive.RoleBatcher)
			if err != nil {
				return fmt.Errorf("failed to derive batcher key from master key: %w", err)
			}
			batcherPrivateKey = derivedKey
			log.Info("Derived batcher private key from master key", "address", derivedAddr.Hex())
		}
		if proposerPrivateKey == "" && withProposer {
			derivedKey, derivedAddr, err := keyderive.DeriveKey(masterPrivateKey, keyderive.RoleProposer)
			if err != nil {
				return fmt.Errorf("failed to derive proposer key from master key: %w", err)
			}
			proposerPrivateKey = derivedKey
			log.Info("Derived proposer private key from master key", "address", derivedAddr.Hex())
		}
	}

	// Ensure JWT secret exists
	if err := ensureJWTSecret(resolvedJWTSecret); err != nil {
		return fmt.Errorf("failed to ensure JWT secret: %w", err)
	}

	// Load genesis
	genesis, err := loadGenesis(resolvedGenesis)
	if err != nil {
		return fmt.Errorf("failed to load genesis: %w", err)
	}

	// Validate batcher/proposer settings early
	if withBatcher && batcherPrivateKey == "" {
		return fmt.Errorf("batcher private key is required when batcher is enabled (set via --batcher-private-key, [batcher] private_key, or --master-private-key)")
	}
	if withProposer {
		if proposerPrivateKey == "" {
			return fmt.Errorf("proposer private key is required when proposer is enabled (set via --proposer-private-key, [proposer] private_key, or --master-private-key)")
		}
		if proposerDGFAddress == "" {
			return fmt.Errorf("dispute-game-factory-address is required when proposer is enabled (set via --dispute-game-factory-address, [proposer] dgf_address in config, or workdir auto-discovery)")
		}
	}

	// Warn if batcher and proposer ended up with the same key (nonce contention)
	if withBatcher && withProposer && batcherPrivateKey != "" && proposerPrivateKey != "" {
		bk := strings.TrimPrefix(batcherPrivateKey, "0x")
		pk := strings.TrimPrefix(proposerPrivateKey, "0x")
		if strings.EqualFold(bk, pk) {
			log.Warn("Batcher and proposer are using the same private key -- this causes L1 nonce contention. " +
				"Use --master-private-key to auto-derive separate keys, or set distinct --batcher-private-key and --proposer-private-key.")
		}
	}

	// Count total startup steps for logging
	totalSteps := 4
	if withBatcher {
		totalSteps++
	}
	if withProposer {
		totalSteps++
	}

	// ── Phase 1: Start op-geth (stays up for the lifetime of the process) ──

	logStep(fmt.Sprintf("STEP 1/%d: Initializing op-geth datadir if needed...", totalSteps))
	if err := initializeOpGeth(resolvedDatadir, genesis); err != nil {
		return fmt.Errorf("failed to initialize op-geth: %w", err)
	}

	// Resolve execution layer log level: [execution.log] > log_level > info
	execLogLevel := globalLogLevel
	if tomlCfg != nil && tomlCfg.Execution != nil && tomlCfg.Execution.Log != nil && tomlCfg.Execution.Log.Level != nil {
		execLogLevel = parseLogLevel(*tomlCfg.Execution.Log.Level)
	}

	logStep(fmt.Sprintf("STEP 2/%d: Starting op-geth execution layer...", totalSteps))
	gethNode, err := startOpGeth(mainCtx, cliCtx, resolvedDatadir, resolvedJWTSecret, genesis, logWriter, execLogLevel)
	if err != nil {
		return fmt.Errorf("failed to start op-geth: %w", err)
	}
	defer func() {
		log.Info("Stopping op-geth...")
		if err := gethNode.Close(); err != nil {
			log.Error("Error closing op-geth", "err", err)
		}
	}()

	// Restore the default logger after startOpGeth overwrote it with the
	// [EXECUTION]-prefixed logger so that top-level messages (step logs,
	// health monitor, shutdown) still go through logWriter.
	log.SetDefault(log.NewLogger(log.NewTerminalHandlerWithLevel(logWriter, globalLogLevel, true)))

	logStep(fmt.Sprintf("STEP 3/%d: Waiting for op-geth to be ready...", totalSteps))
	if err := waitForGethReady(mainCtx, cliCtx); err != nil {
		return fmt.Errorf("op-geth failed to become ready: %w", err)
	}

	// Start execution layer health monitoring (independent of consensus restarts)
	go monitorExecutionLayer(mainCtx, cancel, cliCtx)

	jwtPath := resolvedJWTSecret
	engineEndpoint := fmt.Sprintf("http://%s:%d", cliCtx.String("l2-auth-addr"), cliCtx.Int("l2-auth-port"))

	// Read consensus watchdog configuration
	monitorWindow := cliCtx.Duration("consensus-monitor-window")
	monitorThreshold := cliCtx.Int("consensus-monitor-threshold")
	maxRestarts := cliCtx.Int("consensus-max-restarts")
	restartWindow := cliCtx.Duration("consensus-restart-window")
	restartCooldown := cliCtx.Duration("consensus-restart-cooldown")

	log.Info("Consensus health watchdog configured",
		"monitor_window", monitorWindow,
		"monitor_threshold", monitorThreshold,
		"max_restarts", maxRestarts,
		"restart_window", restartWindow,
		"restart_cooldown", restartCooldown)

	// ── Phase 2: Consensus layer restart loop (op-node + batcher + proposer) ──

	tracker := &restartTracker{
		maxRestarts: maxRestarts,
		window:      restartWindow,
	}

	iteration := 0
	for {
		iteration++

		// Check for cancellation before starting a new iteration
		select {
		case <-mainCtx.Done():
			logStep("Shutting down rollup node...")
			return nil
		default:
		}

		restartCh := make(chan struct{}, 1)

		// Create the consensus logger chain: op-node -> consensusMonitor -> prefixHandler -> output
		consensusLogCfg := oplog.DefaultCLIConfig()
		consensusLogCfg.Level = globalLogLevel
		if tomlCfg != nil && tomlCfg.Node != nil && tomlCfg.Node.Log != nil {
			tomlCfg.Node.Log.applyToLog(&consensusLogCfg)
		}
		baseOpNodeHandler := oplog.NewLogHandler(logWriter, consensusLogCfg)
		prefixed := &prefixHandler{Handler: baseOpNodeHandler, prefix: "[CONSENSUS]"}
		monitor := newConsensusMonitor(prefixed, monitorWindow, monitorThreshold, restartCh)

		// Start op-node
		if iteration == 1 {
			logStep(fmt.Sprintf("STEP 4/%d: Starting op-node consensus layer...", totalSteps))
		} else {
			logStep(fmt.Sprintf("Restarting op-node consensus layer (attempt %d)...", iteration))
		}
		opNode, err := startOpNode(mainCtx, cliCtx, engineEndpoint, jwtPath, monitor, tomlCfg, resolvedL1RPC, resolvedL1Beacon, resolvedL1ChainConfig, resolvedRollupConfig, resolvedDatadir, resolvedSequencer)
		if err != nil {
			return fmt.Errorf("failed to start op-node: %w", err)
		}

		if iteration == 1 {
			logStep("✓ Rollup node started successfully!")
			log.Info("op-geth HTTP RPC", "endpoint", fmt.Sprintf("http://%s:%d", cliCtx.String("l2-http-addr"), cliCtx.Int("l2-http-port")))
			log.Info("op-geth WebSocket RPC", "endpoint", fmt.Sprintf("ws://%s:%d", cliCtx.String("l2-ws-addr"), cliCtx.Int("l2-ws-port")))
			log.Info("op-node RPC", "endpoint", fmt.Sprintf("http://%s:%d", cliCtx.String("op-node-rpc-addr"), cliCtx.Int("op-node-rpc-port")))
		} else {
			logStep("✓ Consensus layer restarted successfully!")
		}

		// Start batcher (optional)
		var batcherSvc *batcher.BatcherService
		if withBatcher {
			// Wait a moment for op-node RPC to be ready
			time.Sleep(2 * time.Second)

			currentStep := 5
			if iteration == 1 {
				logStep(fmt.Sprintf("STEP %d/%d: Starting batcher...", currentStep, totalSteps))
			} else {
				logStep("Restarting batcher...")
			}

			batcherSvc, err = startBatcher(mainCtx, cliCtx, tomlCfg, resolvedL1RPC, batcherPrivateKey, logWriter, globalLogLevel)
			if err != nil {
				stopConsensusLayer(nil, nil, opNode)
				return fmt.Errorf("failed to start batcher: %w", err)
			}

			if iteration == 1 {
				logStep("✓ Batcher started successfully!")
				log.Info("Batcher RPC", "endpoint", "http://127.0.0.1:8548")
			}
		}

		// Start proposer (optional)
		var proposerSvc *ps.ProposerService
		if withProposer {
			// Wait a moment for op-node RPC to be ready (if batcher didn't already wait)
			if !withBatcher {
				time.Sleep(2 * time.Second)
			}

			currentStep := 5
			if withBatcher {
				currentStep = 6
			}
			if iteration == 1 {
				logStep(fmt.Sprintf("STEP %d/%d: Starting proposer...", currentStep, totalSteps))
			} else {
				logStep("Restarting proposer...")
			}

			proposerSvc, err = startProposer(mainCtx, cliCtx, tomlCfg, resolvedL1RPC, proposerPrivateKey, proposerDGFAddress, logWriter, globalLogLevel)
			if err != nil {
				stopConsensusLayer(nil, batcherSvc, opNode)
				return fmt.Errorf("failed to start proposer: %w", err)
			}

			if iteration == 1 {
				logStep("✓ Proposer started successfully!")
				log.Info("Proposer RPC", "endpoint", proposerSvc.HTTPEndpoint())
			}
		}

		// Wait for shutdown signal or consensus health watchdog restart signal
		select {
		case <-mainCtx.Done():
			// Clean shutdown requested (SIGINT/SIGTERM or execution layer failure)
			stopConsensusLayer(proposerSvc, batcherSvc, opNode)
			logStep("Shutting down rollup node...")
			return nil

		case <-restartCh:
			// Consensus health watchdog triggered a restart
			log.Warn("Consensus health watchdog triggered restart",
				"iteration", iteration,
				"restarts_in_window", len(tracker.timestamps))

			stopConsensusLayer(proposerSvc, batcherSvc, opNode)

			// Check circuit breaker before restarting
			if !tracker.canRestart() {
				log.Error("Circuit breaker tripped: too many consensus restarts, shutting down",
					"max_restarts", maxRestarts,
					"restart_window", restartWindow,
					"restarts", len(tracker.timestamps))
				return fmt.Errorf("consensus layer failed %d times in %v, shutting down", maxRestarts, restartWindow)
			}

			log.Info("Cooling down before consensus layer restart...",
				"cooldown", restartCooldown,
				"restarts_so_far", len(tracker.timestamps))
			time.Sleep(restartCooldown)
			log.Info("Restarting consensus layer...")
		}
	}
}

// prefixHandler wraps a slog.Handler to add a prefix to log messages
type prefixHandler struct {
	slog.Handler
	prefix string
}

func (h *prefixHandler) Handle(ctx context.Context, r slog.Record) error {
	// Prepend prefix to the message
	r.Message = h.prefix + " " + r.Message
	return h.Handler.Handle(ctx, r)
}

func (h *prefixHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &prefixHandler{
		Handler: h.Handler.WithAttrs(attrs),
		prefix:  h.prefix,
	}
}

func (h *prefixHandler) WithGroup(name string) slog.Handler {
	return &prefixHandler{
		Handler: h.Handler.WithGroup(name),
		prefix:  h.prefix,
	}
}

// consensusMonitorState holds the shared mutable state for consensus error tracking.
type consensusMonitorState struct {
	mu        sync.Mutex
	errors    []time.Time
	triggered bool
}

// consensusMonitor wraps an slog.Handler to detect consensus engine error loops.
// When "Engine failed temporarily" errors exceed a threshold within a sliding time window,
// it signals a restart via restartCh.
type consensusMonitor struct {
	slog.Handler
	state     *consensusMonitorState
	window    time.Duration
	threshold int
	restartCh chan<- struct{}
}

func newConsensusMonitor(handler slog.Handler, window time.Duration, threshold int, restartCh chan<- struct{}) *consensusMonitor {
	return &consensusMonitor{
		Handler:   handler,
		state:     &consensusMonitorState{},
		window:    window,
		threshold: threshold,
		restartCh: restartCh,
	}
}

func (m *consensusMonitor) Handle(ctx context.Context, r slog.Record) error {
	// Always pass through to the wrapped handler
	err := m.Handler.Handle(ctx, r)

	// Only inspect error-level messages for the target pattern
	if r.Level >= slog.LevelError && strings.Contains(r.Message, "Engine failed temporarily") {
		m.state.mu.Lock()
		defer m.state.mu.Unlock()

		now := time.Now()
		m.state.errors = append(m.state.errors, now)

		// Prune entries outside the sliding window
		cutoff := now.Add(-m.window)
		start := 0
		for start < len(m.state.errors) && m.state.errors[start].Before(cutoff) {
			start++
		}
		if start > 0 {
			m.state.errors = m.state.errors[start:]
		}

		if len(m.state.errors) >= m.threshold && !m.state.triggered {
			m.state.triggered = true
			log.Error("Consensus error loop detected",
				"errors_in_window", len(m.state.errors),
				"window", m.window,
				"threshold", m.threshold)
			select {
			case m.restartCh <- struct{}{}:
			default:
			}
		}
	}

	return err
}

func (m *consensusMonitor) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &consensusMonitor{
		Handler:   m.Handler.WithAttrs(attrs),
		state:     m.state, // share state across derivative handlers
		window:    m.window,
		threshold: m.threshold,
		restartCh: m.restartCh,
	}
}

func (m *consensusMonitor) WithGroup(name string) slog.Handler {
	return &consensusMonitor{
		Handler:   m.Handler.WithGroup(name),
		state:     m.state, // share state across derivative handlers
		window:    m.window,
		threshold: m.threshold,
		restartCh: m.restartCh,
	}
}

// restartTracker tracks consensus restart timestamps and enforces a circuit breaker.
// If the restart count within the window reaches maxRestarts, it signals that the
// node should shut down rather than restart again.
type restartTracker struct {
	timestamps  []time.Time
	maxRestarts int
	window      time.Duration
}

// canRestart records a restart attempt and returns true if the restart is allowed,
// or false if the circuit breaker limit has been reached (too many restarts in window).
func (rt *restartTracker) canRestart() bool {
	now := time.Now()

	// Prune entries outside the window
	cutoff := now.Add(-rt.window)
	start := 0
	for start < len(rt.timestamps) && rt.timestamps[start].Before(cutoff) {
		start++
	}
	if start > 0 {
		rt.timestamps = rt.timestamps[start:]
	}

	// Check if we've already hit the limit
	if len(rt.timestamps) >= rt.maxRestarts {
		return false
	}

	// Record this restart
	rt.timestamps = append(rt.timestamps, now)
	return true
}

// stopConsensusLayer gracefully stops proposer, batcher, and op-node in reverse order.
func stopConsensusLayer(proposerSvc *ps.ProposerService, batcherSvc *batcher.BatcherService, opNode *opnode.OpNode) {
	const stopTimeout = 10 * time.Second

	if proposerSvc != nil {
		log.Info("Stopping proposer...")
		stopCtx, stopCancel := context.WithTimeout(context.Background(), stopTimeout)
		if err := proposerSvc.Stop(stopCtx); err != nil {
			log.Error("Error stopping proposer", "err", err)
		}
		stopCancel()
	}

	if batcherSvc != nil {
		log.Info("Stopping batcher...")
		stopCtx, stopCancel := context.WithTimeout(context.Background(), stopTimeout)
		if err := batcherSvc.Stop(stopCtx); err != nil {
			log.Error("Error stopping batcher", "err", err)
		}
		stopCancel()
	}

	if opNode != nil {
		log.Info("Stopping op-node...")
		stopCtx, stopCancel := context.WithTimeout(context.Background(), stopTimeout)
		if err := opNode.Stop(stopCtx); err != nil {
			log.Error("Error stopping op-node", "err", err)
		}
		stopCancel()
	}
}

// logStep logs a highlighted step message
func logStep(msg string) {
	// Use ANSI color codes for highlighting (bold cyan)
	const boldCyan = "\033[1;36m"
	const reset = "\033[0m"
	fmt.Fprintf(os.Stderr, "%s%s%s\n", boldCyan, msg, reset)
	log.Info(msg)
}

func ensureJWTSecret(jwtPath string) error {
	// Check if file exists
	if _, err := os.Stat(jwtPath); err == nil {
		log.Info("Using existing JWT secret", "path", jwtPath)
		return nil
	}

	// Generate new JWT secret
	log.Info("Generating new JWT secret", "path", jwtPath)
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return fmt.Errorf("failed to generate random secret: %w", err)
	}

	// Write hex-encoded secret to file
	hexSecret := hex.EncodeToString(secret)
	if err := os.WriteFile(jwtPath, []byte(hexSecret), 0o600); err != nil {
		return fmt.Errorf("failed to write JWT secret: %w", err)
	}

	log.Info("Generated JWT secret", "path", jwtPath)
	return nil
}

func loadGenesis(genesisPath string) (*core.Genesis, error) {
	data, err := os.ReadFile(genesisPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read genesis file: %w", err)
	}

	var genesis core.Genesis
	if err := genesis.UnmarshalJSON(data); err != nil {
		return nil, fmt.Errorf("failed to parse genesis JSON: %w", err)
	}

	return &genesis, nil
}

func initializeOpGeth(datadir string, genesis *core.Genesis) error {
	// Create minimal node config just to access database opening functionality
	nodeCfg := &node.Config{
		DataDir: datadir,
	}

	// Create node stack to access database
	stack, err := node.New(nodeCfg)
	if err != nil {
		return fmt.Errorf("failed to create node for initialization: %w", err)
	}
	defer stack.Close()

	// Open the chain database
	chaindb, err := stack.OpenDatabaseWithOptions("chaindata", node.DatabaseOptions{})
	if err != nil {
		return fmt.Errorf("failed to open chain database: %w", err)
	}
	defer chaindb.Close()

	// Check if genesis block already exists
	genesisHash := rawdb.ReadCanonicalHash(chaindb, 0)
	if genesisHash != (common.Hash{}) {
		log.Info("op-geth datadir already initialized", "genesis_hash", genesisHash)
		return nil
	}

	log.Info("Initializing op-geth datadir with genesis block...")

	// Create trie database for initialization
	triedb := triedb.NewDatabase(chaindb, &triedb.Config{
		Preimages: false,
		IsVerkle:  genesis.IsVerkle(),
	})
	defer triedb.Close()

	// Initialize genesis block
	var overrides core.ChainOverrides
	_, hash, compatErr, err := core.SetupGenesisBlockWithOverride(chaindb, triedb, genesis, &overrides)
	if err != nil {
		return fmt.Errorf("failed to write genesis block: %w", err)
	}
	if compatErr != nil {
		return fmt.Errorf("failed to write chain config: %w", compatErr)
	}

	log.Info("Successfully initialized op-geth datadir", "genesis_hash", hash)
	return nil
}

func startOpGeth(ctx context.Context, cliCtx *cli.Context, datadir, jwtSecret string, genesis *core.Genesis, logWriter io.Writer, logLevel slog.Level) (*node.Node, error) {
	// Set up op-geth logger with [EXECUTION] prefix and configured level
	baseHandler := log.NewTerminalHandlerWithLevel(logWriter, logLevel, true)
	prefixedHandler := &prefixHandler{Handler: baseHandler, prefix: "[EXECUTION]"}
	gethLogger := log.NewLogger(prefixedHandler)
	log.SetDefault(gethLogger)

	// Create node config
	nodeCfg := &node.Config{
		Name:        "rollup-geth",
		DataDir:     datadir,
		HTTPHost:    cliCtx.String("l2-http-addr"),
		HTTPPort:    cliCtx.Int("l2-http-port"),
		WSHost:      cliCtx.String("l2-ws-addr"),
		WSPort:      cliCtx.Int("l2-ws-port"),
		AuthAddr:    cliCtx.String("l2-auth-addr"),
		AuthPort:    cliCtx.Int("l2-auth-port"),
		JWTSecret:   jwtSecret,
		HTTPModules: []string{"debug", "admin", "eth", "txpool", "net", "rpc", "web3", "engine"},
		WSModules:   []string{"debug", "admin", "eth", "txpool", "net", "rpc", "web3", "engine"},
	}

	// Create eth config
	ethCfg := &ethconfig.Config{
		Genesis:     genesis,
		NetworkId:   genesis.Config.ChainID.Uint64(),
		StateScheme: "hash",
		Miner:       miner.DefaultConfig,
	}

	// Create and start node
	stack, err := node.New(nodeCfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create geth node: %w", err)
	}

	// Register Ethereum backend
	backend, err := eth.New(stack, ethCfg)
	if err != nil {
		stack.Close()
		return nil, fmt.Errorf("failed to create eth backend: %w", err)
	}

	// Register catalyst (Engine API)
	if err := catalyst.Register(stack, backend); err != nil {
		stack.Close()
		return nil, fmt.Errorf("failed to register catalyst: %w", err)
	}

	// Start the node
	if err := stack.Start(); err != nil {
		stack.Close()
		return nil, fmt.Errorf("failed to start geth node: %w", err)
	}

	return stack, nil
}

func waitForGethReady(ctx context.Context, cliCtx *cli.Context) error {
	// Try to connect to the RPC endpoint
	endpoint := fmt.Sprintf("http://%s:%d", cliCtx.String("l2-http-addr"), cliCtx.Int("l2-http-port"))

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			client, err := rpc.DialContext(ctx, endpoint)
			if err == nil {
				client.Close()
				log.Info("op-geth is ready")
				return nil
			}
			log.Debug("Waiting for op-geth to be ready...", "endpoint", endpoint)
			time.Sleep(500 * time.Millisecond)
		}
	}
}

// Add this function after waitForGethReady

func monitorExecutionLayer(ctx context.Context, cancel context.CancelFunc, cliCtx *cli.Context) {
	httpAddr := cliCtx.String("l2-http-addr")
	httpPort := cliCtx.Int("l2-http-port")
	endpoint := fmt.Sprintf("http://%s:%d", httpAddr, httpPort)

	const (
		checkInterval = 5 * time.Second
		maxFailures   = 3
		checkTimeout  = 2 * time.Second
	)

	log.Info("Starting execution layer health monitor",
		"addr", httpAddr,
		"port", httpPort,
		"endpoint", endpoint,
		"interval", checkInterval,
		"max_failures", maxFailures)

	consecutiveFailures := 0
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkCtx, checkCancel := context.WithTimeout(ctx, checkTimeout)
			client, err := rpc.DialContext(checkCtx, endpoint)
			if err != nil {
				checkCancel()
				consecutiveFailures++
				log.Warn("Execution layer health check failed",
					"addr", httpAddr,
					"port", httpPort,
					"error", err,
					"consecutive_failures", consecutiveFailures)

				if consecutiveFailures >= maxFailures {
					log.Error("Execution layer unresponsive, shutting down",
						"addr", httpAddr,
						"port", httpPort,
						"failures", consecutiveFailures)
					cancel()
					return
				}
				continue
			}

			// Optionally verify with an RPC call
			var blockNumber string
			err = client.CallContext(checkCtx, &blockNumber, "eth_blockNumber")
			client.Close()
			checkCancel()

			if err != nil {
				consecutiveFailures++
				log.Warn("Execution layer RPC call failed",
					"addr", httpAddr,
					"port", httpPort,
					"error", err,
					"consecutive_failures", consecutiveFailures)

				if consecutiveFailures >= maxFailures {
					log.Error("Execution layer unresponsive, shutting down",
						"addr", httpAddr,
						"port", httpPort,
						"failures", consecutiveFailures)
					cancel()
					return
				}
				continue
			}

			// Reset on success
			if consecutiveFailures > 0 {
				log.Info("Execution layer health restored",
					"addr", httpAddr,
					"port", httpPort,
					"block", blockNumber)
			}
			consecutiveFailures = 0
		}
	}
}

func startOpNode(ctx context.Context, cliCtx *cli.Context, engineEndpoint, jwtPath string, logHandler slog.Handler, tomlCfg *RollupNodeConfig, l1RPC, l1Beacon, l1ChainConfigPath, rollupConfigPath, datadir string, sequencer bool) (*opnode.OpNode, error) {
	// Load rollup config
	rollupCfg, err := loadRollupConfig(rollupConfigPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load rollup config: %w", err)
	}

	// Read JWT secret
	jwtSecret := readJWTSecret(jwtPath)

	// Get L1 chain config
	l1ChainConfig, err := getL1ChainConfigResolved(rollupCfg.L1ChainID, l1ChainConfigPath)
	if err != nil {
		return nil, fmt.Errorf("failed to get L1 chain config: %w", err)
	}

	// Create op-node config with RSK defaults
	nodeCfg := &config.Config{
		L1: &config.L1EndpointConfig{
			L1NodeAddr:       l1RPC,
			L1TrustRPC:       true,                 // RSK default: trust L1 RPC for PoW chains
			L1RPCKind:        sources.RPCKindBasic, // RSK default: doesn't support eth_getBlockReceipts
			RateLimit:        0,
			BatchSize:        20,
			HttpPollInterval: time.Millisecond * 100,
			MaxConcurrency:   10,
			CacheSize:        0,
		},
		L2: &config.L2EndpointConfig{
			L2EngineAddr:      engineEndpoint,
			L2EngineJWTSecret: jwtSecret,
		},
		Driver: driver.Config{
			VerifierConfDepth:  4, // RSK default: stay 4 L1 blocks (~2 min) behind the tip to avoid reorg-related receipt fetch failures
			SequencerEnabled:   sequencer,
			SequencerConfDepth: 2,
		},
		Rollup:            *rollupCfg,
		L1ChainConfig:     l1ChainConfig,
		ConfigPersistence: config.DisabledConfigPersistence{},
		RPC: oprpc.CLIConfig{
			ListenAddr:  "127.0.0.1",
			ListenPort:  9545,
			EnableAdmin: true,
		},
		Sync: opsync.Config{
			SyncMode:           opsync.CLSync,
			SkipSyncStartCheck: true, // RSK default: skip L1-origin sanity checks
		},
		L1EpochPollInterval: 0, // RSK default: disabled
		SafeDBPath:          filepath.Join(datadir, "safedb"),
		InteropConfig:       &interop.Config{},
		Cancel: func(err error) {
			log.Warn("op-node requested shutdown", "err", err)
		},
	}

	// Set Beacon config with RSK defaults
	l1BeaconAddr := l1Beacon
	if l1BeaconAddr == "" {
		l1BeaconAddr = "http://localhost:0"
		log.Info("L1 Beacon API not provided, using dummy endpoint (PoW chain, will be ignored)")
	}
	nodeCfg.Beacon = &config.L1BeaconEndpointConfig{
		BeaconAddr:        l1BeaconAddr,
		BeaconCheckIgnore: true, // RSK default: ignore beacon checks for PoW chains
	}

	// Apply TOML config overrides (if provided)
	if tomlCfg != nil {
		tomlCfg.Node.applyToNodeConfig(nodeCfg)
	}

	// Apply CLI flag overrides (highest precedence)
	if cliCtx.IsSet("op-node-rpc-addr") {
		nodeCfg.RPC.ListenAddr = cliCtx.String("op-node-rpc-addr")
	}
	if cliCtx.IsSet("op-node-rpc-port") {
		nodeCfg.RPC.ListenPort = cliCtx.Int("op-node-rpc-port")
	}
	// sequencer already resolved via CoreBool at the top level

	// Create logger from the provided handler (includes [CONSENSUS] prefix and consensus monitor)
	logger := log.NewLogger(logHandler)

	// Create metrics
	metrics := metrics.NewMetrics("rollup-node", nil)

	// Create and start op-node
	opNode, err := opnode.New(ctx, nodeCfg, logger, "", metrics, clock.SystemClock)
	if err != nil {
		return nil, fmt.Errorf("failed to create op-node: %w", err)
	}

	if err := opNode.Start(ctx); err != nil {
		return nil, fmt.Errorf("failed to start op-node: %w", err)
	}

	return opNode, nil
}

func loadRollupConfig(path string) (*rollup.Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read rollup config: %w", err)
	}
	defer file.Close()

	var rollupCfg rollup.Config
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rollupCfg); err != nil {
		return nil, fmt.Errorf("failed to decode rollup config: %w", err)
	}

	return &rollupCfg, nil
}

func readJWTSecret(jwtPath string) [32]byte {
	data, err := os.ReadFile(jwtPath)
	if err != nil {
		panic(fmt.Sprintf("failed to read JWT secret: %v", err))
	}

	// Remove newlines and decode hex
	hexStr := strings.TrimSpace(string(data))
	secret, err := hex.DecodeString(hexStr)
	if err != nil {
		panic(fmt.Sprintf("failed to decode JWT secret: %v", err))
	}

	var secret32 [32]byte
	copy(secret32[:], secret)
	return secret32
}

func getL1ChainConfigResolved(chainID *big.Int, l1ChainConfigPath string) (*params.ChainConfig, error) {
	// First try known chains
	if cfg := opeth.L1ChainConfigByChainID(opeth.ChainIDFromBig(chainID)); cfg != nil {
		log.Info("Using known L1 chain config", "chainID", chainID)
		return cfg, nil
	}

	// If L1 chain config file is provided, load from it
	if l1ChainConfigPath != "" {
		return loadL1ChainConfigFromFile(l1ChainConfigPath, chainID)
	}

	// If no file provided and not a known chain, we need to query L1 RPC
	return nil, fmt.Errorf("L1 chain ID %d is not a known chain. Please provide --l1-chain-config, l1_chain_config in config file, or workdir with l1-chainconfig.json", chainID)
}

func loadL1ChainConfigFromFile(path string, expectedChainID *big.Int) (*params.ChainConfig, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read L1 chain config: %w", err)
	}
	defer file.Close()

	// Try to decode directly as ChainConfig
	var chainConfig params.ChainConfig
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&chainConfig); err == nil {
		if chainConfig.ChainID.Cmp(expectedChainID) != 0 {
			return nil, fmt.Errorf("L1 chain config chain ID mismatch: %v != %v", chainConfig.ChainID, expectedChainID)
		}
		return &chainConfig, nil
	}

	// If that fails, try to load from genesis file format (.config property)
	file.Seek(0, 0)
	var genesis struct {
		Config *params.ChainConfig `json:"config"`
	}
	dec = json.NewDecoder(file)
	if err := dec.Decode(&genesis); err != nil {
		return nil, fmt.Errorf("failed to decode L1 chain config: %w", err)
	}
	if genesis.Config == nil {
		return nil, fmt.Errorf("L1 chain config file does not contain config")
	}
	if genesis.Config.ChainID.Cmp(expectedChainID) != 0 {
		return nil, fmt.Errorf("L1 chain config chain ID mismatch: %v != %v", genesis.Config.ChainID, expectedChainID)
	}
	return genesis.Config, nil
}

// rskAlreadyPublishedErrs lists RSK-specific RPC error messages that indicate
// a transaction is already in the mempool. These map to go-ethereum's
// txpool.ErrAlreadyKnown ("already known") which uses different wording on RSK.
var rskAlreadyPublishedErrs = []string{
	"pending transaction with same hash already exists",
}

// gasPriceSuggester is implemented by ethclient.Client but not part of the txmgr.ETHBackend interface.
type gasPriceSuggester interface {
	SuggestGasPrice(ctx context.Context) (*big.Int, error)
}

// rskGasPriceEstimator is a custom gas price estimator for RSK (PoW chain).
// RSK doesn't support EIP-1559 (no baseFee in headers) or EIP-4844 (no blobs).
// This estimator uses eth_gasPrice as the base fee, with a minimal tip, so
// the txmgr's DynamicFeeTx has gasFeeCap ~= 2 * gasPrice (safe overhead).
func rskGasPriceEstimator(ctx context.Context, backend txmgr.ETHBackend) (*big.Int, *big.Int, *big.Int, error) {
	// Get gas price from eth_gasPrice (legacy gas pricing)
	var gasPrice *big.Int = big.NewInt(0) // default to ~0.065 gwei (RSK minimum gas price)
	// if gps, ok := backend.(gasPriceSuggester); ok {
	// 	var err error
	// 	gasPrice, err = gps.SuggestGasPrice(ctx)
	// 	if err != nil {
	// 		return nil, nil, nil, fmt.Errorf("eth_gasPrice failed: %w", err)
	// 	}
	// } else {
	// 	// Fallback: use a reasonable default for RSK testnet
	// 	gasPrice = big.NewInt(65_164_000) // ~0.065 gwei (RSK minimum gas price)
	// 	log.Warn("Backend doesn't support SuggestGasPrice, using default", "gasPrice", gasPrice)
	// }

	// Use gasPrice as baseFee and a minimal tip (1 wei).
	// The txmgr computes gasFeeCap = baseFee*2 + tip, which gives us ~2x gasPrice headroom.
	tip := big.NewInt(1)

	log.Debug("RSK gas price estimate", "gasPrice", gasPrice, "tip", tip)

	// Return zero blob base fee - RSK doesn't support EIP-4844.
	// Must be non-nil to avoid panic in upstream txmgr metrics (RecordBlobBaseFee).
	return tip, gasPrice, big.NewInt(0), nil
}

// startBatcher starts the batch submitter service
func startBatcher(ctx context.Context, cliCtx *cli.Context, tomlCfg *RollupNodeConfig, l1RPC, privateKey string, logWriter io.Writer, globalLogLevel slog.Level) (*batcher.BatcherService, error) {
	l2RPC := fmt.Sprintf("http://%s:%d", cliCtx.String("l2-http-addr"), cliCtx.Int("l2-http-port"))
	rollupRPC := fmt.Sprintf("http://%s:%d", cliCtx.String("op-node-rpc-addr"), cliCtx.Int("op-node-rpc-port"))

	// Ensure private key has 0x prefix
	if len(privateKey) > 0 && privateKey[0] != '0' {
		privateKey = "0x" + privateKey
	}

	log.Info("Starting batcher",
		"l1_rpc", l1RPC,
		"l2_rpc", l2RPC,
		"rollup_rpc", rollupRPC,
	)

	cfg := &batcher.CLIConfig{
		L1EthRpc:  l1RPC,
		L2EthRpc:  []string{l2RPC},
		RollupRpc: []string{rollupRPC},

		MaxChannelDuration:     0,
		SubSafetyMargin:        10,
		PollInterval:           2 * time.Second,
		MaxPendingTransactions: 1,
		MaxL1TxSize:            120000,
		MaxBlocksPerSpanBatch:  0,
		TargetNumFrames:        1,
		ApproxComprRatio:       0.4,
		Compressor:             "shadow",
		CompressionAlgo:        derive.Zlib,
		Stopped:                false,
		WaitNodeSync:           false,
		CheckRecentTxsDepth:    0,
		BatchType:              0,                  // SingularBatch
		DataAvailabilityType:   flags.CalldataType, // RSK doesn't support blobs

		TxMgrConfig: txmgr.CLIConfig{
			L1RPCURL:                   l1RPC,
			PrivateKey:                 privateKey,
			NumConfirmations:           1,
			SafeAbortNonceTooLowCount:  3,
			FeeLimitMultiplier:         5,
			FeeLimitThresholdGwei:      100.0,
			MinTipCapGwei:              0,                // RSK uses legacy gas pricing; tip is not meaningful
			MinBaseFeeGwei:             0,                // Let RSK's eth_gasPrice drive the fee (currently ~0.0076 gwei)
			RebroadcastInterval:        35 * time.Second, // RSK ~30s blocks; no point rebroadcasting within one block
			ResubmissionTimeout:        90 * time.Second, // ~3 RSK blocks before bumping fees
			NetworkTimeout:             25 * time.Second, // RSK nodes respond slower than Ethereum
			RetryInterval:              5 * time.Second,  // back off between retries to avoid overwhelming L1 RPC
			MaxRetries:                 10,
			TxSendTimeout:              0,
			TxNotInMempoolTimeout:      3 * time.Minute,      // RSK mempool may be slow to reflect new txs
			ReceiptQueryInterval:       5 * time.Second,      // poll receipts less aggressively
			GasPriceEstimatorFn:        rskGasPriceEstimator, // RSK doesn't support eth_blobBaseFee
			UseLegacyTx:                true,                 // RSK doesn't support EIP-1559 tx type
			AlreadyPublishedCustomErrs: rskAlreadyPublishedErrs,
			L1RPCRateLimit:             2,  // 2 req/s sustained; prevents overwhelming RSK L1 nodes
			L1RPCBurst:                 10, // allow short bursts for fee bumps / startup
		},

		LogConfig: oplog.CLIConfig{
			Level:  slog.LevelInfo,
			Color:  true,
			Format: oplog.FormatTerminal,
		},

		MetricsConfig: opmetrics.CLIConfig{
			Enabled: false,
		},

		PprofConfig: oppprof.CLIConfig{
			ListenEnabled: false,
		},

		RPC: oprpc.CLIConfig{
			ListenAddr:  "127.0.0.1",
			ListenPort:  8548,
			EnableAdmin: true,
		},

		ThrottleConfig: batcher.ThrottleConfig{
			// Disable throttling - RSK doesn't support miner_setMaxDASize
			ControllerType:      batcherconfig.StepControllerType,
			LowerThreshold:      0, // 0 disables throttling
			UpperThreshold:      0,
			TxSizeLowerLimit:    0,
			TxSizeUpperLimit:    0,
			BlockSizeLowerLimit: 0,
			BlockSizeUpperLimit: 0,
		},
	}

	// Apply global log level as baseline (per-component [batcher.log] overrides this)
	cfg.LogConfig.Level = globalLogLevel

	// Apply TOML config overrides (if provided)
	if tomlCfg != nil {
		tomlCfg.Batcher.applyTo(cfg)
	}

	// Apply CLI flag overrides (highest precedence)
	if cliCtx.IsSet("batcher-poll-interval") {
		cfg.PollInterval = cliCtx.Duration("batcher-poll-interval")
	}
	if cliCtx.IsSet("batcher-max-channel-duration") {
		cfg.MaxChannelDuration = cliCtx.Uint64("batcher-max-channel-duration")
	}

	// Validate config
	if err := cfg.Check(); err != nil {
		return nil, fmt.Errorf("invalid batcher configuration: %w", err)
	}

	// Create batcher logger with prefix and resolved log level
	batcherLogger := log.NewLogger(&prefixHandler{
		Handler: oplog.NewLogHandler(logWriter, cfg.LogConfig),
		prefix:  "[BATCHER]",
	})

	// Create a context with cancel cause for the batcher
	batcherCtx, cancelCause := context.WithCancelCause(ctx)
	_ = batcherCtx // Use batcherCtx for the service

	// Create batcher service
	service, err := batcher.BatcherServiceFromCLIConfig(ctx, cancelCause, "embedded", cfg, batcherLogger)
	if err != nil {
		return nil, fmt.Errorf("failed to create batcher service: %w", err)
	}

	// Start the batcher
	if err := service.Start(ctx); err != nil {
		return nil, fmt.Errorf("failed to start batcher: %w", err)
	}

	return service, nil
}

// startProposer starts the L2 output proposer service.
func startProposer(ctx context.Context, cliCtx *cli.Context, tomlCfg *RollupNodeConfig, l1RPC, privateKey, dgfAddress string, logWriter io.Writer, globalLogLevel slog.Level) (*ps.ProposerService, error) {
	rollupRPC := fmt.Sprintf("http://%s:%d", cliCtx.String("op-node-rpc-addr"), cliCtx.Int("op-node-rpc-port"))

	// Ensure private key has 0x prefix
	if len(privateKey) > 0 && privateKey[0] != '0' {
		privateKey = "0x" + privateKey
	}

	log.Info("Starting proposer",
		"l1_rpc", l1RPC,
		"rollup_rpc", rollupRPC,
	)

	cfg := &ps.CLIConfig{
		L1EthRpc:          l1RPC,
		RollupRpc:         rollupRPC,
		PollInterval:      2 * time.Second,
		AllowNonFinalized: true, // Required for PoW L1 chains like RSK (no finality beacon)

		DGFAddress:       dgfAddress,
		ProposalInterval: 2 * time.Minute,
		DisputeGameType:  1,

		ActiveSequencerCheckDuration: 5 * time.Second,
		WaitNodeSync:                 false,

		TxMgrConfig: txmgr.CLIConfig{
			L1RPCURL:                   l1RPC,
			PrivateKey:                 privateKey,
			NumConfirmations:           1,
			SafeAbortNonceTooLowCount:  3,
			FeeLimitMultiplier:         5,
			FeeLimitThresholdGwei:      100.0,
			MinTipCapGwei:              0,                // RSK uses legacy gas pricing
			MinBaseFeeGwei:             0,                // Let RSK's eth_gasPrice drive the fee
			RebroadcastInterval:        35 * time.Second, // RSK ~30s blocks; no point rebroadcasting within one block
			ResubmissionTimeout:        90 * time.Second, // ~3 RSK blocks before bumping fees
			NetworkTimeout:             25 * time.Second, // RSK nodes respond slower than Ethereum
			RetryInterval:              5 * time.Second,  // back off between retries to avoid overwhelming L1 RPC
			MaxRetries:                 10,
			TxSendTimeout:              0,
			TxNotInMempoolTimeout:      3 * time.Minute,      // RSK mempool may be slow to reflect new txs
			ReceiptQueryInterval:       5 * time.Second,      // poll receipts less aggressively
			GasPriceEstimatorFn:        rskGasPriceEstimator, // RSK doesn't support eth_blobBaseFee
			UseLegacyTx:                true,                 // RSK doesn't support EIP-1559 tx type
			AlreadyPublishedCustomErrs: rskAlreadyPublishedErrs,
			L1RPCRateLimit:             2,  // 2 req/s sustained; prevents overwhelming RSK L1 nodes
			L1RPCBurst:                 10, // allow short bursts for fee bumps / startup
		},

		LogConfig: oplog.CLIConfig{
			Level:  slog.LevelInfo,
			Color:  true,
			Format: oplog.FormatTerminal,
		},

		MetricsConfig: opmetrics.CLIConfig{
			Enabled: false,
		},

		PprofConfig: oppprof.CLIConfig{
			ListenEnabled: false,
		},

		RPCConfig: oprpc.CLIConfig{
			ListenAddr:  "127.0.0.1",
			ListenPort:  8560,
			EnableAdmin: true,
		},
	}

	// Apply global log level as baseline (per-component [proposer.log] overrides this)
	cfg.LogConfig.Level = globalLogLevel

	// Apply TOML config overrides (if provided)
	if tomlCfg != nil {
		tomlCfg.Proposer.applyTo(cfg)
	}

	// Apply CLI flag overrides (highest precedence)
	// DGF address is already resolved via CoreSetting at the top level
	if cliCtx.IsSet("proposer-proposal-interval") {
		cfg.ProposalInterval = cliCtx.Duration("proposer-proposal-interval")
	}
	if cliCtx.IsSet("proposer-game-type") {
		cfg.DisputeGameType = uint32(cliCtx.Uint("proposer-game-type"))
	}

	log.Info("Proposer config applied",
		"dgf_address", cfg.DGFAddress,
		"proposal_interval", cfg.ProposalInterval,
		"game_type", cfg.DisputeGameType,
	)

	// Validate config
	if err := cfg.Check(); err != nil {
		return nil, fmt.Errorf("invalid proposer configuration: %w", err)
	}

	// Create proposer logger with prefix and resolved log level
	proposerLogger := log.NewLogger(&prefixHandler{
		Handler: oplog.NewLogHandler(logWriter, cfg.LogConfig),
		prefix:  "[PROPOSER]",
	})

	// Create proposer service
	service, err := ps.ProposerServiceFromCLIConfig(ctx, "embedded", cfg, proposerLogger)
	if err != nil {
		return nil, fmt.Errorf("failed to create proposer service: %w", err)
	}

	// Start the proposer
	if err := service.Start(ctx); err != nil {
		return nil, fmt.Errorf("failed to start proposer: %w", err)
	}

	return service, nil
}
