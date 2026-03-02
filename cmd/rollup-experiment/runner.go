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

	"github.com/ethereum/go-ethereum/common"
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

	// sampleCh, when non-nil, receives each ExperimentSample as it is produced.
	// Used by --live mode to feed the analysis TUI in real time.
	sampleCh chan<- ExperimentSample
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
	if err := csvWriter.Write(ExperimentSampleCSVHeader()); err != nil {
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

	// Initialize ERC20 traffic simulator for L2 ERC20 transfer() calls.
	var erc20Traffic *monitor.ERC20TrafficSimulator
	if monCfg.PrivateKey != "" && (r.sim.ERC20TxRate.Start() > 0 || r.sim.ERC20TxRate.IsRandom() || !r.sim.ERC20TxRate.IsConstant()) {
		tokenAddr := monCfg.ERC20TrafficToken
		if tokenAddr == "" {
			tokenAddr = monCfg.USDRIFTokenL2
		}
		if tokenAddr != "" {
			ets, err := monitor.NewERC20TrafficSimulator(ctx, monCfg, metrics, common.HexToAddress(tokenAddr))
			if err != nil {
				r.logger.Warn("ERC20 traffic simulator init failed", "err", err)
			} else {
				erc20Traffic = ets
			}
		} else {
			r.logger.Warn("ERC20 traffic enabled but no L2 token address configured (set usdrif_token_l2 or erc20_traffic_token)")
		}
	}

	// Initialize L1 sender for bridging operations (deposits and withdrawals).
	var l1Sender *monitor.L1Sender
	needsBridge := func(c Curve) bool {
		return c.Start() > 0 || c.IsRandom() || !c.IsConstant()
	}
	if monCfg.PrivateKey != "" && (needsBridge(r.sim.DepositRBTCRate) || needsBridge(r.sim.DepositERC20Rate) ||
		needsBridge(r.sim.WithdrawRBTCRate) || needsBridge(r.sim.WithdrawERC20Rate)) {
		ls, err := monitor.NewL1Sender(ctx, monCfg, metrics)
		if err != nil {
			r.logger.Warn("L1 sender init failed, bridging will be disabled", "err", err)
		} else {
			l1Sender = ls
		}
	}

	// Data-per-tx tracking
	var (
		cumulBatcherDataBytes float64
		lastBatcherDataSize   float64 // deduplicate repeated last-value reads
	)

	// Start timing
	startTime := time.Now()
	sampleTicker := time.NewTicker(r.sim.SampleInterval)
	defer sampleTicker.Stop()

	// Accumulators for dynamic bridge scheduling.
	// Each tick, we accumulate rate * tickDuration and fire an operation when >= 1.0.
	var depositRBTCAccum, depositERC20Accum float64
	var withdrawRBTCAccum, withdrawERC20Accum float64

	// Start initial traffic rate
	initialRate := r.sim.TxRate.Start()
	if traffic != nil && initialRate > 0 {
		traffic.SetNumAccounts(r.sim.Accounts)
		traffic.Start(initialRate)
		r.logger.Info("Traffic started", "rate", initialRate, "accounts", r.sim.Accounts)
	}

	// Start ERC20 traffic
	initialERC20Rate := r.sim.ERC20TxRate.Start()
	if erc20Traffic != nil && initialERC20Rate > 0 {
		erc20Traffic.SetNumAccounts(r.sim.Accounts)
		erc20Traffic.Start(initialERC20Rate)
		r.logger.Info("ERC20 traffic started", "rate", initialERC20Rate, "accounts", r.sim.Accounts)
	}

	rowCount := 0
	var lastRate float64
	var lastERC20Rate float64

	// Determine effective duration for curve interpolation progress.
	// If any condition is time-based, use the shortest time duration.
	// Otherwise fall back to a generous upper bound.
	effectiveDuration := 24 * time.Hour
	for _, cond := range r.sim.Length {
		if cond.Mode == LengthTime && cond.Duration < effectiveDuration {
			effectiveDuration = cond.Duration
		}
	}

	startL1Block := uint64(0)
	startL2Block := uint64(0)
	startBatcherPosts := uint64(0)
	startBatcherBlocks := uint64(0)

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

			// Evaluate ERC20 traffic rate and value curves
			currentERC20Rate := r.sim.ERC20TxRate.AtTime(elapsed, effectiveDuration)
			if erc20Traffic != nil && currentERC20Rate != lastERC20Rate {
				if currentERC20Rate > 0 && lastERC20Rate == 0 {
					erc20Traffic.Start(currentERC20Rate)
				} else if currentERC20Rate == 0 && lastERC20Rate > 0 {
					erc20Traffic.Stop()
				} else if currentERC20Rate > 0 {
					erc20Traffic.SetRate(currentERC20Rate)
				}
				lastERC20Rate = currentERC20Rate
			}
			currentERC20TxValue := r.sim.ERC20TxValue.AtTime(elapsed, effectiveDuration)
			if erc20Traffic != nil {
				erc20Traffic.SetTxValue(big.NewInt(int64(currentERC20TxValue)))
			}

			// Evaluate bridge rate and value curves (deposits)
			currentDepositRBTCRate := r.sim.DepositRBTCRate.AtTime(elapsed, effectiveDuration)
			currentDepositERC20Rate := r.sim.DepositERC20Rate.AtTime(elapsed, effectiveDuration)
			currentDepositRBTCValue := r.sim.DepositRBTCValue.AtTime(elapsed, effectiveDuration)
			currentDepositERC20Value := r.sim.DepositERC20Value.AtTime(elapsed, effectiveDuration)

			// Evaluate bridge rate and value curves (withdrawals)
			currentWithdrawRBTCRate := r.sim.WithdrawRBTCRate.AtTime(elapsed, effectiveDuration)
			currentWithdrawERC20Rate := r.sim.WithdrawERC20Rate.AtTime(elapsed, effectiveDuration)
			currentWithdrawRBTCValue := r.sim.WithdrawRBTCValue.AtTime(elapsed, effectiveDuration)
			currentWithdrawERC20Value := r.sim.WithdrawERC20Value.AtTime(elapsed, effectiveDuration)

			// Dynamic deposit scheduling via accumulator.
			// Each tick accumulates rate * tickDuration; fire operation when >= 1.0.
			tickSeconds := r.sim.SampleInterval.Seconds()
			if l1Sender != nil && currentDepositRBTCRate > 0 {
				l1Sender.SetBridgeAmountRBTC(rbtcStr(currentDepositRBTCValue))
				depositRBTCAccum += currentDepositRBTCRate * tickSeconds
				for depositRBTCAccum >= 1.0 {
					depositRBTCAccum -= 1.0
					go func() {
						r.logger.Info("Triggering RBTC deposit", "rate", currentDepositRBTCRate)
						l1Sender.Deposit()
					}()
				}
			}
			if l1Sender != nil && currentDepositERC20Rate > 0 {
				if currentDepositERC20Value > 0 {
					l1Sender.SetBridgeAmountUSDRIF(rbtcStr(currentDepositERC20Value))
				}
				depositERC20Accum += currentDepositERC20Rate * tickSeconds
				for depositERC20Accum >= 1.0 {
					depositERC20Accum -= 1.0
					go func() {
						r.logger.Info("Triggering ERC20 deposit", "rate", currentDepositERC20Rate)
						l1Sender.DepositUSDRIF()
					}()
				}
			}

			// Dynamic withdrawal scheduling via accumulator.
			if l1Sender != nil && currentWithdrawRBTCRate > 0 {
				l1Sender.SetBridgeAmountRBTC(rbtcStr(currentWithdrawRBTCValue))
				withdrawRBTCAccum += currentWithdrawRBTCRate * tickSeconds
				for withdrawRBTCAccum >= 1.0 {
					withdrawRBTCAccum -= 1.0
					go func() {
						r.logger.Info("Triggering RBTC withdrawal", "rate", currentWithdrawRBTCRate)
						l1Sender.Withdraw()
					}()
				}
			}
			if l1Sender != nil && currentWithdrawERC20Rate > 0 {
				if currentWithdrawERC20Value > 0 {
					l1Sender.SetBridgeAmountUSDRIF(rbtcStr(currentWithdrawERC20Value))
				}
				withdrawERC20Accum += currentWithdrawERC20Rate * tickSeconds
				for withdrawERC20Accum >= 1.0 {
					withdrawERC20Accum -= 1.0
					go func() {
						r.logger.Info("Triggering ERC20 withdrawal", "rate", currentWithdrawERC20Rate)
						l1Sender.WithdrawUSDRIF()
					}()
				}
			}

			// Collect current metric values
			mv := metrics.MetricValues()

			// Track start values for length-based stopping
			if startL1Block == 0 && mv["latest_l1_block"] > 0 {
				startL1Block = uint64(mv["latest_l1_block"])
			}
			if startL2Block == 0 && mv["latest_l2_block"] > 0 {
				startL2Block = uint64(mv["latest_l2_block"])
			}
			if startBatcherPosts == 0 && mv["total_batcher_posts"] > 0 {
				startBatcherPosts = uint64(mv["total_batcher_posts"])
			}
			if startBatcherBlocks == 0 && mv["total_batcher_blocks"] > 0 {
				startBatcherBlocks = uint64(mv["total_batcher_blocks"])
			}

			// Compute amortized L1 cost per L2 tx using cumulative counters
			// maintained by the MetricsStore (incremented exactly once per
			// batcher post / L2 block, avoiding the double-counting that
			// occurs when sampling "last known" values every tick).
			totalBatcherCost := mv["total_batcher_cost_rbtc"]
			totalL2Txs := mv["total_l2_txs"]
			amortizedL1Cost := float64(0)
			if totalL2Txs > 0 && totalBatcherCost > 0 {
				amortizedL1Cost = totalBatcherCost / totalL2Txs
			}

			// Track cumulative batcher data bytes (compressed L1 calldata).
			// batcher_data_size_bytes reports the last batcher post size;
			// only accumulate when it changes to avoid double-counting.
			batcherDataSize := mv["batcher_data_size_bytes"]
			if batcherDataSize > 0 && batcherDataSize != lastBatcherDataSize {
				cumulBatcherDataBytes += batcherDataSize
				lastBatcherDataSize = batcherDataSize
			}

			// Compute amortized compressed/raw data per L2 tx in KB
			compressionRatio := mv["compression_ratio"]
			var compressedPerTxKB, rawPerTxKB float64
			if totalL2Txs > 0 && cumulBatcherDataBytes > 0 {
				compressedPerTxKB = (cumulBatcherDataBytes / totalL2Txs) / 1024.0
				if compressionRatio > 0 {
					rawPerTxKB = compressedPerTxKB / compressionRatio
				}
			}

			// Compute normalized TPS (throughput efficiency ratio)
			normalizedTPS := 0.0
			if currentRate > 0 {
				normalizedTPS = mv["tps"] / currentRate
			}

			// Compute data throughput: cumulative compressed bytes / elapsed wall time
			dataThroughputBytesPerS := 0.0
			if elapsedS := elapsed.Seconds(); elapsedS > 0 && cumulBatcherDataBytes > 0 {
				dataThroughputBytesPerS = cumulBatcherDataBytes / elapsedS
			}

			// Build experiment sample
			sample := ExperimentSample{
				RunID:     r.runID,
				TSeconds:  elapsed.Seconds(),
				Timestamp: time.Now(),
				Knobs: SampleKnobs{
					TxRate:                currentRate,
					TxValue:               currentTxValue,
					Accounts:              r.sim.Accounts,
					DepositRBTCRateS:      currentDepositRBTCRate,
					DepositRBTCValue:      currentDepositRBTCValue,
					DepositERC20RateS:     currentDepositERC20Rate,
					DepositERC20Value:     currentDepositERC20Value,
					WithdrawRBTCRateS:     currentWithdrawRBTCRate,
					WithdrawRBTCValue:     currentWithdrawRBTCValue,
					WithdrawERC20RateS:    currentWithdrawERC20Rate,
					WithdrawERC20Value:    currentWithdrawERC20Value,
					MaxL1TxSize:           r.batcher.MaxL1TxSize,
					MaxChannelDuration:    r.batcher.MaxChannelDuration,
					MaxBlocksPerSpanBatch: r.batcher.MaxBlocksPerSpanBatch,
					MaxPendingTx:          r.batcher.MaxPendingTx,
					GasLimit:              r.batcher.GasLimit,
					BlockTime:             r.batcher.BlockTime,
				},
				Derived: DerivedMetrics{
					AmortizedL1CostPerL2Tx:  amortizedL1Cost,
					TotalTxCostRBTC:         mv["l2_tx_cost_rbtc"] + amortizedL1Cost,
					TotalTxCostMinRBTC:      mv["l2_tx_cost_min_rbtc"] + amortizedL1Cost,
					TotalTxCostMaxRBTC:      mv["l2_tx_cost_max_rbtc"] + amortizedL1Cost,
					CompressedDataPerTxKB:   compressedPerTxKB,
					RawDataPerTxKB:          rawPerTxKB,
					NormalizedTPS:           normalizedTPS,
					DataThroughputBytesPerS: dataThroughputBytesPerS,
				},
			}
			sample.FromMetricValues(mv)

			if err := csvWriter.Write(sample.ToCSVRow()); err != nil {
				r.logger.Error("Failed to write CSV row", "err", err)
			}
			csvWriter.Flush()
			rowCount++

			// Send sample to live analysis TUI if active.
			if r.sampleCh != nil {
				select {
				case r.sampleCh <- sample:
				default:
				}
			}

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

			// Check stopping conditions (OR: any condition met triggers stop)
			if r.shouldStop(elapsed, rowCount, startL1Block, startL2Block, startBatcherPosts, startBatcherBlocks, mv) {
				r.logger.Info("Experiment run completed",
					"run_id", r.runID,
					"rows", rowCount,
					"elapsed", elapsed.Round(time.Second),
				)
				goto done
			}
		}

	}

