package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

// All values overridable via env vars so the binary can be reused across deploys
// without recompiling.
var (
	L1RPC              = envOr("BRIDGE_TEST_L1_RPC", "http://localhost:4444")
	L2RPC              = envOr("BRIDGE_TEST_L2_RPC", "http://localhost:8545")
	OptimismPortalAddr = envOr("BRIDGE_TEST_PORTAL", "0xD5E5b6619C9c790C0eF7363be4F5CEB146B0191E")
	PrivateKeyHex      = envOr("BRIDGE_TEST_PRIVATE_KEY", "ac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80")
	BridgeAmount       = envOrInt64("BRIDGE_TEST_AMOUNT", 10000000000000000) // 0.01 RBTC default
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envOrInt64(key string, def int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

func main() {
	ctx := context.Background()

	// Connect to L1
	l1Client, err := ethclient.Dial(L1RPC)
	if err != nil {
		log.Fatalf("Failed to connect to L1: %v", err)
	}
	defer l1Client.Close()

	// L2 client not used - we use raw HTTP calls to avoid host header issues

	// Parse private key
	privateKey, err := crypto.HexToECDSA(PrivateKeyHex)
	if err != nil {
		log.Fatalf("Failed to parse private key: %v", err)
	}

	publicKey := privateKey.Public()
	publicKeyECDSA, ok := publicKey.(*ecdsa.PublicKey)
	if !ok {
		log.Fatal("Failed to get public key")
	}
	fromAddress := crypto.PubkeyToAddress(*publicKeyECDSA)
	fmt.Printf("Sender address: %s\n", fromAddress.Hex())

	// Get L1 chain ID
	l1ChainID, err := l1Client.ChainID(ctx)
	if err != nil {
		log.Fatalf("Failed to get L1 chain ID: %v", err)
	}
	fmt.Printf("L1 Chain ID: %s\n", l1ChainID.String())

	// Check L1 balance
	l1Balance, err := l1Client.BalanceAt(ctx, fromAddress, nil)
	if err != nil {
		log.Fatalf("Failed to get L1 balance: %v", err)
	}
	fmt.Printf("L1 Balance: %s wei (%.4f RBTC)\n", l1Balance.String(), weiToEth(l1Balance))

	// Check pre-deposit L2 balance
	l2BalanceBefore, err := getL2Balance(fromAddress)
	if err != nil {
		log.Fatalf("Failed to get L2 balance: %v", err)
	}
	fmt.Printf("L2 Balance (before): %s wei (%.4f RBTC)\n", l2BalanceBefore.String(), weiToEth(l2BalanceBefore))

	// Get nonce
	nonce, err := l1Client.PendingNonceAt(ctx, fromAddress)
	if err != nil {
		log.Fatalf("Failed to get nonce: %v", err)
	}
	fmt.Printf("Nonce: %d\n", nonce)

	// Get gas price
	gasPrice, err := l1Client.SuggestGasPrice(ctx)
	if err != nil {
		log.Fatalf("Failed to get gas price: %v", err)
	}
	// RSK has a minimum gas price, ensure we use at least that
	minGasPrice := big.NewInt(60000000) // 0.06 gwei - RSK minimum
	if gasPrice.Cmp(minGasPrice) < 0 {
		gasPrice = minGasPrice
	}
	fmt.Printf("Gas price: %s\n", gasPrice.String())

	// Build the deposit transaction
	// For simplest test: just send ETH to the portal (triggers receive() function)
	portalAddress := common.HexToAddress(OptimismPortalAddr)
	bridgeAmount := big.NewInt(BridgeAmount)

	// Simple ETH transfer to portal (will deposit to same address on L2)
	tx := types.NewTransaction(
		nonce,
		portalAddress,
		bridgeAmount,
		200000, // gas limit - increased for portal receive function
		gasPrice,
		nil, // no data - just ETH transfer
	)

	// Sign the transaction
	signedTx, err := types.SignTx(tx, types.NewEIP155Signer(l1ChainID), privateKey)
	if err != nil {
		log.Fatalf("Failed to sign transaction: %v", err)
	}

	fmt.Printf("\n=== Sending bridge transaction ===\n")
	fmt.Printf("To: %s (OptimismPortal)\n", portalAddress.Hex())
	fmt.Printf("Value: %s wei (%.4f RBTC)\n", bridgeAmount.String(), weiToEth(bridgeAmount))
	fmt.Printf("Tx Hash: %s\n", signedTx.Hash().Hex())

	// Send the transaction
	err = l1Client.SendTransaction(ctx, signedTx)
	if err != nil {
		log.Fatalf("Failed to send transaction: %v", err)
	}
	fmt.Println("Transaction sent!")

	// Wait for L1 confirmation
	fmt.Println("\nWaiting for L1 confirmation...")
	receipt, err := bind.WaitMined(ctx, l1Client, signedTx)
	if err != nil {
		log.Fatalf("Failed to wait for transaction: %v", err)
	}
	fmt.Printf("L1 Transaction mined in block %d\n", receipt.BlockNumber.Uint64())
	fmt.Printf("Gas used: %d\n", receipt.GasUsed)
	fmt.Printf("Status: %d (1=success)\n", receipt.Status)

	if receipt.Status != 1 {
		log.Fatal("Transaction failed!")
	}

	// Wait for L2 to process the deposit
	fmt.Println("\nWaiting for L2 to process deposit (checking every 5 seconds)...")
	l1BlockNumber := receipt.BlockNumber.Uint64()

	for i := 0; i < 60; i++ { // Wait up to 5 minutes
		time.Sleep(5 * time.Second)

		l2BalanceAfter, err := getL2Balance(fromAddress)
		if err != nil {
			fmt.Printf("Error checking L2 balance: %v\n", err)
			continue
		}

		if l2BalanceAfter.Cmp(l2BalanceBefore) > 0 {
			diff := new(big.Int).Sub(l2BalanceAfter, l2BalanceBefore)
			fmt.Printf("\n=== BRIDGE SUCCESS ===\n")
			fmt.Printf("L2 Balance increased by: %s wei (%.4f RBTC)\n", diff.String(), weiToEth(diff))
			fmt.Printf("L2 Balance (after): %s wei (%.4f RBTC)\n", l2BalanceAfter.String(), weiToEth(l2BalanceAfter))
			fmt.Printf("Deposit included from L1 block %d\n", l1BlockNumber)
			return
		}

		fmt.Printf("  Check %d: L2 balance unchanged, waiting...\n", i+1)
	}

	fmt.Println("\nTimeout waiting for L2 deposit. The deposit may still be processing.")
	l2BalanceFinal, _ := getL2Balance(fromAddress)
	fmt.Printf("Final L2 Balance: %s wei\n", l2BalanceFinal.String())
}

func weiToEth(wei *big.Int) float64 {
	weiFloat := new(big.Float).SetInt(wei)
	ethFloat := new(big.Float).Quo(weiFloat, big.NewFloat(1e18))
	result, _ := ethFloat.Float64()
	return result
}

// getL2Balance uses raw HTTP to avoid host header issues
func getL2Balance(address common.Address) (*big.Int, error) {
	reqBody := fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_getBalance","params":["%s","latest"],"id":1}`, address.Hex())
	req, err := http.NewRequest("POST", L2RPC, bytes.NewBufferString(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Host = "127.0.0.1:8545" // Explicitly set host to match what curl sends

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var result struct {
		Result string `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %v, body: %s", err, string(body))
	}
	if result.Error != nil {
		return nil, fmt.Errorf("RPC error: %s", result.Error.Message)
	}

	balance, err := hexutil.DecodeBig(result.Result)
	if err != nil {
		return nil, fmt.Errorf("failed to decode balance: %v", err)
	}
	return balance, nil
}
