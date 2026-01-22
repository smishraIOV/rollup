package sources

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

func TestRpcHeaderToGethHeader(t *testing.T) {
	// Create a mock RSK header
	minGasPrice := hexutil.Big(*big.NewInt(60000000)) // 0.06 gwei
	number := hexutil.Big(*big.NewInt(100))
	difficulty := hexutil.Big(*big.NewInt(1000000))
	gasLimit := hexutil.Uint64(8000000)
	gasUsed := hexutil.Uint64(500000)
	timestamp := hexutil.Uint64(1234567890)

	header := &rpcHeader{
		ParentHash:      common.HexToHash("0x1234"),
		UncleHash:       types.EmptyUncleHash,
		Coinbase:        common.HexToAddress("0xabcd"),
		Root:            common.HexToHash("0x5678"),
		TxHash:          common.HexToHash("0x9999"),
		ReceiptHash:     common.HexToHash("0xaaaa"),
		Bloom:           types.Bloom{},
		Difficulty:      &difficulty,
		Number:          &number,
		GasLimit:        gasLimit,
		GasUsed:         gasUsed,
		Time:            timestamp,
		Extra:           hexutil.Bytes{0x01, 0x02},
		MixDigest:       common.HexToHash("0xbbbb"),
		Nonce:           types.BlockNonce{},
		MinimumGasPrice: &minGasPrice,
		Hash:            common.HexToHash("0xcccc"),
	}

	gethHeader := header.toGethHeader()

	require.Equal(t, header.ParentHash, gethHeader.ParentHash)
	require.Equal(t, header.Coinbase, gethHeader.Coinbase)
	require.Equal(t, header.Root, gethHeader.Root)
	require.Equal(t, uint64(100), gethHeader.Number.Uint64())
	require.Equal(t, uint64(8000000), gethHeader.GasLimit)
	require.Equal(t, uint64(500000), gethHeader.GasUsed)
	require.Equal(t, uint64(1234567890), gethHeader.Time)

	// RSK-specific: minimumGasPrice should be mapped to BaseFee
	require.NotNil(t, gethHeader.BaseFee)
	require.Equal(t, big.NewInt(60000000), gethHeader.BaseFee)
}

func TestRpcHeaderToBlockInfo(t *testing.T) {
	minGasPrice := hexutil.Big(*big.NewInt(60000000))
	number := hexutil.Big(*big.NewInt(100))
	gasLimit := hexutil.Uint64(8000000)
	gasUsed := hexutil.Uint64(500000)
	timestamp := hexutil.Uint64(1234567890)

	header := &rpcHeader{
		ParentHash:      common.HexToHash("0x1234"),
		Coinbase:        common.HexToAddress("0xabcd"),
		Root:            common.HexToHash("0x5678"),
		Number:          &number,
		GasLimit:        gasLimit,
		GasUsed:         gasUsed,
		Time:            timestamp,
		MinimumGasPrice: &minGasPrice,
		Hash:            common.HexToHash("0xcccc"),
	}

	// Test trusted
	info := header.toBlockInfo(true)
	require.Equal(t, header.Hash, info.Hash()) // Should use trusted hash

	// Test untrusted (computes hash from header)
	info = header.toBlockInfo(false)
	require.NotEqual(t, common.Hash{}, info.Hash())
}

func TestRpcTransactionToTransaction(t *testing.T) {
	gasPrice := hexutil.Big(*big.NewInt(60000000))
	value := hexutil.Big(*big.NewInt(1000000000000000000)) // 1 RBTC
	gas := hexutil.Uint64(21000)
	nonce := hexutil.Uint64(5)
	v := hexutil.Big(*big.NewInt(27))
	r := hexutil.Big(*big.NewInt(12345))
	s := hexutil.Big(*big.NewInt(67890))
	to := common.HexToAddress("0x1234567890123456789012345678901234567890")

	tx := &rpcTransaction{
		From:     common.HexToAddress("0xabcd"),
		Gas:      gas,
		GasPrice: &gasPrice,
		Hash:     common.HexToHash("0xffff"),
		Input:    hexutil.Bytes{},
		Nonce:    nonce,
		To:       &to,
		Value:    &value,
		V:        &v,
		R:        &r,
		S:        &s,
	}

	gethTx := tx.toTransaction()

	require.NotNil(t, gethTx)
	require.Equal(t, uint64(5), gethTx.Nonce())
	require.Equal(t, uint64(21000), gethTx.Gas())
	require.Equal(t, big.NewInt(60000000), gethTx.GasPrice())
	require.Equal(t, &to, gethTx.To())
	require.Equal(t, big.NewInt(1000000000000000000), gethTx.Value())
}

