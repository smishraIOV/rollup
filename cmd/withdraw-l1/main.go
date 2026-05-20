// withdraw-l1 completes the L1 side of a normal L2→L1 RBTC withdrawal after initiation
// (e.g. L2StandardBridge.bridgeETHTo). It does not initiate withdrawals and does not use
// forced L1 deposits — use cmd/forced-exit only when the sequencer is unavailable.
//
// Usage:
//
//	go build -o bin/withdraw-l1 ./cmd/withdraw-l1
//
//	# Full path after bridgeETHTo (prove → resolve game → wait → finalize):
//	./bin/withdraw-l1 complete \
//	  --l2-withdrawal-tx 0x... \
//	  --workdir ./33_19_05_2026_200133 \
//	  --l1-rpc http://localhost:4444 \
//	  --l2-rpc http://127.0.0.1:8545 \
//	  --key 0x...
//
//	./bin/withdraw-l1 prove --l2-withdrawal-tx 0x... --workdir ...
//	./bin/withdraw-l1 finalize --l2-withdrawal-tx 0x... --workdir ...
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
	"github.com/ethereum-optimism/optimism/op-node/withdrawals"
)

const faultDisputeGameABI = `[
	{"inputs":[{"name":"_claimIndex","type":"uint256"},{"name":"_numToResolve","type":"uint256"}],"name":"resolveClaim","outputs":[],"stateMutability":"nonpayable","type":"function"},
	{"inputs":[],"name":"resolve","outputs":[{"name":"status_","type":"uint8"}],"stateMutability":"nonpayable","type":"function"},
	{"inputs":[],"name":"status","outputs":[{"name":"","type":"uint8"}],"stateMutability":"view","type":"function"},
	{"inputs":[],"name":"version","outputs":[{"name":"","type":"string"}],"stateMutability":"pure","type":"function"},
	{"inputs":[{"name":"_claimIndex","type":"uint256"}],"name":"getChallengerDuration","outputs":[{"name":"duration_","type":"uint64"}],"stateMutability":"view","type":"function"},
	{"inputs":[],"name":"maxClockDuration","outputs":[{"name":"","type":"uint64"}],"stateMutability":"view","type":"function"},
	{"inputs":[{"name":"","type":"uint256"}],"name":"resolvedSubgames","outputs":[{"name":"","type":"bool"}],"stateMutability":"view","type":"function"}
]`

const anchorStateRegistryABI = `[
	{"inputs":[{"name":"_disputeGame","type":"address"}],"name":"isGameClaimValid","outputs":[{"name":"","type":"bool"}],"stateMutability":"view","type":"function"}
]`

type config struct {
	workdir        string
	portal         string
	dgf            string
	l1RPC          string
	l2RPC          string
	keyHex         string
	l2WithdrawalTx string
	proveTimeout   time.Duration
	checkTimeout   time.Duration
	skipResolve    bool
	skipProve      bool
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	cmd := strings.ToLower(os.Args[1])
	switch cmd {
	case "complete", "prove", "finalize", "help", "-h", "--help":
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		printUsage()
		os.Exit(2)
	}
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		printUsage()
		return
	}

	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	cfg := bindFlags(fs)
	_ = fs.Parse(os.Args[2:])

	ctx := context.Background()
	if err := run(ctx, cmd, cfg); err != nil {
		log.Fatal(err)
	}
}

func printUsage() {
	fmt.Println(`withdraw-l1 — normal L1 finalization for RBTC withdrawals (after bridgeETHTo)

Commands:
  complete   prove, resolve dispute game, wait, finalize (default workflow)
  prove      submit proveWithdrawalTransaction and resolve the game
  finalize   finalizeWithdrawalTransaction (withdrawal must already be proven)

Common flags:
  --l2-withdrawal-tx   L2 tx hash from bridgeETHTo (required)
  --workdir            rollup workdir with l1.json (portal + DGF addresses)
  --l1-rpc             L1 RPC (default http://localhost:4444)
  --l2-rpc             L2 RPC (default http://127.0.0.1:8545)
  --key                private key hex, or $WITHDRAW_L1_KEY
  --portal / --dgf     instead of --workdir
  --prove-timeout      wait for dispute game (0 = unlimited, default 0)
  --check-timeout      poll checkWithdrawal (default 3m)
  --skip-resolve       skip game resolve (already resolved)
  --skip-prove         skip prove tx (already proven; use with complete)`)
}

