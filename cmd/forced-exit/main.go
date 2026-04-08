// forced-exit initiates and completes an L2→L1 withdrawal (exit) from an OP Stack chain.
//
// It first tries to send a direct L2 transaction to L2ToL1MessagePasser.
// If the sequencer does not include it within --l2-timeout, it falls back to
// submitting an OptimismPortal.depositTransaction on L1 which is force-included
// on L2 via deposit derivation, bypassing the sequencer entirely.
//
// After initiation (via either path) it proves and finalises the withdrawal on L1.
// Waiting for a dispute game is unbounded by default (--prove-timeout=0) so the
// tool stays alive even if the proposer is temporarily offline.
//
// RESUMING after a dead L2:
// If the L2 is not running when forced-exit is used, the L1 deposit will be
// submitted successfully, and the tool will print the derived L2 tx hash before
// exiting. Once the L2 is synced (or a read-only archive RPC is available), resume
// with --l2-withdrawal-tx to skip initiation and go straight to prove+finalize:
//
//	forced-exit --l2-withdrawal-tx 0x<hash> --workdir ... --key <hex>
//
// Note: proving still requires an L2 RPC (--l2-rpc) for the storage proof.
//
// Usage:
//
//	forced-exit --workdir /path/to/rollup-workdir --key <hex> --amount 0.01
//	forced-exit --workdir /path/to/rollup-workdir --key <hex> --all
//	forced-exit --portal 0x... --dgf 0x... --l1-rpc https://... --l2-rpc http://... --key <hex> --amount 0.01
//	forced-exit --l2-withdrawal-tx 0x<hash> --workdir ... --l2-rpc http://... --key <hex>
package main

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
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
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-node/withdrawals"
)

var l2ToL1MessagePasser = common.HexToAddress("0x4200000000000000000000000000000000000016")

