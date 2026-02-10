package monitor

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/params"
)

const weiPerRBTC = 1e18

// L2ToL1MessagePasser predeploy address (receives withdrawal txs).
var l2ToL1MessagePasserAddr = common.HexToAddress("0x4200000000000000000000000000000000000016")

// Collector polls L1 and L2 for new blocks and extracts metrics.
type Collector struct {
	ctx     context.Context
	cfg     *Config
	metrics *MetricsStore
	l1      *ethclient.Client
	l2      *ethclient.Client

	lastL2Block uint64
	lastL1Block uint64

	// For posting frequency tracking
	lastBatcherTxTime time.Time

	// L1 addresses for batcher detection
	batchInbox    common.Address
	batcherAddr   common.Address
	depositPortal common.Address

	// Account address for balance/pending tracking (derived from private key)
	account common.Address
}

// NewCollector creates a new Collector. Dials L1 and L2 RPCs.
func NewCollector(ctx context.Context, cfg *Config, metrics *MetricsStore) (*Collector, error) {
	c := &Collector{
		ctx:     ctx,
		cfg:     cfg,
		metrics: metrics,
	}

	// Dial L2
	l2, err := ethclient.DialContext(ctx, cfg.L2RPC)
	if err != nil {
		return nil, fmt.Errorf("dial L2 (%s): %w", cfg.L2RPC, err)
	}
	c.l2 = l2

	// Dial L1 (optional: some metrics won't work without it)
	if cfg.L1RPC != "" {
		l1, err := ethclient.DialContext(ctx, cfg.L1RPC)
		if err != nil {
			metrics.SetStatus(fmt.Sprintf("L2 connected, L1 dial failed: %v", err))
		} else {
			c.l1 = l1
		}
	}

	// Set up batcher detection addresses from rollup config
	if cfg.Rollup != nil {
		c.batchInbox = cfg.Rollup.BatchInbox()
		c.batcherAddr = cfg.Rollup.BatcherAddress()
		c.depositPortal = cfg.Rollup.DepositContract()
	}

	// Derive account address from private key for balance/pending tracking
	if cfg.PrivateKey != "" {
		key, err := crypto.HexToECDSA(cfg.PrivateKey)
		if err == nil {
			c.account = crypto.PubkeyToAddress(key.PublicKey)
		}
	}

	metrics.SetStatus("Connected. Waiting for blocks...")
	return c, nil
}

// Run starts the main polling loops. Blocks until ctx is cancelled.
func (c *Collector) Run() {
	l2Ticker := time.NewTicker(c.cfg.PollInterval)
	defer l2Ticker.Stop()

	// L1 polls less frequently (5x poll interval)
	l1Interval := c.cfg.PollInterval * 5
	l1Ticker := time.NewTicker(l1Interval)
	defer l1Ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-l2Ticker.C:
			c.pollL2()
		case <-l1Ticker.C:
			c.pollL1()
		}
	}
}

// Close closes L1 and L2 clients.
func (c *Collector) Close() {
	if c.l1 != nil {
		c.l1.Close()
	}
	if c.l2 != nil {
		c.l2.Close()
	}
}

// pollL2 fetches new L2 blocks and extracts metrics.
func (c *Collector) pollL2() {
	height, err := c.l2.BlockNumber(c.ctx)
	if err != nil {
		c.metrics.SetStatus(fmt.Sprintf("L2 error: %v", err))
		return
	}

	// On first poll, just set the baseline
	if c.lastL2Block == 0 {
		c.lastL2Block = height
		c.metrics.SetLatestBlocks(0, height)
		c.metrics.SetStatus(fmt.Sprintf("L2 synced at #%d. Polling...", height))
		return
	}

	// Process new blocks
	for blockNum := c.lastL2Block + 1; blockNum <= height; blockNum++ {
		c.processL2Block(blockNum)
	}

	c.lastL2Block = height
	c.metrics.SetLatestBlocks(0, height)

	// Fetch pending txs and balances (best-effort, don't block on errors)
	c.fetchPendingAndBalances()

	statusL1 := ""
	if c.lastL1Block > 0 {
		statusL1 = fmt.Sprintf("  L1: #%d", c.lastL1Block)
	}
	c.metrics.SetStatus(fmt.Sprintf("Polling L2: #%d%s", height, statusL1))
}