func bindFlags(fs *flag.FlagSet) *config {
	cfg := &config{}
	fs.StringVar(&cfg.workdir, "workdir", "", "rollup workdir (reads OptimismPortalProxy + DisputeGameFactoryProxy from l1.json)")
	fs.StringVar(&cfg.portal, "portal", "", "OptimismPortal proxy (if not using --workdir)")
	fs.StringVar(&cfg.dgf, "dgf", "", "DisputeGameFactory proxy (required with --portal)")
	fs.StringVar(&cfg.l1RPC, "l1-rpc", "http://localhost:4444", "L1 RPC URL")
	fs.StringVar(&cfg.l2RPC, "l2-rpc", "http://127.0.0.1:8545", "L2 RPC URL")
	fs.StringVar(&cfg.keyHex, "key", "", "private key hex (or $WITHDRAW_L1_KEY)")
	fs.StringVar(&cfg.l2WithdrawalTx, "l2-withdrawal-tx", "", "L2 withdrawal initiation tx hash")
	fs.DurationVar(&cfg.proveTimeout, "prove-timeout", 0, "timeout waiting for dispute game (0 = unlimited)")
	fs.DurationVar(&cfg.checkTimeout, "check-timeout", 5*time.Minute, "timeout polling checkWithdrawal before finalize")
	fs.BoolVar(&cfg.skipResolve, "skip-resolve", false, "skip dispute game resolve step")
	fs.BoolVar(&cfg.skipProve, "skip-prove", false, "skip prove tx (withdrawal already proven on L1)")
	return cfg
}

