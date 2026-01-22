package sources

import (
	"context"
	"fmt"

	"gorsk/rskblocks"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"rsk-service/eth"
)

// ReceiptsProvider provides methods to fetch receipts for RSK blocks.
type ReceiptsProvider interface {
	// FetchReceipts returns all receipts for the given block.
	// It verifies the receipt root using RSK's binary trie.
	FetchReceipts(ctx context.Context, blockInfo eth.BlockInfo, txHashes []common.Hash) (types.Receipts, error)
}

// validateReceipts validates that the receipt contents are valid for RSK.
// RSK uses a different trie structure (binary vs hexary), so validation differs from Ethereum.
func validateReceipts(block eth.BlockID, receiptHash common.Hash, txHashes []common.Hash, receipts []*types.Receipt) error {
	if len(receipts) != len(txHashes) {
		return fmt.Errorf("got %d receipts but expected %d", len(receipts), len(txHashes))
	}

	if len(txHashes) == 0 {
		if receiptHash != types.EmptyRootHash {
			return fmt.Errorf("no transactions, but got non-empty receipt trie root: %s", receiptHash)
		}
		return nil
	}

	// Validate individual receipt fields
	logIndex := uint(0)
	cumulativeGas := uint64(0)
	for i, r := range receipts {
		if r == nil {
			return fmt.Errorf("receipt of tx %d returns nil on retrieval", i)
		}
		if r.TransactionIndex != uint(i) {
			return fmt.Errorf("receipt %d has unexpected tx index %d", i, r.TransactionIndex)
		}
		if r.BlockNumber == nil {
			return fmt.Errorf("receipt %d has unexpected nil block number, expected %d", i, block.Number)
		}
		if r.BlockNumber.Uint64() != block.Number {
			return fmt.Errorf("receipt %d has unexpected block number %d, expected %d", i, r.BlockNumber, block.Number)
		}
		if r.BlockHash != block.Hash {
			return fmt.Errorf("receipt %d has unexpected block hash %s, expected %s", i, r.BlockHash, block.Hash)
		}
		if expected := r.CumulativeGasUsed - cumulativeGas; r.GasUsed != expected {
			return fmt.Errorf("receipt %d has invalid gas used metadata: %d, expected %d", i, r.GasUsed, expected)
		}
		for j, log := range r.Logs {
			if log.Index != logIndex {
				return fmt.Errorf("log %d (%d of tx %d) has unexpected log index %d", logIndex, j, i, log.Index)
			}
			if log.TxIndex != uint(i) {
				return fmt.Errorf("log %d has unexpected tx index %d", log.Index, log.TxIndex)
			}
			if log.BlockHash != block.Hash {
				return fmt.Errorf("log %d of block %s has unexpected block hash %s", log.Index, block.Hash, log.BlockHash)
			}
			if log.BlockNumber != block.Number {
				return fmt.Errorf("log %d of block %d has unexpected block number %d", log.Index, block.Number, log.BlockNumber)
			}
			if log.TxHash != txHashes[i] {
				return fmt.Errorf("log %d of tx %s has unexpected tx hash %s", log.Index, txHashes[i], log.TxHash)
			}
			if log.Removed {
				return fmt.Errorf("canonical log (%d) must never be removed due to reorg", log.Index)
			}
			logIndex++
		}
		cumulativeGas = r.CumulativeGasUsed
	}

	// Verify receipt trie root using RSK's binary trie
	computedRoot, err := computeRSKReceiptTrieRoot(receipts)
	if err != nil {
		return fmt.Errorf("failed to compute receipt trie root: %w", err)
	}
	if receiptHash != computedRoot {
		return fmt.Errorf("receipt root mismatch: expected %s but computed %s", receiptHash, computedRoot)
	}

	return nil
}

// computeRSKReceiptTrieRoot computes the receipt trie root using RSK's encoding.
func computeRSKReceiptTrieRoot(receipts []*types.Receipt) (common.Hash, error) {
	// Convert types.Receipt to rskblocks.TransactionReceipt
	rskReceipts := make([]*rskblocks.TransactionReceipt, len(receipts))
	for i, r := range receipts {
		rskReceipts[i] = convertToRSKReceipt(r)
	}

	// Use gorsk to compute the receipt trie root
	rootBytes := rskblocks.CalculateReceiptsTrieRoot(rskReceipts)
	return common.BytesToHash(rootBytes), nil
}

// convertToRSKReceipt converts a types.Receipt to an rskblocks.TransactionReceipt.
func convertToRSKReceipt(r *types.Receipt) *rskblocks.TransactionReceipt {
	// Convert logs
	logs := make([]*rskblocks.Log, len(r.Logs))
	for i, log := range r.Logs {
		topics := make([]common.Hash, len(log.Topics))
		copy(topics, log.Topics)
		logs[i] = &rskblocks.Log{
			Address: log.Address,
			Topics:  topics,
			Data:    log.Data,
		}
	}

	// Convert status: 1 = success (0x01), 0 = failure (empty)
	var status []byte
	if r.Status == types.ReceiptStatusSuccessful {
		status = []byte{0x01}
	}

	return &rskblocks.TransactionReceipt{
		PostState:         r.PostState,
		Status:            status,
		CumulativeGasUsed: r.CumulativeGasUsed,
		Bloom:             r.Bloom,
		Logs:              logs,
		TxHash:            r.TxHash,
		ContractAddress:   r.ContractAddress,
		GasUsed:           r.GasUsed,
	}
}

// TransactionsToHashes extracts transaction hashes from a list of transactions.
func TransactionsToHashes(txs types.Transactions) []common.Hash {
	hashes := make([]common.Hash, len(txs))
	for i, tx := range txs {
		hashes[i] = tx.Hash()
	}
	return hashes
}
