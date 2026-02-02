// Package txmgr provides RSK-compatible transaction management.
//
// This file implements an RSK-specific SimpleTxManager that creates LegacyTx
// transactions instead of DynamicFeeTx (EIP-1559) transactions. RSK only
// supports legacy transactions.
package txmgr

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/txpool"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/ethereum-optimism/optimism/op-service/errutil"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	optxmgr "github.com/ethereum-optimism/optimism/op-service/txmgr"
	"github.com/ethereum-optimism/optimism/op-service/txmgr/metrics"
)

var (
	// ErrClosed is returned when the transaction manager is closed.
	ErrClosed = optxmgr.ErrClosed
)

// RSKSimpleTxManager is an RSK-specific implementation of TxManager that
// creates LegacyTx transactions instead of DynamicFeeTx.
type RSKSimpleTxManager struct {
	cfg *optxmgr.Config

	name    string
	chainID *big.Int

	backend             optxmgr.ETHBackend
	l                   log.Logger
	metr                metrics.TxMetricer
	gasPriceEstimatorFn optxmgr.GasPriceEstimatorFn

	nonce     *uint64
	nonceLock sync.RWMutex

	pending atomic.Int64

	closed atomic.Bool
}

// NewRSKSimpleTxManager creates a new RSK-specific transaction manager.
func NewRSKSimpleTxManager(name string, l log.Logger, m metrics.TxMetricer, conf *optxmgr.Config) (*RSKSimpleTxManager, error) {
	if err := conf.Check(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	if conf.GasPriceEstimatorFn == nil {
		conf.GasPriceEstimatorFn = RSKGasPriceEstimatorFn
	}

	return &RSKSimpleTxManager{
		chainID:             conf.ChainID,
		name:                name,
		cfg:                 conf,
		backend:             conf.Backend,
		l:                   l.New("service", name),
		metr:                m,
		gasPriceEstimatorFn: conf.GasPriceEstimatorFn,
	}, nil
}

func (m *RSKSimpleTxManager) ChainID() eth.ChainID {
	return eth.ChainIDFromBig(m.chainID)
}

func (m *RSKSimpleTxManager) From() common.Address {
	return m.cfg.From
}

func (m *RSKSimpleTxManager) BlockNumber(ctx context.Context) (uint64, error) {
	return m.backend.BlockNumber(ctx)
}

func (m *RSKSimpleTxManager) API() rpc.API {
	return rpc.API{
		Namespace: "txmgr",
		Service: &RSKSimpleTxmgrAPI{
			mgr: m,
			l:   m.l,
		},
	}
}

// Close closes the underlying connection.
func (m *RSKSimpleTxManager) Close() {
	m.backend.Close()
	m.closed.Store(true)
}

func (m *RSKSimpleTxManager) IsClosed() bool {
	return m.closed.Load()
}

func (m *RSKSimpleTxManager) txLogger(tx *types.Transaction, logGas bool) log.Logger {
	fields := []any{"tx", tx.Hash().Hex(), "nonce", tx.Nonce()}
	if logGas {
		fields = append(fields, "gasPrice", tx.GasPrice(), "gasLimit", tx.Gas())
	}
	return m.l.New(fields...)
}

// SuggestGasPriceCaps returns gas price suggestions for RSK.
// For RSK, we return gasPrice for both tip and baseFee, and zero for blob fees.
func (m *RSKSimpleTxManager) SuggestGasPriceCaps(ctx context.Context) (tipCap *big.Int, baseFee *big.Int, blobTipCap *big.Int, blobBaseFee *big.Int, err error) {
	tip, base, blobTip, blobBase, err := m.gasPriceEstimatorFn(ctx, m.backend)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// Apply minimums
	minTip := m.cfg.MinTipCap.Load()
	if minTip != nil && tip.Cmp(minTip) < 0 {
		tip = new(big.Int).Set(minTip)
	}

	minBase := m.cfg.MinBaseFee.Load()
	if minBase != nil && base.Cmp(minBase) < 0 {
		base = new(big.Int).Set(minBase)
	}

	return tip, base, blobTip, blobBase, nil
}

// Send creates and sends a transaction, waiting for confirmation.
func (m *RSKSimpleTxManager) Send(ctx context.Context, candidate optxmgr.TxCandidate) (*types.Receipt, error) {
	if m.cfg.TxSendTimeout != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.cfg.TxSendTimeout)
		defer cancel()
	}

	tx, err := m.craftTx(ctx, candidate)
	if err != nil {
		return nil, fmt.Errorf("failed to craft tx: %w", err)
	}

	return m.sendTx(ctx, tx)
}

