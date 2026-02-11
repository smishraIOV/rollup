package monitor

import (
	"context"
	"crypto/ecdsa"
	"encoding/binary"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

// trafficAccount represents a single sender account used by the traffic simulator.
// Each account has its own private key, address, and nonce counter to eliminate
// cross-account nonce contention.
type trafficAccount struct {
	key    *ecdsa.PrivateKey
	addr   common.Address
	nonce  atomic.Uint64
	funded atomic.Bool
}

// TrafficSimulator sends self-transfer L2 transactions at a configurable rate,
// measuring send-to-receipt latency. Uses a worker pool with multiple funded
// accounts for realistic high-throughput traffic.
type TrafficSimulator struct {
	ctx     context.Context
	cfg     *Config
	metrics *MetricsStore
	l2      *ethclient.Client

	mu      sync.Mutex
	running bool
	rate    float64 // txs per second
	stopCh  chan struct{}

	// Multi-account state. accounts slice is append-only (protected by accountsMu).
	// targetAccounts is the desired count; readyAccounts tracks how many are funded.
	accounts       []*trafficAccount
	accountsMu     sync.RWMutex
	targetAccounts atomic.Int32
	readyAccounts  atomic.Int32
}

// NewTrafficSimulator creates a new TrafficSimulator. Requires a private key.
func NewTrafficSimulator(ctx context.Context, cfg *Config, metrics *MetricsStore) (*TrafficSimulator, error) {
	if cfg.PrivateKey == "" {
		return nil, fmt.Errorf("private key required for traffic simulator")
	}

	pk, err := crypto.HexToECDSA(cfg.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("invalid private key: %w", err)
	}

	l2, err := ethclient.DialContext(ctx, cfg.L2RPC)
	if err != nil {
		return nil, fmt.Errorf("dial L2 for traffic: %w", err)
	}

	// Account 0 is the master (configured private key), always considered funded.
	master := &trafficAccount{
		key:  pk,
		addr: crypto.PubkeyToAddress(pk.PublicKey),
	}
	master.funded.Store(true)

	numAccounts := cfg.TrafficAccounts
	if numAccounts <= 0 {
		numAccounts = 1
	}

	ts := &TrafficSimulator{
		ctx:      ctx,
		cfg:      cfg,
		metrics:  metrics,
		l2:       l2,
		rate:     cfg.TrafficRate,
		accounts: []*trafficAccount{master},
	}
	ts.targetAccounts.Store(int32(numAccounts))
	ts.readyAccounts.Store(1) // master is always ready

	return ts, nil
}

// deriveAccount creates a deterministic traffic account from the master key and an index.
// Key = ToECDSA(keccak256(masterKeyBytes || bigEndian(index)))
// Deterministic derivation means the same accounts are reused across restarts,
// avoiding the need to re-fund.
func deriveAccount(masterKey *ecdsa.PrivateKey, index int) *trafficAccount {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(index))
	seed := crypto.Keccak256(masterKey.D.Bytes(), buf[:])
	key, _ := crypto.ToECDSA(seed) // keccak256 output is always a valid scalar
	return &trafficAccount{
		key:  key,
		addr: crypto.PubkeyToAddress(key.PublicKey),
	}
}

// Start begins sending traffic at the given rate (txs/second).
func (ts *TrafficSimulator) Start(rate float64) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if ts.running {
		return
	}

	ts.rate = rate
	if ts.rate <= 0 {
		ts.rate = 1
	}
	ts.running = true
	ts.stopCh = make(chan struct{})
	go ts.loop()
}

// Stop halts traffic generation.
func (ts *TrafficSimulator) Stop() {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if !ts.running {
		return
	}
	ts.running = false
	close(ts.stopCh)
}

// SetRate adjusts the traffic rate while running.
func (ts *TrafficSimulator) SetRate(rate float64) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.rate = rate
}

// IsRunning returns whether the simulator is active.
func (ts *TrafficSimulator) IsRunning() bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.running
}

// SetNumAccounts sets the target number of traffic accounts.
// New accounts are funded asynchronously by the funder goroutine inside loop().
func (ts *TrafficSimulator) SetNumAccounts(n int) {
	if n < 1 {
		n = 1
	}
	ts.targetAccounts.Store(int32(n))
}