func main() {
	var (
		flagWorkdir        = flag.String("workdir", "", "Path to rollup workdir (reads portal + DGF from l1.json)")
		flagPortal         = flag.String("portal", "", "OptimismPortal proxy address (alternative to --workdir)")
		flagDGF            = flag.String("dgf", "", "DisputeGameFactory proxy address (required if --portal)")
		flagL1RPC          = flag.String("l1-rpc", "https://public-node.testnet.rsk.co", "L1 RPC URL")
		flagL2RPC          = flag.String("l2-rpc", "http://127.0.0.1:8545", "L2 RPC URL (must be accessible for the prove step)")
		flagKey            = flag.String("key", "", "Private key hex (or $FORCED_EXIT_KEY)")
		flagAmount         = flag.String("amount", "0.01", "Exit amount in ETH (ignored when --all or --l2-withdrawal-tx is set)")
		flagAll            = flag.Bool("all", false, "Withdraw the entire L2 balance via forced L1 deposit (overrides --amount). Uses --balance if provided, otherwise queries L2.")
		flagBalance        = flag.String("balance", "", "Known L2 balance in ETH for --all mode (skips L2 query entirely)")
		flagTo             = flag.String("to", "", "Target L1 address (default: sender)")
		flagL2Timeout      = flag.Duration("l2-timeout", 60*time.Second, "Timeout waiting for sequencer to include L2 tx before falling back to L1 forced deposit")
		flagProveTout      = flag.Duration("prove-timeout", 0, "Timeout waiting for dispute game (0 = unlimited)")
		flagL2WithdrawalTx = flag.String("l2-withdrawal-tx", "", "Skip initiation: resume from an already-initiated L2 withdrawal tx hash (prove+finalize only)")
		flagDepositTimeout = flag.Duration("deposit-timeout", 0, "Timeout waiting for L1 deposit to appear on L2 (0 = unlimited). When exceeded, prints the L2 tx hash and exits so you can resume later with --l2-withdrawal-tx")
	)
	flag.Parse()

	ctx := context.Background()

	// Resolve private key
	keyHex := *flagKey
	if keyHex == "" {
		keyHex = os.Getenv("FORCED_EXIT_KEY")
	}
	if keyHex == "" {
		log.Fatal("--key or $FORCED_EXIT_KEY required")
	}
	keyHex = strings.TrimPrefix(keyHex, "0x")
	privKey, err := crypto.HexToECDSA(keyHex)
	if err != nil {
		log.Fatalf("invalid private key: %v", err)
	}
	from := crypto.PubkeyToAddress(privKey.PublicKey)
	fmt.Printf("Sender: %s\n", from.Hex())

	// Resolve target
	target := from
	if *flagTo != "" {
		target = common.HexToAddress(*flagTo)
	}
	fmt.Printf("Target:  %s\n\n", target.Hex())

	// Resolve contract addresses
	portalAddr, dgfAddr, err := resolveAddresses(*flagWorkdir, *flagPortal, *flagDGF)
	if err != nil {
		log.Fatalf("addresses: %v", err)
	}
	fmt.Printf("OptimismPortal:      %s\n", portalAddr.Hex())
	fmt.Printf("DisputeGameFactory:  %s\n\n", dgfAddr.Hex())

	// Connect L1 client (always needed)
	l1, err := ethclient.DialContext(ctx, *flagL1RPC)
	if err != nil {
		log.Fatalf("dial L1: %v", err)
	}
	defer l1.Close()

	l1ChainID, err := l1.ChainID(ctx)
	if err != nil {
		log.Fatalf("L1 chainID: %v", err)
	}
	fmt.Printf("L1 chain ID: %s\n", l1ChainID)

	// --- L1-only forced exit: --all with --balance, no L2 needed ---
	if *flagAll && *flagBalance != "" && *flagL2WithdrawalTx == "" {
		balFloat, ok := new(big.Float).SetString(*flagBalance)
		if !ok {
			log.Fatalf("invalid --balance: %s", *flagBalance)
		}
		weiF := new(big.Float).Mul(balFloat, new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)))
		balanceWei, _ := weiF.Int(nil)
		fmt.Printf("Known balance: %s ETH (%s wei)\n", *flagBalance, balanceWei)

		// The forced deposit path sends value on L1, not L2, so no L2 gas reserve needed.
		// The full balance is sent as msg.value in the L1 depositTransaction call.
		amountWei := new(big.Int).Set(balanceWei)
		amountEth := new(big.Float).Quo(new(big.Float).SetInt(amountWei), new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)))
		fmt.Printf("Withdrawal amount: %s ETH (%s wei)\n", amountEth.Text('f', 18), amountWei)

		fmt.Printf("\n=== Forced L1 deposit (L1-only, no L2 connection) ===\n")
		l2TxHash, fErr := forceL1DepositOnly(ctx, l1, privKey, l1ChainID, portalAddr, amountWei, target)
		if fErr != nil {
			log.Fatalf("forced L1 deposit: %v", fErr)
		}
		fmt.Printf("\n=== L1 deposit confirmed ===\n")
		fmt.Printf("Derived L2 withdrawal tx hash: %s\n", l2TxHash.Hex())
		fmt.Printf("\nOnce an L2 RPC is available, resume to prove and finalize:\n")
		fmt.Printf("  forced-exit --l2-withdrawal-tx %s --workdir %s --key %s\n",
			l2TxHash.Hex(), *flagWorkdir, "<key>")
		return
	}

	// --- Standard flow: needs L2 ---
	var l2 *ethclient.Client
	var l2RPC *rpc.Client

	l2, err = ethclient.DialContext(ctx, *flagL2RPC)
	if err != nil {
		log.Fatalf("dial L2: %v", err)
	}
	defer l2.Close()

	l2RPC, err = rpc.DialContext(ctx, *flagL2RPC)
	if err != nil {
		log.Fatalf("dial L2 raw RPC: %v", err)
	}
	defer l2RPC.Close()

	// Health-check the L2 RPC. If unreachable and we have a workdir, start an
	// in-process op-geth from the local chain data instead.
	if _, hcErr := l2.BlockNumber(ctx); hcErr != nil {
		if *flagWorkdir == "" {
			log.Fatalf("L2 RPC unreachable (%v) and no --workdir provided to start local geth", hcErr)
		}
		fmt.Printf("L2 RPC unreachable (%v); starting local op-geth from workdir...\n", hcErr)
		localL2, localL2RPC, stopGeth, startErr := startGethFromWorkdir(ctx, *flagWorkdir)
		if startErr != nil {
			log.Fatalf("start local geth: %v", startErr)
		}
		defer stopGeth()
		l2.Close()
		l2RPC.Close()
		l2 = localL2
		l2RPC = localL2RPC
		fmt.Printf("Local op-geth ready at http://127.0.0.1:%d\n", localL2Port)
	}

	// Resolve amount
	var amountWei *big.Int
	if *flagAll {
		balance, balErr := l2.BalanceAt(ctx, from, nil)
		if balErr != nil {
			log.Fatalf("query L2 balance: %v", balErr)
		}
		head, headErr := l2.HeaderByNumber(ctx, nil)
		if headErr != nil {
			log.Fatalf("L2 header for gas estimate: %v", headErr)
		}
		baseFee := head.BaseFee
		if baseFee == nil || baseFee.Sign() == 0 {
			baseFee = big.NewInt(1_000_000)
		}
		gasReserve := new(big.Int).Mul(big.NewInt(150_000), new(big.Int).Mul(baseFee, big.NewInt(3)))
		amountWei = new(big.Int).Sub(balance, gasReserve)
		if amountWei.Sign() <= 0 {
			log.Fatalf("insufficient balance: %s wei, gas reserve: %s wei", balance, gasReserve)
		}
		amountEth := new(big.Float).Quo(new(big.Float).SetInt(amountWei), new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)))
		fmt.Printf("Balance: %s wei\n", balance)
		fmt.Printf("Gas reserve: %s wei\n", gasReserve)
		fmt.Printf("Amount (all - reserve): %s ETH (%s wei)\n", amountEth.Text('f', 18), amountWei)
	} else {
		amount, ok := new(big.Float).SetString(*flagAmount)
		if !ok {
			log.Fatalf("invalid amount: %s", *flagAmount)
		}
		weiF := new(big.Float).Mul(amount, new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)))
		amountWei, _ = weiF.Int(nil)
		fmt.Printf("Amount:  %s ETH (%s wei)\n", *flagAmount, amountWei)
	}

	// --- Step 1: Initiate withdrawal (or resume from existing tx) ---
	var l2TxHash common.Hash

	if *flagL2WithdrawalTx != "" {
		// Resume mode: skip initiation, use provided L2 tx hash directly.
		l2TxHash = common.HexToHash(*flagL2WithdrawalTx)
		fmt.Printf("\n=== Resuming from existing L2 withdrawal tx ===\n")
		fmt.Printf("L2 tx: %s\n", l2TxHash.Hex())
	} else {
		fmt.Printf("\n=== Step 1: Initiating withdrawal ===\n")
		l2TxHash, err = tryL2Withdrawal(ctx, l2, privKey, amountWei, *flagL2Timeout)
		if err != nil {
			fmt.Printf("L2 path failed or timed out (%v), falling back to forced L1 deposit...\n", err)
			l2TxHash, err = forceL1Deposit(ctx, l1, l2, privKey, l1ChainID, portalAddr, amountWei, target, *flagDepositTimeout)
			if err == errDepositTimeout {
				fmt.Printf("\nL2 deposit timeout reached. The L1 deposit is confirmed; resume once L2 is accessible:\n")
				fmt.Printf("  forced-exit --l2-withdrawal-tx %s [other flags...]\n", l2TxHash.Hex())
				os.Exit(0)
			}
			if err != nil {
				log.Fatalf("forced L1 deposit failed: %v", err)
			}
		}
		fmt.Printf("Withdrawal initiated. L2 tx: %s\n", l2TxHash.Hex())
	}

	l2Receipt, err := waitForReceipt(ctx, l2, l2TxHash, 10*time.Minute)
	if err != nil {
		log.Fatalf("wait for L2 withdrawal receipt: %v", err)
	}
	if l2Receipt.Status != types.ReceiptStatusSuccessful {
		log.Fatalf("withdrawal L2 tx reverted at block %d", l2Receipt.BlockNumber.Uint64())
	}
	fmt.Printf("Confirmed at L2 block #%d\n", l2Receipt.BlockNumber.Uint64())

	// --- Step 2: Prove ---
	fmt.Printf("\n=== Step 2: Proving withdrawal ===\n")
	params, err := proveWithdrawal(ctx, l1, l2, l2RPC, privKey, l1ChainID, portalAddr, dgfAddr, l2TxHash, *flagProveTout)
	if err != nil {
		log.Fatalf("prove: %v", err)
	}
	fmt.Println("Withdrawal proved on L1.")

	// --- Step 3: Resolve dispute game ---
	fmt.Printf("\n=== Step 3: Resolving dispute game ===\n")
	portal2Caller, err := bindingspreview.NewOptimismPortal2Caller(portalAddr, l1)
	if err != nil {
		log.Fatalf("portal2 caller: %v", err)
	}
	wdHash, err := withdrawals.WithdrawalHash(&bindings.L2ToL1MessagePasserMessagePassed{
		Nonce: params.Nonce, Sender: params.Sender, Target: params.Target,
		Value: params.Value, GasLimit: params.GasLimit, Data: params.Data,
	})
	if err != nil {
		log.Fatalf("withdrawal hash: %v", err)
	}
	proven, err := portal2Caller.ProvenWithdrawals(&bind.CallOpts{Context: ctx}, wdHash, from)
	if err != nil {
		log.Fatalf("get proven withdrawal: %v", err)
	}
	if err := resolveGame(ctx, l1, privKey, l1ChainID, proven.DisputeGameProxy); err != nil {
		log.Fatalf("resolve game: %v", err)
	}
	fmt.Println("Dispute game resolved.")

	// --- Step 4: Wait for challenge period ---
	fmt.Printf("\n=== Step 4: Challenge period ===\n")
	for i := 0; i < 12; i++ {
		select {
		case <-ctx.Done():
			log.Fatal("context cancelled")
		case <-time.After(5 * time.Second):
		}
		if err := portal2Caller.CheckWithdrawal(&bind.CallOpts{Context: ctx}, wdHash, from); err == nil {
			fmt.Println("Challenge period passed.")
			break
		}
		if i == 11 {
			fmt.Println("checkWithdrawal did not pass within 60s; proceeding to finalize anyway (delays may be 0).")
		}
	}

	// --- Step 5: Finalize ---
	fmt.Printf("\n=== Step 5: Finalizing withdrawal ===\n")
	portal, err := bindings.NewOptimismPortal(portalAddr, l1)
	if err != nil {
		log.Fatalf("portal: %v", err)
	}
	opts := l1Opts(privKey, l1ChainID)
	finalizeTx, err := portal.FinalizeWithdrawalTransaction(opts, bindings.TypesWithdrawalTransaction{
		Nonce: params.Nonce, Sender: params.Sender, Target: params.Target,
		Value: params.Value, GasLimit: params.GasLimit, Data: params.Data,
	})
	if err != nil {
		log.Fatalf("finalize tx: %v", err)
	}
	finalReceipt, err := waitForReceipt(ctx, l1, finalizeTx.Hash(), 5*time.Minute)
	if err != nil {
		log.Fatalf("wait for finalize receipt: %v", err)
	}
	if finalReceipt.Status != types.ReceiptStatusSuccessful {
		log.Fatalf("finalize reverted at L1 block %d", finalReceipt.BlockNumber.Uint64())
	}
	fmt.Printf("=== COMPLETE: Withdrawal finalized at L1 block #%d. Tx: %s ===\n",
		finalReceipt.BlockNumber.Uint64(), finalizeTx.Hash().Hex())
}