// SendAsync sends a transaction asynchronously.
func (m *RSKSimpleTxManager) SendAsync(ctx context.Context, candidate optxmgr.TxCandidate, ch chan optxmgr.SendResponse) {
	go func() {
		receipt, err := m.Send(ctx, candidate)
		ch <- optxmgr.SendResponse{Receipt: receipt, Err: err}
	}()
}

// craftTx creates a LegacyTx transaction for RSK.
func (m *RSKSimpleTxManager) craftTx(ctx context.Context, candidate optxmgr.TxCandidate) (*types.Transaction, error) {
	var toAddr string
	if candidate.To != nil {
		toAddr = candidate.To.Hex()
	} else {
		toAddr = "contract-creation"
	}
	m.l.Debug("crafting RSK Legacy Transaction",
		"calldata_size", len(candidate.TxData),
		"to", toAddr,
		"value", candidate.Value,
		"gasLimit", candidate.GasLimit,
	)

	// Blobs are not supported on RSK
	if len(candidate.Blobs) > 0 {
		return nil, errors.New("blob transactions are not supported on RSK")
	}

	m.l.Debug("fetching gas price suggestions")
	gasTipCap, baseFee, _, _, err := m.SuggestGasPriceCaps(ctx)
	if err != nil {
		m.metr.RPCError()
		return nil, fmt.Errorf("failed to get gas price info: %w", err)
	}
	m.l.Debug("gas price suggestions received",
		"gasTipCap", gasTipCap,
		"baseFee", baseFee,
	)

	// For legacy transactions, gasPrice = baseFee + tip
	// But since RSK doesn't have EIP-1559, we use the higher of the two
	gasPrice := gasTipCap
	if baseFee.Cmp(gasPrice) > 0 {
		gasPrice = baseFee
		m.l.Debug("using baseFee as gasPrice (higher than tip)", "gasPrice", gasPrice)
	} else {
		m.l.Debug("using gasTipCap as gasPrice", "gasPrice", gasPrice)
	}

	// Estimate gas if not provided
	if candidate.GasLimit == 0 {
		m.l.Debug("gas limit not provided, estimating gas",
			"from", m.cfg.From.Hex(),
			"to", toAddr,
		)
		callMsg := ethereum.CallMsg{
			From:     m.cfg.From,
			To:       candidate.To,
			GasPrice: gasPrice,
			Data:     candidate.TxData,
			Value:    candidate.Value,
		}
		gas, err := m.backend.EstimateGas(ctx, callMsg)
		if err != nil {
			m.l.Error("gas estimation failed",
				"from", m.cfg.From.Hex(),
				"to", toAddr,
				"error", err,
			)
			return nil, fmt.Errorf("failed to estimate gas: %w", errutil.TryAddRevertReason(err))
		}
		candidate.GasLimit = gas
		m.l.Debug("gas estimated", "gasLimit", gas)
	} else {
		m.l.Debug("using provided gas limit", "gasLimit", candidate.GasLimit)
	}

	// Create LegacyTx
	txMessage := &types.LegacyTx{
		To:       candidate.To,
		GasPrice: gasPrice,
		Value:    candidate.Value,
		Data:     candidate.TxData,
		Gas:      candidate.GasLimit,
	}

	m.l.Info("LegacyTx message prepared",
		"to", toAddr,
		"gasPrice", gasPrice,
		"gasLimit", candidate.GasLimit,
		"value", candidate.Value,
		"dataSize", len(candidate.TxData),
	)

	return m.signWithNextNonce(ctx, txMessage)
}