done:
	// Stop traffic
	if traffic != nil {
		traffic.Stop()
	}
	if erc20Traffic != nil {
		erc20Traffic.Stop()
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

// shouldStop returns true if ANY configured stop condition is met.
func (r *Runner) shouldStop(elapsed time.Duration, rowCount int, startL1, startL2, startBatcherPosts, startBatcherBlocks uint64, mv map[string]float64) bool {
	for _, cond := range r.sim.Length {
		if r.conditionMet(cond, elapsed, rowCount, startL1, startL2, startBatcherPosts, startBatcherBlocks, mv) {
			return true
		}
	}
	return false
}

// conditionMet checks a single stop condition.
func (r *Runner) conditionMet(cond ParsedLength, elapsed time.Duration, rowCount int, startL1, startL2, startBatcherPosts, startBatcherBlocks uint64, mv map[string]float64) bool {
	switch cond.Mode {
	case LengthTime:
		return elapsed >= cond.Duration
	case LengthDataPoints:
		return rowCount >= cond.Count
	case LengthL1Blocks:
		if startL1 == 0 {
			return false
		}
		return uint64(mv["latest_l1_block"])-startL1 >= uint64(cond.Count)
	case LengthL2Blocks:
		if startL2 == 0 {
			return false
		}
		return uint64(mv["latest_l2_block"])-startL2 >= uint64(cond.Count)
	case LengthBatcherPosts:
		current := uint64(mv["total_batcher_posts"])
		if current == 0 {
			return false
		}
		return current-startBatcherPosts >= uint64(cond.Count)
	case LengthBatcherBlocks:
		current := uint64(mv["total_batcher_blocks"])
		if current == 0 {
			return false
		}
		return current-startBatcherBlocks >= uint64(cond.Count)
	}
	return false
}

func (r *Runner) batcherMetricsURL() string {
	if r.target.BatcherMetricsURL != "" {
		return r.target.BatcherMetricsURL
	}
	return "http://127.0.0.1:7300/metrics"
}

// buildMonitorConfig creates a monitor.Config from the experiment configuration,
// suitable for passing to the Collector and TrafficSimulator.
func (r *Runner) buildMonitorConfig() *monitor.Config {
	pk := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(r.target.PrivateKey), "0x"))

	cfg := &monitor.Config{
		L1RPC:             r.target.L1RPC,
		L2RPC:             r.target.L2RPC,
		NodeRPC:           r.target.NodeRPC,
		WorkDir:           r.target.WorkDir,
		PrivateKey:        pk,
		PollInterval:      r.sim.SampleInterval,
		HistorySize:       10000,
		TrafficWorkers:    64,
		TrafficAccounts:   r.sim.Accounts,
		OnlyMonologues:    r.sim.OnlyMonologues,
		BridgeAmountRBTC:  rbtcStr(r.sim.DepositRBTCValue.Start()),
		BatcherMetricsURL: r.batcherMetricsURL(),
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
