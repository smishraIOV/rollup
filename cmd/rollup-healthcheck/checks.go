package main

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
	"github.com/jurajpiar/rollup/rsk/opdeployer/keyderive"
)

// CheckStatus represents the result status of a health check.
type CheckStatus int

const (
	StatusPass CheckStatus = iota
	StatusWarn
	StatusFail
	StatusSkip
)

func (s CheckStatus) String() string {
	switch s {
	case StatusPass:
		return "PASS"
	case StatusWarn:
		return "WARN"
	case StatusFail:
		return "FAIL"
	case StatusSkip:
		return "SKIP"
	}
	return "????"
}

// CheckResult holds the outcome of a single health check.
type CheckResult struct {
	Name    string
	Status  CheckStatus
	Message string
}

// HealthConfig holds the resolved configuration for health checks.
type HealthConfig struct {
	L1RPC      string
	L2RPC      string
	NodeRPC    string
	PrivateKey string
	WorkDir    string
	SkipTxTest bool
	Rollup     *monitor.RollupConfig
	L1Addrs    monitor.L1Contracts

	// Prometheus metrics endpoints (optional, enables process-level health checks)
	NodeMetricsURL     string
	BatcherMetricsURL  string
	ProposerMetricsURL string
}

// rpcCheckResult holds connection details from a successful RPC check.
type rpcCheckResult struct {
	client  *ethclient.Client
	chainID *big.Int
	block   uint64
}

// checkL2RPC verifies connectivity to the L2 execution engine.
func checkL2RPC(ctx context.Context, cfg *HealthConfig) (CheckResult, *rpcCheckResult) {
	name := "L2 RPC connectivity"
	if cfg.L2RPC == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no L2 RPC configured"}, nil
	}

	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	client, err := ethclient.DialContext(dialCtx, cfg.L2RPC)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("%s: %v", cfg.L2RPC, err)}, nil
	}

	chainID, err := client.ChainID(dialCtx)
	if err != nil {
		client.Close()
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("%s: chain_id query failed: %v", cfg.L2RPC, err)}, nil
	}

	block, err := client.BlockNumber(dialCtx)
	if err != nil {
		client.Close()
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("%s: block_number query failed: %v", cfg.L2RPC, err)}, nil
	}

	return CheckResult{
		Name:    name,
		Status:  StatusPass,
		Message: fmt.Sprintf("%s (chain_id=%s, block=%d)", cfg.L2RPC, chainID, block),
	}, &rpcCheckResult{client: client, chainID: chainID, block: block}
}

// checkL1RPC verifies connectivity to the L1 chain.
func checkL1RPC(ctx context.Context, cfg *HealthConfig) (CheckResult, *rpcCheckResult) {
	name := "L1 RPC connectivity"
	if cfg.L1RPC == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no L1 RPC configured"}, nil
	}

	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	client, err := ethclient.DialContext(dialCtx, cfg.L1RPC)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("%s: %v", cfg.L1RPC, err)}, nil
	}

	chainID, err := client.ChainID(dialCtx)
	if err != nil {
		client.Close()
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("%s: chain_id query failed: %v", cfg.L1RPC, err)}, nil
	}

	block, err := client.BlockNumber(dialCtx)
	if err != nil {
		client.Close()
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("%s: block_number query failed: %v", cfg.L1RPC, err)}, nil
	}

	return CheckResult{
		Name:    name,
		Status:  StatusPass,
		Message: fmt.Sprintf("%s (chain_id=%s, block=%d)", cfg.L1RPC, chainID, block),
	}, &rpcCheckResult{client: client, chainID: chainID, block: block}
}

// checkNodeRPC verifies connectivity to the op-node consensus layer.
func checkNodeRPC(ctx context.Context, cfg *HealthConfig) CheckResult {
	name := "op-node RPC connectivity"
	if cfg.NodeRPC == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no op-node RPC configured"}
	}

	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	client, err := rpc.DialContext(dialCtx, cfg.NodeRPC)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("%s: %v", cfg.NodeRPC, err)}
	}
	client.Close()

	return CheckResult{
		Name:    name,
		Status:  StatusPass,
		Message: cfg.NodeRPC,
	}
}

