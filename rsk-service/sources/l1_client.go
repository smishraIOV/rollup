package sources

import (
	"context"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"rsk-service/eth"
	"rsk-service/sources/caching"
)

// L1ClientConfig holds configuration for the L1 (RSK) client.
type L1ClientConfig struct {
	EthClientConfig
}

// L1ClientDefaultConfig creates a default L1 client configuration for RSK.
// The span parameter determines the cache size based on the sequencing window.
func L1ClientDefaultConfig(span int) *L1ClientConfig {
	return &L1ClientConfig{
		EthClientConfig: EthClientConfig{
			ReceiptsCacheSize:     span,
			TransactionsCacheSize: span,
			HeadersCacheSize:      span,
			PayloadsCacheSize:     span,
			MaxRequestsPerBatch:   20,
			MaxConcurrentRequests: 10,
			BlockRefsCacheSize:    span,
			TrustRPC:              false,
			MustBePostMerge:       false, // RSK doesn't have post-merge
			MethodResetDuration:   0,
		},
	}
}

// L1ClientSimpleConfig creates a simple L1 client configuration.
func L1ClientSimpleConfig(trustRPC bool, cacheSize int) *L1ClientConfig {
	return &L1ClientConfig{
		EthClientConfig: EthClientConfig{
			ReceiptsCacheSize:     cacheSize,
			TransactionsCacheSize: cacheSize,
			HeadersCacheSize:      cacheSize,
			PayloadsCacheSize:     cacheSize,
			MaxRequestsPerBatch:   20,
			MaxConcurrentRequests: 10,
			BlockRefsCacheSize:    cacheSize,
			TrustRPC:              trustRPC,
			MustBePostMerge:       false,
			MethodResetDuration:   0,
		},
	}
}

// L1Client provides typed bindings to retrieve RSK L1 data from an RPC source.
type L1Client struct {
	*EthClient
}

// NewL1Client creates a new L1 client for RSK.
func NewL1Client(rpcURL string, log log.Logger, metrics caching.Metrics, config *L1ClientConfig) (*L1Client, error) {
	ethClient, err := NewEthClient(rpcURL, log, metrics, &config.EthClientConfig)
	if err != nil {
		return nil, err
	}

	return &L1Client{
		EthClient: ethClient,
	}, nil
}

// L1BlockRefByLabel returns the L1BlockRef for the given block label.
func (s *L1Client) L1BlockRefByLabel(ctx context.Context, label eth.BlockLabel) (eth.L1BlockRef, error) {
	return s.BlockRefByLabel(ctx, label)
}

// L1BlockRefByNumber returns the L1BlockRef for the given block number.
func (s *L1Client) L1BlockRefByNumber(ctx context.Context, num uint64) (eth.L1BlockRef, error) {
	return s.BlockRefByNumber(ctx, num)
}

// L1BlockRefByHash returns the L1BlockRef for the given block hash.
func (s *L1Client) L1BlockRefByHash(ctx context.Context, hash common.Hash) (eth.L1BlockRef, error) {
	return s.BlockRefByHash(ctx, hash)
}