// processL2Block extracts metrics from a single L2 block.
func (c *Collector) processL2Block(blockNum uint64) {
	block, err := c.l2.BlockByNumber(c.ctx, new(big.Int).SetUint64(blockNum))
	if err != nil {
		return
	}

	blockTime := time.Unix(int64(block.Time()), 0)

	var userTxCount int
	var depositCount int
	var withdrawCount int
	var totalCost big.Int
	var costCount int

	for _, tx := range block.Transactions() {
		// Deposit txs (system txs from L1 -> L2)
		if tx.Type() == types.DepositTxType {
			depositCount++
			continue
		}

		// User tx
		userTxCount++

		// Check for withdrawals (txs to L2ToL1MessagePasser)
		if tx.To() != nil && *tx.To() == l2ToL1MessagePasserAddr {
			withdrawCount++
		}

		// Get receipt for tx cost
		receipt, err := c.l2.TransactionReceipt(c.ctx, tx.Hash())
		if err != nil || receipt == nil {
			continue
		}

		cost := txCostFromReceipt(tx, receipt)
		if cost != nil {
			totalCost.Add(&totalCost, cost)
			costCount++
		}
	}

	// TPS: user txs / block time
	blockTimeSec := float64(c.blockTimeSeconds())
	if blockTimeSec <= 0 {
		blockTimeSec = 2.0
	}
	tps := float64(userTxCount) / blockTimeSec
	c.metrics.AddTPS(blockTime, tps)

	// Tx count
	c.metrics.AddL2TxCount(blockTime, float64(userTxCount))

	// Tx cost (average for this block); push 0 when no user txs so chart keeps advancing
	if costCount > 0 {
		avgCost := new(big.Int).Div(&totalCost, big.NewInt(int64(costCount)))
		costRBTC := weiToFloat(avgCost)
		c.metrics.AddL2TxCost(blockTime, costRBTC)
	} else {
		c.metrics.AddL2TxCost(blockTime, 0)
	}

	// L2 Tx Speed: push 0 from collector to keep the chart timeline advancing.
	// Actual latency measurements are pushed by the traffic simulator when active.
	if userTxCount == 0 {
		c.metrics.AddL2TxSpeed(blockTime, 0)
	}

	// Deposits: subtract 1 for the L1 attributes system deposit that every
	// OP Stack L2 block includes as its first transaction.
	userDeposits := depositCount - 1
	if userDeposits < 0 {
		userDeposits = 0
	}
	c.metrics.AddDeposits(blockTime, float64(userDeposits))

	// Withdrawals (always push, even 0, for continuous chart)
	c.metrics.AddWithdrawals(blockTime, float64(withdrawCount))

	// Write stats CSV row for analytics
	var avgCostRBTC float64
	if costCount > 0 {
		avgCost := new(big.Int).Div(&totalCost, big.NewInt(int64(costCount)))
		avgCostRBTC = weiToFloat(avgCost)
	}
	c.metrics.WriteStatsRow(blockTime, blockNum, tps, avgCostRBTC, 0, float64(userTxCount), userDeposits, withdrawCount)
}

// pollL1 fetches new L1 blocks and extracts batcher tx metrics.
func (c *Collector) pollL1() {
	if c.l1 == nil {
		return
	}

	height, err := c.l1.BlockNumber(c.ctx)
	if err != nil {
		return
	}

	// On first poll, set baseline
	if c.lastL1Block == 0 {
		c.lastL1Block = height
		c.metrics.SetLatestBlocks(height, 0)
		return
	}

	// Process new blocks
	for blockNum := c.lastL1Block + 1; blockNum <= height; blockNum++ {
		c.processL1Block(blockNum)
	}

	c.lastL1Block = height
	c.metrics.SetLatestBlocks(height, 0)
}

