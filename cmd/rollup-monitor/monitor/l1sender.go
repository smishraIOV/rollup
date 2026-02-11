package monitor

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/ethereum-optimism/optimism/op-node/bindings"
	bindingspreview "github.com/ethereum-optimism/optimism/op-node/bindings/preview"
	"github.com/ethereum-optimism/optimism/op-node/withdrawals"
)

// L1Sender handles sending deposits (L1->L2) and withdrawals (L2->L1).
type L1Sender struct {
	ctx     context.Context
	cfg     *Config
	metrics *MetricsStore
	l1      *ethclient.Client
	l2      *ethclient.Client
	l2RPC   *rpc.Client // raw RPC client for gethclient (eth_getProof)

	bridgeAmountWei *big.Int
}

// NewL1Sender creates a new L1Sender. Requires private key and L1/L2 RPCs.
func NewL1Sender(ctx context.Context, cfg *Config, metrics *MetricsStore) (*L1Sender, error) {
	if cfg.PrivateKey == "" {
		return nil, fmt.Errorf("private key required for L1 sender")
	}
	if _, err := crypto.HexToECDSA(cfg.PrivateKey); err != nil {
		return nil, fmt.Errorf("invalid private key: %w", err)
	}
	if cfg.Rollup == nil {
		return nil, fmt.Errorf("rollup config required for L1 sender (need deposit contract address)")
	}

	l1, err := ethclient.DialContext(ctx, cfg.L1RPC)
	if err != nil {
		return nil, fmt.Errorf("dial L1 for sender: %w", err)
	}

	l2, err := ethclient.DialContext(ctx, cfg.L2RPC)
	if err != nil {
		l1.Close()
		return nil, fmt.Errorf("dial L2 for sender: %w", err)
	}

	l2RPC, err := rpc.DialContext(ctx, cfg.L2RPC)
	if err != nil {
		l1.Close()
		l2.Close()
		return nil, fmt.Errorf("dial L2 RPC for sender: %w", err)
	}

	// Parse bridge amount
	amount := parseBridgeAmount(cfg.BridgeAmountRBTC)

	return &L1Sender{
		ctx:             ctx,
		cfg:             cfg,
		metrics:         metrics,
		l1:              l1,
		l2:              l2,
		l2RPC:           l2RPC,
		bridgeAmountWei: amount,
	}, nil
}

// Deposit sends a native RBTC deposit from L1 to L2 via OptimismPortal.
func (s *L1Sender) Deposit() {
	pk, err := crypto.HexToECDSA(s.cfg.PrivateKey)
	if err != nil {
		s.metrics.AppendLog("[deposit] key error: %v", err)
		return
	}

	from := crypto.PubkeyToAddress(pk.PublicKey)
	portal := s.cfg.Rollup.DepositContract()

	s.metrics.AppendLog("[deposit] sending %s RBTC from %s to portal %s...",
		weiToRBTCStr(s.bridgeAmountWei), from.Hex()[:10], portal.Hex()[:10])

	chainID, err := s.l1.ChainID(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[deposit] chainID error: %v", err)
		return
	}

	nonce, err := s.l1.PendingNonceAt(s.ctx, from)
	if err != nil {
		s.metrics.AppendLog("[deposit] nonce error: %v", err)
		return
	}

	gasPrice, err := s.l1.SuggestGasPrice(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[deposit] gasPrice error: %v", err)
		return
	}
	if gasPrice.Sign() == 0 {
		gasPrice = big.NewInt(60_000_000) // RSK minimum
	}

	tx := types.NewTransaction(nonce, portal, s.bridgeAmountWei, 200_000, gasPrice, nil)
	signed, err := types.SignTx(tx, types.NewEIP155Signer(chainID), pk)
	if err != nil {
		s.metrics.AppendLog("[deposit] sign error: %v", err)
		return
	}

	if err := s.l1.SendTransaction(s.ctx, signed); err != nil {
		s.metrics.AppendLog("[deposit] send error: %v", err)
		return
	}

	s.metrics.AppendLog("[deposit] tx sent %s, waiting for L1 receipt...", signed.Hash().Hex()[:10])

	// Wait for receipt
	for i := 0; i < 60; i++ {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}

		receipt, err := s.l1.TransactionReceipt(s.ctx, signed.Hash())
		if err == nil && receipt != nil {
			if receipt.Status != 1 {
				s.metrics.AppendLog("[deposit] FAILED at L1 block #%d", receipt.BlockNumber.Uint64())
				return
			}
			// Track deposit gas cost
			gasCost := txCostFromReceipt(signed, receipt)
			gasCostRBTC := weiToFloat(gasCost)
			s.metrics.SetDepositCost(gasCostRBTC)
			s.metrics.AppendLog("[deposit] confirmed at L1 #%d (%s RBTC). Gas cost: %.8f RBTC. L2 balance updates after sequencer processes.",
				receipt.BlockNumber.Uint64(), weiToRBTCStr(s.bridgeAmountWei), gasCostRBTC)
			return
		}
	}

	s.metrics.AppendLog("[deposit] tx %s sent (receipt timeout after 120s)", signed.Hash().Hex()[:10])
}