// signWithNextNonce signs a LegacyTx with the next nonce.
func (m *RSKSimpleTxManager) signWithNextNonce(ctx context.Context, txMessage *types.LegacyTx) (*types.Transaction, error) {
	m.l.Debug("acquiring nonce lock")
	m.nonceLock.Lock()
	defer m.nonceLock.Unlock()

	if m.nonce == nil {
		m.l.Debug("nonce not cached, fetching from network", "from", m.cfg.From.Hex())
		childCtx, cancel := context.WithTimeout(ctx, m.cfg.NetworkTimeout)
		defer cancel()
		nonce, err := m.backend.NonceAt(childCtx, m.cfg.From, nil)
		if err != nil {
			m.metr.RPCError()
			m.l.Error("failed to fetch nonce from network", "from", m.cfg.From.Hex(), "error", err)
			return nil, fmt.Errorf("failed to get nonce: %w", err)
		}
		m.nonce = &nonce
		m.l.Debug("nonce fetched from network", "nonce", nonce)
	} else {
		oldNonce := *m.nonce
		*m.nonce++
		m.l.Debug("incrementing cached nonce", "oldNonce", oldNonce, "newNonce", *m.nonce)
	}

	txMessage.Nonce = *m.nonce
	m.l.Debug("nonce assigned to transaction", "nonce", *m.nonce)

	ctx, cancel := context.WithTimeout(ctx, m.cfg.NetworkTimeout)
	defer cancel()

	m.l.Debug("signing transaction", "from", m.cfg.From.Hex(), "nonce", *m.nonce)
	tx, err := m.cfg.Signer(ctx, m.cfg.From, types.NewTx(txMessage))
	if err != nil {
		m.l.Error("failed to sign transaction", "from", m.cfg.From.Hex(), "nonce", *m.nonce, "error", err)
		*m.nonce--
		m.l.Debug("reverted nonce due to signing failure", "nonce", *m.nonce)
	} else {
		m.metr.RecordNonce(*m.nonce)
		m.l.Debug("transaction signed successfully",
			"txHash", tx.Hash().Hex(),
			"nonce", *m.nonce,
			"gasPrice", tx.GasPrice(),
			"gasLimit", tx.Gas(),
		)
	}
	return tx, err
}

// resetNonce resets the internal nonce tracking.
func (m *RSKSimpleTxManager) resetNonce() {
	m.nonceLock.Lock()
	defer m.nonceLock.Unlock()
	m.nonce = nil
}

// rskSendState tracks the state of a transaction send for RSK.
// This is a simplified version that doesn't rely on unexported fields from op-service/txmgr.
type rskSendState struct {
	bumpCount              int
	bumpFees               bool
	successfulPublishCount int
	txHash                 common.Hash
	mined                  bool
	mu                     sync.Mutex
}

func newRSKSendState() *rskSendState {
	return &rskSendState{}
}

func (s *rskSendState) TxMined(txHash common.Hash) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mined = true
	s.txHash = txHash
}

func (s *rskSendState) IsMined() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mined
}

