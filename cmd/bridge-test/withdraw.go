package main

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/ethereum-optimism/optimism/op-node/bindings"
	bindingspreview "github.com/ethereum-optimism/optimism/op-node/bindings/preview"
	"github.com/ethereum-optimism/optimism/op-node/withdrawals"
)

// l2ToL1MessagePasserAddr is the predeploy that operators send to from L2
// to start a withdrawal. Same on every OP Stack chain.
var l2ToL1MessagePasserAddr = common.HexToAddress("0x4200000000000000000000000000000000000016")

// Timeouts. Withdrawal is a long flow on RSK regtest with the configured
// delays (~5–10 minutes minimum end-to-end). Each step's deadline is
// generous; the overall flow can be cancelled via SIGINT.
const (
	gameWaitTimeout       = 10 * time.Minute
	finalizableTimeout    = 15 * time.Minute
	gameWaitInterval      = 5 * time.Second
	finalizableInterval   = 10 * time.Second
	receiptWaitInterval   = 2 * time.Second
	receiptWaitMaxTries   = 60
	rskFixedGasLimit      = 500_000      // RSK eth_estimateGas misbehaves on portal calls; bypass with a fixed limit
	rskFixedGasPriceWei   = 500_000_000  // 0.5 gwei — clears the legacy floor
)

