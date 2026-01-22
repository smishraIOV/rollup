// +build integration

package sources

import (
	"context"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"rsk-service/eth"
	"rsk-service/sources/caching"
)

// Integration tests for RSK sources.
// These tests require a live RSK node connection.
//
// Run with: go test -tags=integration ./sources/...
//
// Environment variables:
//   RSK_RPC_URL: RSK node RPC URL (default: https://public-node.testnet.rsk.co)

func getTestRPCURL() string {
	url := os.Getenv("RSK_RPC_URL")
	if url == "" {
		url = "https://public-node.testnet.rsk.co"
	}
	return url
}

func skipIfNoConnection(t *testing.T) {
	// Quick connection test
	client, err := NewEthClient(getTestRPCURL(), log.New(), nil, DefaultEthClientConfig(10))
	if err != nil {
		t.Skipf("Skipping integration test: cannot connect to RSK node: %v", err)
	}
	client.Close()
}

func TestIntegrationChainID(t *testing.T) {
	skipIfNoConnection(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewEthClient(getTestRPCURL(), log.New(), nil, DefaultEthClientConfig(10))
	require.NoError(t, err)
	defer client.Close()

	chainID, err := client.ChainID(ctx)
	require.NoError(t, err)
	require.NotNil(t, chainID)

	// RSK testnet chain ID is 31, mainnet is 30
	t.Logf("Connected to RSK network with chain ID: %d", chainID.Int64())
	require.True(t, chainID.Int64() == 30 || chainID.Int64() == 31, "Expected RSK chain ID (30 or 31)")
}

func TestIntegrationBlockNumber(t *testing.T) {
	skipIfNoConnection(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewEthClient(getTestRPCURL(), log.New(), nil, DefaultEthClientConfig(10))
	require.NoError(t, err)
	defer client.Close()

	blockNum, err := client.BlockNumber(ctx)
	require.NoError(t, err)
	require.Greater(t, blockNum, uint64(0), "Block number should be greater than 0")

	t.Logf("Current block number: %d", blockNum)
}

func TestIntegrationInfoByLabel(t *testing.T) {
	skipIfNoConnection(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewEthClient(getTestRPCURL(), log.New(), nil, DefaultEthClientConfig(10))
	require.NoError(t, err)
	defer client.Close()

	// Get latest block
	info, err := client.InfoByLabel(ctx, eth.Unsafe)
	require.NoError(t, err)
	require.NotNil(t, info)

	t.Logf("Latest block: number=%d, hash=%s", info.NumberU64(), info.Hash())

	// Verify RSK-specific fields
	baseFee := info.BaseFee()
	require.NotNil(t, baseFee, "RSK should have minimumGasPrice (mapped to BaseFee)")
	t.Logf("MinimumGasPrice (BaseFee): %s wei", baseFee.String())

	// RSK doesn't support blobs
	require.Nil(t, info.BlobBaseFee(nil))
	require.Nil(t, info.ExcessBlobGas())
	require.Nil(t, info.BlobGasUsed())
}

func TestIntegrationInfoByNumber(t *testing.T) {
	skipIfNoConnection(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewEthClient(getTestRPCURL(), log.New(), nil, DefaultEthClientConfig(10))
	require.NoError(t, err)
	defer client.Close()

	// Get a recent block
	blockNum, err := client.BlockNumber(ctx)
	require.NoError(t, err)

	// Get block 10 blocks ago
	targetBlock := blockNum - 10
	if blockNum < 10 {
		targetBlock = 1
	}

	info, err := client.InfoByNumber(ctx, targetBlock)
	require.NoError(t, err)
	require.NotNil(t, info)
	require.Equal(t, targetBlock, info.NumberU64())

	t.Logf("Block %d: hash=%s, coinbase=%s", info.NumberU64(), info.Hash(), info.Coinbase())
}

func TestIntegrationBlockRefByLabel(t *testing.T) {
	skipIfNoConnection(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewEthClient(getTestRPCURL(), log.New(), nil, DefaultEthClientConfig(10))
	require.NoError(t, err)
	defer client.Close()

	ref, err := client.BlockRefByLabel(ctx, eth.Unsafe)
	require.NoError(t, err)
	require.NotEqual(t, common.Hash{}, ref.Hash)
	require.Greater(t, ref.Number, uint64(0))
	require.Greater(t, ref.Time, uint64(0))

	t.Logf("Block ref: number=%d, hash=%s, time=%d", ref.Number, ref.Hash, ref.Time)
}

func TestIntegrationSuggestGasPrice(t *testing.T) {
	skipIfNoConnection(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewEthClient(getTestRPCURL(), log.New(), nil, DefaultEthClientConfig(10))
	require.NoError(t, err)
	defer client.Close()

	gasPrice, err := client.SuggestGasPrice(ctx)
	require.NoError(t, err)
	require.NotNil(t, gasPrice)
	require.Greater(t, gasPrice.Int64(), int64(0), "Gas price should be greater than 0")

	t.Logf("Suggested gas price: %s wei (%s gwei)", gasPrice.String(), 
		new(big.Int).Div(gasPrice, big.NewInt(1000000000)).String())
}

func TestIntegrationL1Client(t *testing.T) {
	skipIfNoConnection(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := NewL1Client(getTestRPCURL(), log.New(), nil, L1ClientSimpleConfig(true, 10))
	require.NoError(t, err)
	defer client.Close()

	// Test L1BlockRefByLabel
	ref, err := client.L1BlockRefByLabel(ctx, eth.Unsafe)
	require.NoError(t, err)
	require.NotEqual(t, common.Hash{}, ref.Hash)

	t.Logf("L1 block ref: number=%d, hash=%s", ref.Number, ref.Hash)

	// Test L1BlockRefByNumber
	ref2, err := client.L1BlockRefByNumber(ctx, ref.Number)
	require.NoError(t, err)
	require.Equal(t, ref.Number, ref2.Number)
}

// noopMetrics is a no-op implementation of caching.Metrics
type noopMetrics struct{}

func (noopMetrics) CacheAdd(label string, cacheSize int, evicted bool) {}
func (noopMetrics) CacheGet(label string, hit bool)                    {}

var _ caching.Metrics = noopMetrics{}
