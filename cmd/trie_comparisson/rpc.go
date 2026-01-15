package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
)

type rpcBlock struct {
	Hash             string   `json:"hash"`
	Number           string   `json:"number"`
	TransactionsRoot string   `json:"transactionsRoot"`
	Transactions     []string `json:"transactions"`
}

func fetchBlock(ctx context.Context, client *rpc.Client, blockHash string, blockNumber uint64, hasNumber bool) (rpcBlock, json.RawMessage, error) {
	var block rpcBlock
	var raw json.RawMessage
	switch {
	case blockHash != "":
		if err := client.CallContext(ctx, &raw, "eth_getBlockByHash", blockHash, false); err != nil {
			return rpcBlock{}, nil, err
		}
	case hasNumber:
		if err := client.CallContext(ctx, &raw, "eth_getBlockByNumber", hexutil.EncodeUint64(blockNumber), false); err != nil {
			return rpcBlock{}, nil, err
		}
	default:
		return rpcBlock{}, nil, fmt.Errorf("provide either --block-hash or --block-number")
	}

	if err := json.Unmarshal(raw, &block); err != nil {
		return rpcBlock{}, nil, err
	}

	if block.Hash == "" {
		return rpcBlock{}, nil, fmt.Errorf("block not found")
	}
	return block, raw, nil
}

func fetchTransactions(ctx context.Context, client *rpc.Client, hashes []string) ([]rpcTx, error) {
	txs := make([]rpcTx, 0, len(hashes))
	for _, hash := range hashes {
		var tx rpcTx
		if err := client.CallContext(ctx, &tx, "eth_getTransactionByHash", hash); err != nil {
			return nil, err
		}
		if tx.Hash == "" {
			return nil, fmt.Errorf("tx not found: %s", hash)
		}
		txs = append(txs, tx)
	}

	sort.Slice(txs, func(i, j int) bool {
		return hexToUint64(txs[i].TransactionIndex) < hexToUint64(txs[j].TransactionIndex)
	})

	return txs, nil
}

func fetchReceiptRaw(ctx context.Context, client *rpc.Client, txHash string) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := client.CallContext(ctx, &raw, "eth_getTransactionReceipt", txHash); err != nil {
		return nil, err
	}
	return raw, nil
}

func hexToUint64(s string) uint64 {
	if s == "" || s == "0x" {
		return 0
	}
	v, err := hexutil.DecodeUint64(s)
	if err != nil {
		return 0
	}
	return v
}
