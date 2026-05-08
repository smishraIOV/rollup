// drain-roles sweeps the L1 ETH balance of the batcher, proposer, and/or
// challenger accounts back to a target address (defaults to the master
// account).
//
// Keys are either provided explicitly or derived from a master key using the
// same deterministic derivation used by deploy-rollup and rollup-node:
//
//	batcher    = keccak256(masterKeyBytes || "batcher")
//	proposer   = keccak256(masterKeyBytes || "proposer")
//	challenger = keccak256(masterKeyBytes || "challenger")
//
// Usage:
//
//	drain-roles --master-key <hex> --l1-rpc https://...
//	drain-roles --batcher-key <hex> --proposer-key <hex> --challenger-key <hex> --to 0x... --l1-rpc https://...
package main

import (
	"context"
	"crypto/ecdsa"
	"flag"
	"fmt"
	"log"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/jurajpiar/rollup/rsk/opdeployer/keyderive"
)

const transferGas = 21_000

func main() {
	var (
		flagMasterKey     = flag.String("master-key", "", "Master private key hex — batcher, proposer, and challenger keys are derived from this (or $DRAIN_MASTER_KEY)")
		flagBatcherKey    = flag.String("batcher-key", "", "Batcher private key hex (overrides derivation; or $DRAIN_BATCHER_KEY)")
		flagProposerKey   = flag.String("proposer-key", "", "Proposer private key hex (overrides derivation; or $DRAIN_PROPOSER_KEY)")
		flagChallengerKey = flag.String("challenger-key", "", "Challenger private key hex (overrides derivation; or $DRAIN_CHALLENGER_KEY)")
		flagTo            = flag.String("to", "", "Target address to sweep funds to (default: master key address)")
		flagL1RPC         = flag.String("l1-rpc", "https://public-node.testnet.rsk.co", "L1 RPC URL")
		flagDryRun        = flag.Bool("dry-run", false, "Print what would be done without sending any transactions")
		flagMinLeave      = flag.String("min-leave", "0", "Leave at least this many wei in each account (e.g. for future gas)")
	)
	flag.Parse()

	ctx := context.Background()

	// Resolve keys from flags or environment
	masterKeyHex := orEnv(*flagMasterKey, "DRAIN_MASTER_KEY")
	batcherKeyHex := orEnv(*flagBatcherKey, "DRAIN_BATCHER_KEY")
	proposerKeyHex := orEnv(*flagProposerKey, "DRAIN_PROPOSER_KEY")
	challengerKeyHex := orEnv(*flagChallengerKey, "DRAIN_CHALLENGER_KEY")

	if masterKeyHex == "" && batcherKeyHex == "" && proposerKeyHex == "" && challengerKeyHex == "" {
		log.Fatal("--master-key (or at least one of --batcher-key / --proposer-key / --challenger-key) is required")
	}

	// Resolve min-leave
	minLeave := new(big.Int)
	if *flagMinLeave != "0" && *flagMinLeave != "" {
		if _, ok := minLeave.SetString(*flagMinLeave, 10); !ok {
			log.Fatalf("invalid --min-leave value: %s", *flagMinLeave)
		}
	}

	// Build the list of accounts to drain
	type account struct {
		name string
		key  *ecdsa.PrivateKey
		addr common.Address
	}
	var accounts []account

	addKey := func(name, keyHex string) {
		keyHex = strings.TrimPrefix(keyHex, "0x")
		pk, err := crypto.HexToECDSA(keyHex)
		if err != nil {
			log.Fatalf("invalid %s key: %v", name, err)
		}
		addr := crypto.PubkeyToAddress(pk.PublicKey)
		accounts = append(accounts, account{name: name, key: pk, addr: addr})
	}

	// If master key given, derive batcher and proposer unless overridden
	var masterAddr common.Address
	if masterKeyHex != "" {
		masterKeyHex = strings.TrimPrefix(masterKeyHex, "0x")
		masterPK, err := crypto.HexToECDSA(masterKeyHex)
		if err != nil {
			log.Fatalf("invalid master key: %v", err)
		}
		masterAddr = crypto.PubkeyToAddress(masterPK.PublicKey)

		if batcherKeyHex == "" {
			bk, _, err := keyderive.DeriveKey(masterKeyHex, keyderive.RoleBatcher)
			if err != nil {
				log.Fatalf("derive batcher key: %v", err)
			}
			batcherKeyHex = bk
		}
		if proposerKeyHex == "" {
			pk, _, err := keyderive.DeriveKey(masterKeyHex, keyderive.RoleProposer)
			if err != nil {
				log.Fatalf("derive proposer key: %v", err)
			}
			proposerKeyHex = pk
		}
		if challengerKeyHex == "" {
			ck, _, err := keyderive.DeriveKey(masterKeyHex, keyderive.RoleChallenger)
			if err != nil {
				log.Fatalf("derive challenger key: %v", err)
			}
			challengerKeyHex = ck
		}
	}

	if batcherKeyHex != "" {
		addKey("batcher", batcherKeyHex)
	}
	if proposerKeyHex != "" {
		addKey("proposer", proposerKeyHex)
	}
	if challengerKeyHex != "" {
		addKey("challenger", challengerKeyHex)
	}

	// Resolve target address
	var target common.Address
	if *flagTo != "" {
		target = common.HexToAddress(*flagTo)
	} else if masterAddr != (common.Address{}) {
		target = masterAddr
	} else {
		log.Fatal("--to is required when --master-key is not provided")
	}

	// Connect
	l1, err := ethclient.DialContext(ctx, *flagL1RPC)
	if err != nil {
		log.Fatalf("dial L1: %v", err)
	}
	defer l1.Close()

	l1ChainID, err := l1.ChainID(ctx)
	if err != nil {
		log.Fatalf("L1 chainID: %v", err)
	}

	gasPrice, err := l1.SuggestGasPrice(ctx)
	if err != nil {
		log.Fatalf("suggest gas price: %v", err)
	}
	// RSK minimum gas price guard
	if min := big.NewInt(60_000_000); gasPrice.Cmp(min) < 0 {
		gasPrice = min
	}

	gasCost := new(big.Int).Mul(big.NewInt(transferGas), gasPrice)

	fmt.Printf("Target:    %s\n", target.Hex())
	fmt.Printf("L1 chain:  %s\n", l1ChainID)
	fmt.Printf("Gas price: %s wei\n", gasPrice)
	fmt.Printf("Gas cost:  %s wei (%d gas × %s)\n\n", gasCost, transferGas, gasPrice)
	if *flagDryRun {
		fmt.Println("*** DRY RUN — no transactions will be sent ***\n")
	}

	for _, acc := range accounts {
		balance, err := l1.BalanceAt(ctx, acc.addr, nil)
		if err != nil {
			log.Fatalf("balance of %s (%s): %v", acc.name, acc.addr.Hex(), err)
		}

		fmt.Printf("=== %s (%s) ===\n", acc.name, acc.addr.Hex())
		fmt.Printf("  Balance: %s wei\n", balance)

		sendable := new(big.Int).Sub(balance, gasCost)
		if minLeave.Sign() > 0 {
			sendable.Sub(sendable, minLeave)
		}

		if sendable.Sign() <= 0 {
			fmt.Printf("  Skipping: balance too low to cover gas (need > %s wei)\n\n", gasCost)
			continue
		}

		fmt.Printf("  Sending: %s wei → %s\n", sendable, target.Hex())

		if *flagDryRun {
			fmt.Println()
			continue
		}

		txHash, err := sendAll(ctx, l1, l1ChainID, acc.key, acc.addr, target, sendable, gasPrice)
		if err != nil {
			log.Fatalf("send from %s: %v", acc.name, err)
		}
		fmt.Printf("  Tx: %s\n", txHash.Hex())

		receipt, err := waitReceipt(ctx, l1, txHash, 5*time.Minute)
		if err != nil {
			log.Fatalf("wait receipt from %s: %v", acc.name, err)
		}
		if receipt.Status != types.ReceiptStatusSuccessful {
			log.Fatalf("tx from %s reverted at L1 block %d", acc.name, receipt.BlockNumber.Uint64())
		}
		fmt.Printf("  Confirmed at block #%d\n\n", receipt.BlockNumber.Uint64())
	}

	if !*flagDryRun {
		fmt.Println("Done.")
		// Print remaining balances
		for _, acc := range accounts {
			bal, _ := l1.BalanceAt(ctx, acc.addr, nil)
			fmt.Printf("  %s (%s) remaining: %s wei\n", acc.name, acc.addr.Hex(), bal)
		}
	}
}