// checkL2BlockProduction verifies the L2 sequencer is producing blocks.
func checkL2BlockProduction(ctx context.Context, cfg *HealthConfig, l2 *rpcCheckResult) CheckResult {
	name := "L2 block production"
	if l2 == nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: "L2 RPC not available"}
	}

	blockTime := uint64(2) // default L2 block time
	if cfg.Rollup != nil && cfg.Rollup.BlockTime > 0 {
		blockTime = cfg.Rollup.BlockTime
	}

	// Wait 3x the expected block time for at least one new block
	waitDuration := time.Duration(blockTime*3) * time.Second
	startBlock := l2.block

	select {
	case <-ctx.Done():
		return CheckResult{Name: name, Status: StatusSkip, Message: "cancelled"}
	case <-time.After(waitDuration):
	}

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	currentBlock, err := l2.client.BlockNumber(checkCtx)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("failed to re-query block number: %v", err)}
	}

	if currentBlock == startBlock {
		return CheckResult{
			Name:    name,
			Status:  StatusFail,
			Message: fmt.Sprintf("block %d unchanged after %s (expected %ds block time)", startBlock, waitDuration, blockTime),
		}
	}

	newBlocks := currentBlock - startBlock
	actualBlockTime := float64(waitDuration.Seconds()) / float64(newBlocks)
	expectedMax := float64(blockTime) * 2.0

	if actualBlockTime > expectedMax {
		return CheckResult{
			Name:    name,
			Status:  StatusWarn,
			Message: fmt.Sprintf("%d -> %d (+%d in %s, %.1fs/block, expected %ds)", startBlock, currentBlock, newBlocks, waitDuration, actualBlockTime, blockTime),
		}
	}

	return CheckResult{
		Name:    name,
		Status:  StatusPass,
		Message: fmt.Sprintf("%d -> %d (+%d in %s)", startBlock, currentBlock, newBlocks, waitDuration),
	}
}

// checkL1BlockProduction verifies the L1 chain is producing blocks.
func checkL1BlockProduction(ctx context.Context, cfg *HealthConfig, l1 *rpcCheckResult) CheckResult {
	name := "L1 block production"
	if l1 == nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: "L1 RPC not available"}
	}

	// RSK L1 block time is ~30s. Wait 35s.
	waitDuration := 35 * time.Second
	startBlock := l1.block

	select {
	case <-ctx.Done():
		return CheckResult{Name: name, Status: StatusSkip, Message: "cancelled"}
	case <-time.After(waitDuration):
	}

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	currentBlock, err := l1.client.BlockNumber(checkCtx)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("failed to re-query block number: %v", err)}
	}

	if currentBlock == startBlock {
		return CheckResult{
			Name:    name,
			Status:  StatusFail,
			Message: fmt.Sprintf("block %d unchanged after %s", startBlock, waitDuration),
		}
	}

	newBlocks := currentBlock - startBlock
	return CheckResult{
		Name:    name,
		Status:  StatusPass,
		Message: fmt.Sprintf("%d -> %d (+%d in %s)", startBlock, currentBlock, newBlocks, waitDuration),
	}
}

// syncStatusResult mirrors the optimism_syncStatus response fields.
type syncStatusResult struct {
	UnsafeL2 struct {
		Number uint64 `json:"number"`
	} `json:"unsafe_l2"`
	SafeL2 struct {
		Number uint64 `json:"number"`
	} `json:"safe_l2"`
	FinalizedL2 struct {
		Number uint64 `json:"number"`
	} `json:"finalized_l2"`
}

// checkSyncStatus queries the op-node for sync status and checks safe head lag.
func checkSyncStatus(ctx context.Context, cfg *HealthConfig) CheckResult {
	name := "op-node sync status"
	if cfg.NodeRPC == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no op-node RPC configured"}
	}

	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	client, err := rpc.DialContext(dialCtx, cfg.NodeRPC)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("dial failed: %v", err)}
	}
	defer client.Close()

	var raw json.RawMessage
	if err := client.CallContext(dialCtx, &raw, "optimism_syncStatus"); err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("optimism_syncStatus failed: %v", err)}
	}

	var status syncStatusResult
	if err := json.Unmarshal(raw, &status); err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("parse syncStatus failed: %v", err)}
	}

	unsafeL2 := status.UnsafeL2.Number
	safeL2 := status.SafeL2.Number
	lag := uint64(0)
	if unsafeL2 > safeL2 {
		lag = unsafeL2 - safeL2
	}

	msg := fmt.Sprintf("unsafe=%d, safe=%d, finalized=%d, lag=%d blocks",
		unsafeL2, safeL2, status.FinalizedL2.Number, lag)

	if lag >= 100 {
		return CheckResult{Name: name, Status: StatusFail, Message: msg}
	}
	if lag >= 10 {
		return CheckResult{Name: name, Status: StatusWarn, Message: msg}
	}
	if status.FinalizedL2.Number == 0 {
		return CheckResult{Name: name, Status: StatusWarn, Message: msg + " (finalized at genesis)"}
	}
	return CheckResult{Name: name, Status: StatusPass, Message: msg}
}