// runWithdraw performs the L2→L1 bridge end-to-end, with diagnostic output
// at every step. The challenger handles dispute-game resolution out of band,
// so this flow does not call resolveClaim/resolve itself — it only waits
// for the game to reach a finalizable state.
func runWithdraw(ctx context.Context, c *clients) error {
	fmt.Println("=== WITHDRAW ===")

	if c.dgfAddr == (common.Address{}) {
		return fmt.Errorf("DGF address not set (--dgf required for withdraw)")
	}

	// rpc.Client is needed for gethclient.Client (eth_getProof). We dial the
	// L2 RPC twice — once for the typed ethclient, once for the raw rpc.
	l2RPC, err := rpc.DialContext(ctx, L2RPC)
	if err != nil {
		return fmt.Errorf("dial L2 rpc: %w", err)
	}
	defer l2RPC.Close()
	proofCl := gethclient.New(l2RPC)

	// --- Step 1: initiateWithdrawal on L2 ---
	fmt.Printf("\n[1/6] initiating withdrawal of %d wei on L2...\n", BridgeAmount)
	l2Receipt, err := initiateWithdrawal(ctx, c)
	if err != nil {
		return fmt.Errorf("step 1 (initiate): %w", err)
	}
	fmt.Printf("    L2 tx mined at block %d (gas %d)\n",
		l2Receipt.BlockNumber.Uint64(), l2Receipt.GasUsed)

	// --- Step 2: wait for a dispute game to cover the withdrawal block ---
	fmt.Printf("\n[2/6] waiting for a dispute game covering L2 #%d...\n",
		l2Receipt.BlockNumber.Uint64())
	dgfCaller, err := bindings.NewDisputeGameFactoryCaller(c.dgfAddr, c.l1)
	if err != nil {
		return fmt.Errorf("DGF caller: %w", err)
	}
	portal2Caller, err := bindingspreview.NewOptimismPortal2Caller(c.portalAddr, c.l1)
	if err != nil {
		return fmt.Errorf("portal2 caller: %w", err)
	}
	if err := waitForCoveringGame(ctx, dgfCaller, portal2Caller, l2Receipt.BlockNumber); err != nil {
		return fmt.Errorf("step 2 (wait for game): %w", err)
	}
	// One L1 block of slack so the chosen game's view is internally consistent.
	time.Sleep(5 * time.Second)

	// --- Step 3: build proof ---
	fmt.Println("\n[3/6] building withdrawal proof...")
	params, err := withdrawals.ProveWithdrawalParametersFaultProofs(
		ctx, proofCl, c.l2, c.l2, l2Receipt.TxHash, dgfCaller, portal2Caller,
	)
	if err != nil {
		return fmt.Errorf("step 3 (build proof): %w", err)
	}
	fmt.Printf("    output index = %s, withdrawal-proof nodes = %d\n",
		params.L2OutputIndex.String(), len(params.WithdrawalProof))

	// --- Step 4: proveWithdrawalTransaction on L1 ---
	fmt.Println("\n[4/6] sending proveWithdrawalTransaction on L1...")
	portal, err := bindings.NewOptimismPortal(c.portalAddr, c.l1)
	if err != nil {
		return fmt.Errorf("portal binding: %w", err)
	}
	proveReceipt, err := submitProve(ctx, c, portal, params)
	if err != nil {
		return fmt.Errorf("step 4 (prove): %w", err)
	}
	fmt.Printf("    proved at L1 #%d (gas %d)\n",
		proveReceipt.BlockNumber.Uint64(), proveReceipt.GasUsed)

	// --- Step 5: wait for finalization preconditions ---
	wdHash, err := withdrawals.WithdrawalHash(&bindings.L2ToL1MessagePasserMessagePassed{
		Nonce:    params.Nonce,
		Sender:   params.Sender,
		Target:   params.Target,
		Value:    params.Value,
		GasLimit: params.GasLimit,
		Data:     params.Data,
	})
	if err != nil {
		return fmt.Errorf("compute withdrawal hash: %w", err)
	}
	fmt.Printf("\n[5/6] waiting for finalization preconditions (withdrawalHash=%s)...\n", wdHash.Hex())
	if err := waitForFinalizable(ctx, portal2Caller, wdHash, c.from); err != nil {
		return fmt.Errorf("step 5 (wait for finalizable): %w", err)
	}

	// --- Step 6: finalizeWithdrawalTransaction on L1 ---
	fmt.Println("\n[6/6] sending finalizeWithdrawalTransaction on L1...")
	l1Before, err := c.l1.BalanceAt(ctx, c.from, nil)
	if err != nil {
		return fmt.Errorf("L1 balance before finalize: %w", err)
	}
	finalReceipt, err := submitFinalize(ctx, c, portal, params)
	if err != nil {
		return fmt.Errorf("step 6 (finalize): %w", err)
	}
	l1After, err := c.l1.BalanceAt(ctx, c.from, nil)
	if err == nil {
		diff := new(big.Int).Sub(l1After, l1Before)
		// finalize spends gas; on success the withdrawal value should still
		// produce a net-positive delta unless gas exceeds the bridged amount.
		fmt.Printf("    finalized at L1 #%d (gas %d), L1 balance delta: %s wei\n",
			finalReceipt.BlockNumber.Uint64(), finalReceipt.GasUsed, diff.String())
	} else {
		fmt.Printf("    finalized at L1 #%d (gas %d)\n",
			finalReceipt.BlockNumber.Uint64(), finalReceipt.GasUsed)
	}
	fmt.Println("\n=== WITHDRAW SUCCESS ===")
	return nil
}

