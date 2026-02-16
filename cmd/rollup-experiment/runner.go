package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
)

// rbtcToWei converts an RBTC amount (as float64) to a *big.Int in wei (1e18).
func rbtcToWei(rbtc float64) *big.Int {
	if rbtc <= 0 {
		return big.NewInt(0)
	}
	// Use big.Float for precision: rbtc * 1e18
	bf := new(big.Float).SetFloat64(rbtc)
	bf.Mul(bf, new(big.Float).SetFloat64(1e18))
	wei, _ := bf.Int(nil)
	return wei
}

// rbtcStr formats an RBTC float64 as a decimal string suitable for
// SetBridgeAmountRBTC / SetBridgeAmountUSDRIF (e.g. "0.001").
func rbtcStr(rbtc float64) string {
	if rbtc <= 0 {
		return "0"
	}
	// Use enough precision to represent small amounts accurately
	s := strconv.FormatFloat(rbtc, 'f', -1, 64)
	return s
}

// csvColumns defines the enriched CSV header for experiment output.
var csvColumns = []string{
	// Knob columns
	"run_id",
	"t_seconds",
	"tx_rate",
	"tx_value",
	"accounts",
	"deposit_rbtc_rate_s",
	"deposit_rbtc_value",
	"deposit_erc20_rate_s",
	"deposit_erc20_value",
	"max_l1_tx_size",
	"max_channel_duration",
	"max_blocks_per_span_batch",
	"max_pending_tx",
	// Measurement columns
	"timestamp",
	"l2_block",
	"l1_block",
	"tps",
	"l2_tx_cost_rbtc",
	"l2_tx_speed_s",
	"l2_tx_count",
	"l1_tx_count",
	"posting_freq_s",
	"deposits",
	"withdrawals",
	"total_l2_txs",
	"total_deposits",
	"total_withdrawals",
	"safe_head_lag",
	"unsafe_l2",
	"safe_l2",
	"batcher_post_cost_rbtc",
	"batcher_data_size_bytes",
	"compression_ratio",
	"amortized_l1_cost_per_l2_tx",
	"total_tx_cost_rbtc",
}

// RunResult holds the result of a single experiment run.
type RunResult struct {
	RunID        int
	BatcherCfg   BatcherRunConfig
	CSVPath      string
	RowCount     int
	Duration     time.Duration
	FinalMetrics map[string]float64
}

// Runner executes a single experiment run: drives traffic via dynamic curves,
// collects metrics, and writes the enriched CSV output.
type Runner struct {
	runID     int
	logger    *slog.Logger
	target    TargetConfig
	sim       *ResolvedSimConfig
	batcher   BatcherRunConfig
	outputDir string
}

// NewRunner creates a runner for one experiment run.
func NewRunner(runID int, logger *slog.Logger, target TargetConfig, sim *ResolvedSimConfig, batcher BatcherRunConfig, outputDir string) *Runner {
	return &Runner{
		runID:     runID,
		logger:    logger,
		target:    target,
		sim:       sim,
		batcher:   batcher,
		outputDir: outputDir,
	}
}