// Withdraw performs the full L2-to-L1 withdrawal flow:
// 1. Initiate withdrawal on L2 (send to L2ToL1MessagePasser)
// 2. Wait for dispute game covering the L2 block
// 3. Prove withdrawal on L1
// 4. Resolve dispute game
// 5. Wait for challenge period
// 6. Finalize withdrawal on L1
func (s *L1Sender) Withdraw() {
	pk, err := crypto.HexToECDSA(s.cfg.PrivateKey)
	if err != nil {
		s.metrics.AppendLog("[withdraw] key error: %v", err)
		return
	}

	from := crypto.PubkeyToAddress(pk.PublicKey)

	// ---- Step 1: Initiate withdrawal on L2 ----
	s.metrics.AppendLog("[withdraw] step 1/6: initiating %s RBTC from %s on L2...",
		weiToRBTCStr(s.bridgeAmountWei), from.Hex()[:10])

	l2ChainID, err := s.l2.ChainID(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[withdraw] L2 chainID error: %v", err)
		return
	}

	nonce, err := s.l2.PendingNonceAt(s.ctx, from)
	if err != nil {
		s.metrics.AppendLog("[withdraw] nonce error: %v", err)
		return
	}

	gasPrice, err := s.l2.SuggestGasPrice(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[withdraw] gasPrice error: %v", err)
		return
	}
	if gasPrice.Sign() == 0 {
		gasPrice = big.NewInt(1_000_000)
	}

	tx := types.NewTransaction(nonce, l2ToL1MessagePasserAddr, s.bridgeAmountWei, 100_000, gasPrice, nil)
	signed, err := types.SignTx(tx, types.LatestSignerForChainID(l2ChainID), pk)
	if err != nil {
		s.metrics.AppendLog("[withdraw] sign error: %v", err)
		return
	}

	if err := s.l2.SendTransaction(s.ctx, signed); err != nil {
		s.metrics.AppendLog("[withdraw] send error: %v", err)
		return
	}

	s.metrics.AppendLog("[withdraw] L2 tx sent %s, waiting for receipt...", signed.Hash().Hex()[:10])

	// Wait for L2 receipt
	var l2Receipt *types.Receipt
	for i := 0; i < 60; i++ {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		receipt, err := s.l2.TransactionReceipt(s.ctx, signed.Hash())
		if err == nil && receipt != nil {
			if receipt.Status != 1 {
				s.metrics.AppendLog("[withdraw] FAILED at L2 block #%d", receipt.BlockNumber.Uint64())
				return
			}
			l2Receipt = receipt
			break
		}
	}
	if l2Receipt == nil {
		s.metrics.AppendLog("[withdraw] receipt timeout after 120s")
		return
	}

	// Track L2 initiation gas cost
	l2InitCost := receiptGasCost(l2Receipt)
	l2InitCostRBTC := weiToFloat(l2InitCost)

	s.metrics.AppendLog("[withdraw] initiated at L2 #%d (L2 gas: %.8f RBTC). Starting prove+finalize pipeline...",
		l2Receipt.BlockNumber.Uint64(), l2InitCostRBTC)

	// Continue in the same goroutine (Withdraw is already called in a goroutine from TUI)
	proveCost, finalizeCost, ok := s.proveAndFinalize(from, signed.Hash(), l2Receipt)
	if ok {
		s.metrics.SetWithdrawCost(l2InitCostRBTC, proveCost, finalizeCost)
		s.metrics.AppendLog("[withdraw] COMPLETE! %s RBTC returned to %s. Total exit cost: %.8f RBTC (L2:%.8f P:%.8f F:%.8f)",
			weiToRBTCStr(s.bridgeAmountWei), from.Hex()[:10],
			l2InitCostRBTC+proveCost+finalizeCost, l2InitCostRBTC, proveCost, finalizeCost)
	}
}

