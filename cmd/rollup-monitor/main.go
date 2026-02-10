package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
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
				Name:    "workdir",
				Usage:   "Working directory containing rollup.json and l1.json",
				EnvVars: []string{"WORKDIR"},
			},
			&cli.StringFlag{
				Name:    "private-key",
				Usage:   "Private key (hex) for sending txs; env: ROLLUP_STATS_PRIVATE_KEY",
				EnvVars: []string{"ROLLUP_STATS_PRIVATE_KEY"},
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
	cfg, err := monitor.ResolveConfig(file, c.String("l1-rpc"), c.String("l2-rpc"), c.String("workdir"), pk)
	if err != nil {
		return fmt.Errorf("resolve config: %w", err)
	}

	// Create metrics store
	metrics := monitor.NewMetricsStore(cfg.HistorySize)

	// Open log file for persistent logging
	logPath := "rollup-monitor.log"
	if cfg.WorkDir != "" {
		logPath = filepath.Join(cfg.WorkDir, "rollup-monitor.log")
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not open log file %s: %v\n", logPath, err)
	} else {
		defer logFile.Close()
		metrics.SetLogFile(logFile)
		metrics.AppendLog("--- rollup-monitor started (L1=%s L2=%s workdir=%s) ---", cfg.L1RPC, cfg.L2RPC, cfg.WorkDir)
	}

	// Open stats CSV file for analytics export
	statsPath := "rollup-monitor-stats.csv"
	if cfg.WorkDir != "" {
		statsPath = filepath.Join(cfg.WorkDir, "rollup-monitor-stats.csv")
	}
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

	// Create TUI model
	m := monitor.NewModel(cfg, metrics)

	// Create and attach collector
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	collector, err := monitor.NewCollector(ctx, cfg, metrics)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: collector init failed: %v (charts will show no data until connection is available)\n", err)
	} else {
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

	// Run the TUI
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("TUI error: %w", err)
	}

	cancel()
	return nil
}
