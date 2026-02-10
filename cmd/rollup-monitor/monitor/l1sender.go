package monitor

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

// L1Sender handles sending deposits (L1->L2) and withdrawals (L2->L1).
type L1Sender struct {
	ctx     context.Context
	cfg     *Config
	metrics *MetricsStore
	l1      *ethclient.Client
	l2      *ethclient.Client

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

	// Parse bridge amount
	amount := parseBridgeAmount(cfg.BridgeAmountRBTC)

	return &L1Sender{
		ctx:             ctx,
		cfg:             cfg,
		metrics:         metrics,
		l1:              l1,
		l2:              l2,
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
			s.metrics.AppendLog("[deposit] confirmed at L1 #%d (%s RBTC). L2 balance updates after sequencer processes.",
				receipt.BlockNumber.Uint64(), weiToRBTCStr(s.bridgeAmountWei))
			return
		}
	}

	s.metrics.AppendLog("[deposit] tx %s sent (receipt timeout after 120s)", signed.Hash().Hex()[:10])
}

// Withdraw initiates a withdrawal from L2 to L1 by sending value to L2ToL1MessagePasser.
func (s *L1Sender) Withdraw() {
	pk, err := crypto.HexToECDSA(s.cfg.PrivateKey)
	if err != nil {
		s.metrics.AppendLog("[withdraw] key error: %v", err)
		return
	}

	from := crypto.PubkeyToAddress(pk.PublicKey)

	s.metrics.AppendLog("[withdraw] sending %s RBTC from %s to L2ToL1MessagePasser...",
		weiToRBTCStr(s.bridgeAmountWei), from.Hex()[:10])

	chainID, err := s.l2.ChainID(s.ctx)
	if err != nil {
		s.metrics.AppendLog("[withdraw] chainID error: %v", err)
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
	signed, err := types.SignTx(tx, types.LatestSignerForChainID(chainID), pk)
	if err != nil {
		s.metrics.AppendLog("[withdraw] sign error: %v", err)
		return
	}

	if err := s.l2.SendTransaction(s.ctx, signed); err != nil {
		s.metrics.AppendLog("[withdraw] send error: %v", err)
		return
	}

	s.metrics.AppendLog("[withdraw] tx sent %s, waiting for L2 receipt...", signed.Hash().Hex()[:10])

	// Wait for receipt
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
			s.metrics.AppendLog("[withdraw] initiated at L2 #%d (%s RBTC). Prove+finalize on L1 after challenge period.",
				receipt.BlockNumber.Uint64(), weiToRBTCStr(s.bridgeAmountWei))
			return
		}
	}

	s.metrics.AppendLog("[withdraw] tx %s sent (receipt timeout after 120s)", signed.Hash().Hex()[:10])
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