// tryL2Withdrawal sends a direct EIP-1559 L2 tx to L2ToL1MessagePasser with value and
// waits up to timeout for the receipt. Returns an error if the tx is not included in time.
func tryL2Withdrawal(ctx context.Context, l2 *ethclient.Client, privKey *ecdsa.PrivateKey, amount *big.Int, timeout time.Duration) (common.Hash, error) {
	l2ChainID, err := l2.ChainID(ctx)
	if err != nil {
		return common.Hash{}, fmt.Errorf("L2 chainID: %w", err)
	}
	head, err := l2.HeaderByNumber(ctx, nil)
	if err != nil {
		return common.Hash{}, fmt.Errorf("L2 header: %w", err)
	}
	baseFee := head.BaseFee
	if baseFee == nil || baseFee.Sign() == 0 {
		baseFee = big.NewInt(1_000_000)
	}
	tip := big.NewInt(1_000_000)
	feeCap := new(big.Int).Add(new(big.Int).Mul(baseFee, big.NewInt(2)), tip)

	from := crypto.PubkeyToAddress(privKey.PublicKey)
	nonce, err := l2.PendingNonceAt(ctx, from)
	if err != nil {
		return common.Hash{}, fmt.Errorf("nonce: %w", err)
	}

	to := l2ToL1MessagePasser
	dynTx := &types.DynamicFeeTx{
		ChainID:   l2ChainID,
		Nonce:     nonce,
		GasTipCap: tip,
		GasFeeCap: feeCap,
		Gas:       150_000,
		To:        &to,
		Value:     amount,
	}
	signed, err := types.SignTx(types.NewTx(dynTx), types.LatestSignerForChainID(l2ChainID), privKey)
	if err != nil {
		return common.Hash{}, fmt.Errorf("sign L2 tx: %w", err)
	}
	if err := l2.SendTransaction(ctx, signed); err != nil {
		return common.Hash{}, fmt.Errorf("send L2 tx: %w", err)
	}
	txHash := signed.Hash()
	fmt.Printf("L2 withdrawal tx sent: %s (waiting up to %s for inclusion...)\n", txHash.Hex(), timeout)

	receipt, err := waitForReceipt(ctx, l2, txHash, timeout)
	if err != nil {
		return common.Hash{}, fmt.Errorf("L2 tx not included within timeout: %w", err)
	}
	if receipt.Status != types.ReceiptStatusSuccessful {
		return common.Hash{}, fmt.Errorf("L2 withdrawal tx reverted at block %d", receipt.BlockNumber.Uint64())
	}
	return txHash, nil
}