// checkBatcherHealth scans recent L1 blocks for batcher transactions.
func checkBatcherHealth(ctx context.Context, cfg *HealthConfig, l1 *rpcCheckResult) CheckResult {
	name := "Batcher health"
	if l1 == nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: "L1 RPC not available"}
	}
	if cfg.Rollup == nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no workdir configured (need rollup.json for batcher address)"}
	}

	batchInbox := cfg.Rollup.BatchInbox()
	if batchInbox == (common.Address{}) {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no batch inbox address in rollup.json"}
	}

	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	height := l1.block
	scanDepth := uint64(20)
	start := uint64(0)
	if height > scanDepth {
		start = height - scanDepth
	}

	for blockNum := height; blockNum > start; blockNum-- {
		block, err := l1.client.BlockByNumber(checkCtx, new(big.Int).SetUint64(blockNum))
		if err != nil {
			continue
		}
		for _, tx := range block.Transactions() {
			to := tx.To()
			if to != nil && *to == batchInbox {
				blocksAgo := height - blockNum
				if blocksAgo <= 10 {
					return CheckResult{
						Name:    name,
						Status:  StatusPass,
						Message: fmt.Sprintf("batcher tx found in L1 block %d (%d blocks ago)", blockNum, blocksAgo),
					}
				}
				return CheckResult{
					Name:    name,
					Status:  StatusWarn,
					Message: fmt.Sprintf("last batcher tx in L1 block %d (%d blocks ago)", blockNum, blocksAgo),
				}
			}
		}
	}

	return CheckResult{
		Name:    name,
		Status:  StatusFail,
		Message: fmt.Sprintf("no batcher txs to %s in last %d L1 blocks", batchInbox.Hex()[:10]+"...", scanDepth),
	}
}

// checkFunding checks L1 and L2 balances for the configured account.
func checkFunding(ctx context.Context, cfg *HealthConfig, l1, l2 *rpcCheckResult) []CheckResult {
	var results []CheckResult

	pk := deriveAddress(cfg.PrivateKey)
	if pk == (common.Address{}) {
		results = append(results,
			CheckResult{Name: "Account funding (L2)", Status: StatusSkip, Message: "no private key configured"},
			CheckResult{Name: "Account funding (L1)", Status: StatusSkip, Message: "no private key configured"},
		)
		return results
	}

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// L2 balance
	if l2 != nil {
		bal, err := l2.client.BalanceAt(checkCtx, pk, nil)
		if err != nil {
			results = append(results, CheckResult{Name: "Account funding (L2)", Status: StatusFail, Message: fmt.Sprintf("balance query failed: %v", err)})
		} else {
			results = append(results, balanceResult("Account funding (L2)", bal))
		}
	} else {
		results = append(results, CheckResult{Name: "Account funding (L2)", Status: StatusSkip, Message: "L2 RPC not available"})
	}

	// L1 balance
	if l1 != nil {
		bal, err := l1.client.BalanceAt(checkCtx, pk, nil)
		if err != nil {
			results = append(results, CheckResult{Name: "Account funding (L1)", Status: StatusFail, Message: fmt.Sprintf("balance query failed: %v", err)})
		} else {
			results = append(results, balanceResult("Account funding (L1)", bal))
		}
	} else {
		results = append(results, CheckResult{Name: "Account funding (L1)", Status: StatusSkip, Message: "L1 RPC not available"})
	}

	return results
}