// initiateWithdrawal sends RBTC to the L2ToL1MessagePasser predeploy on L2,
// returning the L2 receipt. The receipt is needed for proof construction
// (TxHash + BlockNumber).
func initiateWithdrawal(ctx context.Context, c *clients) (*types.Receipt, error) {
	nonce, err := c.l2.PendingNonceAt(ctx, c.from)
	if err != nil {
		return nil, fmt.Errorf("L2 nonce: %w", err)
	}
	head, err := c.l2.HeaderByNumber(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("L2 head: %w", err)
	}
	baseFee := head.BaseFee
	if baseFee == nil {
		baseFee = big.NewInt(1_000_000)
	}
	tip := big.NewInt(1_000_000)
	feeCap := new(big.Int).Add(new(big.Int).Mul(baseFee, big.NewInt(2)), tip)

	dynTx := &types.DynamicFeeTx{
		ChainID:   c.l2ChainID,
		Nonce:     nonce,
		GasTipCap: tip,
		GasFeeCap: feeCap,
		Gas:       100_000,
		To:        &l2ToL1MessagePasserAddr,
		Value:     big.NewInt(BridgeAmount),
	}
	signed, err := types.SignTx(types.NewTx(dynTx), types.LatestSignerForChainID(c.l2ChainID), c.pk)
	if err != nil {
		return nil, fmt.Errorf("sign L2 tx: %w", err)
	}
	if err := c.l2.SendTransaction(ctx, signed); err != nil {
		return nil, fmt.Errorf("send L2 tx: %w", err)
	}
	fmt.Printf("    L2 tx hash: %s\n", signed.Hash().Hex())

	for i := 0; i < receiptWaitMaxTries; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(receiptWaitInterval):
		}
		r, err := c.l2.TransactionReceipt(ctx, signed.Hash())
		if err == nil && r != nil {
			if r.Status != 1 {
				return nil, fmt.Errorf("L2 tx reverted at block %d", r.BlockNumber.Uint64())
			}
			return r, nil
		}
	}
	return nil, fmt.Errorf("L2 receipt timeout after %s", time.Duration(receiptWaitMaxTries)*receiptWaitInterval)
}

// waitForCoveringGame polls the DGF until the latest game's claimed L2 block
// number is >= our withdrawal's L2 block. Prints progress every poll so the
// operator can see what's happening.
func waitForCoveringGame(
	ctx context.Context,
	dgfCaller *bindings.DisputeGameFactoryCaller,
	portal2Caller *bindingspreview.OptimismPortal2Caller,
	wdL2Block *big.Int,
) error {
	deadline := time.After(gameWaitTimeout)
	ticker := time.NewTicker(gameWaitInterval)
	defer ticker.Stop()
	for {
		latest, err := withdrawals.FindLatestGame(ctx, dgfCaller, portal2Caller)
		if err == nil {
			gameBlock := new(big.Int).SetBytes(latest.ExtraData[0:32])
			if gameBlock.Cmp(wdL2Block) >= 0 {
				fmt.Printf("    found game covering L2 #%s (game claims up to L2 #%s)\n",
					wdL2Block.String(), gameBlock.String())
				return nil
			}
			fmt.Printf("    waiting: latest game claims L2 #%s, need L2 #%s\n",
				gameBlock.String(), wdL2Block.String())
		} else {
			fmt.Printf("    waiting: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("no game covering L2 #%s within %s — is the proposer running?",
				wdL2Block.String(), gameWaitTimeout)
		case <-ticker.C:
		}
	}
}

// submitProve sends the L1 proveWithdrawalTransaction with RSK-friendly gas
// settings. RSK's eth_estimateGas reverts on the portal's complex calls even
// when they'd succeed on-chain, so we hard-code limit + price.
func submitProve(
	ctx context.Context,
	c *clients,
	portal *bindings.OptimismPortal,
	params withdrawals.ProvenWithdrawalParameters,
) (*types.Receipt, error) {
	opts, err := bind.NewKeyedTransactorWithChainID(c.pk, c.l1ChainID)
	if err != nil {
		return nil, fmt.Errorf("transactor: %w", err)
	}
	opts.Context = ctx
	opts.GasLimit = rskFixedGasLimit
	opts.GasPrice = big.NewInt(rskFixedGasPriceWei)

	tx, err := portal.ProveWithdrawalTransaction(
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
		return nil, fmt.Errorf("send prove tx: %w", err)
	}
	fmt.Printf("    L1 tx hash: %s\n", tx.Hash().Hex())
	return waitForReceipt(ctx, c.l1, tx.Hash(), "prove")
}