// NumAccounts returns (target, ready) account counts for TUI display.
func (ts *TrafficSimulator) NumAccounts() (target, ready int) {
	return int(ts.targetAccounts.Load()), int(ts.readyAccounts.Load())
}

// loop is the main traffic generation loop. It uses a dispatcher+worker-pool
// architecture with multiple funded accounts for high throughput:
//
//   - A funder goroutine monitors targetAccounts and funds new derived accounts
//     from the master account via L2 value transfers.
//   - A dispatcher fires at 100 ticks/sec, round-robining work items across
//     funded accounts and pushing them into a buffered work channel.
//   - A pool of worker goroutines reads work items and sends self-transfer txs
//     using the assigned account's key and per-account atomic nonce.
//   - Gas price is refreshed every 30s by a background goroutine.
func (ts *TrafficSimulator) loop() {
	master := ts.accounts[0]

	chainID, err := ts.l2.ChainID(ts.ctx)
	if err != nil {
		ts.metrics.AppendLog("[traffic] chainID error: %v", err)
		return
	}

	signer := types.LatestSignerForChainID(chainID)

	// Fetch gas price once (refreshed periodically by background goroutine).
	gasPrice, err := ts.l2.SuggestGasPrice(ts.ctx)
	if err != nil {
		ts.metrics.AppendLog("[traffic] gasPrice error: %v", err)
		return
	}
	if gasPrice.Sign() == 0 {
		gasPrice = big.NewInt(1_000_000)
	}

	// Re-sync nonces for all funded accounts (handles stop/restart correctly).
	ts.accountsMu.RLock()
	for _, acc := range ts.accounts {
		if acc.funded.Load() {
			if nonce, nerr := ts.l2.PendingNonceAt(ts.ctx, acc.addr); nerr == nil {
				acc.nonce.Store(nonce)
			}
		}
	}
	ts.accountsMu.RUnlock()

	// --- Shared state ---

	var sent, errCount atomic.Int64

	// Gas price protected by RWMutex: refresher writes, workers read.
	var gasMu sync.RWMutex
	currentGasPrice := new(big.Int).Set(gasPrice)

	numWorkers := ts.cfg.TrafficWorkers
	if numWorkers <= 0 {
		numWorkers = 64
	}

	workCh := make(chan *trafficAccount, numWorkers*2)

	ts.metrics.AppendLog("[traffic] started master=%s nonce=%d gasPrice=%s workers=%d accounts=%d",
		master.addr.Hex()[:10], master.nonce.Load(), gasPrice.String(), numWorkers,
		ts.targetAccounts.Load())

	// sendOneTx builds, signs, and sends one self-transfer transaction
	// using the given account's key and per-account nonce.
	sendOneTx := func(acc *trafficAccount) {
		n := acc.nonce.Add(1) - 1

		gasMu.RLock()
		gp := new(big.Int).Set(currentGasPrice)
		gasMu.RUnlock()

		tx := types.NewTransaction(n, acc.addr, big.NewInt(0), 21000, gp, nil)
		signed, signErr := types.SignTx(tx, signer, acc.key)
		if signErr != nil {
			errCount.Add(1)
			ts.metrics.AppendLog("[traffic] sign error: %v", signErr)
			return
		}

		start := time.Now()
		if sendErr := ts.l2.SendTransaction(ts.ctx, signed); sendErr != nil {
			ec := errCount.Add(1)
			if ec <= 3 || ec%50 == 0 {
				ts.metrics.AppendLog("[traffic] send error (acct=%s nonce=%d): %v",
					acc.addr.Hex()[:10], n, sendErr)
			}
			// Re-sync nonce periodically on sustained errors.
			if ec%50 == 0 {
				if freshNonce, nerr := ts.l2.PendingNonceAt(ts.ctx, acc.addr); nerr == nil {
					old := acc.nonce.Load()
					if freshNonce > old {
						acc.nonce.Store(freshNonce)
						ts.metrics.AppendLog("[traffic] re-synced nonce %s: %d -> %d",
							acc.addr.Hex()[:10], old, freshNonce)
					}
				}
			}
			return
		}

		s := sent.Add(1)
		if s == 1 || s%100 == 0 {
			ts.metrics.AppendLog("[traffic] sent=%d err=%d (acct=%s nonce=%d)",
				s, errCount.Load(), acc.addr.Hex()[:10], n+1)
		}

		go ts.waitForReceipt(signed.Hash(), start)
	}

	// done is closed when loop() exits, signaling helper goroutines to stop.
	done := make(chan struct{})
	defer close(done)

	// Start worker pool.
	var wg sync.WaitGroup
	for i := 0; i < numWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for acc := range workCh {
				sendOneTx(acc)
			}
		}()
	}

	// Gas price refresh goroutine.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if gp, gpErr := ts.l2.SuggestGasPrice(ts.ctx); gpErr == nil && gp.Sign() > 0 {
					gasMu.Lock()
					currentGasPrice.Set(gp)
					gasMu.Unlock()
				}
			}
		}
	}()

	// Funder goroutine: watches targetAccounts and funds new derived accounts.
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				ts.fundPendingAccounts(signer, &gasMu, currentGasPrice, done)
			}
		}
	}()

	// Dispatcher: fixed tick rate, batch N items per tick, round-robin across funded accounts.
	const ticksPerSec = 100
	dispatchTicker := time.NewTicker(time.Second / ticksPerSec)
	defer dispatchTicker.Stop()

	var accum float64
	var nextIdx uint64

	for {
		select {
		case <-ts.ctx.Done():
			close(workCh)
			wg.Wait()
			return
		case <-ts.stopCh:
			close(workCh)
			wg.Wait()
			ts.metrics.AppendLog("[traffic] stopped (sent=%d err=%d)", sent.Load(), errCount.Load())
			return
		case <-dispatchTicker.C:
			ts.mu.Lock()
			rate := ts.rate
			ts.mu.Unlock()

			if rate <= 0 {
				continue
			}

			// Active accounts = min(ready, target) so decreasing target takes effect immediately.
			readyCount := int(ts.readyAccounts.Load())
			targetCount := int(ts.targetAccounts.Load())
			activeCount := readyCount
			if targetCount < activeCount {
				activeCount = targetCount
			}
			if activeCount <= 0 {
				continue
			}

			ts.accountsMu.RLock()
			accts := ts.accounts[:activeCount]
			ts.accountsMu.RUnlock()

			accum += rate / ticksPerSec
			batch := int(accum)
			accum -= float64(batch)

			for i := 0; i < batch; i++ {
				acc := accts[nextIdx%uint64(len(accts))]
				nextIdx++
				select {
				case workCh <- acc:
				default:
					// Workers saturated; drop to avoid blocking the dispatcher.
				}
			}
		}
	}
}