// resolveAddresses returns portal and DGF addresses from workdir or flags.
func resolveAddresses(workdir, portalFlag, dgfFlag string) (portal, dgf common.Address, err error) {
	if workdir != "" {
		data, e := os.ReadFile(filepath.Join(workdir, "l1.json"))
		if e != nil {
			return portal, dgf, fmt.Errorf("read l1.json: %w", e)
		}
		var addrs map[string]string
		if e := json.Unmarshal(data, &addrs); e != nil {
			return portal, dgf, fmt.Errorf("parse l1.json: %w", e)
		}
		portal = common.HexToAddress(addrs["OptimismPortalProxy"])
		dgf = common.HexToAddress(addrs["DisputeGameFactoryProxy"])
		if portal == (common.Address{}) {
			return portal, dgf, fmt.Errorf("OptimismPortalProxy not found in l1.json")
		}
		if dgf == (common.Address{}) {
			return portal, dgf, fmt.Errorf("DisputeGameFactoryProxy not found in l1.json")
		}
		return portal, dgf, nil
	}
	if portalFlag == "" {
		return portal, dgf, fmt.Errorf("--workdir or --portal required")
	}
	if dgfFlag == "" {
		return portal, dgf, fmt.Errorf("--dgf required when using --portal")
	}
	return common.HexToAddress(portalFlag), common.HexToAddress(dgfFlag), nil
}

