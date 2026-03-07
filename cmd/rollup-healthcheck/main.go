package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
	"github.com/urfave/cli/v2"
)

func main() {
	app := &cli.App{
		Name:  "rollup-healthcheck",
		Usage: "Run preflight health checks against a running OP Stack L2 rollup",
		Description: `Checks RPC connectivity, block production, sync status, batcher health,
account funding, and transaction inclusion. Useful as a preflight check before
experiments or as a continuous watchdog.

Accepts experiment.toml ([target] section) or rollup-monitor.toml ([general] section)
config formats, plus standalone CLI flags.`,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "config",
				Aliases: []string{"c"},
				Usage:   "Path to TOML config file (experiment.toml or rollup-monitor.toml format)",
				EnvVars: []string{"HEALTHCHECK_CONFIG"},
			},
			&cli.StringFlag{
				Name:    "l1-rpc",
				Usage:   "L1 RPC endpoint URL",
				EnvVars: []string{"L1_RPC"},
			},
			&cli.StringFlag{
				Name:    "l2-rpc",
				Usage:   "L2 execution engine RPC URL",
				EnvVars: []string{"L2_RPC"},
			},
			&cli.StringFlag{
				Name:    "node-rpc",
				Usage:   "op-node consensus RPC URL",
				EnvVars: []string{"NODE_RPC"},
			},
			&cli.StringFlag{
				Name:    "private-key",
				Usage:   "Private key (hex) for funding checks and tx test",
				EnvVars: []string{"HEALTHCHECK_PRIVATE_KEY", "EXPERIMENT_PRIVATE_KEY", "ROLLUP_STATS_PRIVATE_KEY"},
			},
			&cli.StringFlag{
				Name:    "workdir",
				Usage:   "Deployment working directory containing rollup.json and l1.json",
				EnvVars: []string{"WORKDIR"},
			},
			&cli.BoolFlag{
				Name:  "watch",
				Usage: "Run checks continuously on an interval",
				Value: false,
			},
			&cli.StringFlag{
				Name:  "interval",
				Usage: "Polling interval for watch mode (Go duration syntax)",
				Value: "30s",
			},
			&cli.StringFlag{
				Name:    "log-level",
				Usage:   "Log level: debug, info, warn, error",
				Value:   "info",
				EnvVars: []string{"LOG_LEVEL"},
			},
		&cli.BoolFlag{
			Name:  "skip-tx-test",
			Usage: "Skip transaction test",
			Value: false,
		},
		&cli.BoolFlag{
			Name:    "no-notify",
			Usage:   "Disable desktop notifications for new failures in watch mode",
			Value:   false,
			EnvVars: []string{"HEALTHCHECK_NO_NOTIFY"},
		},
		},
		Action: runHealthcheck,
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// resolveConfig builds a HealthConfig by merging TOML config with CLI flags.
func resolveConfig(cliCtx *cli.Context) (*HealthConfig, error) {
	cfg := &HealthConfig{}
	// Load TOML config if provided
	configPath := cliCtx.String("config")
	if configPath != "" {
		data, err := os.ReadFile(configPath)
		if err != nil {
			return nil, fmt.Errorf("read config %s: %w", configPath, err)
		}

		// Detect format: experiment.toml has [target], monitor has [general]
		var probe map[string]interface{}
		if _, err := toml.Decode(string(data), &probe); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", configPath, err)
		}

		if _, ok := probe["target"]; ok {
			// Experiment config format
			var expCfg struct {
				Target struct {
					L1RPC              string `toml:"l1_rpc"`
					L2RPC              string `toml:"l2_rpc"`
					NodeRPC            string `toml:"node_rpc"`
					PrivateKey         string `toml:"private_key"`
					WorkDir            string `toml:"workdir"`
					BatcherMetricsURL  string `toml:"batcher_metrics_url"`
					NodeMetricsURL     string `toml:"node_metrics_url"`
					ProposerMetricsURL string `toml:"proposer_metrics_url"`
				} `toml:"target"`
			}
			if _, err := toml.Decode(string(data), &expCfg); err != nil {
				return nil, fmt.Errorf("parse experiment config: %w", err)
			}
			cfg.L1RPC = expCfg.Target.L1RPC
			cfg.L2RPC = expCfg.Target.L2RPC
			cfg.NodeRPC = expCfg.Target.NodeRPC
			cfg.PrivateKey = expCfg.Target.PrivateKey
			cfg.WorkDir = expCfg.Target.WorkDir
			cfg.BatcherMetricsURL = expCfg.Target.BatcherMetricsURL
			cfg.NodeMetricsURL = expCfg.Target.NodeMetricsURL
			cfg.ProposerMetricsURL = expCfg.Target.ProposerMetricsURL
		} else if _, ok := probe["general"]; ok {
			// Monitor config format
			file, err := monitor.LoadConfigFile(configPath)
			if err != nil {
				return nil, fmt.Errorf("parse monitor config: %w", err)
			}
			cfg.L1RPC = file.General.L1RPC
			cfg.L2RPC = file.General.L2RPC
			cfg.NodeRPC = file.General.NodeRPC
			cfg.PrivateKey = file.General.PrivateKey
			cfg.WorkDir = file.General.WorkDir
			cfg.BatcherMetricsURL = file.Monitor.BatcherMetricsURL
			cfg.NodeMetricsURL = file.Monitor.NodeMetricsURL
			cfg.ProposerMetricsURL = file.Monitor.ProposerMetricsURL
		} else {
			return nil, fmt.Errorf("unrecognized config format in %s (expected [target] or [general] section)", configPath)
		}
	}

	// CLI flag overrides
	if v := cliCtx.String("l1-rpc"); v != "" {
		cfg.L1RPC = v
	}
	if v := cliCtx.String("l2-rpc"); v != "" {
		cfg.L2RPC = v
	}
	if v := cliCtx.String("node-rpc"); v != "" {
		cfg.NodeRPC = v
	}
	if v := cliCtx.String("private-key"); v != "" {
		cfg.PrivateKey = v
	}
	if v := cliCtx.String("workdir"); v != "" {
		cfg.WorkDir = v
	}
	if v := cliCtx.Bool("skip-tx-test"); v {
		cfg.SkipTxTest = v
	}

	// Normalize private key
	cfg.PrivateKey = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(cfg.PrivateKey), "0x"))

	// Load rollup config from workdir
	if cfg.WorkDir != "" {
		rollup, err := monitor.LoadRollupConfig(cfg.WorkDir)
		if err == nil {
			cfg.Rollup = rollup
		}
		addrs, err := monitor.LoadL1Contracts(cfg.WorkDir)
		if err == nil {
			cfg.L1Addrs = addrs
		}
	}

	// Validate: at least one RPC must be configured
	if cfg.L1RPC == "" && cfg.L2RPC == "" && cfg.NodeRPC == "" {
		return nil, fmt.Errorf("no RPC endpoints configured; use --config, --l1-rpc, --l2-rpc, or --node-rpc")
	}

	return cfg, nil
}