func run(ctx context.Context, cmd string, cfg *config) error {
	if cfg.l2WithdrawalTx == "" {
		return fmt.Errorf("--l2-withdrawal-tx is required")
	}
	keyHex := cfg.keyHex
	if keyHex == "" {
		keyHex = os.Getenv("WITHDRAW_L1_KEY")
	}
	if keyHex == "" {
		return fmt.Errorf("--key or $WITHDRAW_L1_KEY is required")
	}
	keyHex = strings.TrimPrefix(keyHex, "0x")
	privKey, err := crypto.HexToECDSA(keyHex)
	if err != nil {
		return fmt.Errorf("invalid private key: %w", err)
	}
	from := crypto.PubkeyToAddress(privKey.PublicKey)

	portalAddr, dgfAddr, err := resolveAddresses(cfg.workdir, cfg.portal, cfg.dgf)
	if err != nil {
		return err
	}

	l1, err := ethclient.DialContext(ctx, cfg.l1RPC)
	if err != nil {
		return fmt.Errorf("dial L1: %w", err)
	}
	defer l1.Close()
	l2, err := ethclient.DialContext(ctx, cfg.l2RPC)
	if err != nil {
		return fmt.Errorf("dial L2: %w", err)
	}
	defer l2.Close()
	l2RPC, err := rpc.DialContext(ctx, cfg.l2RPC)
	if err != nil {
		return fmt.Errorf("dial L2 RPC: %w", err)
	}
	defer l2RPC.Close()

	l1ChainID, err := l1.ChainID(ctx)
	if err != nil {
		return fmt.Errorf("L1 chain ID: %w", err)
	}

	l2TxHash := common.HexToHash(cfg.l2WithdrawalTx)
	fmt.Printf("withdraw-l1 %s\n", cmd)
	fmt.Printf("  proof submitter: %s\n", from.Hex())
	fmt.Printf("  L2 withdrawal tx: %s\n", l2TxHash.Hex())
	fmt.Printf("  OptimismPortal:   %s\n", portalAddr.Hex())
	fmt.Printf("  DGF:              %s\n\n", dgfAddr.Hex())

	l2Receipt, err := waitForReceipt(ctx, l2, l2TxHash, 2*time.Minute)
	if err != nil {
		return fmt.Errorf("L2 withdrawal receipt: %w", err)
	}
	if l2Receipt.Status != types.ReceiptStatusSuccessful {
		return fmt.Errorf("L2 withdrawal tx reverted at block %d", l2Receipt.BlockNumber.Uint64())
	}
	fmt.Printf("L2 withdrawal confirmed at block #%d\n\n", l2Receipt.BlockNumber.Uint64())

	dgfCaller, err := bindings.NewDisputeGameFactoryCaller(dgfAddr, l1)
	if err != nil {
		return fmt.Errorf("DGF caller: %w", err)
	}
	portal2Caller, err := bindingspreview.NewOptimismPortal2Caller(portalAddr, l1)
	if err != nil {
		return fmt.Errorf("portal2 caller: %w", err)
	}
	portal, err := bindings.NewOptimismPortal(portalAddr, l1)
	if err != nil {
		return fmt.Errorf("portal: %w", err)
	}

	var params withdrawals.ProvenWithdrawalParameters

	buildParams := func() (withdrawals.ProvenWithdrawalParameters, error) {
		if err := waitForGame(ctx, dgfCaller, portal2Caller, l2Receipt, cfg.proveTimeout); err != nil {
			return withdrawals.ProvenWithdrawalParameters{}, err
		}
		time.Sleep(5 * time.Second)
		proofCl := gethclient.New(l2RPC)
		return withdrawals.ProveWithdrawalParametersFaultProofs(ctx, proofCl, l2, l2, l2TxHash, dgfCaller, portal2Caller)
	}

	switch cmd {
	case "complete":
		if cfg.skipProve {
			fmt.Println("Skipping prove (--skip-prove); loading withdrawal parameters from L2...")
			params, err = buildParams()
			if err != nil {
				return fmt.Errorf("build withdrawal parameters: %w", err)
			}
		} else {
			params, err = proveWithdrawal(ctx, l1, l2, l2RPC, privKey, l1ChainID, portal, dgfCaller, portal2Caller, l2TxHash, l2Receipt, cfg.proveTimeout)
			if err != nil {
				return err
			}
		}
		if !cfg.skipResolve {
			if err := resolveGame(ctx, l1, privKey, l1ChainID, portal2Caller, params, from); err != nil {
				return err
			}
		}
		asrAddr, err := anchorRegistryFromWorkdir(cfg.workdir)
		if err != nil {
			return err
		}
		if err := waitGameClaimValid(ctx, l1, asrAddr, params, from, portal2Caller); err != nil {
			return err
		}
		if err := waitCheckWithdrawal(ctx, portal2Caller, params, from, cfg.checkTimeout); err != nil {
			fmt.Printf("checkWithdrawal: %v (attempting finalize anyway)\n", err)
		}
		return finalizeWithdrawal(ctx, l1, portal, privKey, l1ChainID, params)

	case "prove":
		params, err = proveWithdrawal(ctx, l1, l2, l2RPC, privKey, l1ChainID, portal, dgfCaller, portal2Caller, l2TxHash, l2Receipt, cfg.proveTimeout)
		if err != nil {
			return err
		}
		if cfg.skipResolve {
			fmt.Println("Skipping game resolve (--skip-resolve).")
			return nil
		}
		return resolveGame(ctx, l1, privKey, l1ChainID, portal2Caller, params, from)

	case "finalize":
		params, err = buildParams()
		if err != nil {
			return fmt.Errorf("build withdrawal parameters: %w", err)
		}
		wdHash, err := withdrawalHash(params)
		if err != nil {
			return err
		}
		proven, err := portal2Caller.ProvenWithdrawals(&bind.CallOpts{Context: ctx}, wdHash, from)
		if err != nil {
			return fmt.Errorf("provenWithdrawals: %w", err)
		}
		if proven.Timestamp == 0 {
			return fmt.Errorf("withdrawal not proven yet for submitter %s; run withdraw-l1 prove first", from.Hex())
		}
		asrAddr, err := anchorRegistryFromWorkdir(cfg.workdir)
		if err != nil {
			return err
		}
		if err := waitGameClaimValid(ctx, l1, asrAddr, params, from, portal2Caller); err != nil {
			return err
		}
		if err := waitCheckWithdrawal(ctx, portal2Caller, params, from, cfg.checkTimeout); err != nil {
			fmt.Printf("checkWithdrawal: %v (attempting finalize anyway)\n", err)
		}
		return finalizeWithdrawal(ctx, l1, portal, privKey, l1ChainID, params)

	default:
		return fmt.Errorf("internal: unhandled command %q", cmd)
	}
}