// sendTx submits a transaction and waits for confirmation, bumping gas as needed.
func (m *RSKSimpleTxManager) sendTx(ctx context.Context, tx *types.Transaction) (*types.Receipt, error) {
	m.l.Info("sendTx starting",
		"txHash", tx.Hash().Hex(),
		"nonce", tx.Nonce(),
		"gasPrice", tx.GasPrice(),
		"gasLimit", tx.Gas(),
	)

	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sendState := newRSKSendState()
	retryCount := uint64(0)
	receiptChan := make(chan *types.Receipt, 1)
	bumpFeeTimeout := m.GetBumpFeeRetryTime()
	bumpFeeTicker := time.NewTicker(bumpFeeTimeout)
	defer bumpFeeTicker.Stop()

	m.l.Debug("sendTx loop configuration",
		"bumpFeeTimeout", bumpFeeTimeout,
		"maxRetries", m.cfg.MaxRetries,
	)

	// Track the RSK-computed tx hash that was successfully published
	// This is the hash we'll query for receipts, as RSK may compute it differently
	var publishedRskHash common.Hash
	published := false
	waitStarted := false
	loopIteration := 0

	for {
		loopIteration++
		m.l.Debug("sendTx loop iteration",
			"iteration", loopIteration,
			"published", published,
			"waitStarted", waitStarted,
			"retryCount", retryCount,
		)
		if m.closed.Load() {
			m.txLogger(tx, false).Warn("TxManager closed, aborting transaction submission")
			return nil, ErrClosed
		}

		if !published {
			var err error
			var wasNonceTooLow bool
			var rskHash common.Hash
			tx, published, wasNonceTooLow, rskHash, err = m.publishTx(ctx, tx, sendState)
			if published {
				retryCount = 0
				// Only start wait goroutine for the FIRST successful publish
				// or if we got "nonce too low" which means original tx was mined
				if !waitStarted {
					if wasNonceTooLow && publishedRskHash != (common.Hash{}) {
						// Original tx was mined, query for that hash
						m.l.Info("Original transaction was mined, querying for receipt", "rskHash", publishedRskHash.Hex())
					} else {
						// First successful publish, track the RSK hash
						publishedRskHash = rskHash
						m.l.Info("Tracking RSK hash for receipt queries", "rskHash", publishedRskHash.Hex())
					}
					wg.Add(1)
					waitStarted = true
					txHashToQuery := publishedRskHash
					go func() {
						defer wg.Done()
						m.waitForTxHash(ctx, txHashToQuery, sendState, receiptChan)
					}()
				}
				// If wasNonceTooLow, original tx is mined, just wait for receipt
			} else if err != nil {
				if retryCount >= m.cfg.MaxRetries {
					m.txLogger(tx, false).Warn("Aborting transaction submission retry", "err", err, "retries", retryCount)
					return nil, err
				}
				retryCount++
				time.Sleep(max(time.Millisecond, m.cfg.RetryInterval))
				continue
			}
		}

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case receipt := <-receiptChan:
			m.metr.RecordGasBumpCount(sendState.bumpCount)
			m.metr.TxConfirmed(receipt)
			return receipt, nil
		case <-bumpFeeTicker.C:
			if published && !sendState.IsMined() {
				newTx, err := m.increaseGasPrice(ctx, tx)
				if err != nil {
					m.l.Warn("Failed to increase gas price", "err", err)
					continue
				}
				m.l.Info("Bumped gas price, attempting republish",
					"oldLocalHash", tx.Hash().Hex(),
					"newLocalHash", newTx.Hash().Hex(),
					"originalRskHash", publishedRskHash.Hex())
				tx = newTx
				sendState.bumpCount++
				sendState.bumpFees = true
				published = false // Need to republish
			}
		}
	}
}

// errStringMatch returns true if err.Error() matches the target error string.
func errStringMatch(err, target error) bool {
	if err == nil || target == nil {
		return err == target
	}
	return strings.Contains(err.Error(), target.Error())
}

// RSKHashSender is an interface for backends that can return the actual tx hash from RSK
type RSKHashSender interface {
	SendTransactionReturnHash(ctx context.Context, tx *types.Transaction) (common.Hash, error)
}

