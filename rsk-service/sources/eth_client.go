// Package sources provides RSK-compatible RPC client bindings.
//
// This package wraps gorsk/ethclient to provide a client that implements
// the op-service APIs interface while handling RSK-specific differences:
//   - No EIP-1559 (uses legacy gasPrice)
//   - No blob transactions (EIP-4844)
//   - RSK binary trie for proof verification
//   - RSK-specific block header structure
package sources

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	gorskClient "gorsk/ethclient"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rpc"

	"rsk-service/eth"
	"rsk-service/sources/caching"
)

// EthClientConfig holds configuration for the RSK Eth client.
type EthClientConfig struct {
	// Maximum number of requests to make per batch
	MaxRequestsPerBatch int

	// limit concurrent requests
	MaxConcurrentRequests int

	// cache sizes (in number of blocks)
	ReceiptsCacheSize     int
	TransactionsCacheSize int
	HeadersCacheSize      int
	PayloadsCacheSize     int
	BlockRefsCacheSize    int

	// If the RPC is untrusted, verify against block-hash
	TrustRPC bool

	// RSK-specific: not applicable since RSK doesn't enforce post-merge rules
	MustBePostMerge bool

	// Method reset duration
	MethodResetDuration time.Duration
}

// DefaultEthClientConfig creates a new eth client config with reasonable defaults for RSK.
func DefaultEthClientConfig(cacheSize int) *EthClientConfig {
	return &EthClientConfig{
		ReceiptsCacheSize:     cacheSize,
		TransactionsCacheSize: cacheSize,
		HeadersCacheSize:      cacheSize,
		PayloadsCacheSize:     cacheSize,
		MaxRequestsPerBatch:   20,
		MaxConcurrentRequests: 10,
		BlockRefsCacheSize:    cacheSize,
		TrustRPC:              false,
		MustBePostMerge:       false, // RSK doesn't have post-merge concept
		MethodResetDuration:   time.Minute,
	}
}

func (c *EthClientConfig) Check() error {
	if c.ReceiptsCacheSize < 0 {
		return fmt.Errorf("invalid receipts cache size: %d", c.ReceiptsCacheSize)
	}
	if c.TransactionsCacheSize < 0 {
		return fmt.Errorf("invalid transactions cache size: %d", c.TransactionsCacheSize)
	}
	if c.HeadersCacheSize < 0 {
		return fmt.Errorf("invalid headers cache size: %d", c.HeadersCacheSize)
	}
	if c.PayloadsCacheSize < 0 {
		return fmt.Errorf("invalid payloads cache size: %d", c.PayloadsCacheSize)
	}
	if c.BlockRefsCacheSize < 0 {
		return fmt.Errorf("invalid blockrefs cache size: %d", c.BlockRefsCacheSize)
	}
	if c.MaxConcurrentRequests < 1 {
		return fmt.Errorf("expected at least 1 concurrent request, but max is %d", c.MaxConcurrentRequests)
	}
	if c.MaxRequestsPerBatch < 1 {
		return fmt.Errorf("expected at least 1 request per batch, but max is: %d", c.MaxRequestsPerBatch)
	}
	return nil
}

// EthClient provides RSK-compatible ethereum data retrieval with caching.
type EthClient struct {
	client   *gorskClient.Client
	rpcURL   string
	trustRPC bool
	log      log.Logger

	// caches
	transactionsCache *caching.LRUCache[common.Hash, types.Transactions]
	headersCache      *caching.LRUCache[common.Hash, eth.BlockInfo]
	payloadsCache     *caching.LRUCache[common.Hash, *eth.ExecutionPayloadEnvelope]
	blockRefsCache    *caching.LRUCache[common.Hash, eth.BlockRef]
}

// NewEthClient creates a new RSK Eth client with the given configuration.
func NewEthClient(rpcURL string, log log.Logger, metrics caching.Metrics, config *EthClientConfig) (*EthClient, error) {
	if err := config.Check(); err != nil {
		return nil, fmt.Errorf("bad config: %w", err)
	}

	// Create gorsk client
	client, err := gorskClient.Dial(rpcURL)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to RSK node: %w", err)
	}

	return &EthClient{
		client:            client,
		rpcURL:            rpcURL,
		trustRPC:          config.TrustRPC,
		log:               log,
		transactionsCache: caching.NewLRUCache[common.Hash, types.Transactions](metrics, "txs", config.TransactionsCacheSize),
		headersCache:      caching.NewLRUCache[common.Hash, eth.BlockInfo](metrics, "headers", config.HeadersCacheSize),
		payloadsCache:     caching.NewLRUCache[common.Hash, *eth.ExecutionPayloadEnvelope](metrics, "payloads", config.PayloadsCacheSize),
		blockRefsCache:    caching.NewLRUCache[common.Hash, eth.BlockRef](metrics, "blockrefs", config.BlockRefsCacheSize),
	}, nil
}

