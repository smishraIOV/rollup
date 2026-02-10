package monitor

import (
	"context"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

// TrafficSimulator sends self-transfer L2 transactions at a configurable rate,
// measuring send-to-receipt latency.
type TrafficSimulator struct {
	ctx     context.Context
	cfg     *Config
	metrics *MetricsStore
	l2      *ethclient.Client

	mu      sync.Mutex
	running bool
	rate    float64 // txs per second
	stopCh  chan struct{}
}

// NewTrafficSimulator creates a new TrafficSimulator. Requires a private key.
func NewTrafficSimulator(ctx context.Context, cfg *Config, metrics *MetricsStore) (*TrafficSimulator, error) {
	if cfg.PrivateKey == "" {
		return nil, fmt.Errorf("private key required for traffic simulator")
	}

	// Validate private key
	if _, err := crypto.HexToECDSA(cfg.PrivateKey); err != nil {
		return nil, fmt.Errorf("invalid private key: %w", err)
	}

	l2, err := ethclient.DialContext(ctx, cfg.L2RPC)
	if err != nil {
		return nil, fmt.Errorf("dial L2 for traffic: %w", err)
	}

	return &TrafficSimulator{
		ctx:     ctx,
		cfg:     cfg,
		metrics: metrics,
		l2:      l2,
		rate:    cfg.TrafficRate,
	}, nil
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

func (ts *TrafficSimulator) loop() {
	pk, err := crypto.HexToECDSA(ts.cfg.PrivateKey)
	if err != nil {
		ts.metrics.AppendLog("[traffic] key error: %v", err)
		return
	}

	from := crypto.PubkeyToAddress(pk.PublicKey)

	chainID, err := ts.l2.ChainID(ts.ctx)
	if err != nil {
		ts.metrics.AppendLog("[traffic] chainID error: %v", err)
		return
	}

	signer := types.LatestSignerForChainID(chainID)

	// Fetch initial nonce once; track locally to avoid repeated PendingNonceAt
	// calls racing at high send rates.
	nonce, err := ts.l2.PendingNonceAt(ts.ctx, from)
	if err != nil {
		ts.metrics.AppendLog("[traffic] nonce error: %v", err)
		return
	}

	// Fetch gas price once (refresh periodically)
	gasPrice, err := ts.l2.SuggestGasPrice(ts.ctx)
	if err != nil {
		ts.metrics.AppendLog("[traffic] gasPrice error: %v", err)
		return
	}
	if gasPrice.Sign() == 0 {
		gasPrice = big.NewInt(1_000_000)
	}

	var sent, errors int
	gasPriceRefresh := time.Now()

	ts.metrics.AppendLog("[traffic] started addr=%s nonce=%d gasPrice=%s", from.Hex()[:10], nonce, gasPrice.String())

	for {
		ts.mu.Lock()
		rate := ts.rate
		ts.mu.Unlock()

		if rate <= 0 {
			rate = 1
		}
		interval := time.Duration(float64(time.Second) / rate)

		select {
		case <-ts.ctx.Done():
			return
		case <-ts.stopCh:
			ts.metrics.AppendLog("[traffic] stopped (sent=%d err=%d)", sent, errors)
			return
		case <-time.After(interval):
		}

		// Refresh gas price every 30 seconds
		if time.Since(gasPriceRefresh) > 30*time.Second {
			if gp, err := ts.l2.SuggestGasPrice(ts.ctx); err == nil {
				if gp.Sign() > 0 {
					gasPrice = gp
				}
			}
			gasPriceRefresh = time.Now()
		}

		// Build and sign a self-transfer (0 value, 21000 gas)
		tx := types.NewTransaction(nonce, from, big.NewInt(0), 21000, gasPrice, nil)
		signed, err := types.SignTx(tx, signer, pk)
		if err != nil {
			errors++
			ts.metrics.AppendLog("[traffic] sign error: %v", err)
			continue
		}

		// Send and measure latency
		start := time.Now()
		if err := ts.l2.SendTransaction(ts.ctx, signed); err != nil {
			errors++
			ts.metrics.AppendLog("[traffic] send error (nonce=%d): %v", nonce, err)
			// On repeated errors, re-sync nonce from chain
			if errors%5 == 0 {
				if freshNonce, nerr := ts.l2.PendingNonceAt(ts.ctx, from); nerr == nil {
					ts.metrics.AppendLog("[traffic] re-synced nonce: %d -> %d", nonce, freshNonce)
					nonce = freshNonce
				}
			}
			continue
		}

		sent++
		nonce++ // increment locally after successful send

		if sent == 1 || sent%10 == 0 {
			ts.metrics.AppendLog("[traffic] sent=%d err=%d nonce=%d", sent, errors, nonce)
		}

		// Wait for receipt in background to not block the send loop
		go ts.waitForReceipt(signed.Hash(), start)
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