// checkRoleFunding derives batcher and proposer addresses from the master
// private key and checks their L1 balances. If rollup.json is available the
// derived batcher address is cross-checked against the on-chain value.
func checkRoleFunding(ctx context.Context, cfg *HealthConfig, l1 *rpcCheckResult) []CheckResult {
	var results []CheckResult

	if cfg.PrivateKey == "" {
		results = append(results,
			CheckResult{Name: "Batcher funding (L1)", Status: StatusSkip, Message: "no private key configured"},
			CheckResult{Name: "Proposer funding (L1)", Status: StatusSkip, Message: "no private key configured"},
		)
		return results
	}
	if l1 == nil {
		results = append(results,
			CheckResult{Name: "Batcher funding (L1)", Status: StatusSkip, Message: "L1 RPC not available"},
			CheckResult{Name: "Proposer funding (L1)", Status: StatusSkip, Message: "L1 RPC not available"},
		)
		return results
	}

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	type role struct {
		name    string
		keyRole string
	}
	roles := []role{
		{"Batcher funding (L1)", keyderive.RoleBatcher},
		{"Proposer funding (L1)", keyderive.RoleProposer},
	}

	for _, r := range roles {
		_, addr, err := keyderive.DeriveKey(cfg.PrivateKey, r.keyRole)
		if err != nil {
			results = append(results, CheckResult{Name: r.name, Status: StatusFail, Message: fmt.Sprintf("key derivation failed: %v", err)})
			continue
		}

		// Cross-check derived batcher address against rollup.json
		if r.keyRole == keyderive.RoleBatcher && cfg.Rollup != nil {
			onChain := cfg.Rollup.BatcherAddress()
			if onChain != (common.Address{}) && onChain != addr {
				results = append(results, CheckResult{
					Name:    r.name,
					Status:  StatusWarn,
					Message: fmt.Sprintf("derived %s differs from rollup.json %s", addr.Hex()[:10]+"...", onChain.Hex()[:10]+"..."),
				})
				continue
			}
		}

		bal, err := l1.client.BalanceAt(checkCtx, addr, nil)
		if err != nil {
			results = append(results, CheckResult{Name: r.name, Status: StatusFail, Message: fmt.Sprintf("balance query failed: %v", err)})
			continue
		}
		br := balanceResult(r.name, bal)
		br.Message = fmt.Sprintf("%s (%s)", br.Message, addr.Hex()[:10]+"...")
		results = append(results, br)
	}

	return results
}

// checkTxTest sends a zero-value self-transfer on L2 and waits for inclusion.
func checkTxTest(ctx context.Context, cfg *HealthConfig, l2 *rpcCheckResult, l2BlocksOK bool) CheckResult {
	name := "Transaction test"
	if cfg.PrivateKey == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no private key configured"}
	}
	if l2 == nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: "L2 RPC not available"}
	}
	if !l2BlocksOK {
		return CheckResult{Name: name, Status: StatusSkip, Message: "L2 block production failed"}
	}

	pk, err := crypto.HexToECDSA(cfg.PrivateKey)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("invalid private key: %v", err)}
	}
	addr := crypto.PubkeyToAddress(pk.PublicKey)

	sendCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	nonce, err := l2.client.PendingNonceAt(sendCtx, addr)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("nonce query failed: %v", err)}
	}

	gasPrice, err := l2.client.SuggestGasPrice(sendCtx)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("gas price query failed: %v", err)}
	}

	tx := types.NewTransaction(nonce, addr, big.NewInt(0), 21000, gasPrice, nil)
	signer := types.NewEIP155Signer(l2.chainID)
	signed, err := types.SignTx(tx, signer, pk)
	if err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("sign failed: %v", err)}
	}

	start := time.Now()
	if err := l2.client.SendTransaction(sendCtx, signed); err != nil {
		return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("send failed: %v", err)}
	}

	txHash := signed.Hash()

	// Poll for receipt
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-sendCtx.Done():
			return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("tx %s not included after %s", txHash.Hex()[:10]+"...", time.Since(start).Round(time.Second))}
		case <-ticker.C:
			receipt, err := l2.client.TransactionReceipt(sendCtx, txHash)
			if err != nil {
				continue
			}
			if receipt != nil {
				elapsed := time.Since(start).Round(time.Millisecond)
				if receipt.Status == types.ReceiptStatusSuccessful {
					return CheckResult{Name: name, Status: StatusPass, Message: fmt.Sprintf("tx confirmed in %s (block %d)", elapsed, receipt.BlockNumber.Uint64())}
				}
				return CheckResult{Name: name, Status: StatusFail, Message: fmt.Sprintf("tx reverted in block %d after %s", receipt.BlockNumber.Uint64(), elapsed)}
			}
		}
	}
}