// Run executes the experiment. It blocks until the simulation length is reached
// or the context is cancelled.
func (r *Runner) Run(ctx context.Context) (*RunResult, error) {
	r.logger.Info("Starting experiment run",
		"run_id", r.runID,
		"max_l1_tx_size", r.batcher.MaxL1TxSize,
		"max_channel_duration", r.batcher.MaxChannelDuration,
		"length", r.sim.Length,
	)

	// Build a monitor.Config for the collector and traffic simulator
	monCfg := r.buildMonitorConfig()

	// Create metrics store
	metrics := monitor.NewMetricsStore(10000) // large buffer for experiments

	// Open CSV output
	csvPath := fmt.Sprintf("%s/experiment_run_%d.csv", r.outputDir, r.runID)
	csvFile, err := os.Create(csvPath)
	if err != nil {
		return nil, fmt.Errorf("create CSV file: %w", err)
	}
	defer csvFile.Close()

	csvWriter := csv.NewWriter(csvFile)
	defer csvWriter.Flush()

	// Write header
	if err := csvWriter.Write(csvColumns); err != nil {
		return nil, fmt.Errorf("write CSV header: %w", err)
	}

	// Initialize the collector
	collector, err := monitor.NewCollector(ctx, monCfg, metrics)
	if err != nil {
		r.logger.Warn("Collector init failed, metrics will be limited", "err", err)
	} else {
		go collector.Run()
	}

	// Initialize the traffic simulator
	var traffic *monitor.TrafficSimulator
	if monCfg.PrivateKey != "" && r.sim.TxRate.Start() > 0 {
		ts, err := monitor.NewTrafficSimulator(ctx, monCfg, metrics)
		if err != nil {
			r.logger.Warn("Traffic simulator init failed", "err", err)
		} else {
			traffic = ts
		}
	}

	// Initialize L1 sender for bridging operations
	var l1Sender *monitor.L1Sender
	if monCfg.PrivateKey != "" && (r.sim.DepositRBTCInterval > 0 || r.sim.DepositERC20Interval > 0) {
		ls, err := monitor.NewL1Sender(ctx, monCfg, metrics)
		if err != nil {
			r.logger.Warn("L1 sender init failed, bridging will be disabled", "err", err)
		} else {
			l1Sender = ls
		}
	}

	// Amortized L1 cost tracking
	var (
		cumulBatcherCost float64
		cumulL2Txs       float64
	)

	// Start timing
	startTime := time.Now()
	sampleTicker := time.NewTicker(r.sim.SampleInterval)
	defer sampleTicker.Stop()

	// Bridge deposit tickers (nil if disabled)
	var depositRBTCTicker, depositERC20Ticker *time.Ticker
	if r.sim.DepositRBTCInterval > 0 {
		depositRBTCTicker = time.NewTicker(r.sim.DepositRBTCInterval)
		defer depositRBTCTicker.Stop()
	}
	if r.sim.DepositERC20Interval > 0 {
		depositERC20Ticker = time.NewTicker(r.sim.DepositERC20Interval)
		defer depositERC20Ticker.Stop()
	}

	// Start initial traffic rate
	initialRate := r.sim.TxRate.Start()
	if traffic != nil && initialRate > 0 {
		traffic.SetNumAccounts(r.sim.Accounts)
		traffic.Start(initialRate)
		r.logger.Info("Traffic started", "rate", initialRate, "accounts", r.sim.Accounts)
	}

	rowCount := 0
	var lastRate float64

	// Determine effective duration for time-based simulation
	effectiveDuration := r.sim.Length.Duration
	if r.sim.Length.Mode != LengthTime {
		effectiveDuration = 24 * time.Hour // generous upper bound for non-time modes
	}

	startL1Block := uint64(0)
	startL2Block := uint64(0)

	for {
		select {
		case <-ctx.Done():
			r.logger.Info("Experiment run cancelled", "run_id", r.runID)
			goto done

		case <-sampleTicker.C:
			elapsed := time.Since(startTime)
			progress := float64(elapsed) / float64(effectiveDuration)

			// Evaluate simulation curves and apply dynamic values
			currentRate := r.sim.TxRate.AtTime(elapsed, effectiveDuration)
			if traffic != nil && currentRate != lastRate {
				if currentRate > 0 && lastRate == 0 {
					traffic.Start(currentRate)
				} else if currentRate == 0 && lastRate > 0 {
					traffic.Stop()
				} else if currentRate > 0 {
					traffic.SetRate(currentRate)
				}
				lastRate = currentRate
			}

			// Evaluate tx value curve and apply to traffic simulator
			currentTxValue := r.sim.TxValue.AtTime(elapsed, effectiveDuration)
			if traffic != nil {
				traffic.SetTxValue(rbtcToWei(currentTxValue))
			}

			// Evaluate bridge value curves and apply to L1 sender
			currentDepositRBTCValue := r.sim.DepositRBTCValue.AtTime(elapsed, effectiveDuration)
			currentDepositERC20Value := r.sim.DepositERC20Value.AtTime(elapsed, effectiveDuration)
			if l1Sender != nil {
				l1Sender.SetBridgeAmountRBTC(rbtcStr(currentDepositRBTCValue))
				if currentDepositERC20Value > 0 {
					l1Sender.SetBridgeAmountUSDRIF(rbtcStr(currentDepositERC20Value))
				}
			}

			// Collect current metric values
			mv := metrics.MetricValues()

			// Track start blocks for length-based stopping
			if startL1Block == 0 && mv["latest_l1_block"] > 0 {
				startL1Block = uint64(mv["latest_l1_block"])
			}
			if startL2Block == 0 && mv["latest_l2_block"] > 0 {
				startL2Block = uint64(mv["latest_l2_block"])
			}

			// Compute amortized L1 cost per L2 tx
			batcherCost := mv["batcher_post_cost_rbtc"]
			l2TxCount := mv["l2_tx_count"]
			if batcherCost > 0 {
				cumulBatcherCost += batcherCost
			}
			if l2TxCount > 0 {
				cumulL2Txs += l2TxCount
			}
			amortizedL1Cost := float64(0)
			if cumulL2Txs > 0 {
				amortizedL1Cost = cumulBatcherCost / cumulL2Txs
			}
			totalTxCost := mv["l2_tx_cost_rbtc"] + amortizedL1Cost

			// Build CSV row
			row := []string{
				// Knob columns
				strconv.Itoa(r.runID),
				fmt.Sprintf("%.2f", elapsed.Seconds()),
				fmt.Sprintf("%.2f", currentRate),
				rbtcStr(currentTxValue),
				strconv.Itoa(r.sim.Accounts),
				fmt.Sprintf("%.0f", r.sim.DepositRBTCInterval.Seconds()),
				rbtcStr(currentDepositRBTCValue),
				fmt.Sprintf("%.0f", r.sim.DepositERC20Interval.Seconds()),
				rbtcStr(currentDepositERC20Value),
				strconv.FormatUint(r.batcher.MaxL1TxSize, 10),
				strconv.FormatUint(r.batcher.MaxChannelDuration, 10),
				strconv.FormatUint(r.batcher.MaxBlocksPerSpanBatch, 10),
				strconv.FormatUint(r.batcher.MaxPendingTx, 10),
				// Measurement columns
				time.Now().Format("2006-01-02T15:04:05.000Z"),
				fmt.Sprintf("%.0f", mv["latest_l2_block"]),
				fmt.Sprintf("%.0f", mv["latest_l1_block"]),
				fmt.Sprintf("%.4f", mv["tps"]),
				fmt.Sprintf("%.12f", mv["l2_tx_cost_rbtc"]),
				fmt.Sprintf("%.4f", mv["l2_tx_speed_s"]),
				fmt.Sprintf("%.0f", mv["l2_tx_count"]),
				fmt.Sprintf("%.0f", mv["l1_tx_count"]),
				fmt.Sprintf("%.2f", mv["posting_freq_s"]),
				fmt.Sprintf("%.0f", mv["deposits"]),
				fmt.Sprintf("%.0f", mv["withdrawals"]),
				fmt.Sprintf("%.0f", mv["total_l2_txs"]),
				fmt.Sprintf("%.0f", mv["total_deposits"]),
				fmt.Sprintf("%.0f", mv["total_withdrawals"]),
				fmt.Sprintf("%.0f", mv["safe_head_lag"]),
				fmt.Sprintf("%.0f", mv["unsafe_l2"]),
				fmt.Sprintf("%.0f", mv["safe_l2"]),
				fmt.Sprintf("%.12f", mv["batcher_post_cost_rbtc"]),
				fmt.Sprintf("%.0f", mv["batcher_data_size_bytes"]),
				fmt.Sprintf("%.4f", mv["compression_ratio"]),
				fmt.Sprintf("%.12f", amortizedL1Cost),
				fmt.Sprintf("%.12f", totalTxCost),
			}

			if err := csvWriter.Write(row); err != nil {
				r.logger.Error("Failed to write CSV row", "err", err)
			}
			csvWriter.Flush()
			rowCount++

			// Log progress periodically
			if rowCount%30 == 0 {
				r.logger.Info("Experiment progress",
					"run_id", r.runID,
					"elapsed", elapsed.Round(time.Second),
					"progress", fmt.Sprintf("%.1f%%", progress*100),
					"rows", rowCount,
					"tps", fmt.Sprintf("%.1f", mv["tps"]),
					"tx_rate", fmt.Sprintf("%.1f", currentRate),
				)
			}

			// Check stopping conditions
			if r.shouldStop(elapsed, rowCount, startL1Block, startL2Block, mv) {
				r.logger.Info("Experiment run completed",
					"run_id", r.runID,
					"rows", rowCount,
					"elapsed", elapsed.Round(time.Second),
				)
				goto done
			}
		}

		// Handle bridge deposit tickers (non-blocking)
		if depositRBTCTicker != nil && l1Sender != nil {
			select {
			case <-depositRBTCTicker.C:
				go func() {
					r.logger.Info("Triggering RBTC deposit")
					l1Sender.Deposit()
				}()
			default:
			}
		}
		if depositERC20Ticker != nil && l1Sender != nil {
			select {
			case <-depositERC20Ticker.C:
				go func() {
					r.logger.Info("Triggering ERC20 deposit")
					l1Sender.DepositUSDRIF()
				}()
			default:
			}
		}
	}

done:
	// Stop traffic
	if traffic != nil {
		traffic.Stop()
	}

	finalMetrics := metrics.MetricValues()
	duration := time.Since(startTime)

	return &RunResult{
		RunID:        r.runID,
		BatcherCfg:   r.batcher,
		CSVPath:      csvPath,
		RowCount:     rowCount,
		Duration:     duration,
		FinalMetrics: finalMetrics,
	}, nil
}