// proveAndFinalize handles steps 2-6 of the withdrawal flow.
// Returns (proveCostRBTC, finalizeCostRBTC, success).
func (s *L1Sender) proveAndFinalize(from common.Address, l2TxHash common.Hash, l2Receipt *types.Receipt) (float64, float64, bool) {
	privKey, err := crypto.HexToECDSA(s.cfg.PrivateKey)
	if err != nil {
		s.metrics.AppendLog("[withdraw] key error: %v", err)
		return 0, 0, false
	}

	portalAddr := s.cfg.L1Addrs.OptimismPortal()
	dgfAddr := s.cfg.L1Addrs.DisputeGameFactory()

	if portalAddr == (common.Address{}) {
		s.metrics.AppendLog("[withdraw] OptimismPortalProxy not configured in l1.json")
		return 0, 0, false
	}
	if dgfAddr == (common.Address{}) {
		s.metrics.AppendLog("[withdraw] DisputeGameFactoryProxy not configured in l1.json")
		return 0, 0, false
	}

	// ---- Step 2: Wait for dispute game covering our L2 block ----
	s.metrics.AppendLog("[withdraw] step 2/6: waiting for dispute game covering L2 #%d...", l2Receipt.BlockNumber.Uint64())

	dgfCaller, err := bindings.NewDisputeGameFactoryCaller(dgfAddr, s.l1)
	if err != nil {
		s.metrics.AppendLog("[withdraw] create DGF caller error: %v", err)
		return 0, 0, false
	}
	portal2Caller, err := bindingspreview.NewOptimismPortal2Caller(portalAddr, s.l1)
	if err != nil {
		s.metrics.AppendLog("[withdraw] create portal2 caller error: %v", err)
		return 0, 0, false
	}

	// Poll until a dispute game covers our L2 block
	var gameL2BlockNumber *big.Int
	deadline := time.After(10 * time.Minute)
	for {
		select {
		case <-s.ctx.Done():
			return 0, 0, false
		case <-deadline:
			s.metrics.AppendLog("[withdraw] timeout waiting for dispute game (10m). Is op-proposer running?")
			return 0, 0, false
		case <-time.After(5 * time.Second):
		}

		latestGame, err := withdrawals.FindLatestGame(s.ctx, dgfCaller, portal2Caller)
		if err != nil {
			// No games yet, keep waiting
			continue
		}
		gameL2BlockNumber = new(big.Int).SetBytes(latestGame.ExtraData[0:32])
		if gameL2BlockNumber.Cmp(l2Receipt.BlockNumber) >= 0 {
			s.metrics.AppendLog("[withdraw] dispute game found covering L2 #%d (game covers up to #%d)",
				l2Receipt.BlockNumber.Uint64(), gameL2BlockNumber.Uint64())
			break
		}
	}

	// Wait one more L1 block for timestamp safety
	time.Sleep(5 * time.Second)

	// ---- Step 3: Prove withdrawal on L1 ----
	s.metrics.AppendLog("[withdraw] step 3/6: building withdrawal proof...")

	proofCl := gethclient.New(s.l2RPC)
	params, err := withdrawals.ProveWithdrawalParametersFaultProofs(
		s.ctx, proofCl, s.l2, s.l2, l2TxHash, dgfCaller, portal2Caller,
	)
	if err != nil {
		s.metrics.AppendLog("[withdraw] build proof error: %v", err)
		return 0, 0, false
	}

	s.metrics.AppendLog("[withdraw] proof built: gameIndex=%s proofNodes=%d",
		params.L2OutputIndex.String(), len(params.WithdrawalProof))

	l1ChainID, err := s.l1.ChainID(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[withdraw] L1 chainID error: %v", err)
		return 0, 0, false
	}

	portal, err := bindings.NewOptimismPortal(portalAddr, s.l1)
	if err != nil {
		s.metrics.AppendLog("[withdraw] create portal error: %v", err)
		return 0, 0, false
	}

	opts, err := bind.NewKeyedTransactorWithChainID(privKey, l1ChainID)
	if err != nil {
		s.metrics.AppendLog("[withdraw] create transactor error: %v", err)
		return 0, 0, false
	}

	// RSK's eth_estimateGas incorrectly reverts for complex calls that succeed on-chain.
	// Bypass gas estimation by setting a fixed gas limit.
	opts.GasLimit = 500_000
	// RSK also needs an explicit gas price (no EIP-1559 support)
	opts.GasPrice = big.NewInt(500_000_000)

	s.metrics.AppendLog("[withdraw] sending proveWithdrawalTransaction on L1 (gasLimit=500000)...")

	var proveTx *types.Transaction
	proveTx, err = portal.ProveWithdrawalTransaction(
		opts,
		bindings.TypesWithdrawalTransaction{
			Nonce:    params.Nonce,
			Sender:   params.Sender,
			Target:   params.Target,
			Value:    params.Value,
			GasLimit: params.GasLimit,
			Data:     params.Data,
		},
		params.L2OutputIndex,
		params.OutputRootProof,
		params.WithdrawalProof,
	)
	if err != nil {
		s.metrics.AppendLog("[withdraw] prove failed after retries: %v", err)
		return 0, 0, false
	}

	// Wait for prove receipt
	proveReceipt := s.waitForL1Receipt(proveTx.Hash(), "prove")
	if proveReceipt == nil {
		return 0, 0, false
	}
	if proveReceipt.Status != types.ReceiptStatusSuccessful {
		s.metrics.AppendLog("[withdraw] prove tx REVERTED at L1 #%d", proveReceipt.BlockNumber.Uint64())
		return 0, 0, false
	}
	proveCost := receiptGasCost(proveReceipt)
	proveCostRBTC := weiToFloat(proveCost)
	s.metrics.AppendLog("[withdraw] proved at L1 #%d (gas cost: %.8f RBTC)", proveReceipt.BlockNumber.Uint64(), proveCostRBTC)

	// ---- Step 4: Resolve dispute game ----
	s.metrics.AppendLog("[withdraw] step 4/6: resolving dispute game...")

	// Get the dispute game proxy address from the proven withdrawal
	wdHash, err := withdrawals.WithdrawalHash(&bindings.L2ToL1MessagePasserMessagePassed{
		Nonce:    params.Nonce,
		Sender:   params.Sender,
		Target:   params.Target,
		Value:    params.Value,
		GasLimit: params.GasLimit,
		Data:     params.Data,
	})
	if err != nil {
		s.metrics.AppendLog("[withdraw] compute withdrawal hash error: %v", err)
		return 0, 0, false
	}

	proven, err := portal2Caller.ProvenWithdrawals(&bind.CallOpts{Context: s.ctx}, wdHash, from)
	if err != nil {
		s.metrics.AppendLog("[withdraw] get proven withdrawal error: %v", err)
		return 0, 0, false
	}

	gameProxy := proven.DisputeGameProxy
	s.metrics.AppendLog("[withdraw] dispute game at %s, resolving...", gameProxy.Hex()[:10])

	// Build minimal ABI for resolveClaim and resolve
	if err := s.resolveDisputeGame(l1ChainID, gameProxy); err != nil {
		s.metrics.AppendLog("[withdraw] game resolution error: %v", err)
		return 0, 0, false
	}

	// ---- Step 5: Wait for challenge period ----
	s.metrics.AppendLog("[withdraw] step 5/6: waiting for challenge period...")

	// Poll CheckWithdrawal until it succeeds.
	// Since delays are set to 0, this should pass quickly once the game is resolved.
	// RSK's eth_call may falsely fail, so we limit retries and proceed to finalize anyway.
	checkDeadline := time.After(2 * time.Minute)
	checkAttempts := 0
checkLoop:
	for {
		select {
		case <-s.ctx.Done():
			return 0, 0, false
		case <-checkDeadline:
			s.metrics.AppendLog("[withdraw] checkWithdrawal did not pass within 2m, proceeding to finalize anyway (RSK eth_call may be unreliable)")
			break checkLoop
		case <-time.After(5 * time.Second):
		}
		checkAttempts++

		err := portal2Caller.CheckWithdrawal(&bind.CallOpts{Context: s.ctx}, wdHash, from)
		if err == nil {
			s.metrics.AppendLog("[withdraw] withdrawal ready for finalization!")
			break checkLoop
		}
		s.metrics.AppendLog("[withdraw] checkWithdrawal attempt %d: %v", checkAttempts, err)
		// After delays=0 and game resolved, if eth_call keeps failing, proceed anyway
		if checkAttempts >= 5 {
			s.metrics.AppendLog("[withdraw] proceeding to finalize despite checkWithdrawal failures (delays=0)")
			break checkLoop
		}
	}

	// ---- Step 6: Finalize withdrawal on L1 ----
	s.metrics.AppendLog("[withdraw] step 6/6: finalizing withdrawal on L1...")

	// Need fresh opts with a new nonce
	opts, err = bind.NewKeyedTransactorWithChainID(privKey, l1ChainID)
	if err != nil {
		s.metrics.AppendLog("[withdraw] create transactor error: %v", err)
		return 0, 0, false
	}
	// RSK gas estimation workaround
	opts.GasLimit = 500_000
	opts.GasPrice = big.NewInt(500_000_000)

	finalizeTx, err := portal.FinalizeWithdrawalTransaction(
		opts,
		bindings.TypesWithdrawalTransaction{
			Nonce:    params.Nonce,
			Sender:   params.Sender,
			Target:   params.Target,
			Value:    params.Value,
			GasLimit: params.GasLimit,
			Data:     params.Data,
		},
	)
	if err != nil {
		s.metrics.AppendLog("[withdraw] finalize tx error: %v", err)
		return 0, 0, false
	}

	finalizeReceipt := s.waitForL1Receipt(finalizeTx.Hash(), "finalize")
	if finalizeReceipt == nil {
		return 0, 0, false
	}
	if finalizeReceipt.Status != types.ReceiptStatusSuccessful {
		s.metrics.AppendLog("[withdraw] finalize REVERTED at L1 #%d", finalizeReceipt.BlockNumber.Uint64())
		return 0, 0, false
	}

	finalizeCost := receiptGasCost(finalizeReceipt)
	finalizeCostRBTC := weiToFloat(finalizeCost)

	s.metrics.AppendLog("[withdraw] COMPLETE! Withdrawal finalized at L1 #%d. Exit cost (prove+finalize): %.8f RBTC (prove: %.8f, finalize: %.8f)",
		finalizeReceipt.BlockNumber.Uint64(),
		proveCostRBTC+finalizeCostRBTC, proveCostRBTC, finalizeCostRBTC)

	return proveCostRBTC, finalizeCostRBTC, true
}