// publishTx publishes the transaction to the network.
// Returns: (tx, published, wasNonceTooLow, rskHash, error)
// wasNonceTooLow is true if the error was "nonce too low" on resubmission, meaning the original tx was mined.
// rskHash is the actual transaction hash as computed by RSK (may differ from tx.Hash()).
func (m *RSKSimpleTxManager) publishTx(ctx context.Context, tx *types.Transaction, sendState *rskSendState) (*types.Transaction, bool, bool, common.Hash, error) {
	l := m.txLogger(tx, true)

	l.Info("publishing RSK transaction")

	cCtx, cancel := context.WithTimeout(ctx, m.cfg.NetworkTimeout)
	defer cancel()

	var err error
	var rskHash common.Hash

	// Try to get the actual hash from RSK if the backend supports it
	if rskSender, ok := m.backend.(RSKHashSender); ok {
		rskHash, err = rskSender.SendTransactionReturnHash(cCtx, tx)
	} else {
		// Fallback to standard send (use computed hash)
		err = m.backend.SendTransaction(cCtx, tx)
		rskHash = tx.Hash()
	}

	if err == nil {
		m.metr.TxPublished("")
		localHash := tx.Hash()
		if rskHash != localHash {
			l.Info("RSK returned different hash than computed",
				"rskHash", rskHash.Hex(),
				"localHash", localHash.Hex(),
				"usingRskHash", true)
		}
		l.Info("Transaction successfully published", "txHash", rskHash.Hex(), "nonce", tx.Nonce())
		sendState.successfulPublishCount++
		return tx, true, false, rskHash, nil
	}

	// If the transaction was already published, handle certain errors gracefully
	if sendState.successfulPublishCount > 0 {
		switch {
		case errStringMatch(err, core.ErrNonceTooLow):
			l.Info("nonce too low on resubmission - original tx was mined", "err", err)
			return tx, true, true, common.Hash{}, nil // wasNonceTooLow = true
		case errStringMatch(err, txpool.ErrAlreadyKnown):
			l.Debug("resubmitted already known transaction", "err", err)
			return tx, true, false, tx.Hash(), nil
		}
	}

	// Check for common rejected transaction errors
	errStr := err.Error()
	switch {
	case strings.Contains(errStr, "nonce too low"):
		l.Warn("transaction rejected: nonce too low", "err", err)
		m.metr.TxPublished("nonce_too_low")
		return tx, false, false, common.Hash{}, err
	case strings.Contains(errStr, "replacement transaction underpriced"):
		l.Warn("transaction rejected: underpriced", "err", err)
		m.metr.TxPublished("underpriced")
		sendState.bumpFees = true
		return tx, false, false, common.Hash{}, nil // Will retry with higher gas
	case strings.Contains(errStr, "gas price not enough to bump transaction"):
		// This error occurs when trying to replace a pending transaction with a higher gas price,
		// but RSK rejects it because the bump isn't sufficient. This typically happens when:
		// 1. There's a pending tx from a previous run with same nonce and higher gas price
		// 2. The original tx is still in the mempool and might get mined
		// We should NOT abort - continue waiting for the original transaction receipt.
		l.Warn("transaction rejected: bump price too low, continuing to wait for original", "err", err)
		m.metr.TxPublished("bump_underpriced")
		// Return published=true so we continue waiting for the original receipt
		// Return nil error so we don't abort
		return tx, true, false, common.Hash{}, nil
	case strings.Contains(errStr, "insufficient funds"):
		l.Error("transaction rejected: insufficient funds", "err", err)
		m.metr.TxPublished("insufficient_funds")
		return tx, false, false, common.Hash{}, err
	default:
		m.metr.RPCError()
		l.Error("unable to publish transaction", "err", err)
		m.metr.TxPublished("failed")
		return tx, false, false, common.Hash{}, err
	}
}

// waitForTxHash waits for a transaction with the given hash to be mined.
func (m *RSKSimpleTxManager) waitForTxHash(ctx context.Context, txHash common.Hash, sendState *rskSendState, receiptChan chan *types.Receipt) {
	queryTicker := time.NewTicker(m.cfg.ReceiptQueryInterval)
	defer queryTicker.Stop()

	m.l.Info("Starting to wait for transaction receipt", "hash", txHash.Hex(), "queryInterval", m.cfg.ReceiptQueryInterval)

	queryCount := 0
	for {
		select {
		case <-ctx.Done():
			m.l.Info("Context cancelled while waiting for receipt", "hash", txHash.Hex(), "queryCount", queryCount)
			return
		case <-queryTicker.C:
			queryCount++
			m.l.Debug("Querying for transaction receipt", "hash", txHash.Hex(), "queryCount", queryCount)
			receipt, err := m.queryReceipt(ctx, txHash, sendState)
			if err != nil {
				m.l.Info("Failed to query receipt", "hash", txHash.Hex(), "err", err, "queryCount", queryCount)
				continue
			}
			if receipt != nil {
				m.l.Info("Transaction receipt found", "hash", txHash.Hex(), "status", receipt.Status, "blockNumber", receipt.BlockNumber, "queryCount", queryCount)
				select {
				case receiptChan <- receipt:
				default:
				}
				return
			}
			// Log every 10 queries if still not found
			if queryCount%10 == 0 {
				m.l.Info("Still waiting for transaction receipt", "hash", txHash.Hex(), "queryCount", queryCount)
			}
		}
	}
}

