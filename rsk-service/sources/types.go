package sources

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/holiman/uint256"

	"rsk-service/eth"
)

// rpcHeader represents an RSK block header as returned by RPC.
// RSK headers have minimumGasPrice instead of baseFee, and additional merged mining fields.
type rpcHeader struct {
	ParentHash  common.Hash      `json:"parentHash"`
	UncleHash   common.Hash      `json:"sha3Uncles"`
	Coinbase    common.Address   `json:"miner"`
	Root        common.Hash      `json:"stateRoot"`
	TxHash      common.Hash      `json:"transactionsRoot"`
	ReceiptHash common.Hash      `json:"receiptsRoot"`
	Bloom       types.Bloom      `json:"logsBloom"`
	Difficulty  *hexutil.Big     `json:"difficulty"`
	Number      *hexutil.Big     `json:"number"`
	GasLimit    hexutil.Uint64   `json:"gasLimit"`
	GasUsed     hexutil.Uint64   `json:"gasUsed"`
	Time        hexutil.Uint64   `json:"timestamp"`
	Extra       hexutil.Bytes    `json:"extraData"`
	MixDigest   common.Hash      `json:"mixHash"`
	Nonce       types.BlockNonce `json:"nonce"`

	// RSK-specific: minimumGasPrice instead of baseFee
	MinimumGasPrice *hexutil.Big `json:"minimumGasPrice"`

	// RSK-specific fields
	PaidFees   *hexutil.Big    `json:"paidFees,omitempty"`
	UncleCount *hexutil.Uint64 `json:"uncleCount,omitempty"`

	// Merged mining fields (RSK-specific)
	BitcoinMergedMiningHeader              *hexutil.Bytes `json:"bitcoinMergedMiningHeader,omitempty"`
	BitcoinMergedMiningMerkleProof         *hexutil.Bytes `json:"bitcoinMergedMiningMerkleProof,omitempty"`
	BitcoinMergedMiningCoinbaseTransaction *hexutil.Bytes `json:"bitcoinMergedMiningCoinbaseTransaction,omitempty"`

	// Hash is included in the response
	Hash common.Hash `json:"hash"`
}

// toBlockInfo converts an rpcHeader to a BlockInfo.
func (h *rpcHeader) toBlockInfo(trusted bool) eth.BlockInfo {
	header := h.toGethHeader()
	if trusted {
		return eth.HeaderBlockInfoTrusted(h.Hash, header)
	}
	return eth.HeaderBlockInfo(header)
}

// toGethHeader converts an rpcHeader to a go-ethereum types.Header.
func (h *rpcHeader) toGethHeader() *types.Header {
	header := &types.Header{
		ParentHash:  h.ParentHash,
		UncleHash:   h.UncleHash,
		Coinbase:    h.Coinbase,
		Root:        h.Root,
		TxHash:      h.TxHash,
		ReceiptHash: h.ReceiptHash,
		Bloom:       h.Bloom,
		Difficulty:  (*big.Int)(h.Difficulty),
		Number:      (*big.Int)(h.Number),
		GasLimit:    uint64(h.GasLimit),
		GasUsed:     uint64(h.GasUsed),
		Time:        uint64(h.Time),
		Extra:       h.Extra,
		MixDigest:   h.MixDigest,
		Nonce:       h.Nonce,
	}

	// Map RSK's minimumGasPrice to BaseFee for compatibility
	if h.MinimumGasPrice != nil {
		header.BaseFee = (*big.Int)(h.MinimumGasPrice)
	}

	return header
}

// rpcBlock represents an RSK block as returned by RPC.
type rpcBlock struct {
	rpcHeader
	Transactions []rpcTransaction `json:"transactions"`
}