// l1Opts returns a transactor suitable for RSK L1 (legacy gas, fixed limit to bypass estimation).
func l1Opts(privKey *ecdsa.PrivateKey, chainID *big.Int) *bind.TransactOpts {
	opts, _ := bind.NewKeyedTransactorWithChainID(privKey, chainID)
	opts.GasLimit = 500_000
	opts.GasPrice = big.NewInt(500_000_000) // 0.5 gwei
	return opts
}

// waitForReceipt polls for a tx receipt until timeout.
func waitForReceipt(ctx context.Context, client *ethclient.Client, txHash common.Hash, timeout time.Duration) (*types.Receipt, error) {
	deadline := time.Now().Add(timeout)
	for {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timeout waiting for receipt %s", txHash.Hex())
		}
		receipt, err := client.TransactionReceipt(ctx, txHash)
		if err == nil && receipt != nil {
			return receipt, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// proveWithdrawal builds and submits the prove transaction, waiting for a dispute game first.
func proveWithdrawal(ctx context.Context, l1, l2 *ethclient.Client, l2RPC *rpc.Client, privKey *ecdsa.PrivateKey, l1ChainID *big.Int, portalAddr, dgfAddr common.Address, l2TxHash common.Hash, proveTimeout time.Duration) (withdrawals.ProvenWithdrawalParameters, error) {
	dgfCaller, err := bindings.NewDisputeGameFactoryCaller(dgfAddr, l1)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("dgf caller: %w", err)
	}
	portal2Caller, err := bindingspreview.NewOptimismPortal2Caller(portalAddr, l1)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("portal2 caller: %w", err)
	}

	// Get the L2 receipt so we know which block number to wait for
	l2Receipt, err := waitForReceipt(ctx, l2, l2TxHash, 2*time.Minute)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("get L2 receipt for game search: %w", err)
	}

	fmt.Printf("Waiting for dispute game covering L2 block #%d", l2Receipt.BlockNumber.Uint64())
	if proveTimeout > 0 {
		fmt.Printf(" (timeout: %s)", proveTimeout)
	} else {
		fmt.Printf(" (no timeout — waiting indefinitely)")
	}
	fmt.Println("...")

	var proveCtx context.Context
	var proveCancel context.CancelFunc
	if proveTimeout > 0 {
		proveCtx, proveCancel = context.WithTimeout(ctx, proveTimeout)
	} else {
		proveCtx, proveCancel = context.WithCancel(ctx)
	}
	defer proveCancel()

	tick := time.NewTicker(5 * time.Second)
	logTick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	defer logTick.Stop()