func anchorRegistryFromWorkdir(workdir string) (common.Address, error) {
	if workdir == "" {
		return common.Address{}, fmt.Errorf("--workdir required to locate AnchorStateRegistryProxy")
	}
	data, err := os.ReadFile(filepath.Join(workdir, "l1.json"))
	if err != nil {
		return common.Address{}, fmt.Errorf("read l1.json: %w", err)
	}
	var addrs map[string]string
	if err := json.Unmarshal(data, &addrs); err != nil {
		return common.Address{}, fmt.Errorf("parse l1.json: %w", err)
	}
	asr := common.HexToAddress(addrs["AnchorStateRegistryProxy"])
	if asr == (common.Address{}) {
		return common.Address{}, fmt.Errorf("AnchorStateRegistryProxy missing in l1.json")
	}
	return asr, nil
}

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
			return portal, dgf, fmt.Errorf("OptimismPortalProxy missing in l1.json")
		}
		if dgf == (common.Address{}) {
			return portal, dgf, fmt.Errorf("DisputeGameFactoryProxy missing in l1.json")
		}
		return portal, dgf, nil
	}
	if portalFlag == "" {
		return portal, dgf, fmt.Errorf("--workdir or --portal is required")
	}
	if dgfFlag == "" {
		return portal, dgf, fmt.Errorf("--dgf is required when using --portal")
	}
	return common.HexToAddress(portalFlag), common.HexToAddress(dgfFlag), nil
}

func l1Opts(privKey *ecdsa.PrivateKey, chainID *big.Int, gasLimit uint64) *bind.TransactOpts {
	opts, _ := bind.NewKeyedTransactorWithChainID(privKey, chainID)
	opts.GasLimit = gasLimit
	opts.GasPrice = big.NewInt(500_000_000)
	return opts
}

// minL1FinalizeGas returns a safe L1 tx gas limit for portal finalize: the withdrawal's
// GasLimit must be forwarded to L1StandardBridge via SafeCall.callWithMinGas (see
// OptimismPortal2 + 63/64 rule in SafeCall.hasMinGas).
func minL1FinalizeGas(withdrawalGasLimit *big.Int) uint64 {
	if withdrawalGasLimit == nil || withdrawalGasLimit.Sign() <= 0 {
		return 2_000_000
	}
	// gasleft * 63 >= withdrawalGas * 64 + 63*40_000  =>  gasleft >= withdrawalGas*64/63 + 40_000
	min := new(big.Int).Add(
		new(big.Int).Div(new(big.Int).Mul(withdrawalGasLimit, big.NewInt(64)), big.NewInt(63)),
		big.NewInt(200_000), // portal overhead + buffer before SafeCall
	)
	if !min.IsUint64() {
		return 10_000_000
	}
	g := min.Uint64()
	if g < 2_000_000 {
		return 2_000_000
	}
	return g
}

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

