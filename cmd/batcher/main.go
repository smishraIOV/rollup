package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/log"
	"github.com/urfave/cli/v2"

	"github.com/ethereum-optimism/optimism/op-batcher/batcher"
	"github.com/ethereum-optimism/optimism/op-batcher/config"
	"github.com/ethereum-optimism/optimism/op-batcher/flags"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	opmetrics "github.com/ethereum-optimism/optimism/op-service/metrics"
	"github.com/ethereum-optimism/optimism/op-service/oppprof"
	oprpc "github.com/ethereum-optimism/optimism/op-service/rpc"
	"github.com/ethereum-optimism/optimism/op-service/txmgr"
)

var Version = "dev"

func main() {
	app := &cli.App{
		Name:        "batcher",
		Usage:       "OP Stack Batch Submitter for RSK L1",
		Description: "Submits L2 batches to L1 (RSK). Configured with sensible defaults for RSK compatibility.",
		Flags:       appFlags(),
		Action:      runBatcher,
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func appFlags() []cli.Flag {
	return []cli.Flag{
		// Required flags
		&cli.StringFlag{
			Name:     "l1-rpc",
			Usage:    "L1 (RSK) RPC URL",
			EnvVars:  []string{"L1_RPC_URL"},
			Required: true,
		},
		&cli.StringFlag{
			Name:    "l2-rpc",
			Usage:   "L2 execution engine (op-geth) RPC URL",
			EnvVars: []string{"L2_RPC_URL"},
			Value:   "http://127.0.0.1:8545",
		},
		&cli.StringFlag{
			Name:    "rollup-rpc",
			Usage:   "Rollup node (op-node) RPC URL",
			EnvVars: []string{"ROLLUP_RPC_URL"},
			Value:   "http://127.0.0.1:9545",
		},
		&cli.StringFlag{
			Name:     "private-key",
			Usage:    "Private key for signing batch transactions (hex, with or without 0x prefix)",
			EnvVars:  []string{"BATCHER_PRIVATE_KEY"},
			Required: true,
		},

		// Optional configuration
		&cli.DurationFlag{
			Name:    "poll-interval",
			Usage:   "How often to poll L2 for new blocks",
			EnvVars: []string{"BATCHER_POLL_INTERVAL"},
			Value:   2 * time.Second, // Faster for RSK's block times
		},
		&cli.Uint64Flag{
			Name:    "max-channel-duration",
			Usage:   "Maximum L1 blocks to keep a channel open (0 = disabled)",
			EnvVars: []string{"BATCHER_MAX_CHANNEL_DURATION"},
			Value:   0,
		},
		&cli.Uint64Flag{
			Name:    "max-l1-tx-size",
			Usage:   "Maximum size of batch transaction in bytes",
			EnvVars: []string{"BATCHER_MAX_L1_TX_SIZE"},
			Value:   120000,
		},
		&cli.Uint64Flag{
			Name:    "sub-safety-margin",
			Usage:   "Safety margin in L1 blocks for channel timeout",
			EnvVars: []string{"BATCHER_SUB_SAFETY_MARGIN"},
			Value:   10,
		},
		&cli.Uint64Flag{
			Name:    "num-confirmations",
			Usage:   "Number of L1 confirmations to wait for batch transactions",
			EnvVars: []string{"BATCHER_NUM_CONFIRMATIONS"},
			Value:   1, // Lower for faster RSK testing
		},
		&cli.BoolFlag{
			Name:    "stopped",
			Usage:   "Start batcher in stopped state (requires admin RPC to start)",
			EnvVars: []string{"BATCHER_STOPPED"},
			Value:   false,
		},
		&cli.BoolFlag{
			Name:    "wait-node-sync",
			Usage:   "Wait for sequencer to sync at startup",
			EnvVars: []string{"BATCHER_WAIT_NODE_SYNC"},
			Value:   false,
		},

		// RPC server flags
		&cli.BoolFlag{
			Name:    "rpc-enable-admin",
			Usage:   "Enable admin RPC API",
			EnvVars: []string{"BATCHER_RPC_ENABLE_ADMIN"},
			Value:   true,
		},
		&cli.StringFlag{
			Name:    "rpc-addr",
			Usage:   "RPC server listen address",
			EnvVars: []string{"BATCHER_RPC_ADDR"},
			Value:   "127.0.0.1",
		},
		&cli.IntFlag{
			Name:    "rpc-port",
			Usage:   "RPC server listen port",
			EnvVars: []string{"BATCHER_RPC_PORT"},
			Value:   8548,
		},

		// Metrics
		&cli.BoolFlag{
			Name:    "metrics-enabled",
			Usage:   "Enable Prometheus metrics server",
			EnvVars: []string{"BATCHER_METRICS_ENABLED"},
			Value:   false,
		},
		&cli.StringFlag{
			Name:    "metrics-addr",
			Usage:   "Metrics listen address",
			EnvVars: []string{"BATCHER_METRICS_ADDR"},
			Value:   "0.0.0.0",
		},
		&cli.IntFlag{
			Name:    "metrics-port",
			Usage:   "Metrics listen port",
			EnvVars: []string{"BATCHER_METRICS_PORT"},
			Value:   7300,
		},

		// Logging
		&cli.StringFlag{
			Name:    "log-level",
			Usage:   "Log level (trace, debug, info, warn, error, crit)",
			EnvVars: []string{"BATCHER_LOG_LEVEL"},
			Value:   "info",
		},
	}
}

func runBatcher(cliCtx *cli.Context) error {
	// Setup logging
	logLevel := slog.LevelInfo
	switch cliCtx.String("log-level") {
	case "trace":
		logLevel = slog.LevelDebug - 4 // trace is below debug
	case "debug":
		logLevel = slog.LevelDebug
	case "info":
		logLevel = slog.LevelInfo
	case "warn":
		logLevel = slog.LevelWarn
	case "error":
		logLevel = slog.LevelError
	case "crit":
		logLevel = slog.LevelError + 4 // crit is above error
	}

	logger := log.NewLogger(log.NewTerminalHandlerWithLevel(os.Stdout, logLevel, true))

	logger.Info("Starting OP Stack Batcher for RSK",
		"l1_rpc", cliCtx.String("l1-rpc"),
		"l2_rpc", cliCtx.String("l2-rpc"),
		"rollup_rpc", cliCtx.String("rollup-rpc"),
	)

	// Build CLIConfig for the batcher service
	cfg := buildCLIConfig(cliCtx, logLevel)

	// Validate config
	if err := cfg.Check(); err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}

	// Create context with cancellation
	ctx, cancelCause := context.WithCancelCause(context.Background())
	defer cancelCause(nil)

	// Create batcher service
	service, err := batcher.BatcherServiceFromCLIConfig(ctx, cancelCause, Version, cfg, logger)
	if err != nil {
		return fmt.Errorf("failed to create batcher service: %w", err)
	}

	// Start the batcher
	if err := service.Start(ctx); err != nil {
		return fmt.Errorf("failed to start batcher: %w", err)
	}

	logger.Info("Batcher started successfully")

	// Wait for shutdown signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	logger.Info("Received shutdown signal, stopping batcher...")

	// Stop the batcher
	if err := service.Stop(ctx); err != nil {
		logger.Error("Error stopping batcher", "err", err)
	}

	logger.Info("Batcher stopped")
	return nil
}

func buildCLIConfig(cliCtx *cli.Context, logLevel slog.Level) *batcher.CLIConfig {
	privateKey := cliCtx.String("private-key")
	// Ensure private key has 0x prefix for txmgr
	if len(privateKey) > 0 && privateKey[0] != '0' {
		privateKey = "0x" + privateKey
	}

	return &batcher.CLIConfig{
		L1EthRpc:  cliCtx.String("l1-rpc"),
		L2EthRpc:  []string{cliCtx.String("l2-rpc")},
		RollupRpc: []string{cliCtx.String("rollup-rpc")},

		MaxChannelDuration:     cliCtx.Uint64("max-channel-duration"),
		SubSafetyMargin:        cliCtx.Uint64("sub-safety-margin"),
		PollInterval:           cliCtx.Duration("poll-interval"),
		MaxPendingTransactions: 1,
		MaxL1TxSize:            cliCtx.Uint64("max-l1-tx-size"),
		MaxBlocksPerSpanBatch:  0,
		TargetNumFrames:        1,
		ApproxComprRatio:       0.4,
		Compressor:             "shadow",
		CompressionAlgo:        derive.Zlib,
		Stopped:                cliCtx.Bool("stopped"),
		WaitNodeSync:           cliCtx.Bool("wait-node-sync"),
		CheckRecentTxsDepth:    0,
		BatchType:              0,                  // SingularBatch
		DataAvailabilityType:   flags.CalldataType, // RSK doesn't support blobs

		TxMgrConfig: txmgr.CLIConfig{
			L1RPCURL:                  cliCtx.String("l1-rpc"),
			PrivateKey:                privateKey,
			NumConfirmations:          cliCtx.Uint64("num-confirmations"),
			SafeAbortNonceTooLowCount: 3,
			FeeLimitMultiplier:        5,
			FeeLimitThresholdGwei:     100.0,
			MinTipCapGwei:             1.0,
			MinBaseFeeGwei:            1.0,
			RebroadcastInterval:       12 * time.Second,
			ResubmissionTimeout:       48 * time.Second,
			NetworkTimeout:            10 * time.Second,
			RetryInterval:             1 * time.Second,
			MaxRetries:                10,
			TxSendTimeout:             0,
			TxNotInMempoolTimeout:     2 * time.Minute,
			ReceiptQueryInterval:      1 * time.Second,
		},

		LogConfig: oplog.CLIConfig{
			Level:  logLevel,
			Color:  true,
			Format: oplog.FormatTerminal,
		},

		MetricsConfig: opmetrics.CLIConfig{
			Enabled:    cliCtx.Bool("metrics-enabled"),
			ListenAddr: cliCtx.String("metrics-addr"),
			ListenPort: cliCtx.Int("metrics-port"),
		},

		PprofConfig: oppprof.CLIConfig{
			ListenEnabled: false,
		},

		RPC: oprpc.CLIConfig{
			ListenAddr:  cliCtx.String("rpc-addr"),
			ListenPort:  cliCtx.Int("rpc-port"),
			EnableAdmin: cliCtx.Bool("rpc-enable-admin"),
		},

		ThrottleConfig: batcher.ThrottleConfig{
			ControllerType:      config.QuadraticControllerType,
			LowerThreshold:      3_200_000,
			UpperThreshold:      12_800_000,
			TxSizeLowerLimit:    150,
			TxSizeUpperLimit:    20_000,
			BlockSizeLowerLimit: 2_000,
			BlockSizeUpperLimit: 130_000,
		},
	}
}