// resolveDisputeGame calls resolveClaim(0, 0) then resolve() on the dispute game proxy.
// If the game is already resolved (status != 0), it skips both calls.
func (s *L1Sender) resolveDisputeGame(l1ChainID *big.Int, gameProxy common.Address) error {
	privKey, err := crypto.HexToECDSA(s.cfg.PrivateKey)
	if err != nil {
		return fmt.Errorf("key error: %w", err)
	}

	// Parse minimal ABI for FaultDisputeGame
	gameABI, err := abi.JSON(strings.NewReader(faultDisputeGameABI))
	if err != nil {
		return fmt.Errorf("parse game ABI: %w", err)
	}

	contract := bind.NewBoundContract(gameProxy, gameABI, s.l1, s.l1, s.l1)

	// Check if the game is already resolved before attempting resolveClaim/resolve.
	var statusResult []interface{}
	err = contract.Call(&bind.CallOpts{Context: s.ctx}, &statusResult, "status")
	if err == nil && len(statusResult) > 0 {
		if st, ok := statusResult[0].(uint8); ok && st != 0 {
			s.metrics.AppendLog("[withdraw] game already resolved (status=%d), skipping resolution", st)
			return nil
		}
	}

	opts, err := bind.NewKeyedTransactorWithChainID(privKey, l1ChainID)
	if err != nil {
		return fmt.Errorf("create transactor: %w", err)
	}
	// RSK gas estimation workaround
	opts.GasLimit = 200_000
	opts.GasPrice = big.NewInt(500_000_000)

	// Retry resolveClaim until it succeeds (game clock may not have expired yet).
	// Give up after a limited number of consecutive failures to handle stub games
	// that don't need resolveClaim.
	resolveClaimDeadline := time.After(10 * time.Minute)
	consecutiveFailures := 0
	for {
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-resolveClaimDeadline:
			return fmt.Errorf("timeout waiting for game clock to expire")
		case <-time.After(10 * time.Second):
		}

		tx, err := contract.Transact(opts, "resolveClaim", big.NewInt(0), big.NewInt(0))
		if err != nil {
			consecutiveFailures++
			// After 3 consecutive failures, the game may not require resolveClaim (e.g. stub).
			// Proceed directly to resolve().
			if consecutiveFailures >= 3 {
				s.metrics.AppendLog("[withdraw] resolveClaim failed %d times, skipping to resolve()", consecutiveFailures)
				break
			}
			continue
		}
		consecutiveFailures = 0

		receipt := s.waitForL1Receipt(tx.Hash(), "resolveClaim")
		if receipt != nil && receipt.Status == types.ReceiptStatusSuccessful {
			s.metrics.AppendLog("[withdraw] resolveClaim succeeded at L1 #%d", receipt.BlockNumber.Uint64())
			break
		}
		// If reverted, the claim may already be resolved; try resolve() next
		if receipt != nil {
			break
		}
	}

	// Call resolve()
	opts, err = bind.NewKeyedTransactorWithChainID(privKey, l1ChainID)
	if err != nil {
		return fmt.Errorf("create transactor: %w", err)
	}
	// RSK gas estimation workaround
	opts.GasLimit = 200_000
	opts.GasPrice = big.NewInt(500_000_000)

	tx, err := contract.Transact(opts, "resolve")
	if err != nil {
		// Game may already be resolved
		s.metrics.AppendLog("[withdraw] resolve() call error (may already be resolved): %v", err)
		return nil
	}

	receipt := s.waitForL1Receipt(tx.Hash(), "resolve")
	if receipt != nil && receipt.Status == types.ReceiptStatusSuccessful {
		s.metrics.AppendLog("[withdraw] game resolved at L1 #%d", receipt.BlockNumber.Uint64())
	} else if receipt != nil {
		s.metrics.AppendLog("[withdraw] resolve may have been front-run (game likely already resolved)")
	}

	return nil
}