// NewEthClientFromClient creates an EthClient from an existing gorsk client.
func NewEthClientFromClient(client *gorskClient.Client, log log.Logger, metrics caching.Metrics, config *EthClientConfig) (*EthClient, error) {
	if err := config.Check(); err != nil {
		return nil, fmt.Errorf("bad config: %w", err)
	}

	return &EthClient{
		client:            client,
		trustRPC:          config.TrustRPC,
		log:               log,
		transactionsCache: caching.NewLRUCache[common.Hash, types.Transactions](metrics, "txs", config.TransactionsCacheSize),
		headersCache:      caching.NewLRUCache[common.Hash, eth.BlockInfo](metrics, "headers", config.HeadersCacheSize),
		payloadsCache:     caching.NewLRUCache[common.Hash, *eth.ExecutionPayloadEnvelope](metrics, "payloads", config.PayloadsCacheSize),
		blockRefsCache:    caching.NewLRUCache[common.Hash, eth.BlockRef](metrics, "blockrefs", config.BlockRefsCacheSize),
	}, nil
}

// Close closes the underlying RPC connection.
func (s *EthClient) Close() {
	s.client.Close()
}

// ChainID returns the chain ID.
func (s *EthClient) ChainID(ctx context.Context) (*big.Int, error) {
	return s.client.ChainID(ctx)
}

// SubscribeNewHead subscribes to new block headers.
func (s *EthClient) SubscribeNewHead(ctx context.Context, ch chan<- *types.Header) (ethereum.Subscription, error) {
	return s.client.Client().Subscribe(ctx, "eth", ch, "newHeads")
}

// InfoByHash returns block info by hash.
func (s *EthClient) InfoByHash(ctx context.Context, hash common.Hash) (eth.BlockInfo, error) {
	if info, ok := s.headersCache.Get(hash); ok {
		return info, nil
	}
	return s.headerByHash(ctx, hash)
}

// InfoByNumber returns block info by number.
func (s *EthClient) InfoByNumber(ctx context.Context, number uint64) (eth.BlockInfo, error) {
	// Can't hit cache when querying by number due to reorgs
	return s.headerByNumber(ctx, big.NewInt(int64(number)))
}

// InfoByLabel returns block info by label (latest, safe, finalized).
func (s *EthClient) InfoByLabel(ctx context.Context, label eth.BlockLabel) (eth.BlockInfo, error) {
	// Can't hit cache when querying by label
	return s.headerByLabel(ctx, label)
}

// InfoAndTxsByHash returns block info and transactions by hash.
func (s *EthClient) InfoAndTxsByHash(ctx context.Context, hash common.Hash) (eth.BlockInfo, types.Transactions, error) {
	if info, ok := s.headersCache.Get(hash); ok {
		if txs, ok := s.transactionsCache.Get(hash); ok {
			return info, txs, nil
		}
	}
	return s.blockByHash(ctx, hash)
}

// InfoAndTxsByNumber returns block info and transactions by number.
func (s *EthClient) InfoAndTxsByNumber(ctx context.Context, number uint64) (eth.BlockInfo, types.Transactions, error) {
	return s.blockByNumber(ctx, big.NewInt(int64(number)))
}

// InfoAndTxsByLabel returns block info and transactions by label.
func (s *EthClient) InfoAndTxsByLabel(ctx context.Context, label eth.BlockLabel) (eth.BlockInfo, types.Transactions, error) {
	return s.blockByLabel(ctx, label)
}

// PayloadByHash returns execution payload by hash.
func (s *EthClient) PayloadByHash(ctx context.Context, hash common.Hash) (*eth.ExecutionPayloadEnvelope, error) {
	if payload, ok := s.payloadsCache.Get(hash); ok {
		return payload, nil
	}
	return s.payloadByHash(ctx, hash)
}

// PayloadByNumber returns execution payload by number.
func (s *EthClient) PayloadByNumber(ctx context.Context, number uint64) (*eth.ExecutionPayloadEnvelope, error) {
	return s.payloadByNumber(ctx, big.NewInt(int64(number)))
}

