// Package txmgr provides RSK-compatible transaction management.
//
// This package provides an RSK-specific SimpleTxManager that creates LegacyTx
// transactions instead of DynamicFeeTx (EIP-1559). RSK only supports legacy
// transactions.
//
// Key differences from op-service/txmgr:
//   - Creates LegacyTx instead of DynamicFeeTx
//   - No blob transaction support
//   - RSK-specific timing: 30-second block time
//   - Uses gasPrice instead of baseFee + priorityFee
//
// # Usage
//
// To create an RSK-compatible transaction manager:
//
//	cfg, err := txmgr.NewRSKTxMgrConfig(ctx, rpcURL, signer, fromAddr, logger)
//	if err != nil {
//	    return err
//	}
//	mgr, err := txmgr.NewRSKSimpleTxManager("rsk-txmgr", logger, metrics, cfg)
//
// # Gas Price Estimators
//
// This package provides several gas price estimators for different use cases:
//
//   - RSKGasPriceEstimatorFn: Basic estimator using eth_gasPrice
//   - RSKGasPriceEstimatorFnWithMinimum: Enforces minimum gas prices
//   - RSKDeployerGasPriceEstimator: Padded estimator for contract deployments
package txmgr

import (
	"context"
	"math/big"
	"time"

	gorskClient "gorsk/ethclient"

	"github.com/ethereum-optimism/optimism/op-service/crypto"
	optxmgr "github.com/ethereum-optimism/optimism/op-service/txmgr"
	"github.com/ethereum-optimism/optimism/op-service/txmgr/metrics"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
)

// RSKTxMgrConfig provides RSK-specific default configuration values for txmgr.
// These are tuned for RSK's ~30 second block time and legacy gas pricing.
var RSKTxMgrConfig = gorskClient.RSKTxMgrConfig

// RSKGasPriceEstimatorFn is a GasPriceEstimatorFn for RSK that handles the lack of EIP-1559.
// It returns gasPrice for tip, minimumGasPrice for baseFee, and zero for blob fees.
var RSKGasPriceEstimatorFn = gorskClient.RSKGasPriceEstimatorFn

// RSKGasPriceEstimatorFnWithMinimum returns a GasPriceEstimatorFn that enforces
// minimum gas price values.
var RSKGasPriceEstimatorFnWithMinimum = gorskClient.RSKGasPriceEstimatorFnWithMinimum

// RSKDeployerGasPriceEstimator is a custom gas price estimator for use with op-deployer
// on RSK networks. It pads the gas price by 50% to ensure transactions get included.
var RSKDeployerGasPriceEstimator = gorskClient.RSKDeployerGasPriceEstimator

// NewRSKTxMgrConfig creates a txmgr.Config configured for RSK networks.
// It uses the RSK ethclient and RSKGasPriceEstimatorFn instead of the default
// Ethereum client and estimator.
func NewRSKTxMgrConfig(
	ctx context.Context,
	rpcURL string,
	signer crypto.SignerFn,
	from common.Address,
	l log.Logger,
) (*optxmgr.Config, error) {
	return gorskClient.NewRSKTxMgrConfig(ctx, rpcURL, signer, from, l)
}

// DialRSKClient dials an RSK node and returns a client suitable for use with txmgr.
func DialRSKClient(rpcURL string) (*gorskClient.Client, error) {
	return gorskClient.Dial(rpcURL)
}

// DialRSKClientContext dials an RSK node with context.
func DialRSKClientContext(ctx context.Context, rpcURL string) (*gorskClient.Client, error) {
	return gorskClient.DialContext(ctx, rpcURL)
}

// Client is the gorsk RSK client type.
type Client = gorskClient.Client

// RSK network constants
const (
	// RSKMainnetChainID is the chain ID for RSK mainnet
	RSKMainnetChainID = 30
	// RSKTestnetChainID is the chain ID for RSK testnet
	RSKTestnetChainID = 31

	// RSKBlockTime is the approximate block time for RSK (~30 seconds)
	RSKBlockTime = 30 * time.Second

	// RSKMinGasPrice is the minimum gas price for RSK (0.06 gwei)
	RSKMinGasPrice = 60000000 // 0.06 gwei in wei
)