func orEnv(flag, envVar string) string {
	if flag != "" {
		return flag
	}
	return os.Getenv(envVar)
}

// sendAll sends amount from the given key to target using a legacy L1 transaction.
func sendAll(ctx context.Context, l1 *ethclient.Client, chainID *big.Int, pk *ecdsa.PrivateKey, from, to common.Address, amount, gasPrice *big.Int) (common.Hash, error) {
	nonce, err := l1.PendingNonceAt(ctx, from)
	if err != nil {
		return common.Hash{}, fmt.Errorf("nonce: %w", err)
	}

	tx := types.NewTransaction(nonce, to, amount, transferGas, gasPrice, nil)
	signed, err := types.SignTx(tx, types.NewEIP155Signer(chainID), pk)
	if err != nil {
		return common.Hash{}, fmt.Errorf("sign: %w", err)
	}
	if err := l1.SendTransaction(ctx, signed); err != nil {
		return common.Hash{}, fmt.Errorf("send: %w", err)
	}
	return signed.Hash(), nil
}

// waitReceipt polls for a tx receipt until timeout.
func waitReceipt(ctx context.Context, l1 *ethclient.Client, txHash common.Hash, timeout time.Duration) (*types.Receipt, error) {
	deadline := time.Now().Add(timeout)
	for {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timeout waiting for receipt %s", txHash.Hex())
		}
		receipt, err := l1.TransactionReceipt(ctx, txHash)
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