// submitFinalize sends the L1 finalizeWithdrawalTransaction. Same RSK gas
// workaround as submitProve.
func submitFinalize(
	ctx context.Context,
	c *clients,
	portal *bindings.OptimismPortal,
	params withdrawals.ProvenWithdrawalParameters,
) (*types.Receipt, error) {
	opts, err := bind.NewKeyedTransactorWithChainID(c.pk, c.l1ChainID)
	if err != nil {
		return nil, fmt.Errorf("transactor: %w", err)
	}
	opts.Context = ctx
	opts.GasLimit = rskFixedGasLimit
	opts.GasPrice = big.NewInt(rskFixedGasPriceWei)

	tx, err := portal.FinalizeWithdrawalTransaction(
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
		// On a revert during eth_call, geth surfaces the data; try to make
		// sense of it.
		return nil, fmt.Errorf("send finalize tx: %w", decodePortalRevert(err))
	}
	fmt.Printf("    L1 tx hash: %s\n", tx.Hash().Hex())
	return waitForReceipt(ctx, c.l1, tx.Hash(), "finalize")
}

// waitForFinalizable polls portal.checkWithdrawal until it stops reverting,
// printing the failure reason each loop. The portal enforces three things:
// proof maturity delay elapsed, game resolved (status=DEFENDER_WINS), and
// dispute-game finality delay elapsed. Each surfaces as a different revert
// when not yet ready — we just print the message and let the operator
// understand the wait.
func waitForFinalizable(
	ctx context.Context,
	portal2Caller *bindingspreview.OptimismPortal2Caller,
	wdHash common.Hash,
	from common.Address,
) error {
	deadline := time.After(finalizableTimeout)
	ticker := time.NewTicker(finalizableInterval)
	defer ticker.Stop()
	attempt := 0
	for {
		attempt++
		err := portal2Caller.CheckWithdrawal(&bind.CallOpts{Context: ctx}, wdHash, from)
		if err == nil {
			fmt.Println("    withdrawal is now finalizable")
			return nil
		}
		fmt.Printf("    attempt %d: %s\n", attempt, summarizeCheckError(err))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("withdrawal not finalizable within %s; last reason: %v",
				finalizableTimeout, err)
		case <-ticker.C:
		}
	}
}

// waitForReceipt polls L1 for a tx receipt with a generous deadline.
// Used after sending prove/finalize. Surfaces revert status with the L1
// block number so the operator can investigate.
func waitForReceipt(ctx context.Context, l1 ethereum.ChainReader, hash common.Hash, label string) (*types.Receipt, error) {
	for i := 0; i < receiptWaitMaxTries; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(receiptWaitInterval):
		}
		// ethereum.ChainReader doesn't expose TransactionReceipt; we use
		// the more specific RPC via type assertion.
		r, err := l1.(interface {
			TransactionReceipt(context.Context, common.Hash) (*types.Receipt, error)
		}).TransactionReceipt(ctx, hash)
		if err == nil && r != nil {
			if r.Status != 1 {
				return r, fmt.Errorf("%s tx reverted at L1 #%d (tx=%s)", label, r.BlockNumber.Uint64(), hash.Hex())
			}
			return r, nil
		}
	}
	return nil, fmt.Errorf("%s receipt timeout (tx=%s)", label, hash.Hex())
}

// summarizeCheckError shortens the long revert payloads from CheckWithdrawal
// into something readable. The portal's revert reasons are short strings;
// we extract them when present and otherwise return the raw error.
func summarizeCheckError(err error) string {
	s := err.Error()
	// Strip JSON-RPC noise; keep the essentials.
	s = strings.TrimPrefix(s, "execution reverted: ")
	if i := strings.Index(s, "OptimismPortal:"); i >= 0 {
		return strings.TrimSpace(s[i:])
	}
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

// decodePortalRevert is best-effort: the portal sometimes uses custom errors
// (4-byte selectors with no string), in which case we just return the raw
// error. For string-based reverts, we trim the prefix.
func decodePortalRevert(err error) error {
	if err == nil {
		return nil
	}
	s := err.Error()
	s = strings.TrimPrefix(s, "execution reverted: ")
	if !strings.Contains(s, "0x") {
		return fmt.Errorf("%s", s)
	}
	return err
}