// PayloadByLabel returns execution payload by label.
func (s *EthClient) PayloadByLabel(ctx context.Context, label eth.BlockLabel) (*eth.ExecutionPayloadEnvelope, error) {
	return s.payloadByLabel(ctx, label)
}

// FetchReceipts returns block info and receipts for a block.
func (s *EthClient) FetchReceipts(ctx context.Context, blockHash common.Hash) (eth.BlockInfo, types.Receipts, error) {
	info, txs, err := s.InfoAndTxsByHash(ctx, blockHash)
	if err != nil {
		return nil, nil, fmt.Errorf("querying block: %w", err)
	}

	// Fetch receipts for each transaction
	receipts := make(types.Receipts, len(txs))
	for i, tx := range txs {
		receipt, err := s.client.TransactionReceipt(ctx, tx.Hash())
		if err != nil {
			return nil, nil, fmt.Errorf("failed to get receipt for tx %s: %w", tx.Hash(), err)
		}
		receipts[i] = receipt
	}

	return info, receipts, nil
}

// TransactionReceipt returns a transaction receipt by hash.
func (s *EthClient) TransactionReceipt(ctx context.Context, txHash common.Hash) (*types.Receipt, error) {
	return s.client.TransactionReceipt(ctx, txHash)
}

// GetProof returns an account proof result for RSK.
// Uses RSK's binary trie verification.
func (s *EthClient) GetProof(ctx context.Context, address common.Address, storage []common.Hash, blockTag string) (*eth.AccountResult, error) {
	var result *eth.AccountResult
	err := s.client.Client().CallContext(ctx, &result, "eth_getProof", address, storage, blockTag)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, ethereum.NotFound
	}
	if len(result.StorageProof) != len(storage) {
		return nil, fmt.Errorf("missing storage proof data, got %d but requested %d", len(result.StorageProof), len(storage))
	}
	for i, key := range storage {
		if !bytes.Equal(key[:], result.StorageProof[i].Key) {
			return nil, fmt.Errorf("unexpected storage proof key for entry %d", i)
		}
	}
	return result, nil
}

// GetStorageAt returns storage value without verification.
func (s *EthClient) GetStorageAt(ctx context.Context, address common.Address, storageSlot common.Hash, blockTag string) (common.Hash, error) {
	result, err := s.client.StorageAt(ctx, address, storageSlot, nil)
	if err != nil {
		return common.Hash{}, err
	}
	return common.BytesToHash(result), nil
}

// ReadStorageAt reads storage with optional verification.
func (s *EthClient) ReadStorageAt(ctx context.Context, address common.Address, storageSlot common.Hash, blockHash common.Hash) (common.Hash, error) {
	if s.trustRPC {
		return s.GetStorageAt(ctx, address, storageSlot, blockHash.String())
	}

	block, err := s.InfoByHash(ctx, blockHash)
	if err != nil {
		return common.Hash{}, fmt.Errorf("failed to get block %s: %w", blockHash, err)
	}

	result, err := s.GetProof(ctx, address, []common.Hash{storageSlot}, blockHash.String())
	if err != nil {
		return common.Hash{}, fmt.Errorf("failed to get proof: %w", err)
	}

	if err := result.Verify(block.Root()); err != nil {
		return common.Hash{}, fmt.Errorf("proof verification failed: %w", err)
	}

	value := result.StorageProof[0].Value.ToInt()
	return common.BytesToHash(value.Bytes()), nil
}

// BlockRefByLabel returns block ref by label.
func (s *EthClient) BlockRefByLabel(ctx context.Context, label eth.BlockLabel) (eth.BlockRef, error) {
	info, err := s.InfoByLabel(ctx, label)
	if err != nil {
		if strings.Contains(err.Error(), "block not found") || strings.Contains(err.Error(), "Unknown block") {
			err = ethereum.NotFound
		}
		return eth.BlockRef{}, fmt.Errorf("failed to fetch head header: %w", err)
	}
	ref := eth.InfoToL1BlockRef(info)
	s.blockRefsCache.Add(ref.Hash, ref)
	return ref, nil
}

// BlockRefByNumber returns block ref by number.
func (s *EthClient) BlockRefByNumber(ctx context.Context, num uint64) (eth.BlockRef, error) {
	info, err := s.InfoByNumber(ctx, num)
	if err != nil {
		return eth.BlockRef{}, fmt.Errorf("failed to fetch header by num %d: %w", num, err)
	}
	ref := eth.InfoToL1BlockRef(info)
	s.blockRefsCache.Add(ref.Hash, ref)
	return ref, nil
}