// deriveAddress returns the Ethereum address for the given hex private key,
// or the zero address if the key is empty or invalid.
func deriveAddress(hexKey string) common.Address {
	if hexKey == "" {
		return common.Address{}
	}
	pk, err := crypto.HexToECDSA(hexKey)
	if err != nil {
		return common.Address{}
	}
	return crypto.PubkeyToAddress(pk.PublicKey)
}

// privateKey parses the hex private key, used only for assertions during checkTxTest.
var _ *ecdsa.PrivateKey

// balanceResult creates a CheckResult for a balance value.
func balanceResult(name string, bal *big.Int) CheckResult {
	rbtc := weiToRBTC(bal)
	msg := fmt.Sprintf("%.6f RBTC", rbtc)
	if bal.Sign() == 0 {
		return CheckResult{Name: name, Status: StatusFail, Message: msg + " (empty)"}
	}
	// Warn if less than 0.01 RBTC
	threshold := new(big.Int).Mul(big.NewInt(1e16), big.NewInt(1)) // 0.01 RBTC
	if bal.Cmp(threshold) < 0 {
		return CheckResult{Name: name, Status: StatusWarn, Message: msg + " (low)"}
	}
	return CheckResult{Name: name, Status: StatusPass, Message: msg}
}

// weiToRBTC converts wei to RBTC as a float64.
func weiToRBTC(wei *big.Int) float64 {
	if wei == nil || wei.Sign() == 0 {
		return 0
	}
	f := new(big.Float).SetInt(wei)
	f.Quo(f, new(big.Float).SetFloat64(1e18))
	r, _ := f.Float64()
	return r
}

// --- Prometheus-based health checks ---

// checkProcessLiveness scrapes a Prometheus /metrics endpoint and verifies the
// process is up (responds + "up" gauge == 1).
func checkProcessLiveness(ctx context.Context, name, metricsURL string) CheckResult {
	checkName := fmt.Sprintf("%s process health", name)
	if metricsURL == "" {
		return CheckResult{Name: checkName, Status: StatusSkip, Message: "no metrics URL configured"}
	}

	result, err := monitor.ScrapePrometheus(ctx, metricsURL)
	if err != nil {
		return CheckResult{Name: checkName, Status: StatusFail, Message: fmt.Sprintf("unreachable: %v", err)}
	}

	if up, ok := result.Get("_up"); ok && up == 1 {
		return CheckResult{Name: checkName, Status: StatusPass, Message: fmt.Sprintf("UP (%s)", metricsURL)}
	} else if ok && up != 1 {
		return CheckResult{Name: checkName, Status: StatusFail, Message: fmt.Sprintf("DOWN (up=%v)", up)}
	}
	// No "up" gauge but endpoint responded
	return CheckResult{Name: checkName, Status: StatusPass, Message: fmt.Sprintf("reachable (%s)", metricsURL)}
}

// checkDerivationHealth scrapes op-node metrics for derivation error and pipeline
// reset counters. Non-zero values are informational; very high counts warn.
func checkDerivationHealth(ctx context.Context, cfg *HealthConfig) CheckResult {
	name := "Derivation health"
	if cfg.NodeMetricsURL == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no node metrics URL configured"}
	}

	result, err := monitor.ScrapePrometheus(ctx, cfg.NodeMetricsURL)
	if err != nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: fmt.Sprintf("scrape failed: %v", err)}
	}

	derivErrs, _ := result.Get("derivation_errors_total")
	pipelineResets, _ := result.Get("pipeline_resets_total")
	seqErrs, _ := result.Get("sequencing_errors_total")

	msg := fmt.Sprintf("deriv_errors=%.0f, pipeline_resets=%.0f, seq_errors=%.0f", derivErrs, pipelineResets, seqErrs)

	if derivErrs > 100 || seqErrs > 50 {
		return CheckResult{Name: name, Status: StatusWarn, Message: msg + " (high error counts)"}
	}
	return CheckResult{Name: name, Status: StatusPass, Message: msg}
}