// waitForL1Receipt polls for a transaction receipt on L1.
func (s *L1Sender) waitForL1Receipt(txHash common.Hash, label string) *types.Receipt {
	for i := 0; i < 60; i++ {
		select {
		case <-s.ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
		receipt, err := s.l1.TransactionReceipt(s.ctx, txHash)
		if err == nil && receipt != nil {
			return receipt
		}
	}
	s.metrics.AppendLog("[withdraw] %s receipt timeout (tx %s)", label, txHash.Hex()[:10])
	return nil
}

// Minimal ABI for FaultDisputeGame contract (resolveClaim, resolve, and status).
const faultDisputeGameABI = `[
	{
		"inputs": [{"name": "_claimIndex", "type": "uint256"}, {"name": "_numToResolve", "type": "uint256"}],
		"name": "resolveClaim",
		"outputs": [],
		"stateMutability": "nonpayable",
		"type": "function"
	},
	{
		"inputs": [],
		"name": "resolve",
		"outputs": [{"name": "status_", "type": "uint8"}],
		"stateMutability": "nonpayable",
		"type": "function"
	},
	{
		"inputs": [],
		"name": "status",
		"outputs": [{"name": "", "type": "uint8"}],
		"stateMutability": "view",
		"type": "function"
	}
]`

// DepositUSDRIF performs an ERC20 deposit of USDRIF from L1 to L2 via L1StandardBridge.
// Flow: approve L1StandardBridge to spend USDRIF, then call depositERC20.
func (s *L1Sender) DepositUSDRIF() {
	if s.cfg.USDRIFTokenL1 == "" || s.cfg.USDRIFTokenL2 == "" {
		s.metrics.AppendLog("[usdrif] USDRIF token addresses not configured")
		return
	}

	bridgeAddr := s.cfg.L1Addrs.L1StandardBridge()
	if bridgeAddr == (common.Address{}) {
		s.metrics.AppendLog("[usdrif] L1StandardBridgeProxy not configured in l1.json")
		return
	}

	pk, err := crypto.HexToECDSA(s.cfg.PrivateKey)
	if err != nil {
		s.metrics.AppendLog("[usdrif] key error: %v", err)
		return
	}
	from := crypto.PubkeyToAddress(pk.PublicKey)
	l1Token := common.HexToAddress(s.cfg.USDRIFTokenL1)
	l2Token := common.HexToAddress(s.cfg.USDRIFTokenL2)

	// Parse bridge amount (USDRIF has 18 decimals like RBTC)
	amount := parseBridgeAmount(s.cfg.BridgeAmountUSDRIF)
	if amount.Sign() <= 0 {
		amount = big.NewInt(1e15) // 0.001 USDRIF default
	}

	l1ChainID, err := s.l1.ChainID(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[usdrif] chainID error: %v", err)
		return
	}

	s.metrics.AppendLog("[usdrif] depositing %s USDRIF from %s via L1StandardBridge %s...",
		weiToRBTCStr(amount), from.Hex()[:10], bridgeAddr.Hex()[:10])

	// Parse minimal ABIs
	erc20ABI, err := abi.JSON(strings.NewReader(erc20ApproveABI))
	if err != nil {
		s.metrics.AppendLog("[usdrif] parse ERC20 ABI: %v", err)
		return
	}
	bridgeABI, err := abi.JSON(strings.NewReader(l1StandardBridgeDepositABI))
	if err != nil {
		s.metrics.AppendLog("[usdrif] parse bridge ABI: %v", err)
		return
	}

	var totalGasCost big.Int

	// Step 1: Approve L1StandardBridge to spend USDRIF
	s.metrics.AppendLog("[usdrif] step 1/2: approving bridge to spend USDRIF...")
	approveData, err := erc20ABI.Pack("approve", bridgeAddr, amount)
	if err != nil {
		s.metrics.AppendLog("[usdrif] pack approve: %v", err)
		return
	}

	nonce, err := s.l1.PendingNonceAt(s.ctx, from)
	if err != nil {
		s.metrics.AppendLog("[usdrif] nonce error: %v", err)
		return
	}
	gasPrice, err := s.l1.SuggestGasPrice(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[usdrif] gasPrice error: %v", err)
		return
	}
	if gasPrice.Sign() == 0 {
		gasPrice = big.NewInt(60_000_000) // RSK minimum
	}

	approveTx := types.NewTransaction(nonce, l1Token, big.NewInt(0), 100_000, gasPrice, approveData)
	signedApprove, err := types.SignTx(approveTx, types.NewEIP155Signer(l1ChainID), pk)
	if err != nil {
		s.metrics.AppendLog("[usdrif] sign approve: %v", err)
		return
	}
	if err := s.l1.SendTransaction(s.ctx, signedApprove); err != nil {
		s.metrics.AppendLog("[usdrif] send approve: %v", err)
		return
	}

	approveReceipt := s.waitForL1Receipt(signedApprove.Hash(), "usdrif-approve")
	if approveReceipt == nil {
		return
	}
	if approveReceipt.Status != types.ReceiptStatusSuccessful {
		s.metrics.AppendLog("[usdrif] approve REVERTED at L1 #%d", approveReceipt.BlockNumber.Uint64())
		return
	}
	approveCost := receiptGasCost(approveReceipt)
	totalGasCost.Add(&totalGasCost, approveCost)
	s.metrics.AppendLog("[usdrif] approved at L1 #%d (gas: %.8f RBTC)", approveReceipt.BlockNumber.Uint64(), weiToFloat(approveCost))

	// Step 2: Call depositERC20 on L1StandardBridge
	s.metrics.AppendLog("[usdrif] step 2/2: depositing via L1StandardBridge...")
	depositData, err := bridgeABI.Pack("depositERC20", l1Token, l2Token, amount, uint32(200_000), []byte{})
	if err != nil {
		s.metrics.AppendLog("[usdrif] pack depositERC20: %v", err)
		return
	}

	nonce, err = s.l1.PendingNonceAt(s.ctx, from)
	if err != nil {
		s.metrics.AppendLog("[usdrif] nonce error: %v", err)
		return
	}

	depositTx := types.NewTransaction(nonce, bridgeAddr, big.NewInt(0), 300_000, gasPrice, depositData)
	signedDeposit, err := types.SignTx(depositTx, types.NewEIP155Signer(l1ChainID), pk)
	if err != nil {
		s.metrics.AppendLog("[usdrif] sign deposit: %v", err)
		return
	}
	if err := s.l1.SendTransaction(s.ctx, signedDeposit); err != nil {
		s.metrics.AppendLog("[usdrif] send deposit: %v", err)
		return
	}

	depositReceipt := s.waitForL1Receipt(signedDeposit.Hash(), "usdrif-deposit")
	if depositReceipt == nil {
		return
	}
	if depositReceipt.Status != types.ReceiptStatusSuccessful {
		s.metrics.AppendLog("[usdrif] deposit REVERTED at L1 #%d", depositReceipt.BlockNumber.Uint64())
		return
	}
	depositCost := receiptGasCost(depositReceipt)
	totalGasCost.Add(&totalGasCost, depositCost)
	totalCostRBTC := weiToFloat(&totalGasCost)

	s.metrics.SetUSDRIFDepositCost(totalCostRBTC)
	s.metrics.AppendLog("[usdrif] COMPLETE! %s USDRIF deposited at L1 #%d. Total gas cost: %.8f RBTC (approve: %.8f, deposit: %.8f)",
		weiToRBTCStr(amount), depositReceipt.BlockNumber.Uint64(),
		totalCostRBTC, weiToFloat(approveCost), weiToFloat(depositCost))
}

// WithdrawUSDRIF performs the full L2-to-L1 USDRIF withdrawal flow:
// 1. On L2: call L2StandardBridge.withdraw(l2Token, amount, minGasLimit, extraData)
// 2-6. Same as RBTC withdrawal (wait for game, prove, resolve, challenge, finalize).
func (s *L1Sender) WithdrawUSDRIF() {
	if s.cfg.USDRIFTokenL2 == "" {
		s.metrics.AppendLog("[usdrif-withdraw] USDRIF L2 token address not configured")
		return
	}

	pk, err := crypto.HexToECDSA(s.cfg.PrivateKey)
	if err != nil {
		s.metrics.AppendLog("[usdrif-withdraw] key error: %v", err)
		return
	}

	from := crypto.PubkeyToAddress(pk.PublicKey)
	l2Token := common.HexToAddress(s.cfg.USDRIFTokenL2)

	// Parse bridge amount (USDRIF has 18 decimals like RBTC)
	amount := parseBridgeAmount(s.cfg.BridgeAmountUSDRIF)
	if amount.Sign() <= 0 {
		amount = big.NewInt(1e15) // 0.001 USDRIF default
	}

	// ---- Step 1: Initiate withdrawal on L2 via L2StandardBridge ----
	s.metrics.AppendLog("[usdrif-withdraw] step 1/6: withdrawing %s USDRIF from %s via L2StandardBridge...",
		weiToRBTCStr(amount), from.Hex()[:10])

	l2ChainID, err := s.l2.ChainID(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[usdrif-withdraw] L2 chainID error: %v", err)
		return
	}

	// Parse L2StandardBridge withdraw ABI
	bridgeABI, err := abi.JSON(strings.NewReader(l2StandardBridgeWithdrawABI))
	if err != nil {
		s.metrics.AppendLog("[usdrif-withdraw] parse bridge ABI: %v", err)
		return
	}

	// Pack the withdraw call: withdraw(address _l2Token, uint256 _amount, uint32 _minGasLimit, bytes _extraData)
	withdrawData, err := bridgeABI.Pack("withdraw", l2Token, amount, uint32(200_000), []byte{})
	if err != nil {
		s.metrics.AppendLog("[usdrif-withdraw] pack withdraw: %v", err)
		return
	}

	nonce, err := s.l2.PendingNonceAt(s.ctx, from)
	if err != nil {
		s.metrics.AppendLog("[usdrif-withdraw] nonce error: %v", err)
		return
	}

	gasPrice, err := s.l2.SuggestGasPrice(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[usdrif-withdraw] gasPrice error: %v", err)
		return
	}
	if gasPrice.Sign() == 0 {
		gasPrice = big.NewInt(1_000_000)
	}

	// L2StandardBridge is at predeploy 0x4200000000000000000000000000000000000010
	l2BridgeAddr := common.HexToAddress("0x4200000000000000000000000000000000000010")

	tx := types.NewTransaction(nonce, l2BridgeAddr, big.NewInt(0), 200_000, gasPrice, withdrawData)
	signed, err := types.SignTx(tx, types.LatestSignerForChainID(l2ChainID), pk)
	if err != nil {
		s.metrics.AppendLog("[usdrif-withdraw] sign error: %v", err)
		return
	}

	if err := s.l2.SendTransaction(s.ctx, signed); err != nil {
		s.metrics.AppendLog("[usdrif-withdraw] send error: %v", err)
		return
	}

	s.metrics.AppendLog("[usdrif-withdraw] L2 tx sent %s, waiting for receipt...", signed.Hash().Hex()[:10])

	// Wait for L2 receipt
	var l2Receipt *types.Receipt
	for i := 0; i < 60; i++ {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		receipt, err := s.l2.TransactionReceipt(s.ctx, signed.Hash())
		if err == nil && receipt != nil {
			if receipt.Status != 1 {
				s.metrics.AppendLog("[usdrif-withdraw] FAILED at L2 block #%d", receipt.BlockNumber.Uint64())
				return
			}
			l2Receipt = receipt
			break
		}
	}
	if l2Receipt == nil {
		s.metrics.AppendLog("[usdrif-withdraw] receipt timeout after 120s")
		return
	}

	// Track L2 initiation gas cost
	l2InitCost := receiptGasCost(l2Receipt)
	l2InitCostRBTC := weiToFloat(l2InitCost)

	s.metrics.AppendLog("[usdrif-withdraw] initiated at L2 #%d (L2 gas: %.8f RBTC). Starting prove+finalize pipeline...",
		l2Receipt.BlockNumber.Uint64(), l2InitCostRBTC)

	// Steps 2-6: reuse the same prove+finalize pipeline as RBTC withdrawal
	proveCost, finalizeCost, ok := s.proveAndFinalize(from, signed.Hash(), l2Receipt)
	if ok {
		s.metrics.SetUSDRIFWithdrawCost(l2InitCostRBTC, proveCost, finalizeCost)
		s.metrics.AppendLog("[usdrif-withdraw] COMPLETE! %s USDRIF withdrawn. Total exit cost: %.8f RBTC (L2:%.8f P:%.8f F:%.8f)",
			weiToRBTCStr(amount), l2InitCostRBTC+proveCost+finalizeCost,
			l2InitCostRBTC, proveCost, finalizeCost)
	}
}

// Minimal ABI for L2StandardBridge withdraw function.
const l2StandardBridgeWithdrawABI = `[
	{
		"inputs": [
			{"name": "_l2Token", "type": "address"},
			{"name": "_amount", "type": "uint256"},
			{"name": "_minGasLimit", "type": "uint32"},
			{"name": "_extraData", "type": "bytes"}
		],
		"name": "withdraw",
		"outputs": [],
		"stateMutability": "payable",
		"type": "function"
	}
]`

// Minimal ABI for ERC20 approve function.
const erc20ApproveABI = `[
	{
		"inputs": [{"name": "spender", "type": "address"}, {"name": "amount", "type": "uint256"}],
		"name": "approve",
		"outputs": [{"name": "", "type": "bool"}],
		"stateMutability": "nonpayable",
		"type": "function"
	}
]`

// Minimal ABI for L1StandardBridge depositERC20 function.
const l1StandardBridgeDepositABI = `[
	{
		"inputs": [
			{"name": "_l1Token", "type": "address"},
			{"name": "_l2Token", "type": "address"},
			{"name": "_amount", "type": "uint256"},
			{"name": "_minGasLimit", "type": "uint32"},
			{"name": "_extraData", "type": "bytes"}
		],
		"name": "depositERC20",
		"outputs": [],
		"stateMutability": "nonpayable",
		"type": "function"
	}
]`

// receiptGasCost computes the gas cost from a receipt: effectiveGasPrice * gasUsed.
func receiptGasCost(receipt *types.Receipt) *big.Int {
	gasPrice := receipt.EffectiveGasPrice
	if gasPrice == nil || gasPrice.Sign() == 0 {
		return big.NewInt(0)
	}
	return new(big.Int).Mul(gasPrice, new(big.Int).SetUint64(receipt.GasUsed))
}

// parseBridgeAmount converts an RBTC string like "0.01" to wei.
func parseBridgeAmount(rbtcStr string) *big.Int {
	if rbtcStr == "" {
		return big.NewInt(1e16) // 0.01 RBTC
	}
	f := new(big.Float)
	if _, ok := f.SetString(rbtcStr); !ok {
		return big.NewInt(1e16)
	}
	f.Mul(f, big.NewFloat(weiPerRBTC))
	wei, _ := f.Int(nil)
	if wei.Sign() <= 0 {
		return big.NewInt(1e16)
	}
	return wei
}

// weiToRBTCStr converts wei to a human-readable RBTC string.
func weiToRBTCStr(wei *big.Int) string {
	if wei == nil {
		return "0"
	}
	f := new(big.Float).SetInt(wei)
	f.Quo(f, big.NewFloat(weiPerRBTC))
	return f.Text('f', 8)
}