func runHealthcheck(cliCtx *cli.Context) error {
	cfg, err := resolveConfig(cliCtx)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()

	watch := cliCtx.Bool("watch")
	if !watch {
		exitCode, _, _ := runOnce(ctx, cfg, os.Stdout, false)
		os.Exit(exitCode)
	}

	// Watch mode
	intervalStr := cliCtx.String("interval")
	interval, err := time.ParseDuration(intervalStr)
	if err != nil || interval <= 0 {
		interval = 30 * time.Second
	}

	// Track previously-failing checks so we only notify on new failures.
	prevFailing := make(map[string]bool)

	// prevLines is the total number of terminal lines printed by the previous
	// cycle (header + results + summary). Zero on the first iteration so that
	// no cursor movement is attempted and output is written normally.
	prevLines := 0

	for {
		overwrite := prevLines > 0
		if overwrite {
			// Move cursor back to the top of the previous cycle's output so
			// that new results overwrite stale ones line-by-line.
			fmt.Printf("\033[%dA", prevLines)
		}

		headerLines := printWatchHeader(interval, overwrite)
		_, results, resultLines := runOnce(ctx, cfg, os.Stdout, overwrite)
		prevLines = headerLines + resultLines

		// Detect newly-failed checks and send a notification.
		var newFailures []CheckResult
		currentFailing := make(map[string]bool)
		for _, r := range results {
			if r.Status == StatusFail {
				currentFailing[r.Name] = true
				if !prevFailing[r.Name] {
					newFailures = append(newFailures, r)
				}
			}
		}
		if len(newFailures) > 0 && !cliCtx.Bool("no-notify") {
			sendNotification(newFailures)
		}
		prevFailing = currentFailing

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// printWatchHeader prints the 3-line watch-mode header (title, timestamp, blank
// line). When overwrite is true each line is cleared before printing so it
// overwrites the corresponding line from the previous cycle. Returns 3 (the
// number of lines written).
func printWatchHeader(interval time.Duration, overwrite bool) int {
	if overwrite {
		fmt.Printf("\r\033[2Krollup-healthcheck (watch mode, interval=%s)\n", interval)
		fmt.Printf("\r\033[2KTime: %s\n", time.Now().Format("2006-01-02 15:04:05"))
		fmt.Printf("\r\033[2K\n")
	} else {
		fmt.Printf("rollup-healthcheck (watch mode, interval=%s)\n", interval)
		fmt.Printf("Time: %s\n", time.Now().Format("2006-01-02 15:04:05"))
		fmt.Printf("\n")
	}
	return 3
}