// shouldStop returns true if the experiment should stop based on the configured length mode.
func (r *Runner) shouldStop(elapsed time.Duration, rowCount int, startL1, startL2 uint64, mv map[string]float64) bool {
	switch r.sim.Length.Mode {
	case LengthTime:
		return elapsed >= r.sim.Length.Duration
	case LengthDataPoints:
		return rowCount >= r.sim.Length.Count
	case LengthL1Blocks:
		if startL1 == 0 {
			return false
		}
		currentL1 := uint64(mv["latest_l1_block"])
		return currentL1-startL1 >= uint64(r.sim.Length.Count)
	case LengthL2Blocks:
		if startL2 == 0 {
			return false
		}
		currentL2 := uint64(mv["latest_l2_block"])
		return currentL2-startL2 >= uint64(r.sim.Length.Count)
	}
	return false
}

// buildMonitorConfig creates a monitor.Config from the experiment configuration,
// suitable for passing to the Collector and TrafficSimulator.
func (r *Runner) buildMonitorConfig() *monitor.Config {
	pk := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(r.target.PrivateKey), "0x"))

	cfg := &monitor.Config{
		L1RPC:            r.target.L1RPC,
		L2RPC:            r.target.L2RPC,
		NodeRPC:          r.target.NodeRPC,
		WorkDir:          r.target.WorkDir,
		PrivateKey:       pk,
		PollInterval:     r.sim.SampleInterval,
		HistorySize:      10000,
		TrafficWorkers:   64,
		TrafficAccounts:  r.sim.Accounts,
		BridgeAmountRBTC:  rbtcStr(r.sim.DepositRBTCValue.Start()),
		BatcherMetricsURL: "http://127.0.0.1:7300/metrics",
	}

	erc20Start := r.sim.DepositERC20Value.Start()
	if erc20Start > 0 {
		cfg.BridgeAmountUSDRIF = rbtcStr(erc20Start)
	}
	if r.sim.ERC20ContractL1 != "" {
		cfg.USDRIFTokenL1 = r.sim.ERC20ContractL1
	}
	if r.sim.ERC20ContractL2 != "" {
		cfg.USDRIFTokenL2 = r.sim.ERC20ContractL2
	}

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

	return cfg
}