// processL1Block extracts metrics from a single L1 block.
func (c *Collector) processL1Block(blockNum uint64) {
	block, err := c.l1.BlockByNumber(c.ctx, new(big.Int).SetUint64(blockNum))
	if err != nil {
		return
	}

	blockTime := time.Unix(int64(block.Time()), 0)
	txCount := len(block.Transactions())
	c.metrics.AddL1TxCount(blockTime, float64(txCount))

	// Detect batcher txs for posting frequency
	if c.batchInbox == (common.Address{}) {
		// No batch inbox configured; push 0 to keep chart advancing
		c.metrics.AddPostingFreq(blockTime, 0)
		return
	}

	foundBatcher := false

	for i, tx := range block.Transactions() {
		if tx.To() == nil || *tx.To() != c.batchInbox {
			continue
		}

		// Use TransactionSender which reads the "from" field cached from the
		// RPC response (BlockByNumber returns full txs). Falls back to local
		// signature recovery. This works correctly on RSK where local recovery
		// may fail due to non-standard signature encoding.
		sender, err := c.l1.TransactionSender(c.ctx, tx, block.Hash(), uint(i))
		if err != nil {
			// Fallback: try local recovery
			signer := types.LatestSignerForChainID(big.NewInt(int64(c.l1ChainID())))
			sender, err = types.Sender(signer, tx)
			if err != nil {
				c.metrics.AppendLog("[batcher] sender recovery failed L1 #%d tx %d: %v", blockNum, i, err)
				continue
			}
		}
		if sender != c.batcherAddr {
			continue
		}

		// Batcher tx found -- record posting frequency
		foundBatcher = true
		if !c.lastBatcherTxTime.IsZero() {
			interval := blockTime.Sub(c.lastBatcherTxTime).Seconds()
			c.metrics.AddPostingFreq(blockTime, interval)
			c.metrics.AppendLog("[batcher] post detected L1 #%d, interval %.1fs", blockNum, interval)
		} else {
			c.metrics.AppendLog("[batcher] first post detected L1 #%d", blockNum)
		}
		c.lastBatcherTxTime = blockTime
	}

	// Push 0 when no batcher tx in this block to keep the chart advancing
	if !foundBatcher {
		c.metrics.AddPostingFreq(blockTime, 0)
	}
}

// fetchPendingAndBalances queries L1 and L2 for pending tx counts and balances.
func (c *Collector) fetchPendingAndBalances() {
	if c.account == (common.Address{}) {
		return
	}

	var l1Pending, l2Pending uint64
	var l1Bal, l2Bal float64

	// L2 pending: difference between pending nonce and confirmed nonce
	if pendingNonce, err := c.l2.PendingNonceAt(c.ctx, c.account); err == nil {
		if confirmedNonce, err := c.l2.NonceAt(c.ctx, c.account, nil); err == nil {
			if pendingNonce > confirmedNonce {
				l2Pending = pendingNonce - confirmedNonce
			}
		}
	}

	// L2 balance
	if bal, err := c.l2.BalanceAt(c.ctx, c.account, nil); err == nil {
		l2Bal = weiToFloat(bal)
	}

	// L1 pending and balance
	if c.l1 != nil {
		if pendingNonce, err := c.l1.PendingNonceAt(c.ctx, c.account); err == nil {
			if confirmedNonce, err := c.l1.NonceAt(c.ctx, c.account, nil); err == nil {
				if pendingNonce > confirmedNonce {
					l1Pending = pendingNonce - confirmedNonce
				}
			}
		}
		if bal, err := c.l1.BalanceAt(c.ctx, c.account, nil); err == nil {
			l1Bal = weiToFloat(bal)
		}
	}

	c.metrics.SetPendingAndBalances(l1Pending, l2Pending, l1Bal, l2Bal)
}

// blockTimeSeconds returns the L2 block time from config, or 2 as default.
func (c *Collector) blockTimeSeconds() uint64 {
	if c.cfg.Rollup != nil && c.cfg.Rollup.BlockTime > 0 {
		return c.cfg.Rollup.BlockTime
	}
	return 2
}

// l1ChainID returns the L1 chain ID from config, or mainnet (1) as fallback.
func (c *Collector) l1ChainID() uint64 {
	if c.cfg.Rollup != nil && c.cfg.Rollup.L1ChainID > 0 {
		return c.cfg.Rollup.L1ChainID
	}
	return params.MainnetChainConfig.ChainID.Uint64()
}

// txCostFromReceipt computes the total tx cost from receipt (gas + L1 fee).
func txCostFromReceipt(tx *types.Transaction, receipt *types.Receipt) *big.Int {
	gasPrice := tx.GasPrice()
	if gasPrice == nil {
		gasPrice = big.NewInt(0)
	}
	if receipt.EffectiveGasPrice != nil && receipt.EffectiveGasPrice.Sign() > 0 {
		gasPrice = receipt.EffectiveGasPrice
	}
	cost := new(big.Int).Mul(gasPrice, big.NewInt(int64(receipt.GasUsed)))
	if receipt.L1Fee != nil && receipt.L1Fee.Sign() > 0 {
		cost.Add(cost, receipt.L1Fee)
	}
	return cost
}

// weiToFloat converts wei to RBTC as a float64.
func weiToFloat(wei *big.Int) float64 {
	if wei == nil {
		return 0
	}
	f := new(big.Float).SetInt(wei)
	f.Quo(f, big.NewFloat(weiPerRBTC))
	result, _ := f.Float64()
	return result
}