gameWait:
	for {
		select {
		case <-proveCtx.Done():
			return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("timeout waiting for dispute game")
		case <-logTick.C:
			fmt.Printf("Still waiting for dispute game covering L2 block #%d...\n", l2Receipt.BlockNumber.Uint64())
		case <-tick.C:
			g, e := withdrawals.FindLatestGame(proveCtx, dgfCaller, portal2Caller)
			if e != nil {
				continue
			}
			if len(g.ExtraData) >= 32 {
				blockNum := new(big.Int).SetBytes(g.ExtraData[0:32])
				if blockNum.Cmp(l2Receipt.BlockNumber) >= 0 {
					break gameWait
				}
			}
		}
	}

	fmt.Println("Dispute game found. Building withdrawal proof...")
	time.Sleep(5 * time.Second) // one extra L1 block for timestamp safety

	proofCl := gethclient.New(l2RPC)
	params, err := withdrawals.ProveWithdrawalParametersFaultProofs(proveCtx, proofCl, l2, l2, l2TxHash, dgfCaller, portal2Caller)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("build proof: %w", err)
	}

	portal, err := bindings.NewOptimismPortal(portalAddr, l1)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("portal transactor: %w", err)
	}
	opts := l1Opts(privKey, l1ChainID)
	proveTx, err := portal.ProveWithdrawalTransaction(opts,
		bindings.TypesWithdrawalTransaction{
			Nonce: params.Nonce, Sender: params.Sender, Target: params.Target,
			Value: params.Value, GasLimit: params.GasLimit, Data: params.Data,
		},
		params.L2OutputIndex, params.OutputRootProof, params.WithdrawalProof,
	)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("prove tx: %w", err)
	}
	fmt.Printf("Prove tx: %s\n", proveTx.Hash().Hex())
	receipt, err := waitForReceipt(ctx, l1, proveTx.Hash(), 5*time.Minute)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("wait prove receipt: %w", err)
	}
	if receipt.Status != types.ReceiptStatusSuccessful {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("prove tx reverted at L1 block %d", receipt.BlockNumber.Uint64())
	}
	return params, nil
}

// resolveGame calls resolveClaim + resolve on the dispute game proxy.
func resolveGame(ctx context.Context, l1 *ethclient.Client, privKey *ecdsa.PrivateKey, l1ChainID *big.Int, gameProxy common.Address) error {
	gameABI, err := abi.JSON(strings.NewReader(faultDisputeGameABI))
	if err != nil {
		return fmt.Errorf("parse game ABI: %w", err)
	}
	contract := bind.NewBoundContract(gameProxy, gameABI, l1, l1, l1)

	// Check if already resolved
	var statusResult []interface{}
	if e := contract.Call(&bind.CallOpts{Context: ctx}, &statusResult, "status"); e == nil && len(statusResult) > 0 {
		if st, ok := statusResult[0].(uint8); ok && st != 0 {
			fmt.Printf("Game already resolved (status=%d)\n", st)
			return nil
		}
	}

	opts := l1Opts(privKey, l1ChainID)
	opts.GasLimit = 200_000

	// resolveClaim with retries
	resolveDeadline := time.After(10 * time.Minute)
	consecutive := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-resolveDeadline:
			return fmt.Errorf("timeout waiting for game clock")
		case <-time.After(10 * time.Second):
		}
		tx, e := contract.Transact(opts, "resolveClaim", big.NewInt(0), big.NewInt(0))
		if e != nil {
			consecutive++
			if consecutive >= 3 {
				fmt.Println("resolveClaim not needed, proceeding to resolve()")
				break
			}
			continue
		}
		consecutive = 0
		if r, _ := waitForReceipt(ctx, l1, tx.Hash(), 2*time.Minute); r != nil && r.Status == types.ReceiptStatusSuccessful {
			break
		}
		break
	}

	// resolve
	opts2 := l1Opts(privKey, l1ChainID)
	opts2.GasLimit = 200_000
	tx, err := contract.Transact(opts2, "resolve")
	if err != nil {
		fmt.Printf("resolve() error (may already be resolved): %v\n", err)
		return nil
	}
	if r, _ := waitForReceipt(ctx, l1, tx.Hash(), 2*time.Minute); r != nil {
		fmt.Printf("Game resolved at L1 block #%d\n", r.BlockNumber.Uint64())
	}
	return nil
}

