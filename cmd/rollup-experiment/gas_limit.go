package main

import (
	"context"
	"crypto/ecdsa"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
)

// setGasLimitABI is the ABI for SystemConfig.setGasLimit(uint64).
const setGasLimitABI = `[{"inputs":[{"internalType":"uint64","name":"_gasLimit","type":"uint64"}],"name":"setGasLimit","outputs":[],"stateMutability":"nonpayable","type":"function"}]`

// GasLimitChanger calls SystemConfig.setGasLimit() on L1 to change the L2 gas limit at runtime.
type GasLimitChanger struct {
	logger       *slog.Logger
	l1RPC        string
	systemConfig common.Address
	privateKey   *ecdsa.PrivateKey
	chainID      *big.Int
}

// NewGasLimitChanger creates a gas limit changer using the experiment's L1 RPC
// and the SystemConfigProxy address from l1.json in the workdir.
//
// The SystemConfig.setGasLimit call requires the contract owner, which is the
// address derived from master_private_key in the rollup-node config (set as
// finalSystemOwner / systemConfigOwner during deployment). If rollupNodeConfig
// is provided, master_private_key is read from it; otherwise the experiment's
// target.private_key is used as a fallback.
func NewGasLimitChanger(logger *slog.Logger, target TargetConfig, rollupNodeConfig string) (*GasLimitChanger, error) {
	addrs, err := monitor.LoadL1Contracts(target.WorkDir)
	if err != nil {
		return nil, fmt.Errorf("load l1.json: %w", err)
	}

	sysConfigAddr := addrs["SystemConfigProxy"]
	if sysConfigAddr == "" {
		return nil, fmt.Errorf("SystemConfigProxy not found in l1.json")
	}

	pkHex, err := resolveOwnerKey(target, rollupNodeConfig)
	if err != nil {
		return nil, err
	}

	key, err := crypto.HexToECDSA(pkHex)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}

	client, err := ethclient.Dial(target.L1RPC)
	if err != nil {
		return nil, fmt.Errorf("dial L1 RPC: %w", err)
	}
	defer client.Close()

	chainID, err := client.ChainID(context.Background())
	if err != nil {
		return nil, fmt.Errorf("get L1 chain ID: %w", err)
	}

	addr := crypto.PubkeyToAddress(key.PublicKey)
	logger.Info("Gas limit changer initialized",
		"system_config", sysConfigAddr,
		"owner", addr.Hex(),
	)

	return &GasLimitChanger{
		logger:       logger,
		l1RPC:        target.L1RPC,
		systemConfig: common.HexToAddress(sysConfigAddr),
		privateKey:   key,
		chainID:      chainID,
	}, nil
}

// resolveOwnerKey returns the hex-encoded private key (without 0x prefix) for
// the SystemConfig owner. It reads master_private_key from the rollup-node
// config when available, falling back to the experiment's target.private_key.
func resolveOwnerKey(target TargetConfig, rollupNodeConfig string) (string, error) {
	if rollupNodeConfig != "" {
		mk, err := readMasterKey(rollupNodeConfig)
		if err == nil && mk != "" {
			return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(mk), "0x")), nil
		}
	}

	pk := target.PrivateKey
	if pk == "" {
		return "", fmt.Errorf("no private key available: set master_private_key in rollup-node config or target.private_key in experiment config")
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(pk), "0x")), nil
}

// rollupNodeKeyConfig is a minimal struct for extracting master_private_key
// from a rollup-node TOML config.
type rollupNodeKeyConfig struct {
	MasterPrivateKey *string `toml:"master_private_key"`
}

// readMasterKey parses just the master_private_key from a rollup-node TOML.
func readMasterKey(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read rollup-node config %s: %w", path, err)
	}
	var cfg rollupNodeKeyConfig
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return "", fmt.Errorf("parse rollup-node config %s: %w", path, err)
	}
	if cfg.MasterPrivateKey == nil {
		return "", nil
	}
	return *cfg.MasterPrivateKey, nil
}

// CurrentGasLimit queries the latest L2 block to determine the current gas limit.
func (g *GasLimitChanger) CurrentGasLimit(ctx context.Context, l2RPC string) (uint64, error) {
	client, err := ethclient.DialContext(ctx, l2RPC)
	if err != nil {
		return 0, fmt.Errorf("dial L2: %w", err)
	}
	defer client.Close()

	block, err := client.BlockByNumber(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("get latest L2 block: %w", err)
	}
	return block.GasLimit(), nil
}

// SetGasLimit sends a transaction to SystemConfig.setGasLimit(newLimit) on L1
// and waits for confirmation.
func (g *GasLimitChanger) SetGasLimit(ctx context.Context, newLimit uint64) error {
	client, err := ethclient.DialContext(ctx, g.l1RPC)
	if err != nil {
		return fmt.Errorf("dial L1: %w", err)
	}
	defer client.Close()

	parsed, err := abi.JSON(strings.NewReader(setGasLimitABI))
	if err != nil {
		return fmt.Errorf("parse ABI: %w", err)
	}

	data, err := parsed.Pack("setGasLimit", newLimit)
	if err != nil {
		return fmt.Errorf("pack setGasLimit: %w", err)
	}

	from := crypto.PubkeyToAddress(g.privateKey.PublicKey)
	nonce, err := client.PendingNonceAt(ctx, from)
	if err != nil {
		return fmt.Errorf("get nonce: %w", err)
	}

	gasPrice, err := client.SuggestGasPrice(ctx)
	if err != nil {
		return fmt.Errorf("suggest gas price: %w", err)
	}

	tx := types.NewTransaction(nonce, g.systemConfig, big.NewInt(0), 200_000, gasPrice, data)
	signedTx, err := types.SignTx(tx, types.NewEIP155Signer(g.chainID), g.privateKey)
	if err != nil {
		return fmt.Errorf("sign tx: %w", err)
	}

	if err := client.SendTransaction(ctx, signedTx); err != nil {
		return fmt.Errorf("send setGasLimit tx: %w", err)
	}

	g.logger.Info("setGasLimit tx sent, waiting for confirmation",
		"tx", signedTx.Hash().Hex(),
		"gas_limit", newLimit,
	)

	// Poll for receipt
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	timeout := time.After(120 * time.Second)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return fmt.Errorf("timeout waiting for setGasLimit tx %s", signedTx.Hash().Hex())
		case <-ticker.C:
			receipt, err := client.TransactionReceipt(ctx, signedTx.Hash())
			if err != nil {
				continue
			}
			if receipt.Status == types.ReceiptStatusFailed {
				return fmt.Errorf("setGasLimit tx reverted: %s", signedTx.Hash().Hex())
			}
			g.logger.Info("setGasLimit confirmed, waiting for L2 propagation",
				"tx", signedTx.Hash().Hex(),
				"block", receipt.BlockNumber,
				"gas_limit", newLimit,
			)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
			}
			return nil
		}
	}
}
