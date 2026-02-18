package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
	"github.com/urfave/cli/v2"
)

func main() {
	app := &cli.App{
		Name:  "rollup-experiment",
		Usage: "Run automated experiments against a running OP Stack L2 rollup",
		Description: `Drives traffic with dynamic curves, manages batcher configurations,
collects enriched metrics, and produces analysis-ready CSV and markdown reports.

The experiment is configured via a TOML file that defines:
  - target: the running L2 endpoints to connect to
  - simulation: dynamic traffic parameters (rates, accounts, bridge ops)
  - batcher: knobs to sweep across runs (array values = multiple runs)
  - measurements: which metrics to collect`,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:     "config",
				Aliases:  []string{"c"},
				Usage:    "Path to experiment TOML config file",
				Required: true,
				EnvVars:  []string{"EXPERIMENT_CONFIG"},
			},
			&cli.StringFlag{
				Name:    "output",
				Aliases: []string{"o"},
				Usage:   "Output directory for CSV and reports",
				Value:   "",
				EnvVars: []string{"EXPERIMENT_OUTPUT"},
			},
			&cli.StringFlag{
				Name:    "batcher-bin",
				Usage:   "Path to compiled batcher binary (if omitted, the experiment runs without batcher management)",
				EnvVars: []string{"BATCHER_BIN"},
			},
			&cli.BoolFlag{
				Name:  "no-batcher",
				Usage: "Skip batcher management (assume batcher is already running)",
				Value: false,
			},
			&cli.StringFlag{
				Name:    "log-level",
				Usage:   "Log level: debug, info, warn, error",
				Value:   "info",
				EnvVars: []string{"LOG_LEVEL"},
			},
			&cli.BoolFlag{
				Name:  "live",
				Usage: "Show real-time analysis TUI while the experiment runs",
				Value: false,
			},
		},
		Action: runExperiment,
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func runExperiment(cliCtx *cli.Context) error {
	// Setup logger
	logLevel := slog.LevelInfo
	switch cliCtx.String("log-level") {
	case "debug":
		logLevel = slog.LevelDebug
	case "warn":
		logLevel = slog.LevelWarn
	case "error":
		logLevel = slog.LevelError
	}
	// In live mode, route logs to the TUI action log panel instead of
	// stdout/stderr to avoid display corruption on the altscreen.
	var actionLog *experimentLog
	var logger *slog.Logger
	if cliCtx.Bool("live") {
		actionLog = newExperimentLog(200)
		logger = slog.New(newTUILogHandler(actionLog, logLevel))
	} else {
		logger = slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	}

	// Load experiment config
	configPath := cliCtx.String("config")
	cfg, err := LoadExperimentConfig(configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	logger.Info("Loaded experiment config", "path", configPath)

	// Resolve simulation config
	simCfg, err := ResolveSimulation(cfg.Simulation)
	if err != nil {
		return fmt.Errorf("resolve simulation: %w", err)
	}
	logger.Info("Simulation config resolved",
		"length", simCfg.Length,
		"accounts", simCfg.Accounts,
		"sample_interval", simCfg.SampleInterval,
		"tx_rate", simCfg.TxRate.Describe(),
		"tx_value", simCfg.TxValue.Describe(),
		"deposit_rbtc_value", simCfg.DepositRBTCValue.Describe(),
		"deposit_erc20_value", simCfg.DepositERC20Value.Describe(),
	)

	// Expand batcher sweep
	batcherRuns := ExpandBatcherSweep(cfg.Batcher)
	logger.Info("Batcher sweep expanded", "runs", len(batcherRuns))
	for i, run := range batcherRuns {
		logger.Info("  Run config",
			"run", i+1,
			"max_l1_tx_size", run.MaxL1TxSize,
			"max_channel_duration", run.MaxChannelDuration,
			"max_blocks_per_span_batch", run.MaxBlocksPerSpanBatch,
			"max_pending_tx", run.MaxPendingTx,
		)
	}

	// Validate batcher runs against rollup fork schedule
	if cfg.Target.WorkDir != "" {
		rollupCfg, err := monitor.LoadRollupConfig(cfg.Target.WorkDir)
		if err != nil {
			logger.Warn("Could not load rollup.json for validation; skipping fork checks", "err", err)
		} else {
			before := len(batcherRuns)
			batcherRuns = FilterBatcherRuns(batcherRuns, rollupCfg, logger)
			if skipped := before - len(batcherRuns); skipped > 0 {
				logger.Warn("Filtered out unsupported batcher configurations",
					"skipped", skipped,
					"remaining", len(batcherRuns),
				)
			}
		}
	}

	if len(batcherRuns) == 0 {
		return fmt.Errorf("no valid batcher configurations remain after validation; check rollup.json fork schedule")
	}

	// Prepare output directory
	outputDir := cliCtx.String("output")
	if outputDir == "" {
		outputDir = fmt.Sprintf("experiment_%s", time.Now().Format("20060102_150405"))
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	absOutput, _ := filepath.Abs(outputDir)
	logger.Info("Output directory", "path", absOutput)

	// Copy experiment config to output dir for reproducibility
	cfgData, _ := os.ReadFile(configPath)
	if len(cfgData) > 0 {
		os.WriteFile(filepath.Join(outputDir, "experiment.toml"), cfgData, 0644)
	}

	// Setup batcher process manager
	noBatcher := cliCtx.Bool("no-batcher")
	var batcherProc *BatcherProcess
	if !noBatcher {
		batcherBin := cliCtx.String("batcher-bin")
		if batcherBin != "" {
			resolved, err := ResolveBatcherBinary(batcherBin)
			if err != nil {
				return fmt.Errorf("resolve batcher binary: %w", err)
			}
			batcherProc = NewBatcherProcess(logger, resolved)
			logger.Info("Batcher process manager initialized", "binary", resolved)
		} else {
			logger.Info("No batcher binary specified; batcher management disabled (use --batcher-bin or --no-batcher)")
			noBatcher = true
		}
	}

	// Setup signal handling
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		logger.Info("Received signal, stopping experiment...", "signal", sig)
		cancel()
	}()

	// Live analysis TUI setup
	liveMode := cliCtx.Bool("live")
	var sampleCh chan ExperimentSample
	var waitTUI func() error
	if liveMode {
		sampleCh = make(chan ExperimentSample, 256)
		watcher := NewCSVWatcherWithChannel(sampleCh)
		go watcher.Run()
		waitTUI = RunAnalysisTUIAsync(watcher, outputDir, simCfg.SampleInterval, actionLog)
		logger.Info("Live analysis TUI started")
	}

	// Run experiments
	var results []*RunResult
	for i, batcherCfg := range batcherRuns {
		runID := i + 1
		logger.Info("=== Starting experiment run ===",
			"run", runID,
			"total_runs", len(batcherRuns),
		)

		// Start batcher with this run's config
		if batcherProc != nil {
			if err := batcherProc.Start(ctx, cfg.Target, batcherCfg); err != nil {
				logger.Error("Failed to start batcher", "err", err)
				return fmt.Errorf("start batcher for run %d: %w", runID, err)
			}
			// Wait for batcher to initialize
			time.Sleep(3 * time.Second)
		}

		// Create and run the experiment
		runner := NewRunner(runID, logger, cfg.Target, simCfg, batcherCfg, outputDir)
		if sampleCh != nil {
			runner.sampleCh = sampleCh
		}
		result, err := runner.Run(ctx)
		if err != nil {
			logger.Error("Experiment run failed", "run", runID, "err", err)
		} else {
			results = append(results, result)
			logger.Info("Experiment run completed",
				"run", runID,
				"rows", result.RowCount,
				"duration", result.Duration.Round(time.Second),
				"csv", result.CSVPath,
			)
		}

		// Stop batcher between runs
		if batcherProc != nil {
			if err := batcherProc.Stop(); err != nil {
				logger.Warn("Error stopping batcher", "err", err)
			}
			// Cool down between runs
			if i < len(batcherRuns)-1 {
				logger.Info("Cooling down between runs...", "cooldown", "5s")
				time.Sleep(5 * time.Second)
			}
		}

		// Check if cancelled
		select {
		case <-ctx.Done():
			logger.Info("Experiment cancelled, stopping after run", "run", runID)
			goto generateReport
		default:
		}
	}

generateReport:
	// Close sample channel so the live TUI watcher stops.
	if sampleCh != nil {
		close(sampleCh)
	}

	// Generate report
	if len(results) > 0 {
		reportPath := filepath.Join(outputDir, "report.md")
		if err := GenerateReport(results, reportPath); err != nil {
			logger.Error("Failed to generate report", "err", err)
		} else {
			logger.Info("Report generated", "path", reportPath)
		}

		// Generate combined CSV
		combinedPath := filepath.Join(outputDir, "combined.csv")
		if err := CombineCSVs(results, combinedPath); err != nil {
			logger.Error("Failed to combine CSVs", "err", err)
		} else {
			logger.Info("Combined CSV generated", "path", combinedPath)
		}
	}

	// Wait for the live TUI to exit (user presses q).
	if waitTUI != nil {
		logger.Info("Experiment complete. Live analysis TUI still running — press q to exit.")
		if err := waitTUI(); err != nil {
			logger.Warn("Analysis TUI error", "err", err)
		}
	}

	logger.Info("Experiment complete",
		"total_runs", len(results),
		"output", absOutput,
	)
	return nil
}
