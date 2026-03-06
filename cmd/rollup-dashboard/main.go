package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jurajpiar/rollup/cmd/rollup-dashboard/dashboard"
	"github.com/urfave/cli/v2"
)

func main() {
	app := &cli.App{
		Name:  "rollup-dashboard",
		Usage: "Interactive TUI for running and managing a rollup node",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "config",
				Aliases: []string{"c"},
				Usage:   "Path to rollup-node TOML config file",
				EnvVars: []string{"ROLLUP_NODE_CONFIG"},
			},
			&cli.StringFlag{
				Name:    "rollup-node-bin",
				Usage:   "Path to rollup-node binary",
				Value:   "rollup-node",
				EnvVars: []string{"ROLLUP_NODE_BIN"},
			},
			&cli.BoolFlag{
				Name:    "attach",
				Aliases: []string{"a"},
				Usage:   "Attach to an already-running rollup-node (don't start a subprocess)",
				EnvVars: []string{"ROLLUP_DASHBOARD_ATTACH"},
			},
			&cli.IntFlag{
				Name:  "log-buffer",
				Usage: "Log ring buffer capacity",
				Value: 10000,
			},
		},
		Action: runDashboard,
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func runDashboard(cliCtx *cli.Context) error {
	configPath := cliCtx.String("config")
	binPath := cliCtx.String("rollup-node-bin")

	// Resolve config path to absolute
	if configPath != "" {
		absPath, err := filepath.Abs(configPath)
		if err != nil {
			return fmt.Errorf("resolve config path: %w", err)
		}
		configPath = absPath
	}

	// Auto-discover config if not specified
	if configPath == "" {
		candidates := []string{
			"rollup-node.toml",
			"rollup-node_*.toml",
		}
		for _, pattern := range candidates {
			matches, _ := filepath.Glob(pattern)
			if len(matches) > 0 {
				absPath, _ := filepath.Abs(matches[0])
				configPath = absPath
				break
			}
		}
	}

	// Load configuration from rollup-node TOML
	cfg, err := dashboard.LoadConfig(binPath, configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	if cliCtx.IsSet("log-buffer") {
		cfg.LogBufferSize = cliCtx.Int("log-buffer")
	}

	// Load current batcher settings from config
	batcherSettings, err := dashboard.LoadBatcherSettings(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not load batcher settings: %v (using defaults)\n", err)
		batcherSettings.SetDefaults()
	}

	// Use a plain cancellable context. Bubble Tea handles Ctrl+C / SIGINT
	// natively as a key event, so we must not steal it with signal.NotifyContext.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	attachMode := cliCtx.Bool("attach")

	// Create the TUI model
	model := dashboard.NewModel(ctx, cfg, batcherSettings, attachMode)

	// Run the Bubble Tea program
	p := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("TUI error: %w", err)
	}

	return nil
}