func waitForGame(ctx context.Context, dgfCaller *bindings.DisputeGameFactoryCaller, portal2Caller *bindingspreview.OptimismPortal2Caller, l2Receipt *types.Receipt, proveTimeout time.Duration) error {
	fmt.Printf("Waiting for dispute game covering L2 block #%d", l2Receipt.BlockNumber.Uint64())
	if proveTimeout > 0 {
		fmt.Printf(" (timeout %s)", proveTimeout)
	} else {
		fmt.Print(" (no timeout)")
	}
	fmt.Println("...")

	var proveCtx context.Context
	var cancel context.CancelFunc
	if proveTimeout > 0 {
		proveCtx, cancel = context.WithTimeout(ctx, proveTimeout)
	} else {
		proveCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	logTick := time.NewTicker(30 * time.Second)
	defer logTick.Stop()

	for {
		select {
		case <-proveCtx.Done():
			return fmt.Errorf("timeout waiting for dispute game")
		case <-logTick.C:
			fmt.Printf("  still waiting for game covering L2 #%d...\n", l2Receipt.BlockNumber.Uint64())
		case <-tick.C:
			g, e := withdrawals.FindLatestGame(proveCtx, dgfCaller, portal2Caller)
			if e != nil {
				continue
			}
			if len(g.ExtraData) >= 32 {
				blockNum := new(big.Int).SetBytes(g.ExtraData[0:32])
				if blockNum.Cmp(l2Receipt.BlockNumber) >= 0 {
					fmt.Printf("Dispute game found (covers L2 up to #%s)\n", blockNum.String())
					return nil
				}
			}
		}
	}
}

func proveWithdrawal(
	ctx context.Context,
	l1, l2 *ethclient.Client,
	l2RPC *rpc.Client,
	privKey *ecdsa.PrivateKey,
	l1ChainID *big.Int,
	portal *bindings.OptimismPortal,
	dgfCaller *bindings.DisputeGameFactoryCaller,
	portal2Caller *bindingspreview.OptimismPortal2Caller,
	l2TxHash common.Hash,
	l2Receipt *types.Receipt,
	proveTimeout time.Duration,
) (withdrawals.ProvenWithdrawalParameters, error) {
	if err := waitForGame(ctx, dgfCaller, portal2Caller, l2Receipt, proveTimeout); err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, err
	}

	fmt.Println("Building withdrawal proof...")
	time.Sleep(5 * time.Second)

	proofCl := gethclient.New(l2RPC)
	params, err := withdrawals.ProveWithdrawalParametersFaultProofs(ctx, proofCl, l2, l2, l2TxHash, dgfCaller, portal2Caller)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("build proof: %w", err)
	}
	fmt.Printf("  output index: %s  proof nodes: %d\n", params.L2OutputIndex.String(), len(params.WithdrawalProof))

	wd := bindings.TypesWithdrawalTransaction{
		Nonce: params.Nonce, Sender: params.Sender, Target: params.Target,
		Value: params.Value, GasLimit: params.GasLimit, Data: params.Data,
	}

	fmt.Println("Submitting proveWithdrawalTransaction on L1...")
	opts := l1Opts(privKey, l1ChainID, 500_000)
	proveTx, err := portal.ProveWithdrawalTransaction(opts, wd, params.L2OutputIndex, params.OutputRootProof, params.WithdrawalProof)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("prove tx: %w", err)
	}
	fmt.Printf("  prove tx: %s\n", proveTx.Hash().Hex())

	receipt, err := waitForReceipt(ctx, l1, proveTx.Hash(), 5*time.Minute)
	if err != nil {
		return withdrawals.ProvenWithdrawalParameters{}, err
	}
	if receipt.Status != types.ReceiptStatusSuccessful {
		return withdrawals.ProvenWithdrawalParameters{}, fmt.Errorf("prove tx reverted at L1 block %d", receipt.BlockNumber.Uint64())
	}
	fmt.Printf("Proved at L1 block #%d\n\n", receipt.BlockNumber.Uint64())
	return params, nil
}

func withdrawalHash(params withdrawals.ProvenWithdrawalParameters) (common.Hash, error) {
	return withdrawals.WithdrawalHash(&bindings.L2ToL1MessagePasserMessagePassed{
		Nonce: params.Nonce, Sender: params.Sender, Target: params.Target,
		Value: params.Value, GasLimit: params.GasLimit, Data: params.Data,
	})
}

func gameStatus(ctx context.Context, contract *bind.BoundContract) (uint8, error) {
	var statusResult []interface{}
	if err := contract.Call(&bind.CallOpts{Context: ctx}, &statusResult, "status"); err != nil {
		return 0, err
	}
	if len(statusResult) == 0 {
		return 0, fmt.Errorf("empty status result")
	}
	st, ok := statusResult[0].(uint8)
	if !ok {
		return 0, fmt.Errorf("unexpected status type %T", statusResult[0])
	}
	return st, nil
}