// BlockRefByHash returns block ref by hash.
func (s *EthClient) BlockRefByHash(ctx context.Context, hash common.Hash) (eth.BlockRef, error) {
	if ref, ok := s.blockRefsCache.Get(hash); ok {
		return ref, nil
	}
	info, err := s.InfoByHash(ctx, hash)
	if err != nil {
		return eth.BlockRef{}, fmt.Errorf("failed to fetch header by hash %v: %w", hash, err)
	}
	ref := eth.InfoToL1BlockRef(info)
	s.blockRefsCache.Add(ref.Hash, ref)
	return ref, nil
}

// SuggestGasPrice returns suggested gas price.
func (s *EthClient) SuggestGasPrice(ctx context.Context) (*big.Int, error) {
	return s.client.SuggestGasPrice(ctx)
}

// SuggestGasPrice returns suggested gas price.
func (s *EthClient) SuggestGasTipCap(ctx context.Context) (*big.Int, error) {
	return s.client.SuggestGasPrice(ctx)
}

// EstimateGas estimates gas for a transaction.
func (s *EthClient) EstimateGas(ctx context.Context, msg ethereum.CallMsg) (uint64, error) {
	return s.client.EstimateGas(ctx, msg)
}

// Call executes a message call.
func (s *EthClient) Call(ctx context.Context, msg ethereum.CallMsg, blockNumber rpc.BlockNumber) ([]byte, error) {
	var blockNum *big.Int
	if blockNumber >= 0 {
		blockNum = big.NewInt(int64(blockNumber))
	}
	return s.client.CallContract(ctx, msg, blockNum)
}

// SendTransaction sends a signed transaction.
func (s *EthClient) SendTransaction(ctx context.Context, tx *types.Transaction) error {
	return s.client.SendTransaction(ctx, tx)
}

// PendingNonceAt returns pending nonce.
func (s *EthClient) PendingNonceAt(ctx context.Context, account common.Address) (uint64, error) {
	return s.client.PendingNonceAt(ctx, account)
}

// NonceAt returns nonce at block number.
func (s *EthClient) NonceAt(ctx context.Context, account common.Address, blockNumber *big.Int) (uint64, error) {
	return s.client.NonceAt(ctx, account, blockNumber)
}

// BalanceAt returns balance at block number.
func (s *EthClient) BalanceAt(ctx context.Context, account common.Address, blockNumber *big.Int) (*big.Int, error) {
	return s.client.BalanceAt(ctx, account, blockNumber)
}

// CodeAtHash returns code at block hash.
func (s *EthClient) CodeAtHash(ctx context.Context, account common.Address, blockHash common.Hash) ([]byte, error) {
	// RSK doesn't have a native code-by-hash method, so we need to get the block number first
	info, err := s.InfoByHash(ctx, blockHash)
	if err != nil {
		return nil, err
	}
	return s.client.CodeAt(ctx, account, big.NewInt(int64(info.NumberU64())))
}

// BlockNumber returns the latest block number.
func (s *EthClient) BlockNumber(ctx context.Context) (uint64, error) {
	return s.client.BlockNumber(ctx)
}

// Client returns the underlying RPC client.
func (s *EthClient) Client() *rpc.Client {
	return s.client.Client()
}

// Internal methods for fetching data

