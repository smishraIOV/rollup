package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"math/big"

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

	"github.com/ethereum-optimism/optimism/op-batcher/batcher"
	batcherconfig "github.com/ethereum-optimism/optimism/op-batcher/config"
	"github.com/ethereum-optimism/optimism/op-batcher/flags"
	ps "github.com/ethereum-optimism/optimism/op-proposer/proposer"
	"github.com/ethereum-optimism/optimism/op-node/config"
	"github.com/ethereum-optimism/optimism/op-node/metrics"
	opnode "github.com/ethereum-optimism/optimism/op-node/node"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-node/rollup/driver"
	"github.com/ethereum-optimism/optimism/op-node/rollup/interop"
	"github.com/ethereum-optimism/optimism/op-node/rollup/sync"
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
				Name:     "l1-rpc",
				Usage:    "L1 RPC endpoint URL",
				Required: true,
				EnvVars:  []string{"L1_RPC"},
			},
			&cli.StringFlag{
				Name:     "l1-beacon",
				Usage:    "L1 Beacon API endpoint URL",
				Required: false,
				EnvVars:  []string{"L1_BEACON"},
			},
			&cli.StringFlag{
				Name:     "rollup-config",
				Usage:    "Path to rollup config JSON file",
				Required: true,
				EnvVars:  []string{"ROLLUP_CONFIG"},
			},
			&cli.StringFlag{
				Name:     "genesis",
				Usage:    "Path to genesis JSON file",
				Required: true,
				EnvVars:  []string{"GENESIS"},
			},
			&cli.StringFlag{
				Name:     "datadir",
				Usage:    "Data directory for op-geth",
				Required: true,
				EnvVars:  []string{"DATADIR"},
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
		},
		Action: runRollupNode,
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func runRollupNode(ctx *cli.Context) error {
	// Setup logging
	log.SetDefault(log.NewLogger(log.NewTerminalHandler(os.Stdout, true)))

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

	// Ensure JWT secret exists
	jwtPath := ctx.String("jwt-secret")
	if err := ensureJWTSecret(jwtPath); err != nil {
		return fmt.Errorf("failed to ensure JWT secret: %w", err)
	}

	// Load genesis
	genesisPath := ctx.String("genesis")
	genesis, err := loadGenesis(genesisPath)
	if err != nil {
		return fmt.Errorf("failed to load genesis: %w", err)
	}

	// Initialize op-geth if needed
	totalSteps := 4
	if ctx.Bool("with-batcher") {
		totalSteps++
	}
	if ctx.Bool("with-proposer") {
		totalSteps++
	}

	logStep(fmt.Sprintf("STEP 1/%d: Initializing op-geth datadir if needed...", totalSteps))
	if err := initializeOpGeth(ctx, genesis); err != nil {
		return fmt.Errorf("failed to initialize op-geth: %w", err)
	}

	// Start op-geth
	logStep(fmt.Sprintf("STEP 2/%d: Starting op-geth execution layer...", totalSteps))
	gethNode, err := startOpGeth(mainCtx, ctx, genesis)
	if err != nil {
		return fmt.Errorf("failed to start op-geth: %w", err)
	}
	defer func() {
		log.Info("Stopping op-geth...")
		if err := gethNode.Close(); err != nil {
			log.Error("Error closing op-geth", "err", err)
		}
	}()

	// Wait for op-geth to be ready
	logStep(fmt.Sprintf("STEP 3/%d: Waiting for op-geth to be ready...", totalSteps))
	if err := waitForGethReady(mainCtx, ctx); err != nil {
		return fmt.Errorf("op-geth failed to become ready: %w", err)
	}

	// Start execution layer health monitoring
	go monitorExecutionLayer(mainCtx, cancel, ctx)

	// Get the engine API endpoint
	engineEndpoint := fmt.Sprintf("http://%s:%d", ctx.String("l2-auth-addr"), ctx.Int("l2-auth-port"))

	// Start op-node
	logStep(fmt.Sprintf("STEP 4/%d: Starting op-node consensus layer...", totalSteps))
	opNode, err := startOpNode(mainCtx, ctx, engineEndpoint, jwtPath)
	if err != nil {
		return fmt.Errorf("failed to start op-node: %w", err)
	}
	defer func() {
		log.Info("Stopping op-node...")
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer stopCancel()
		if err := opNode.Stop(stopCtx); err != nil {
			log.Error("Error stopping op-node", "err", err)
		}
	}()

	logStep("✓ Rollup node started successfully!")
	log.Info("op-geth HTTP RPC", "endpoint", fmt.Sprintf("http://%s:%d", ctx.String("l2-http-addr"), ctx.Int("l2-http-port")))
	log.Info("op-geth WebSocket RPC", "endpoint", fmt.Sprintf("ws://%s:%d", ctx.String("l2-ws-addr"), ctx.Int("l2-ws-port")))
	log.Info("op-node RPC", "endpoint", fmt.Sprintf("http://%s:%d", ctx.String("op-node-rpc-addr"), ctx.Int("op-node-rpc-port")))

	// Track the current step number for optional components
	currentStep := 5

	// Optionally start the batcher (after op-node since batcher needs op-node RPC)
	var batcherService *batcher.BatcherService
	if ctx.Bool("with-batcher") {
		// Wait a moment for op-node RPC to be ready
		time.Sleep(2 * time.Second)

		logStep(fmt.Sprintf("STEP %d/%d: Starting batcher...", currentStep, totalSteps))
		currentStep++

		batcherPrivateKey := ctx.String("batcher-private-key")
		if batcherPrivateKey == "" {
			return fmt.Errorf("--batcher-private-key is required when --with-batcher is enabled")
		}

		var err error
		batcherService, err = startBatcher(mainCtx, ctx)
		if err != nil {
			return fmt.Errorf("failed to start batcher: %w", err)
		}
		defer func() {
			log.Info("Stopping batcher...")
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer stopCancel()
			if err := batcherService.Stop(stopCtx); err != nil {
				log.Error("Error stopping batcher", "err", err)
			}
		}()

		logStep("✓ Batcher started successfully!")
		log.Info("Batcher RPC", "endpoint", "http://127.0.0.1:8548")
	}

	// Optionally start the proposer (after op-node since proposer needs op-node RPC)
	var proposerService *ps.ProposerService
	if ctx.Bool("with-proposer") {
		// Wait a moment for op-node RPC to be ready (if batcher didn't already wait)
		if !ctx.Bool("with-batcher") {
			time.Sleep(2 * time.Second)
		}

		logStep(fmt.Sprintf("STEP %d/%d: Starting proposer...", currentStep, totalSteps))

		proposerPrivateKey := ctx.String("proposer-private-key")
		if proposerPrivateKey == "" {
			return fmt.Errorf("--proposer-private-key is required when --with-proposer is enabled")
		}
		dgfAddress := ctx.String("dispute-game-factory-address")
		if dgfAddress == "" {
			return fmt.Errorf("--dispute-game-factory-address is required when --with-proposer is enabled")
		}

		var err error
		proposerService, err = startProposer(mainCtx, ctx)
		if err != nil {
			return fmt.Errorf("failed to start proposer: %w", err)
		}
		defer func() {
			log.Info("Stopping proposer...")
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer stopCancel()
			if err := proposerService.Stop(stopCtx); err != nil {
				log.Error("Error stopping proposer", "err", err)
			}
		}()

		logStep("✓ Proposer started successfully!")
		log.Info("Proposer RPC", "endpoint", proposerService.HTTPEndpoint())
	}

	// Wait for context cancellation
	<-mainCtx.Done()
	logStep("Shutting down rollup node...")

	return nil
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
	if err := os.WriteFile(jwtPath, []byte(hexSecret), 0600); err != nil {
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

func initializeOpGeth(cliCtx *cli.Context, genesis *core.Genesis) error {
	datadir := cliCtx.String("datadir")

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

func startOpGeth(ctx context.Context, cliCtx *cli.Context, genesis *core.Genesis) (*node.Node, error) {
	// Set up op-geth logger with [EXECUTION] prefix
	baseHandler := log.NewTerminalHandler(os.Stdout, true)
	prefixedHandler := &prefixHandler{Handler: baseHandler, prefix: "[EXECUTION]"}
	gethLogger := log.NewLogger(prefixedHandler)
	log.SetDefault(gethLogger)

	// Create node config
	nodeCfg := &node.Config{
		Name:        "rollup-geth",
		DataDir:     cliCtx.String("datadir"),
		HTTPHost:    cliCtx.String("l2-http-addr"),
		HTTPPort:    cliCtx.Int("l2-http-port"),
		WSHost:      cliCtx.String("l2-ws-addr"),
		WSPort:      cliCtx.Int("l2-ws-port"),
		AuthAddr:    cliCtx.String("l2-auth-addr"),
		AuthPort:    cliCtx.Int("l2-auth-port"),
		JWTSecret:   cliCtx.String("jwt-secret"),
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

func startOpNode(ctx context.Context, cliCtx *cli.Context, engineEndpoint, jwtPath string) (*opnode.OpNode, error) {
	// Load rollup config
	rollupConfigPath := cliCtx.String("rollup-config")
	rollupCfg, err := loadRollupConfig(rollupConfigPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load rollup config: %w", err)
	}

	// Read JWT secret
	jwtSecret := readJWTSecret(jwtPath)

	// Get L1 chain config
	l1ChainConfig, err := getL1ChainConfig(rollupCfg.L1ChainID, cliCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to get L1 chain config: %w", err)
	}

	// Create op-node config
	nodeCfg := &config.Config{
		L1: &config.L1EndpointConfig{
			L1NodeAddr:       cliCtx.String("l1-rpc"),
			L1TrustRPC:       true, // Hardcoded: trust L1 RPC for PoW chains like RSK
			L1RPCKind:        sources.RPCKindBasic, // RSK doesn't support eth_getBlockReceipts; use per-tx receipts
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
			SequencerEnabled:   cliCtx.Bool("sequencer"),
			SequencerConfDepth: 2,
		},
		Rollup:            *rollupCfg,
		L1ChainConfig:     l1ChainConfig,
		ConfigPersistence: config.DisabledConfigPersistence{}, // Required for sequencer state listener
		RPC: oprpc.CLIConfig{
			ListenAddr:  cliCtx.String("op-node-rpc-addr"),
			ListenPort:  cliCtx.Int("op-node-rpc-port"),
			EnableAdmin: true,
		},
		Sync: sync.Config{
			SyncMode:           sync.CLSync,
			SkipSyncStartCheck: true, // Skip L1-origin sanity checks during walk-back to speed up reset
		},
		L1EpochPollInterval: 0, // Disabled: RSK doesn't support "safe"/"finalized" block labels
		SafeDBPath:          filepath.Join(cliCtx.String("datadir"), "safedb"), // Persist safe head progress across restarts
		InteropConfig:       &interop.Config{},                                // Empty config to disable indexing mode
		Cancel: func(err error) {
			log.Warn("op-node requested shutdown", "err", err)
		},
	}

	// Set Beacon config: required if EcotoneTime is set, even for PoW chains
	// For PoW chains like RSK, use a dummy endpoint with BeaconCheckIgnore=true
	l1BeaconAddr := cliCtx.String("l1-beacon")
	if l1BeaconAddr == "" {
		// Use dummy endpoint for PoW chains - will be ignored due to BeaconCheckIgnore=true
		l1BeaconAddr = "http://localhost:0"
		log.Info("L1 Beacon API not provided, using dummy endpoint (PoW chain, will be ignored)")
	}
	nodeCfg.Beacon = &config.L1BeaconEndpointConfig{
		BeaconAddr:        l1BeaconAddr,
		BeaconCheckIgnore: true, // Hardcoded: ignore beacon health checks for PoW chains
	}

	// Create logger with [CONSENSUS] prefix for op-node
	baseHandler := oplog.NewLogHandler(os.Stdout, oplog.DefaultCLIConfig())
	prefixedHandler := &prefixHandler{Handler: baseHandler, prefix: "[CONSENSUS]"}
	logger := log.NewLogger(prefixedHandler)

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

func getL1ChainConfig(chainID *big.Int, cliCtx *cli.Context) (*params.ChainConfig, error) {
	// First try known chains
	if cfg := opeth.L1ChainConfigByChainID(opeth.ChainIDFromBig(chainID)); cfg != nil {
		log.Info("Using known L1 chain config", "chainID", chainID)
		return cfg, nil
	}

	// If L1 chain config file is provided, load from it
	if l1ChainConfigPath := cliCtx.String("l1-chain-config"); l1ChainConfigPath != "" {
		return loadL1ChainConfigFromFile(l1ChainConfigPath, chainID)
	}

	// If no file provided and not a known chain, we need to query L1 RPC
	// For now, return an error asking for the config file
	return nil, fmt.Errorf("L1 chain ID %d is not a known chain. Please provide --l1-chain-config with path to L1 chain config JSON file", chainID)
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
	var gasPrice *big.Int
	if gps, ok := backend.(gasPriceSuggester); ok {
		var err error
		gasPrice, err = gps.SuggestGasPrice(ctx)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("eth_gasPrice failed: %w", err)
		}
	} else {
		// Fallback: use a reasonable default for RSK testnet
		gasPrice = big.NewInt(65_164_000) // ~0.065 gwei (RSK minimum gas price)
		log.Warn("Backend doesn't support SuggestGasPrice, using default", "gasPrice", gasPrice)
	}

	// Use gasPrice as baseFee and a minimal tip (1 wei).
	// The txmgr computes gasFeeCap = baseFee*2 + tip, which gives us ~2x gasPrice headroom.
	tip := big.NewInt(1)

	log.Debug("RSK gas price estimate", "gasPrice", gasPrice, "tip", tip)

	// Return nil for blob base fee - RSK doesn't support EIP-4844
	return tip, gasPrice, nil, nil
}

// startBatcher starts the batch submitter service
func startBatcher(ctx context.Context, cliCtx *cli.Context) (*batcher.BatcherService, error) {
	l1RPC := cliCtx.String("l1-rpc")
	l2RPC := fmt.Sprintf("http://%s:%d", cliCtx.String("l2-http-addr"), cliCtx.Int("l2-http-port"))
	rollupRPC := fmt.Sprintf("http://%s:%d", cliCtx.String("op-node-rpc-addr"), cliCtx.Int("op-node-rpc-port"))

	privateKey := cliCtx.String("batcher-private-key")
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

		MaxChannelDuration:     cliCtx.Uint64("batcher-max-channel-duration"),
		SubSafetyMargin:        10,
		PollInterval:           cliCtx.Duration("batcher-poll-interval"),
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
			L1RPCURL:                  l1RPC,
			PrivateKey:                privateKey,
			NumConfirmations:          1,
			SafeAbortNonceTooLowCount: 3,
			FeeLimitMultiplier:        5,
			FeeLimitThresholdGwei:     100.0,
			MinTipCapGwei:             0,     // RSK uses legacy gas pricing; tip is not meaningful
			MinBaseFeeGwei:            0,     // Let RSK's eth_gasPrice drive the fee (currently ~0.0076 gwei)
			RebroadcastInterval:       12 * time.Second,
			ResubmissionTimeout:       48 * time.Second,
			NetworkTimeout:            10 * time.Second,
			RetryInterval:             1 * time.Second,
			MaxRetries:                10,
			TxSendTimeout:             0,
			TxNotInMempoolTimeout:     2 * time.Minute,
			ReceiptQueryInterval:      1 * time.Second,
			GasPriceEstimatorFn:       rskGasPriceEstimator, // RSK doesn't support eth_blobBaseFee
			UseLegacyTx:              true,                  // RSK doesn't support EIP-1559 tx type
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

	// Validate config
	if err := cfg.Check(); err != nil {
		return nil, fmt.Errorf("invalid batcher configuration: %w", err)
	}

	// Create batcher logger with prefix
	batcherLogger := log.NewLogger(&prefixHandler{
		Handler: log.NewTerminalHandler(os.Stdout, true),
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
func startProposer(ctx context.Context, cliCtx *cli.Context) (*ps.ProposerService, error) {
	l1RPC := cliCtx.String("l1-rpc")
	rollupRPC := fmt.Sprintf("http://%s:%d", cliCtx.String("op-node-rpc-addr"), cliCtx.Int("op-node-rpc-port"))

	privateKey := cliCtx.String("proposer-private-key")
	// Ensure private key has 0x prefix
	if len(privateKey) > 0 && privateKey[0] != '0' {
		privateKey = "0x" + privateKey
	}

	dgfAddress := cliCtx.String("dispute-game-factory-address")
	proposalInterval := cliCtx.Duration("proposer-proposal-interval")
	gameType := uint32(cliCtx.Uint("proposer-game-type"))

	log.Info("Starting proposer",
		"l1_rpc", l1RPC,
		"rollup_rpc", rollupRPC,
		"dgf_address", dgfAddress,
		"proposal_interval", proposalInterval,
		"game_type", gameType,
	)

	cfg := &ps.CLIConfig{
		L1EthRpc:          l1RPC,
		RollupRpc:         rollupRPC,
		PollInterval:      2 * time.Second,
		AllowNonFinalized: true, // Required for PoW L1 chains like RSK (no finality beacon)

		DGFAddress:       dgfAddress,
		ProposalInterval: proposalInterval,
		DisputeGameType:  gameType,

		ActiveSequencerCheckDuration: 5 * time.Second,
		WaitNodeSync:                 false,

		TxMgrConfig: txmgr.CLIConfig{
			L1RPCURL:                  l1RPC,
			PrivateKey:                privateKey,
			NumConfirmations:          1,
			SafeAbortNonceTooLowCount: 3,
			FeeLimitMultiplier:        5,
			FeeLimitThresholdGwei:     100.0,
			MinTipCapGwei:             0,     // RSK uses legacy gas pricing
			MinBaseFeeGwei:            0,     // Let RSK's eth_gasPrice drive the fee
			RebroadcastInterval:       12 * time.Second,
			ResubmissionTimeout:       48 * time.Second,
			NetworkTimeout:            10 * time.Second,
			RetryInterval:             1 * time.Second,
			MaxRetries:                10,
			TxSendTimeout:             0,
			TxNotInMempoolTimeout:     2 * time.Minute,
			ReceiptQueryInterval:      1 * time.Second,
			GasPriceEstimatorFn:       rskGasPriceEstimator, // RSK doesn't support eth_blobBaseFee
			UseLegacyTx:              true,                  // RSK doesn't support EIP-1559 tx type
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

	// Validate config
	if err := cfg.Check(); err != nil {
		return nil, fmt.Errorf("invalid proposer configuration: %w", err)
	}

	// Create proposer logger with prefix
	proposerLogger := log.NewLogger(&prefixHandler{
		Handler: log.NewTerminalHandler(os.Stdout, true),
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