func isStubGame(ctx context.Context, contract *bind.BoundContract) bool {
	var ver []interface{}
	if err := contract.Call(&bind.CallOpts{Context: ctx}, &ver, "version"); err != nil || len(ver) == 0 {
		return false
	}
	s, ok := ver[0].(string)
	return ok && s == "1.0.0"
}

func resolveGame(ctx context.Context, l1 *ethclient.Client, privKey *ecdsa.PrivateKey, l1ChainID *big.Int, portal2Caller *bindingspreview.OptimismPortal2Caller, params withdrawals.ProvenWithdrawalParameters, from common.Address) error {
	wdHash, err := withdrawalHash(params)
	if err != nil {
		return err
	}
	proven, err := portal2Caller.ProvenWithdrawals(&bind.CallOpts{Context: ctx}, wdHash, from)
	if err != nil {
		return fmt.Errorf("provenWithdrawals: %w", err)
	}
	gameProxy := proven.DisputeGameProxy
	fmt.Printf("Resolving dispute game %s...\n", gameProxy.Hex())

	gameABI, err := abi.JSON(strings.NewReader(faultDisputeGameABI))
	if err != nil {
		return fmt.Errorf("parse game ABI: %w", err)
	}
	contract := bind.NewBoundContract(gameProxy, gameABI, l1, l1, l1)

	st, err := gameStatus(ctx, contract)
	if err != nil {
		return fmt.Errorf("game status: %w", err)
	}
	if st != 0 {
		fmt.Printf("Game already resolved (status=%d)\n\n", st)
		return nil
	}

	stub := isStubGame(ctx, contract)
	if stub {
		fmt.Println("Detected PermissionedDisputeGameStub (version 1.0.0)")
	} else {
		fmt.Println("Detected full dispute game (resolveClaim + resolve required)")
	}

	opts := l1Opts(privKey, l1ChainID, 200_000)

	if !stub {
		resolveDeadline := time.After(12 * time.Minute)
		attempt := 0
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-resolveDeadline:
				return fmt.Errorf("timeout waiting for resolveClaim (game clock may still be running)")
			case <-time.After(10 * time.Second):
			}
			attempt++
			var dur []interface{}
			if e := contract.Call(&bind.CallOpts{Context: ctx}, &dur, "getChallengerDuration", big.NewInt(0)); e == nil && len(dur) > 0 {
				fmt.Printf("  resolveClaim attempt %d (challenger duration %v)\n", attempt, dur[0])
			} else {
				fmt.Printf("  resolveClaim attempt %d\n", attempt)
			}

			tx, e := contract.Transact(opts, "resolveClaim", big.NewInt(0), big.NewInt(0))
			if e != nil {
				continue
			}
			r, _ := waitForReceipt(ctx, l1, tx.Hash(), 2*time.Minute)
			if r != nil && r.Status == types.ReceiptStatusSuccessful {
				fmt.Printf("  resolveClaim succeeded at L1 #%d\n", r.BlockNumber.Uint64())
				break
			}
			if r != nil {
				fmt.Printf("  resolveClaim reverted at L1 #%d, retrying...\n", r.BlockNumber.Uint64())
			}
		}
	}

	opts2 := l1Opts(privKey, l1ChainID, 200_000)
	tx, err := contract.Transact(opts2, "resolve")
	if err != nil {
		return fmt.Errorf("resolve(): %w", err)
	}
	r, err := waitForReceipt(ctx, l1, tx.Hash(), 2*time.Minute)
	if err != nil {
		return fmt.Errorf("wait resolve receipt: %w", err)
	}
	if r.Status != types.ReceiptStatusSuccessful {
		return fmt.Errorf("resolve() reverted at L1 block %d", r.BlockNumber.Uint64())
	}
	st, err = gameStatus(ctx, contract)
	if err != nil {
		return err
	}
	if st == 0 {
		return fmt.Errorf("resolve() tx mined but game status still IN_PROGRESS")
	}
	fmt.Printf("Game resolved at L1 block #%d (status=%d)\n\n", r.BlockNumber.Uint64(), st)
	return nil
}