// queryReceipt queries for a transaction receipt.
func (m *RSKSimpleTxManager) queryReceipt(ctx context.Context, txHash common.Hash, sendState *rskSendState) (*types.Receipt, error) {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.NetworkTimeout)
	defer cancel()

	receipt, err := m.backend.TransactionReceipt(ctx, txHash)
	if err != nil {
		// Check if it's a "not found" error (common for pending transactions)
		errStr := err.Error()
		if strings.Contains(errStr, "not found") || strings.Contains(errStr, "NotFound") {
			// This is expected for pending transactions, don't treat as RPC error
			return nil, nil
		}
		m.metr.RPCError()
		return nil, err
	}

	if receipt == nil {
		return nil, nil
	}

	m.l.Debug("Receipt received from RPC", "hash", txHash.Hex(), "blockNumber", receipt.BlockNumber, "status", receipt.Status)

	// Check confirmations
	// "1 confirmation" means the transaction is included in at least 1 block (the block it was mined in)
	// So: confirmations = currentBlock - txBlock + 1
	// e.g., tx in block 4, current block 4 = 1 confirmation
	// e.g., tx in block 4, current block 5 = 2 confirmations
	if m.cfg.NumConfirmations > 0 {
		blockNum, err := m.backend.BlockNumber(ctx)
		if err != nil {
			m.l.Warn("Failed to get block number for confirmation check", "err", err)
			return nil, err
		}
		receiptBlockNum := receipt.BlockNumber.Uint64()
		// Add 1 because being in a block counts as 1 confirmation
		confirmations := blockNum - receiptBlockNum + 1
		m.l.Debug("Confirmation check", "currentBlock", blockNum, "receiptBlock", receiptBlockNum, "confirmations", confirmations, "required", m.cfg.NumConfirmations)
		if confirmations < m.cfg.NumConfirmations {
			m.l.Debug("Waiting for more confirmations", "have", confirmations, "need", m.cfg.NumConfirmations)
			return nil, nil
		}
		m.l.Info("Transaction confirmed", "hash", txHash.Hex(), "confirmations", confirmations)
	}

	sendState.TxMined(txHash)
	return receipt, nil
}