func TestRpcTransactionNilTo(t *testing.T) {
	// Contract creation transaction (nil To)
	gasPrice := hexutil.Big(*big.NewInt(60000000))
	value := hexutil.Big(*big.NewInt(0))
	gas := hexutil.Uint64(100000)
	nonce := hexutil.Uint64(0)
	v := hexutil.Big(*big.NewInt(27))
	r := hexutil.Big(*big.NewInt(1))
	s := hexutil.Big(*big.NewInt(1))

	tx := &rpcTransaction{
		Gas:      gas,
		GasPrice: &gasPrice,
		Nonce:    nonce,
		To:       nil, // Contract creation
		Value:    &value,
		Input:    hexutil.Bytes{0x60, 0x80}, // Some bytecode
		V:        &v,
		R:        &r,
		S:        &s,
	}

	gethTx := tx.toTransaction()
	require.Nil(t, gethTx.To())
}

func TestRpcBlockToBlockInfoAndTxs(t *testing.T) {
	minGasPrice := hexutil.Big(*big.NewInt(60000000))
	number := hexutil.Big(*big.NewInt(100))
	gasLimit := hexutil.Uint64(8000000)
	timestamp := hexutil.Uint64(1234567890)

	gasPrice := hexutil.Big(*big.NewInt(60000000))
	value := hexutil.Big(*big.NewInt(1000000000000000000))
	gas := hexutil.Uint64(21000)
	nonce := hexutil.Uint64(0)
	v := hexutil.Big(*big.NewInt(27))
	r := hexutil.Big(*big.NewInt(1))
	s := hexutil.Big(*big.NewInt(1))
	to := common.HexToAddress("0x1234")

	block := &rpcBlock{
		rpcHeader: rpcHeader{
			ParentHash:      common.HexToHash("0x1234"),
			Coinbase:        common.HexToAddress("0xabcd"),
			Root:            common.HexToHash("0x5678"),
			Number:          &number,
			GasLimit:        gasLimit,
			Time:            timestamp,
			MinimumGasPrice: &minGasPrice,
			Hash:            common.HexToHash("0xcccc"),
		},
		Transactions: []rpcTransaction{
			{
				Gas:      gas,
				GasPrice: &gasPrice,
				Nonce:    nonce,
				To:       &to,
				Value:    &value,
				V:        &v,
				R:        &r,
				S:        &s,
			},
		},
	}

	info, txs := block.toBlockInfoAndTxs(true)

	require.NotNil(t, info)
	require.Equal(t, block.Hash, info.Hash())
	require.Equal(t, uint64(100), info.NumberU64())

	require.Len(t, txs, 1)
	require.Equal(t, uint64(21000), txs[0].Gas())
}

func TestRpcBlockToExecutionPayloadEnvelope(t *testing.T) {
	minGasPrice := hexutil.Big(*big.NewInt(60000000))
	number := hexutil.Big(*big.NewInt(100))
	gasLimit := hexutil.Uint64(8000000)
	gasUsed := hexutil.Uint64(21000)
	timestamp := hexutil.Uint64(1234567890)

	gasPrice := hexutil.Big(*big.NewInt(60000000))
	value := hexutil.Big(*big.NewInt(0))
	gas := hexutil.Uint64(21000)
	nonce := hexutil.Uint64(0)
	v := hexutil.Big(*big.NewInt(27))
	r := hexutil.Big(*big.NewInt(1))
	s := hexutil.Big(*big.NewInt(1))
	to := common.HexToAddress("0x1234")

	block := &rpcBlock{
		rpcHeader: rpcHeader{
			ParentHash:      common.HexToHash("0x1234"),
			Coinbase:        common.HexToAddress("0xabcd"),
			Root:            common.HexToHash("0x5678"),
			ReceiptHash:     common.HexToHash("0x9999"),
			Number:          &number,
			GasLimit:        gasLimit,
			GasUsed:         gasUsed,
			Time:            timestamp,
			MinimumGasPrice: &minGasPrice,
			Hash:            common.HexToHash("0xcccc"),
			Extra:           hexutil.Bytes{},
		},
		Transactions: []rpcTransaction{
			{
				Gas:      gas,
				GasPrice: &gasPrice,
				Nonce:    nonce,
				To:       &to,
				Value:    &value,
				V:        &v,
				R:        &r,
				S:        &s,
			},
		},
	}

	envelope := block.toExecutionPayloadEnvelope()

	require.NotNil(t, envelope)
	require.NotNil(t, envelope.ExecutionPayload)

	payload := envelope.ExecutionPayload
	require.Equal(t, block.ParentHash, payload.ParentHash)
	require.Equal(t, block.Coinbase, payload.FeeRecipient)
	require.Equal(t, block.Hash, payload.BlockHash)
	require.Equal(t, uint64(100), uint64(payload.BlockNumber))
	require.Equal(t, uint64(8000000), uint64(payload.GasLimit))
	require.Equal(t, uint64(21000), uint64(payload.GasUsed))
	require.Len(t, payload.Transactions, 1)
}