func waitGameClaimValid(ctx context.Context, l1 *ethclient.Client, asrAddr common.Address, params withdrawals.ProvenWithdrawalParameters, from common.Address, portal2Caller *bindingspreview.OptimismPortal2Caller) error {
	wdHash, err := withdrawalHash(params)
	if err != nil {
		return err
	}
	proven, err := portal2Caller.ProvenWithdrawals(&bind.CallOpts{Context: ctx}, wdHash, from)
	if err != nil {
		return fmt.Errorf("provenWithdrawals: %w", err)
	}
	gameProxy := proven.DisputeGameProxy

	asrABI, err := abi.JSON(strings.NewReader(anchorStateRegistryABI))
	if err != nil {
		return fmt.Errorf("parse ASR ABI: %w", err)
	}
	asr := bind.NewBoundContract(asrAddr, asrABI, l1, l1, l1)

	fmt.Printf("Waiting for AnchorStateRegistry.isGameClaimValid on %s...\n", gameProxy.Hex()[:10])
	deadline := time.After(5 * time.Minute)
	attempt := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("timeout waiting for isGameClaimValid (need game resolved + disputeGameFinalityDelay)")
		case <-time.After(10 * time.Second):
		}
		attempt++
		var valid []interface{}
		err := asr.Call(&bind.CallOpts{Context: ctx}, &valid, "isGameClaimValid", gameProxy)
		if err == nil && len(valid) > 0 {
			if ok, isBool := valid[0].(bool); isBool {
				if ok {
					fmt.Println("Game claim valid in AnchorStateRegistry.")
					return nil
				}
				fmt.Printf("  attempt %d: isGameClaimValid=false (waiting for game finality delay)\n", attempt)
				continue
			}
		}
		if err != nil {
			fmt.Printf("  attempt %d: isGameClaimValid error: %v\n", attempt, err)
		}
	}
}

func waitCheckWithdrawal(ctx context.Context, portal2Caller *bindingspreview.OptimismPortal2Caller, params withdrawals.ProvenWithdrawalParameters, from common.Address, timeout time.Duration) error {
	wdHash, err := withdrawalHash(params)
	if err != nil {
		return err
	}
	fmt.Printf("Waiting for checkWithdrawal (up to %s)...\n", timeout)
	deadline := time.After(timeout)
	attempt := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("timeout after %s", timeout)
		case <-time.After(10 * time.Second):
		}
		attempt++
		err := portal2Caller.CheckWithdrawal(&bind.CallOpts{Context: ctx}, wdHash, from)
		if err == nil {
			fmt.Println("checkWithdrawal passed.")
			return nil
		}
		fmt.Printf("  attempt %d: %v\n", attempt, err)
	}
}

func finalizeWithdrawal(ctx context.Context, l1 *ethclient.Client, portal *bindings.OptimismPortal, privKey *ecdsa.PrivateKey, l1ChainID *big.Int, params withdrawals.ProvenWithdrawalParameters) error {
	gasLimit := minL1FinalizeGas(params.GasLimit)
	fmt.Printf("Submitting finalizeWithdrawalTransaction on L1 (tx gasLimit=%d, withdrawal gasLimit=%s)...\n",
		gasLimit, params.GasLimit.String())
	opts := l1Opts(privKey, l1ChainID, gasLimit)
	tx, err := portal.FinalizeWithdrawalTransaction(opts, bindings.TypesWithdrawalTransaction{
		Nonce: params.Nonce, Sender: params.Sender, Target: params.Target,
		Value: params.Value, GasLimit: params.GasLimit, Data: params.Data,
	})
	if err != nil {
		return fmt.Errorf("finalize tx: %w", err)
	}
	fmt.Printf("  finalize tx: %s\n", tx.Hash().Hex())

	receipt, err := waitForReceipt(ctx, l1, tx.Hash(), 5*time.Minute)
	if err != nil {
		return err
	}
	if receipt.Status != types.ReceiptStatusSuccessful {
		return fmt.Errorf("finalize tx reverted at L1 block %d", receipt.BlockNumber.Uint64())
	}
	fmt.Printf("\nCOMPLETE: withdrawal finalized at L1 block #%d\n", receipt.BlockNumber.Uint64())
	return nil
}