func (s *EthClient) headerByHash(ctx context.Context, hash common.Hash) (eth.BlockInfo, error) {
	header, err := s.client.HeaderByNumber(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Need to fetch by hash - use RPC call directly
	var rpcHeader *rpcHeader
	err = s.client.Client().CallContext(ctx, &rpcHeader, "eth_getBlockByHash", hash, false)
	if err != nil {
		return nil, err
	}
	if rpcHeader == nil {
		return nil, ethereum.NotFound
	}
	_ = header // unused, we use rpcHeader
	info := rpcHeader.toBlockInfo(s.trustRPC)
	s.headersCache.Add(info.Hash(), info)
	return info, nil
}

func (s *EthClient) headerByNumber(ctx context.Context, number *big.Int) (eth.BlockInfo, error) {
	header, err := s.client.HeaderByNumber(ctx, number)
	if err != nil {
		return nil, err
	}
	info := eth.HeaderBlockInfo(header)
	s.headersCache.Add(info.Hash(), info)
	return info, nil
}

func (s *EthClient) headerByLabel(ctx context.Context, label eth.BlockLabel) (eth.BlockInfo, error) {
	var rpcHeader *rpcHeader
	err := s.client.Client().CallContext(ctx, &rpcHeader, "eth_getBlockByNumber", string(label), false)
	if err != nil {
		return nil, err
	}
	if rpcHeader == nil {
		return nil, ethereum.NotFound
	}
	info := rpcHeader.toBlockInfo(s.trustRPC)
	s.headersCache.Add(info.Hash(), info)
	return info, nil
}

func (s *EthClient) blockByHash(ctx context.Context, hash common.Hash) (eth.BlockInfo, types.Transactions, error) {
	var rpcBlock *rpcBlock
	err := s.client.Client().CallContext(ctx, &rpcBlock, "eth_getBlockByHash", hash, true)
	if err != nil {
		return nil, nil, err
	}
	if rpcBlock == nil {
		return nil, nil, ethereum.NotFound
	}
	info, txs := rpcBlock.toBlockInfoAndTxs(s.trustRPC)
	s.headersCache.Add(info.Hash(), info)
	s.transactionsCache.Add(info.Hash(), txs)
	return info, txs, nil
}

func (s *EthClient) blockByNumber(ctx context.Context, number *big.Int) (eth.BlockInfo, types.Transactions, error) {
	var rpcBlock *rpcBlock
	err := s.client.Client().CallContext(ctx, &rpcBlock, "eth_getBlockByNumber", toBlockNumArg(number), true)
	if err != nil {
		return nil, nil, err
	}
	if rpcBlock == nil {
		return nil, nil, ethereum.NotFound
	}
	info, txs := rpcBlock.toBlockInfoAndTxs(s.trustRPC)
	s.headersCache.Add(info.Hash(), info)
	s.transactionsCache.Add(info.Hash(), txs)
	return info, txs, nil
}

func (s *EthClient) blockByLabel(ctx context.Context, label eth.BlockLabel) (eth.BlockInfo, types.Transactions, error) {
	var rpcBlock *rpcBlock
	err := s.client.Client().CallContext(ctx, &rpcBlock, "eth_getBlockByNumber", string(label), true)
	if err != nil {
		return nil, nil, err
	}
	if rpcBlock == nil {
		return nil, nil, ethereum.NotFound
	}
	info, txs := rpcBlock.toBlockInfoAndTxs(s.trustRPC)
	s.headersCache.Add(info.Hash(), info)
	s.transactionsCache.Add(info.Hash(), txs)
	return info, txs, nil
}

func (s *EthClient) payloadByHash(ctx context.Context, hash common.Hash) (*eth.ExecutionPayloadEnvelope, error) {
	var rpcBlock *rpcBlock
	err := s.client.Client().CallContext(ctx, &rpcBlock, "eth_getBlockByHash", hash, true)
	if err != nil {
		return nil, err
	}
	if rpcBlock == nil {
		return nil, ethereum.NotFound
	}
	envelope := rpcBlock.toExecutionPayloadEnvelope()
	s.payloadsCache.Add(envelope.ExecutionPayload.BlockHash, envelope)
	return envelope, nil
}

func (s *EthClient) payloadByNumber(ctx context.Context, number *big.Int) (*eth.ExecutionPayloadEnvelope, error) {
	var rpcBlock *rpcBlock
	err := s.client.Client().CallContext(ctx, &rpcBlock, "eth_getBlockByNumber", toBlockNumArg(number), true)
	if err != nil {
		return nil, err
	}
	if rpcBlock == nil {
		return nil, ethereum.NotFound
	}
	envelope := rpcBlock.toExecutionPayloadEnvelope()
	s.payloadsCache.Add(envelope.ExecutionPayload.BlockHash, envelope)
	return envelope, nil
}

func (s *EthClient) payloadByLabel(ctx context.Context, label eth.BlockLabel) (*eth.ExecutionPayloadEnvelope, error) {
	var rpcBlock *rpcBlock
	err := s.client.Client().CallContext(ctx, &rpcBlock, "eth_getBlockByNumber", string(label), true)
	if err != nil {
		return nil, err
	}
	if rpcBlock == nil {
		return nil, ethereum.NotFound
	}
	envelope := rpcBlock.toExecutionPayloadEnvelope()
	s.payloadsCache.Add(envelope.ExecutionPayload.BlockHash, envelope)
	return envelope, nil
}

func toBlockNumArg(number *big.Int) string {
	if number == nil {
		return "latest"
	}
	if number.Sign() >= 0 {
		return hexutil.EncodeBig(number)
	}
	if number.IsInt64() {
		return rpc.BlockNumber(number.Int64()).String()
	}
	return "latest"
}