// toBlockInfoAndTxs converts an rpcBlock to BlockInfo and Transactions.
func (b *rpcBlock) toBlockInfoAndTxs(trusted bool) (eth.BlockInfo, types.Transactions) {
	info := b.rpcHeader.toBlockInfo(trusted)
	txs := make(types.Transactions, len(b.Transactions))
	for i, tx := range b.Transactions {
		txs[i] = tx.toTransaction()
	}
	return info, txs
}

// toExecutionPayloadEnvelope converts an rpcBlock to an ExecutionPayloadEnvelope.
func (b *rpcBlock) toExecutionPayloadEnvelope() *eth.ExecutionPayloadEnvelope {
	// Convert transactions to opaque bytes
	txData := make([]eth.Data, len(b.Transactions))
	for i, tx := range b.Transactions {
		txBytes, _ := tx.toTransaction().MarshalBinary()
		txData[i] = txBytes
	}

	// Convert base fee to uint256
	var baseFee eth.Uint256Quantity
	if b.MinimumGasPrice != nil {
		baseFee = eth.Uint256Quantity(*uint256.MustFromBig((*big.Int)(b.MinimumGasPrice)))
	}

	payload := &eth.ExecutionPayload{
		ParentHash:    b.ParentHash,
		FeeRecipient:  b.Coinbase,
		StateRoot:     eth.Bytes32(b.Root),
		ReceiptsRoot:  eth.Bytes32(b.ReceiptHash),
		LogsBloom:     eth.Bytes256(b.Bloom),
		PrevRandao:    eth.Bytes32(b.MixDigest),
		BlockNumber:   eth.Uint64Quantity((*big.Int)(b.Number).Uint64()),
		GasLimit:      eth.Uint64Quantity(b.GasLimit),
		GasUsed:       eth.Uint64Quantity(b.GasUsed),
		Timestamp:     eth.Uint64Quantity(b.Time),
		ExtraData:     eth.BytesMax32(b.Extra),
		BaseFeePerGas: baseFee,
		BlockHash:     b.Hash,
		Transactions:  txData,
	}

	return &eth.ExecutionPayloadEnvelope{
		ExecutionPayload: payload,
	}
}

// rpcTransaction represents a transaction as returned by RSK RPC.
type rpcTransaction struct {
	BlockHash        *common.Hash    `json:"blockHash,omitempty"`
	BlockNumber      *hexutil.Big    `json:"blockNumber,omitempty"`
	From             common.Address  `json:"from"`
	Gas              hexutil.Uint64  `json:"gas"`
	GasPrice         *hexutil.Big    `json:"gasPrice"`
	Hash             common.Hash     `json:"hash"`
	Input            hexutil.Bytes   `json:"input"`
	Nonce            hexutil.Uint64  `json:"nonce"`
	To               *common.Address `json:"to"`
	TransactionIndex *hexutil.Uint64 `json:"transactionIndex,omitempty"`
	Value            *hexutil.Big    `json:"value"`
	V                *hexutil.Big    `json:"v"`
	R                *hexutil.Big    `json:"r"`
	S                *hexutil.Big    `json:"s"`
}

// toTransaction converts an rpcTransaction to a types.Transaction.
func (tx *rpcTransaction) toTransaction() *types.Transaction {
	// RSK uses legacy transactions only
	var to *common.Address
	if tx.To != nil {
		to = tx.To
	}

	gasPrice := big.NewInt(0)
	if tx.GasPrice != nil {
		gasPrice = (*big.Int)(tx.GasPrice)
	}

	value := big.NewInt(0)
	if tx.Value != nil {
		value = (*big.Int)(tx.Value)
	}

	// Create legacy transaction
	legacyTx := &types.LegacyTx{
		Nonce:    uint64(tx.Nonce),
		GasPrice: gasPrice,
		Gas:      uint64(tx.Gas),
		To:       to,
		Value:    value,
		Data:     tx.Input,
		V:        (*big.Int)(tx.V),
		R:        (*big.Int)(tx.R),
		S:        (*big.Int)(tx.S),
	}

	return types.NewTx(legacyTx)
}