// fundPendingAccounts generates and funds accounts up to targetAccounts.
// Called periodically by the funder goroutine inside loop().
func (ts *TrafficSimulator) fundPendingAccounts(
	signer types.Signer,
	gasMu *sync.RWMutex,
	currentGasPrice *big.Int,
	done <-chan struct{},
) {
	target := int(ts.targetAccounts.Load())
	ready := int(ts.readyAccounts.Load())

	if ready >= target {
		return
	}

	master := ts.accounts[0]

	// Ensure we have enough account slots generated (append-only).
	ts.accountsMu.Lock()
	for len(ts.accounts) < target {
		idx := len(ts.accounts)
		acc := deriveAccount(master.key, idx)
		ts.accounts = append(ts.accounts, acc)
	}
	ts.accountsMu.Unlock()

	// Fund each unfunded account sequentially.
	for i := ready; i < target; i++ {
		select {
		case <-done:
			return
		default:
		}

		ts.accountsMu.RLock()
		acc := ts.accounts[i]
		ts.accountsMu.RUnlock()

		if acc.funded.Load() {
			// Already funded (e.g. from a previous session); just sync nonce.
			if nonce, err := ts.l2.PendingNonceAt(ts.ctx, acc.addr); err == nil {
				acc.nonce.Store(nonce)
			}
			ts.readyAccounts.Store(int32(i + 1))
			continue
		}

		// Check if already has sufficient balance (deterministic keys survive restarts).
		bal, err := ts.l2.BalanceAt(ts.ctx, acc.addr, nil)
		if err != nil {
			ts.metrics.AppendLog("[traffic] balance check error for %s: %v", acc.addr.Hex()[:10], err)
			return // retry next tick
		}

		gasMu.RLock()
		gp := new(big.Int).Set(currentGasPrice)
		gasMu.RUnlock()

		// Minimum balance: enough for 10000 self-transfers.
		minBalance := new(big.Int).Mul(gp, big.NewInt(21000*10000))
		// Also ensure at least 0.001 ETH (1e15 wei).
		ethMin := new(big.Int).Exp(big.NewInt(10), big.NewInt(15), nil)
		if minBalance.Cmp(ethMin) < 0 {
			minBalance = ethMin
		}

		if bal.Cmp(minBalance) >= 0 {
			// Already funded from a prior run.
			if nonce, nerr := ts.l2.PendingNonceAt(ts.ctx, acc.addr); nerr == nil {
				acc.nonce.Store(nonce)
			}
			acc.funded.Store(true)
			ts.readyAccounts.Store(int32(i + 1))
			ts.metrics.AppendLog("[traffic] account %d/%d %s already funded (bal=%s)",
				i+1, target, acc.addr.Hex()[:10], bal.String())
			continue
		}

		// Fund from master account via L2 value transfer.
		fundAmount := new(big.Int).Set(minBalance)
		n := master.nonce.Add(1) - 1

		tx := types.NewTransaction(n, acc.addr, fundAmount, 21000, gp, nil)
		signed, signErr := types.SignTx(tx, signer, master.key)
		if signErr != nil {
			ts.metrics.AppendLog("[traffic] fund sign error: %v", signErr)
			master.nonce.Add(^uint64(0)) // rollback nonce claim
			return
		}

		if sendErr := ts.l2.SendTransaction(ts.ctx, signed); sendErr != nil {
			ts.metrics.AppendLog("[traffic] fund send error for %s: %v",
				acc.addr.Hex()[:10], sendErr)
			master.nonce.Add(^uint64(0)) // rollback nonce claim
			// Re-sync master nonce.
			if freshNonce, nerr := ts.l2.PendingNonceAt(ts.ctx, master.addr); nerr == nil {
				master.nonce.Store(freshNonce)
			}
			return
		}

		ts.metrics.AppendLog("[traffic] funding account %d/%d %s (amount=%s)",
			i+1, target, acc.addr.Hex()[:10], fundAmount.String())

		// Wait for receipt before marking funded (ensures balance is available).
		hash := signed.Hash()
		funded := false
		for attempt := 0; attempt < 60; attempt++ {
			select {
			case <-done:
				return
			case <-time.After(500 * time.Millisecond):
			}
			receipt, rErr := ts.l2.TransactionReceipt(ts.ctx, hash)
			if rErr == nil && receipt != nil {
				funded = true
				break
			}
		}

		if !funded {
			ts.metrics.AppendLog("[traffic] fund timeout for %s", acc.addr.Hex()[:10])
			return
		}

		// Fetch nonce for the newly funded account.
		if nonce, nerr := ts.l2.PendingNonceAt(ts.ctx, acc.addr); nerr == nil {
			acc.nonce.Store(nonce)
		}

		acc.funded.Store(true)
		ts.readyAccounts.Store(int32(i + 1))
		ts.metrics.AppendLog("[traffic] account %d/%d %s ready", i+1, target, acc.addr.Hex()[:10])
	}
}

func (ts *TrafficSimulator) waitForReceipt(txHash [32]byte, start time.Time) {
	hash := txHash
	for i := 0; i < 120; i++ {
		select {
		case <-ts.ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}

		receipt, err := ts.l2.TransactionReceipt(ts.ctx, hash)
		if err == nil && receipt != nil {
			latency := time.Since(start).Seconds()
			ts.metrics.AddL2TxSpeed(time.Now(), latency)
			return
		}
	}
}