// checkBatcherPipeline scrapes op-batcher metrics for channel timeouts, failed
// transactions, and pending block backlog.
func checkBatcherPipeline(ctx context.Context, cfg *HealthConfig) CheckResult {
	name := "Batcher pipeline health"
	if cfg.BatcherMetricsURL == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no batcher metrics URL configured"}
	}

	result, err := monitor.ScrapePrometheus(ctx, cfg.BatcherMetricsURL)
	if err != nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: fmt.Sprintf("scrape failed: %v", err)}
	}

	channelTimeouts, _ := result.GetLabeled("channel_total", "stage", "timed_out")
	txFailed, _ := result.GetLabeled("batcher_tx_total", "stage", "failed")
	pendingBlocks, _ := result.BatcherPendingBlocksCount()

	msg := fmt.Sprintf("channel_timeouts=%.0f, tx_failed=%.0f, pending_blocks=%.0f", channelTimeouts, txFailed, pendingBlocks)

	if txFailed > 10 {
		return CheckResult{Name: name, Status: StatusFail, Message: msg + " (many failed submissions)"}
	}
	if channelTimeouts > 5 || txFailed > 0 {
		return CheckResult{Name: name, Status: StatusWarn, Message: msg}
	}
	return CheckResult{Name: name, Status: StatusPass, Message: msg}
}

// checkPrometheusBalance scrapes a component's Prometheus endpoint for its
// balance gauge and checks if it's adequate.
func checkPrometheusBalance(ctx context.Context, componentName, metricsURL string) CheckResult {
	name := fmt.Sprintf("%s balance (Prometheus)", componentName)
	if metricsURL == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no metrics URL configured"}
	}

	result, err := monitor.ScrapePrometheus(ctx, metricsURL)
	if err != nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: fmt.Sprintf("scrape failed: %v", err)}
	}

	balance, ok := result.Get("_balance")
	if !ok {
		return CheckResult{Name: name, Status: StatusSkip, Message: "balance metric not found"}
	}

	msg := fmt.Sprintf("%.6f RBTC", balance)
	if balance == 0 {
		return CheckResult{Name: name, Status: StatusFail, Message: msg + " (empty)"}
	}
	if balance < 0.01 {
		return CheckResult{Name: name, Status: StatusWarn, Message: msg + " (low)"}
	}
	return CheckResult{Name: name, Status: StatusPass, Message: msg}
}

// checkProposerProgress scrapes op-proposer metrics for the proposed sequence
// number and verifies it's a reasonable value (> 0).
func checkProposerProgress(ctx context.Context, cfg *HealthConfig) CheckResult {
	name := "Proposer progress"
	if cfg.ProposerMetricsURL == "" {
		return CheckResult{Name: name, Status: StatusSkip, Message: "no proposer metrics URL configured"}
	}

	result, err := monitor.ScrapePrometheus(ctx, cfg.ProposerMetricsURL)
	if err != nil {
		return CheckResult{Name: name, Status: StatusSkip, Message: fmt.Sprintf("scrape failed: %v", err)}
	}

	seqNum, ok := result.Get("proposed_sequence_number")
	if !ok {
		return CheckResult{Name: name, Status: StatusWarn, Message: "proposed_sequence_number metric not found"}
	}

	msg := fmt.Sprintf("proposed_sequence_number=%.0f", seqNum)
	if seqNum == 0 {
		return CheckResult{Name: name, Status: StatusWarn, Message: msg + " (no proposals yet)"}
	}
	return CheckResult{Name: name, Status: StatusPass, Message: msg}
}

// runPrometheusChecks runs all Prometheus-based health checks and returns results.
func runPrometheusChecks(ctx context.Context, cfg *HealthConfig) []CheckResult {
	var results []CheckResult

	// Process liveness
	results = append(results, checkProcessLiveness(ctx, "op-node", cfg.NodeMetricsURL))
	results = append(results, checkProcessLiveness(ctx, "op-batcher", cfg.BatcherMetricsURL))
	results = append(results, checkProcessLiveness(ctx, "op-proposer", cfg.ProposerMetricsURL))

	// Derivation health
	results = append(results, checkDerivationHealth(ctx, cfg))

	// Batcher pipeline health
	results = append(results, checkBatcherPipeline(ctx, cfg))

	// Balance checks via Prometheus
	results = append(results, checkPrometheusBalance(ctx, "Batcher", cfg.BatcherMetricsURL))
	results = append(results, checkPrometheusBalance(ctx, "Proposer", cfg.ProposerMetricsURL))

	// Proposer progress
	results = append(results, checkProposerProgress(ctx, cfg))

	return results
}
