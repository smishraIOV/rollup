package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

// Defaults bind to 127.0.0.1 explicitly so we don't get caught by macOS
// resolving "localhost" to IPv6 first — the batcher's RPC binds to *:8545
// IPv6 by default and would intercept connections meant for op-geth.
var (
	L1RPC              = envOr("BRIDGE_TEST_L1_RPC", "http://127.0.0.1:4444")
	L2RPC              = envOr("BRIDGE_TEST_L2_RPC", "http://127.0.0.1:8545")
	OptimismPortalAddr = envOr("BRIDGE_TEST_PORTAL", "0xD5E5b6619C9c790C0eF7363be4F5CEB146B0191E")
	DGFAddr            = envOr("BRIDGE_TEST_DGF", "")
	PrivateKeyHex      = envOr("BRIDGE_TEST_PRIVATE_KEY", "ac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80")
	BridgeAmount       = envOrInt64("BRIDGE_TEST_AMOUNT", 10000000000000000) // 0.01 RBTC default
	Mode               = envOr("BRIDGE_TEST_MODE", "deposit")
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

// parseFlags wires CLI flags onto the package-level config vars. Precedence
// is CLI > env > hardcoded default.
func parseFlags() {
	flag.StringVar(&L1RPC, "l1-rpc", L1RPC, "L1 RPC endpoint URL")
	flag.StringVar(&L2RPC, "l2-rpc", L2RPC, "L2 RPC endpoint URL")
	flag.StringVar(&OptimismPortalAddr, "portal", OptimismPortalAddr, "OptimismPortal proxy address on L1")
	flag.StringVar(&DGFAddr, "dgf", DGFAddr, "DisputeGameFactory proxy address on L1 (required for withdraw / roundtrip)")
	flag.StringVar(&PrivateKeyHex, "private-key", PrivateKeyHex, "Hex-encoded private key for the sender (with or without 0x prefix)")
	flag.StringVar(&Mode, "mode", Mode, "Test mode: deposit | withdraw | roundtrip")
	amountFlag := flag.Int64("amount", BridgeAmount, "Bridge amount in wei")
	flag.Parse()
	BridgeAmount = *amountFlag
	PrivateKeyHex = strings.TrimPrefix(PrivateKeyHex, "0x")
}

func main() {
	parseFlags()
	ctx := context.Background()

	c, err := connect(ctx)
	if err != nil {
		log.Fatalf("setup: %v", err)
	}
	defer c.Close()

	printPreamble(ctx, c)

	switch Mode {
	case "deposit":
		if err := runDeposit(ctx, c); err != nil {
			log.Fatalf("deposit failed: %v", err)
		}
	case "withdraw":
		if DGFAddr == "" {
			log.Fatal("--dgf is required for withdraw mode")
		}
		if err := runWithdraw(ctx, c); err != nil {
			log.Fatalf("withdraw failed: %v", err)
		}
	case "roundtrip":
		if DGFAddr == "" {
			log.Fatal("--dgf is required for roundtrip mode")
		}
		if err := runDeposit(ctx, c); err != nil {
			log.Fatalf("roundtrip: deposit failed: %v", err)
		}
		fmt.Println("\n=== DEPOSIT COMPLETE — proceeding to withdrawal ===")
		fmt.Println()
		if err := runWithdraw(ctx, c); err != nil {
			log.Fatalf("roundtrip: withdraw failed: %v", err)
		}
	default:
		log.Fatalf("unknown --mode %q (want deposit | withdraw | roundtrip)", Mode)
	}
}

// clients bundles everything the steps need. Built once at start so the
// flow functions don't have to re-derive addresses or re-dial RPCs.
type clients struct {
	l1         *ethclient.Client
	l2         *ethclient.Client
	pk         *ecdsa.PrivateKey
	from       common.Address
	l1ChainID  *big.Int
	l2ChainID  *big.Int
	portalAddr common.Address
	dgfAddr    common.Address // zero address when not configured
}

func (c *clients) Close() {
	if c.l1 != nil {
		c.l1.Close()
	}
	if c.l2 != nil {
		c.l2.Close()
	}
}

func connect(ctx context.Context) (*clients, error) {
	pk, err := crypto.HexToECDSA(PrivateKeyHex)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	pub, ok := pk.Public().(*ecdsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("derive public key")
	}

	l1, err := ethclient.DialContext(ctx, L1RPC)
	if err != nil {
		return nil, fmt.Errorf("dial L1: %w", err)
	}
	l2, err := ethclient.DialContext(ctx, L2RPC)
	if err != nil {
		l1.Close()
		return nil, fmt.Errorf("dial L2: %w", err)
	}

	l1ChainID, err := l1.ChainID(ctx)
	if err != nil {
		return nil, fmt.Errorf("L1 chain ID: %w", err)
	}
	l2ChainID, err := l2.ChainID(ctx)
	if err != nil {
		return nil, fmt.Errorf("L2 chain ID: %w", err)
	}

	c := &clients{
		l1:         l1,
		l2:         l2,
		pk:         pk,
		from:       crypto.PubkeyToAddress(*pub),
		l1ChainID:  l1ChainID,
		l2ChainID:  l2ChainID,
		portalAddr: common.HexToAddress(OptimismPortalAddr),
	}
	if DGFAddr != "" {
		c.dgfAddr = common.HexToAddress(DGFAddr)
	}
	return c, nil
}

func printPreamble(ctx context.Context, c *clients) {
	fmt.Printf("Mode:           %s\n", Mode)
	fmt.Printf("Sender:         %s\n", c.from.Hex())
	fmt.Printf("L1 RPC:         %s  (chain %s)\n", L1RPC, c.l1ChainID.String())
	fmt.Printf("L2 RPC:         %s  (chain %s)\n", L2RPC, c.l2ChainID.String())
	fmt.Printf("Portal:         %s\n", c.portalAddr.Hex())
	if c.dgfAddr != (common.Address{}) {
		fmt.Printf("DGF:            %s\n", c.dgfAddr.Hex())
	}

	if l1Bal, err := c.l1.BalanceAt(ctx, c.from, nil); err == nil {
		fmt.Printf("L1 balance:     %s wei (%.4f RBTC)\n", l1Bal.String(), weiToEth(l1Bal))
	}
	if l2Bal, err := getL2Balance(c.from); err == nil {
		fmt.Printf("L2 balance:     %s wei (%.4f RBTC)\n", l2Bal.String(), weiToEth(l2Bal))
	}
	fmt.Println()
}

// runDeposit performs the L1→L2 bridge: send RBTC to the OptimismPortal,
// wait for op-node to derive the deposit and op-geth to credit the L2 balance.
func runDeposit(ctx context.Context, c *clients) error {
	fmt.Println("=== DEPOSIT ===")

	l2Before, err := getL2Balance(c.from)
	if err != nil {
		return fmt.Errorf("L2 balance: %w", err)
	}

	nonce, err := c.l1.PendingNonceAt(ctx, c.from)
	if err != nil {
		return fmt.Errorf("nonce: %w", err)
	}

	gasPrice, err := c.l1.SuggestGasPrice(ctx)
	if err != nil {
		return fmt.Errorf("gas price: %w", err)
	}
	if min := big.NewInt(60_000_000); gasPrice.Cmp(min) < 0 {
		gasPrice = min
	}

	bridgeAmount := big.NewInt(BridgeAmount)
	tx := types.NewTransaction(nonce, c.portalAddr, bridgeAmount, 200_000, gasPrice, nil)
	signed, err := types.SignTx(tx, types.NewEIP155Signer(c.l1ChainID), c.pk)
	if err != nil {
		return fmt.Errorf("sign: %w", err)
	}

	fmt.Printf("Sending %s wei to portal %s\n", bridgeAmount.String(), c.portalAddr.Hex())
	fmt.Printf("L1 tx: %s\n", signed.Hash().Hex())
	if err := c.l1.SendTransaction(ctx, signed); err != nil {
		return fmt.Errorf("send: %w", err)
	}

	receipt, err := bind.WaitMined(ctx, c.l1, signed)
	if err != nil {
		return fmt.Errorf("wait mined: %w", err)
	}
	if receipt.Status != 1 {
		return fmt.Errorf("L1 tx reverted at block %d", receipt.BlockNumber.Uint64())
	}
	fmt.Printf("L1 mined at block %d, gas %d\n", receipt.BlockNumber.Uint64(), receipt.GasUsed)

	fmt.Println("Waiting for L2 to credit deposit (5s ticks, 5min budget)...")
	deadline := time.After(5 * time.Minute)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for i := 1; ; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			final, _ := getL2Balance(c.from)
			return fmt.Errorf("timeout waiting for L2 deposit; final L2 balance %s wei (was %s)", final, l2Before)
		case <-ticker.C:
		}
		l2After, err := getL2Balance(c.from)
		if err != nil {
			fmt.Printf("  check %d: balance lookup failed: %v\n", i, err)
			continue
		}
		if l2After.Cmp(l2Before) > 0 {
			diff := new(big.Int).Sub(l2After, l2Before)
			fmt.Printf("\nDeposit credited: +%s wei (L2 balance now %s wei)\n", diff.String(), l2After.String())
			return nil
		}
		fmt.Printf("  check %d: L2 balance unchanged\n", i)
	}
}

// weiToEth is a display helper — float64 is fine for log output, do not use
// for any arithmetic that affects the chain.
func weiToEth(wei *big.Int) float64 {
	weiFloat := new(big.Float).SetInt(wei)
	ethFloat := new(big.Float).Quo(weiFloat, big.NewFloat(1e18))
	result, _ := ethFloat.Float64()
	return result
}

// getL2Balance uses raw HTTP to avoid host header issues that older op-geth
// builds had with go-ethereum's default RPC client.
func getL2Balance(address common.Address) (*big.Int, error) {
	reqBody := fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_getBalance","params":["%s","latest"],"id":1}`, address.Hex())
	req, err := http.NewRequest("POST", L2RPC, bytes.NewBufferString(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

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
		return nil, fmt.Errorf("parse: %w body=%s", err, string(body))
	}
	if result.Error != nil {
		return nil, fmt.Errorf("RPC: %s", result.Error.Message)
	}
	balance, err := hexutil.DecodeBig(result.Result)
	if err != nil {
		return nil, fmt.Errorf("decode balance %q: %w", result.Result, err)
	}
	return balance, nil
}
