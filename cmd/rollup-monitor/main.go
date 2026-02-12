package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
	"github.com/jurajpiar/rollup/internal/redact"
	"github.com/urfave/cli/v2"
)

const defaultConfigPath = "rollup-monitor.toml"

func main() {
	app := &cli.App{
		Name:  "rollup-monitor",
		Usage: "Real-time TUI dashboard for OP Stack rollup metrics",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "config",
				Aliases: []string{"c"},
				Usage:   "Path to TOML config file",
				Value:   defaultConfigPath,
				EnvVars: []string{"ROLLUP_MONITOR_CONFIG"},
			},
			&cli.StringFlag{
				Name:    "l1-rpc",
				Usage:   "L1 (RSK) RPC URL (overrides config)",
				EnvVars: []string{"L1_RPC_URL"},
			},
			&cli.StringFlag{
				Name:    "l2-rpc",
				Usage:   "L2 execution RPC URL (overrides config)",
				EnvVars: []string{"L2_RPC_URL"},
			},
			&cli.StringFlag{
				Name:    "node-rpc",
				Usage:   "op-node RPC URL for sync status (overrides config)",
				EnvVars: []string{"NODE_RPC_URL"},
			},
			&cli.StringFlag{
				Name:    "workdir",
				Usage:   "Working directory containing rollup.json and l1.json",
				EnvVars: []string{"WORKDIR"},
			},
			&cli.StringFlag{
				Name:    "private-key",
				Usage:   "Private key (hex) for sending txs; env: ROLLUP_STATS_PRIVATE_KEY",
				EnvVars: []string{"ROLLUP_STATS_PRIVATE_KEY"},
			},
			&cli.IntFlag{
				Name:    "history-blocks",
				Usage:   "Number of L2 blocks to replay from chain on startup (0 = disabled)",
				EnvVars: []string{"HISTORY_BLOCKS"},
			},
			&cli.StringFlag{
				Name:    "load-stats",
				Usage:   "Path to CSV stats file to load on startup (auto-detected from workdir if not set)",
				EnvVars: []string{"LOAD_STATS"},
			},
			&cli.BoolFlag{
				Name:    "headless",
				Usage:   "Run without TUI (log-only mode, for use in scripts/CI)",
				EnvVars: []string{"HEADLESS"},
			},
		},
		Action: run,
	}
	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func run(c *cli.Context) error {
	configPath := c.String("config")
	workdir := c.String("workdir")

	// If --workdir is given but --config was not explicitly set,
	// look for the config inside the workdir.
	if workdir != "" && !c.IsSet("config") {
		configPath = filepath.Join(workdir, "rollup-monitor.toml")
	}

	// Create default config file if it doesn't exist
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		dir := filepath.Dir(configPath)
		if dir != "." && dir != "" {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return fmt.Errorf("create config dir: %w", err)
			}
		}
		if err := os.WriteFile(configPath, []byte(monitor.DefaultConfigFileContent()), 0644); err != nil {
			return fmt.Errorf("create default config: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Created default config at %s\n", configPath)
	}

	// Load TOML config
	file, err := monitor.LoadConfigFile(configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	// Resolve config with CLI overrides
	pk := strings.TrimSpace(strings.TrimPrefix(c.String("private-key"), "0x"))
	cfg, err := monitor.ResolveConfig(file, c.String("l1-rpc"), c.String("l2-rpc"), c.String("node-rpc"), workdir, pk, c.String("load-stats"), c.Int("history-blocks"))
	if err != nil {
		return fmt.Errorf("resolve config: %w", err)
	}

	// Store config path so the TUI can save prompted values back to the TOML file.
	cfg.ConfigPath = configPath

	// Create metrics store
	metrics := monitor.NewMetricsStore(cfg.HistorySize)

	// Open log file for persistent logging under <workdir>/logs/
	logDir := "."
	if cfg.WorkDir != "" {
		logDir = filepath.Join(cfg.WorkDir, "logs")
		if err := os.MkdirAll(logDir, 0755); err != nil {
			return fmt.Errorf("create logs dir: %w", err)
		}
	}
	logPath := filepath.Join(logDir, "rollup-monitor.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not open log file %s: %v\n", logPath, err)
	} else {
		defer logFile.Close()
		metrics.SetLogFile(logFile)
		metrics.AppendLog("--- rollup-monitor started (L1=%s L2=%s workdir=%s) ---", redact.URL(cfg.L1RPC), redact.URL(cfg.L2RPC), cfg.WorkDir)
	}

	// Determine stats CSV path (also under <workdir>/logs/)
	statsPath := filepath.Join(logDir, "rollup-monitor-stats.csv")

	// Load historical data from CSV if available
	var csvLastL2, csvLastL1 uint64
	csvLoaded := false
	loadPath := cfg.LoadStatsPath
	if loadPath == "" {
		// Auto-detect: use the stats CSV from workdir if it exists
		if _, serr := os.Stat(statsPath); serr == nil {
			loadPath = statsPath
		}
	}
	if loadPath != "" {
		if csvFile, oerr := os.Open(loadPath); oerr == nil {
			l2, l1, rows, lerr := metrics.LoadFromCSV(csvFile)
			csvFile.Close()
			if lerr != nil {
				metrics.AppendLog("[startup] CSV load error: %v", lerr)
			} else if rows > 0 {
				csvLastL2 = l2
				csvLastL1 = l1
				csvLoaded = true
				metrics.AppendLog("[startup] loaded %d data points from %s (L2 #%d, L1 #%d)", rows, loadPath, l2, l1)
			}
		}
	}

	// Open stats CSV file for analytics export (append mode)
	statsFile, err := os.OpenFile(statsPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not open stats file %s: %v\n", statsPath, err)
	} else {
		defer statsFile.Close()
		// Only write header if file is new (empty)
		if fi, serr := statsFile.Stat(); serr == nil && fi.Size() == 0 {
			metrics.SetStatsFile(statsFile)
		} else {
			// File already has content; just set the writer (no header)
			metrics.SetStatsFileNoHeader(statsFile)
		}
	}

	// Create context for background operations
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Create TUI model
	m := monitor.NewModel(ctx, cfg, metrics)

	collector, err := monitor.NewCollector(ctx, cfg, metrics)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: collector init failed: %v (charts will show no data until connection is available)\n", err)
	} else {
		// Configure backfill. history_blocks takes priority so the user
		// always gets the requested replay depth. When a CSV is also
		// loaded, both are set and backfill() uses the wider range.
		if cfg.HistoryBlocks > 0 {
			collector.SetHistoryBlocks(cfg.HistoryBlocks)
		}
		if csvLoaded {
			collector.SetStartBlocks(csvLastL2, csvLastL1)
		}
		m.SetCollector(collector)
		go collector.Run()
	}

	// Create and attach traffic simulator
	trafficSim, err := monitor.NewTrafficSimulator(ctx, cfg, metrics)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: traffic simulator init failed: %v\n", err)
	} else {
		m.SetTrafficSimulator(trafficSim)
	}

	// Create and attach L1 sender
	l1Sender, err := monitor.NewL1Sender(ctx, cfg, metrics)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: L1 sender init failed: %v\n", err)
	} else {
		m.SetL1Sender(l1Sender)
	}

	// Run headless or TUI mode
	if c.Bool("headless") {
		// Headless mode: block until signal
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		metrics.AppendLog("[headless] running without TUI, send SIGINT/SIGTERM to stop")

		// Trigger a single withdrawal for testing
		if l1Sender != nil {
			metrics.AppendLog("[headless] triggering L2 withdrawal...")
			go l1Sender.Withdraw()
		}

		<-sigCh
		metrics.AppendLog("[headless] shutting down...")
		cancel()
		return nil
	}

	// Run the TUI
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("TUI error: %w", err)
	}

	cancel()
	return nil
}