// increaseGasPrice creates a new transaction with higher gas price.
func (m *RSKSimpleTxManager) increaseGasPrice(ctx context.Context, tx *types.Transaction) (*types.Transaction, error) {
	m.txLogger(tx, true).Info("bumping gas price for RSK transaction")

	m.l.Debug("fetching gas price suggestions for bump")
	gasTipCap, baseFee, _, _, err := m.SuggestGasPriceCaps(ctx)
	if err != nil {
		m.txLogger(tx, false).Warn("failed to get suggested gas price", "err", err)
		return nil, err
	}
	m.l.Debug("gas price suggestions for bump",
		"gasTipCap", gasTipCap,
		"baseFee", baseFee,
	)

	// Calculate new gas price with bump
	oldGasPrice := tx.GasPrice()
	newGasPrice := gasTipCap
	if baseFee.Cmp(newGasPrice) > 0 {
		newGasPrice = baseFee
	}
	m.l.Debug("initial new gas price calculated",
		"oldGasPrice", oldGasPrice,
		"newGasPrice", newGasPrice,
	)

	// Ensure at least 15% bump for replacement
	minBump := new(big.Int).Div(oldGasPrice, big.NewInt(15))
	minNewPrice := new(big.Int).Add(oldGasPrice, minBump)
	if newGasPrice.Cmp(minNewPrice) < 0 {
		m.l.Debug("applying minimum 15% bump",
			"minBump", minBump,
			"minNewPrice", minNewPrice,
			"adjustedNewPrice", minNewPrice,
		)
		newGasPrice = minNewPrice
	}

	// Check fee limits
	feeLimitThreshold := m.cfg.FeeLimitThreshold.Load()
	if feeLimitThreshold != nil && newGasPrice.Cmp(feeLimitThreshold) > 0 {
		feeLimitMultiplier := m.cfg.FeeLimitMultiplier.Load()
		maxPrice := new(big.Int).Mul(feeLimitThreshold, big.NewInt(int64(feeLimitMultiplier)))
		m.l.Debug("checking fee limits",
			"feeLimitThreshold", feeLimitThreshold,
			"feeLimitMultiplier", feeLimitMultiplier,
			"maxPrice", maxPrice,
			"newGasPrice", newGasPrice,
		)
		if newGasPrice.Cmp(maxPrice) > 0 {
			m.l.Error("gas price exceeds limit",
				"newGasPrice", newGasPrice,
				"maxPrice", maxPrice,
			)
			return nil, fmt.Errorf("gas price %v exceeds limit %v", newGasPrice, maxPrice)
		}
	}

	m.l.Info("gas price bumped",
		"old", oldGasPrice,
		"new", newGasPrice,
		"increase", new(big.Int).Sub(newGasPrice, oldGasPrice),
		"increasePercent", float64(new(big.Int).Sub(newGasPrice, oldGasPrice).Int64())*100/float64(oldGasPrice.Int64()),
	)

	// Re-estimate gas
	m.l.Debug("re-estimating gas for bumped transaction")
	callMsg := ethereum.CallMsg{
		From:     m.cfg.From,
		To:       tx.To(),
		GasPrice: newGasPrice,
		Data:     tx.Data(),
		Value:    tx.Value(),
	}
	gas, err := m.backend.EstimateGas(ctx, callMsg)
	if err != nil {
		m.l.Warn("failed to re-estimate gas", "err", err, "tx", tx.Hash(), "gaslimit", tx.Gas())
		return nil, err
	}
	m.l.Debug("gas re-estimated",
		"estimatedGas", gas,
		"originalGas", tx.Gas(),
	)
	if tx.Gas() > gas {
		m.l.Debug("using original gas limit (higher than estimate)", "gasLimit", tx.Gas())
		gas = tx.Gas()
	}

	// Create new LegacyTx with bumped gas price
	newTxMessage := &types.LegacyTx{
		Nonce:    tx.Nonce(),
		To:       tx.To(),
		GasPrice: newGasPrice,
		Value:    tx.Value(),
		Data:     tx.Data(),
		Gas:      gas,
	}

	m.l.Debug("signing bumped transaction",
		"nonce", tx.Nonce(),
		"newGasPrice", newGasPrice,
		"gasLimit", gas,
	)

	ctx, cancel := context.WithTimeout(ctx, m.cfg.NetworkTimeout)
	defer cancel()

	newTx, err := m.cfg.Signer(ctx, m.cfg.From, types.NewTx(newTxMessage))
	if err != nil {
		m.l.Error("failed to sign bumped transaction", "error", err)
		return nil, err
	}

	m.l.Info("bumped transaction signed",
		"oldHash", tx.Hash().Hex(),
		"newHash", newTx.Hash().Hex(),
		"oldGasPrice", oldGasPrice,
		"newGasPrice", newGasPrice,
	)
	return newTx, nil
}

// GetBumpFeeRetryTime returns the time to wait before bumping fees.
func (m *RSKSimpleTxManager) GetBumpFeeRetryTime() time.Duration {
	val := m.cfg.ResubmissionTimeout.Load()
	if val == 0 {
		return 90 * time.Second // Default for RSK: ~3 blocks
	}
	return time.Duration(val)
}

// GetRebroadcastInterval returns the rebroadcast interval.
func (m *RSKSimpleTxManager) GetRebroadcastInterval() time.Duration {
	val := m.cfg.RebroadcastInterval.Load()
	if val == 0 {
		return 30 * time.Second // Default for RSK: 1 block time
	}
	return time.Duration(val)
}

// RSKSimpleTxmgrAPI is the API for the RSK transaction manager.
type RSKSimpleTxmgrAPI struct {
	mgr *RSKSimpleTxManager
	l   log.Logger
}

// GetMinBaseFee returns the minimum base fee.
func (a *RSKSimpleTxmgrAPI) GetMinBaseFee(_ context.Context) (*big.Int, error) {
	return a.mgr.cfg.MinBaseFee.Load(), nil
}

// SetMinBaseFee sets the minimum base fee.
func (a *RSKSimpleTxmgrAPI) SetMinBaseFee(_ context.Context, val *big.Int) error {
	a.mgr.cfg.MinBaseFee.Store(val)
	a.l.Info("SetMinBaseFee", "val", val)
	return nil
}

// Verify RSKSimpleTxManager implements TxManager interface
var _ optxmgr.TxManager = (*RSKSimpleTxManager)(nil)