// RSKMainnetRPC is the public RPC endpoint for RSK mainnet
const RSKMainnetRPC = "https://public-node.rsk.co"

// RSKTestnetRPC is the public RPC endpoint for RSK testnet
const RSKTestnetRPC = "https://public-node.testnet.rsk.co"

// DefaultRSKTxMgrDefaults returns default transaction manager values suitable for RSK.
type DefaultRSKTxMgrDefaults struct {
	NumConfirmations          uint64
	SafeAbortNonceTooLowCount uint64
	FeeLimitMultiplier        uint64
	FeeLimitThresholdGwei     float64
	MinTipCapGwei             float64
	MinBaseFeeGwei            float64
	RebroadcastInterval       time.Duration
	ResubmissionTimeout       time.Duration
	NetworkTimeout            time.Duration
	RetryInterval             time.Duration
	MaxRetries                uint64
	TxSendTimeout             time.Duration
	TxNotInMempoolTimeout     time.Duration
	ReceiptQueryInterval      time.Duration
}

// GetDefaultRSKTxMgrDefaults returns the default values for RSK transaction management.
func GetDefaultRSKTxMgrDefaults() DefaultRSKTxMgrDefaults {
	return DefaultRSKTxMgrDefaults{
		NumConfirmations:          RSKTxMgrConfig.NumConfirmations,
		SafeAbortNonceTooLowCount: RSKTxMgrConfig.SafeAbortNonceTooLowCount,
		FeeLimitMultiplier:        RSKTxMgrConfig.FeeLimitMultiplier,
		FeeLimitThresholdGwei:     RSKTxMgrConfig.FeeLimitThresholdGwei,
		MinTipCapGwei:             RSKTxMgrConfig.MinTipCapGwei,
		MinBaseFeeGwei:            RSKTxMgrConfig.MinBaseFeeGwei,
		RebroadcastInterval:       RSKTxMgrConfig.RebroadcastInterval,
		ResubmissionTimeout:       RSKTxMgrConfig.ResubmissionTimeout,
		NetworkTimeout:            RSKTxMgrConfig.NetworkTimeout,
		RetryInterval:             RSKTxMgrConfig.RetryInterval,
		MaxRetries:                RSKTxMgrConfig.MaxRetries,
		TxSendTimeout:             RSKTxMgrConfig.TxSendTimeout,
		TxNotInMempoolTimeout:     RSKTxMgrConfig.TxNotInMempoolTimeout,
		ReceiptQueryInterval:      RSKTxMgrConfig.ReceiptQueryInterval,
	}
}

// GasPriceEstimatorFn is a function type for gas price estimation.
type GasPriceEstimatorFn = optxmgr.GasPriceEstimatorFn

// ETHBackend is the interface required by the transaction manager.
type ETHBackend = optxmgr.ETHBackend

// TxManager is the transaction manager interface.
type TxManager = optxmgr.TxManager

// TxCandidate represents a transaction to be sent.
type TxCandidate = optxmgr.TxCandidate

// Config is the transaction manager configuration.
type Config = optxmgr.Config

// SimpleTxManager is the simple transaction manager type.
type SimpleTxManager = optxmgr.SimpleTxManager

// NewSimpleTxManagerFromConfig creates a new simple transaction manager from a config.
// Note: Use NewRSKTxMgrConfig to create the config for RSK.
func NewSimpleTxManagerFromConfig(name string, l log.Logger, m TxMetricer, cfg *Config) (*SimpleTxManager, error) {
	return optxmgr.NewSimpleTxManagerFromConfig(name, l, m, cfg)
}

// TxMetricer is the interface for transaction metrics.
type TxMetricer = metrics.TxMetricer

// MinGasPriceWei returns the minimum gas price for RSK in wei.
func MinGasPriceWei() *big.Int {
	return big.NewInt(RSKMinGasPrice)
}