// forceL1Deposit submits a depositTransaction on L1 that force-includes a withdrawal
// initiation on L2 via the deposit derivation pipeline, bypassing the sequencer.
// depositTimeout limits how long to wait for L2 to pick up the deposit; 0 = unlimited.
// If the timeout is exceeded the function returns errDepositTimeout so the caller can
// print the L2 tx hash and instruct the user to resume with --l2-withdrawal-tx.
func forceL1Deposit(ctx context.Context, l1, l2 *ethclient.Client, privKey *ecdsa.PrivateKey, l1ChainID *big.Int, portalAddr common.Address, amount *big.Int, target common.Address, depositTimeout time.Duration) (common.Hash, error) {
	// Encode initiateWithdrawal(target, 0, "") calldata
	initiateABI, err := abi.JSON(strings.NewReader(`[{"inputs":[{"name":"_target","type":"address"},{"name":"_gasLimit","type":"uint256"},{"name":"_data","type":"bytes"}],"name":"initiateWithdrawal","stateMutability":"payable","type":"function"}]`))
	if err != nil {
		return common.Hash{}, fmt.Errorf("parse initiateWithdrawal ABI: %w", err)
	}
	data, err := initiateABI.Pack("initiateWithdrawal", target, big.NewInt(0), []byte{})
	if err != nil {
		return common.Hash{}, fmt.Errorf("pack initiateWithdrawal: %w", err)
	}

	portal, err := bindings.NewOptimismPortal(portalAddr, l1)
	if err != nil {
		return common.Hash{}, fmt.Errorf("portal: %w", err)
	}

	opts := l1Opts(privKey, l1ChainID)
	opts.Value = amount

	fmt.Printf("Submitting forced L1 deposit: %s wei → L2ToL1MessagePasser via OptimismPortal\n", amount)
	tx, err := portal.DepositTransaction(opts, l2ToL1MessagePasser, amount, 150_000, false, data)
	if err != nil {
		return common.Hash{}, fmt.Errorf("depositTransaction: %w", err)
	}
	fmt.Printf("L1 deposit tx: %s\n", tx.Hash().Hex())

	l1Receipt, err := waitForReceipt(ctx, l1, tx.Hash(), 5*time.Minute)
	if err != nil {
		return common.Hash{}, fmt.Errorf("wait L1 deposit receipt: %w", err)
	}
	if l1Receipt.Status != types.ReceiptStatusSuccessful {
		return common.Hash{}, fmt.Errorf("L1 deposit reverted at block %d", l1Receipt.BlockNumber.Uint64())
	}
	fmt.Printf("L1 deposit confirmed at block #%d\n", l1Receipt.BlockNumber.Uint64())

	// Derive the L2 deposit tx hash from the TransactionDeposited event log
	l2TxHash, err := depositTxHashFromReceipt(l1Receipt)
	if err != nil {
		return common.Hash{}, fmt.Errorf("derive L2 deposit tx hash: %w", err)
	}
	fmt.Printf("L2 deposit tx hash (derived): %s\n", l2TxHash.Hex())

	// Wait for L2 inclusion. Derivation always happens eventually, but if the L2
	// is not running we honour depositTimeout and tell the user how to resume.
	if depositTimeout > 0 {
		fmt.Printf("Waiting for deposit to appear on L2 (timeout: %s)...\n", depositTimeout)
	} else {
		fmt.Println("Waiting for deposit to appear on L2 (no timeout — use --deposit-timeout to limit)...")
	}
	var depositDeadline <-chan time.Time
	if depositTimeout > 0 {
		depositDeadline = time.After(depositTimeout)
	}
	for {
		select {
		case <-ctx.Done():
			return common.Hash{}, ctx.Err()
		case <-depositDeadline:
			return l2TxHash, errDepositTimeout
		case <-time.After(2 * time.Second):
		}
		r, err := l2.TransactionReceipt(ctx, l2TxHash)
		if err == nil && r != nil {
			fmt.Printf("Deposit included on L2 at block #%d\n", r.BlockNumber.Uint64())
			return l2TxHash, nil
		}
	}
}

// errDepositTimeout is returned when the deposit timeout is reached waiting for L2 inclusion.
var errDepositTimeout = fmt.Errorf("deposit timeout")

