package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/jurajpiar/rollup/internal/rollupstats"
	"github.com/urfave/cli/v2"
)

func main() {
	app := &cli.App{
		Name:  "rollup-stats",
		Usage: "Collect stats for an OP Stack rollup on testnet (tx speed, cost, TPS, bridging, exit, L1 batch cost)",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:     "l1-rpc",
				Usage:    "L1 (RSK) RPC URL",
				Required: true,
				EnvVars:  []string{"L1_RPC_URL"},
			},
			&cli.StringFlag{
				Name:     "l2-rpc",
				Usage:    "L2 execution RPC URL",
				Required: true,
				EnvVars:  []string{"L2_RPC_URL"},
			},
			&cli.StringFlag{
				Name:     "workdir",
				Usage:    "Working directory containing rollup.json and l1.json (e.g. 31_05_02_2026_93111)",
				Required: true,
				EnvVars:  []string{"WORKDIR"},
			},
			&cli.IntFlag{
				Name:  "sample-txs",
				Usage: "Number of L2 txs to send for speed/cost sampling (0 = use chain data only). With --private-key, sends txs and measures speed + cost automatically.",
				Value: 0,
			},
			&cli.StringFlag{
				Name:    "private-key",
				Usage:   "Private key (hex) for sending sample L2 txs; must have L2 RBTC. Env: ROLLUP_STATS_PRIVATE_KEY",
				EnvVars: []string{"ROLLUP_STATS_PRIVATE_KEY"},
			},
			&cli.IntFlag{
				Name:  "blocks",
				Usage: "Number of L2 blocks to scan for TPS and tx cost",
				Value: 200,
			},
			&cli.BoolFlag{
				Name:  "compression",
				Usage: "Report max data compression ratio (sample payload; best on regtest)",
				Value: false,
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
	pk := strings.TrimSpace(strings.TrimPrefix(c.String("private-key"), "0x"))
	cfg := &rollupstats.Config{
		L1RPC:       c.String("l1-rpc"),
		L2RPC:       c.String("l2-rpc"),
		WorkDir:     c.String("workdir"),
		SampleTxs:   c.Int("sample-txs"),
		Blocks:      c.Int("blocks"),
		Compression: c.Bool("compression"),
		PrivateKey:  pk,
	}

	runner, err := rollupstats.NewRunner(cfg)
	if err != nil {
		return err
	}
	defer runner.Close()

	log.Println("=== Rollup stats (L2 fees in RBTC) ===")
	log.Printf("L2 Chain ID: %d  Block time: %ds  Workdir: %s\n", cfg.Rollup.L2ChainID, cfg.Rollup.BlockTime, cfg.WorkDir)
	out, err := runner.RunExperiment(rollupstats.ExpRunAll)
	if err != nil {
		return err
	}
	log.Println(out)
	return nil
}