// forceL1DepositOnly submits a forced L1 deposit that initiates a withdrawal of existing
// L2 funds, without connecting to L2 at all. The deposit tx is force-included on L2 via
// deposit derivation; it calls L2ToL1MessagePasser with the account's existing L2 balance.
//
// No L1 value is sent (msg.value = 0) — the _value parameter in depositTransaction tells
// the L2 deposit tx to send `amount` from the sender's existing L2 balance to the message
// passer contract.
func forceL1DepositOnly(ctx context.Context, l1 *ethclient.Client, privKey *ecdsa.PrivateKey, l1ChainID *big.Int, portalAddr common.Address, amount *big.Int, target common.Address) (common.Hash, error) {
	initiateABI, err := abi.JSON(strings.NewReader(`[{"inputs":[{"name":"_target","type":"address"},{"name":"_gasLimit","type":"uint256"},{"name":"_data","type":"bytes"}],"name":"initiateWithdrawal","stateMutability":"payable","type":"function"}]`))
	if err != nil {
		return common.Hash{}, fmt.Errorf("parse initiateWithdrawal ABI: %w", err)
	}
	data, err := initiateABI.Pack("initiateWithdrawal", target, big.NewInt(0), []byte{})
	if err != nil {
		return common.Hash{}, fmt.Errorf("pack initiateWithdrawal: %w", err)
	}

	portal, err := bindings.NewOptimismPortal(portalAddr, l1)
	if err != nil {
		return common.Hash{}, fmt.Errorf("portal: %w", err)
	}

	// No L1 value needed — the amount comes from the sender's existing L2 balance.
	// The _value parameter in depositTransaction sets the L2 tx value, which spends
	// from the sender's L2 balance (not from L1 msg.value).
	opts := l1Opts(privKey, l1ChainID)
	opts.Value = big.NewInt(0)

	fmt.Printf("Submitting forced L1 deposit: withdrawing %s wei of existing L2 balance via OptimismPortal\n", amount)
	tx, err := portal.DepositTransaction(opts, l2ToL1MessagePasser, amount, 150_000, false, data)
	if err != nil {
		return common.Hash{}, fmt.Errorf("depositTransaction: %w", err)
	}
	fmt.Printf("L1 deposit tx: %s\n", tx.Hash().Hex())

	l1Receipt, err := waitForReceipt(ctx, l1, tx.Hash(), 5*time.Minute)
	if err != nil {
		return common.Hash{}, fmt.Errorf("wait L1 deposit receipt: %w", err)
	}
	if l1Receipt.Status != types.ReceiptStatusSuccessful {
		return common.Hash{}, fmt.Errorf("L1 deposit reverted at block %d", l1Receipt.BlockNumber.Uint64())
	}
	fmt.Printf("L1 deposit confirmed at block #%d\n", l1Receipt.BlockNumber.Uint64())

	l2TxHash, err := depositTxHashFromReceipt(l1Receipt)
	if err != nil {
		return common.Hash{}, fmt.Errorf("derive L2 deposit tx hash: %w", err)
	}
	return l2TxHash, nil
}

// depositTxHashFromReceipt derives the L2 deposit transaction hash from an L1 receipt
// containing a TransactionDeposited event from OptimismPortal.
func depositTxHashFromReceipt(receipt *types.Receipt) (common.Hash, error) {
	for _, lg := range receipt.Logs {
		if len(lg.Topics) == 0 || lg.Topics[0] != derive.DepositEventABIHash {
			continue
		}
		dep, err := derive.UnmarshalDepositLogEvent(lg)
		if err != nil {
			continue
		}
		return types.NewTx(dep).Hash(), nil
	}
	return common.Hash{}, fmt.Errorf("no TransactionDeposited event found in receipt")
}

// faultDisputeGameABI is a minimal ABI for resolveClaim, resolve, and status.
const faultDisputeGameABI = `[
	{"inputs":[{"name":"_claimIndex","type":"uint256"},{"name":"_numToResolve","type":"uint256"}],"name":"resolveClaim","outputs":[],"stateMutability":"nonpayable","type":"function"},
	{"inputs":[],"name":"resolve","outputs":[{"name":"status_","type":"uint8"}],"stateMutability":"nonpayable","type":"function"},
	{"inputs":[],"name":"status","outputs":[{"name":"","type":"uint8"}],"stateMutability":"view","type":"function"}
]`
