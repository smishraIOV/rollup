package eth

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

func TestBlockLabel(t *testing.T) {
	require.Equal(t, BlockLabel("latest"), Unsafe)
	require.Equal(t, BlockLabel("safe"), Safe)
	require.Equal(t, BlockLabel("finalized"), Finalized)

	// Test Arg method
	require.Equal(t, "latest", Unsafe.Arg())
	require.Equal(t, "safe", Safe.Arg())
}

func TestBlockID(t *testing.T) {
	hash := common.HexToHash("0x1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef")
	id := BlockID{
		Hash:   hash,
		Number: 12345,
	}

	require.Contains(t, id.String(), "12345")
	require.Contains(t, id.String(), hash.String())
}

func TestL1BlockRef(t *testing.T) {
	ref := L1BlockRef{
		Hash:       common.HexToHash("0x1234"),
		Number:     100,
		ParentHash: common.HexToHash("0x5678"),
		Time:       1234567890,
	}

	// Test ID()
	id := ref.ID()
	require.Equal(t, ref.Hash, id.Hash)
	require.Equal(t, ref.Number, id.Number)

	// Test ParentID()
	parentID := ref.ParentID()
	require.Equal(t, ref.ParentHash, parentID.Hash)
	require.Equal(t, uint64(99), parentID.Number)

	// Test ParentID() at genesis
	genesisRef := L1BlockRef{Number: 0}
	genesisParentID := genesisRef.ParentID()
	require.Equal(t, uint64(0), genesisParentID.Number)
}

func TestL2BlockRef(t *testing.T) {
	ref := L2BlockRef{
		Hash:           common.HexToHash("0x1234"),
		Number:         100,
		ParentHash:     common.HexToHash("0x5678"),
		Time:           1234567890,
		L1Origin:       BlockID{Hash: common.HexToHash("0xabcd"), Number: 50},
		SequenceNumber: 5,
	}

	// Test BlockRef()
	blockRef := ref.BlockRef()
	require.Equal(t, ref.Hash, blockRef.Hash)
	require.Equal(t, ref.Number, blockRef.Number)

	// Test ID()
	id := ref.ID()
	require.Equal(t, ref.Hash, id.Hash)
}

func TestChainID(t *testing.T) {
	// Test from uint64
	rskMainnet := ChainIDFromUInt64(30)
	v, ok := rskMainnet.Uint64()
	require.True(t, ok)
	require.Equal(t, uint64(30), v)
	require.Equal(t, "30", rskMainnet.String())

	// Test from big.Int
	rskTestnet := ChainIDFromBig(big.NewInt(31))
	v, ok = rskTestnet.Uint64()
	require.True(t, ok)
	require.Equal(t, uint64(31), v)

	// Test from string
	parsed, err := ChainIDFromString("30")
	require.NoError(t, err)
	require.Equal(t, rskMainnet, parsed)

	parsedHex, err := ChainIDFromString("0x1e")
	require.NoError(t, err)
	require.Equal(t, rskMainnet, parsedHex)

	// Test comparison
	require.Equal(t, 0, rskMainnet.Cmp(rskMainnet))
	require.Equal(t, -1, rskMainnet.Cmp(rskTestnet))
	require.Equal(t, 1, rskTestnet.Cmp(rskMainnet))
}

func TestBytes32(t *testing.T) {
	var b Bytes32
	err := b.UnmarshalText([]byte("0x0000000000000000000000000000000000000000000000000000000000000001"))
	require.NoError(t, err)
	require.Equal(t, byte(1), b[31])

	text, err := b.MarshalText()
	require.NoError(t, err)
	require.Contains(t, string(text), "0x")
}

func TestBlockInfo(t *testing.T) {
	// Create a mock header
	header := &types.Header{
		ParentHash: common.HexToHash("0x1234"),
		Coinbase:   common.HexToAddress("0xabcd"),
		Root:       common.HexToHash("0x5678"),
		Number:     big.NewInt(100),
		Time:       1234567890,
		GasLimit:   8000000,
		GasUsed:    500000,
		BaseFee:    big.NewInt(60000000), // RSK minimumGasPrice
		MixDigest:  common.HexToHash("0x9999"),
	}

	// Test HeaderBlockInfo
	info := HeaderBlockInfo(header)
	require.Equal(t, header.Hash(), info.Hash())
	require.Equal(t, header.ParentHash, info.ParentHash())
	require.Equal(t, header.Coinbase, info.Coinbase())
	require.Equal(t, header.Root, info.Root())
	require.Equal(t, uint64(100), info.NumberU64())
	require.Equal(t, uint64(1234567890), info.Time())
	require.Equal(t, big.NewInt(60000000), info.BaseFee())
	require.Equal(t, uint64(8000000), info.GasLimit())
	require.Equal(t, uint64(500000), info.GasUsed())

	// RSK-specific: these should return nil
	require.Nil(t, info.BlobBaseFee(nil))
	require.Nil(t, info.ExcessBlobGas())
	require.Nil(t, info.BlobGasUsed())
	require.Nil(t, info.ParentBeaconRoot())
	require.Nil(t, info.WithdrawalsRoot())
}

func TestHeaderBlockInfoTrusted(t *testing.T) {
	header := &types.Header{
		Number: big.NewInt(100),
	}
	trustedHash := common.HexToHash("0xabcdef")

	info := HeaderBlockInfoTrusted(trustedHash, header)
	require.Equal(t, trustedHash, info.Hash())
	require.Equal(t, uint64(100), info.NumberU64())
}

func TestInfoToL1BlockRef(t *testing.T) {
	header := &types.Header{
		ParentHash: common.HexToHash("0x1234"),
		Number:     big.NewInt(100),
		Time:       1234567890,
	}

	info := HeaderBlockInfo(header)
	ref := InfoToL1BlockRef(info)

	require.Equal(t, info.Hash(), ref.Hash)
	require.Equal(t, uint64(100), ref.Number)
	require.Equal(t, header.ParentHash, ref.ParentHash)
	require.Equal(t, uint64(1234567890), ref.Time)
}

func TestExecutionPayload(t *testing.T) {
	payload := &ExecutionPayload{
		ParentHash:  common.HexToHash("0x1234"),
		FeeRecipient: common.HexToAddress("0xabcd"),
		BlockNumber: Uint64Quantity(100),
		BlockHash:   common.HexToHash("0x5678"),
		Timestamp:   Uint64Quantity(1234567890),
	}

	// Test ID()
	id := payload.ID()
	require.Equal(t, payload.BlockHash, id.Hash)
	require.Equal(t, uint64(100), id.Number)

	// Test ParentID()
	parentID := payload.ParentID()
	require.Equal(t, payload.ParentHash, parentID.Hash)
	require.Equal(t, uint64(99), parentID.Number)

	// Test BlockRef()
	ref := payload.BlockRef()
	require.Equal(t, payload.BlockHash, ref.Hash)
	require.Equal(t, uint64(100), ref.Number)
}

func TestExecutionPayloadCheckEqual(t *testing.T) {
	payload1 := &ExecutionPayload{
		ParentHash:  common.HexToHash("0x1234"),
		FeeRecipient: common.HexToAddress("0xabcd"),
		BlockNumber: Uint64Quantity(100),
		BlockHash:   common.HexToHash("0x5678"),
	}

	payload2 := &ExecutionPayload{
		ParentHash:  common.HexToHash("0x1234"),
		FeeRecipient: common.HexToAddress("0xabcd"),
		BlockNumber: Uint64Quantity(100),
		BlockHash:   common.HexToHash("0x5678"),
	}

	err := payload1.CheckEqual(payload2)
	require.NoError(t, err)

	// Test mismatch
	payload2.BlockNumber = Uint64Quantity(101)
	err = payload1.CheckEqual(payload2)
	require.Error(t, err)
	require.Contains(t, err.Error(), "BlockNumber mismatch")
}

func TestSystemConfigScalars(t *testing.T) {
	// Test Bedrock format
	var bedrockScalar [32]byte
	bedrockScalar[0] = L1ScalarBedrock
	bedrockScalar[31] = 100 // BaseFeeScalar

	scalars, err := DecodeScalar(bedrockScalar)
	require.NoError(t, err)
	require.Equal(t, uint32(0), scalars.BlobBaseFeeScalar)
	require.Equal(t, uint32(100), scalars.BaseFeeScalar)

	// Test Ecotone format
	var ecotoneScalar [32]byte
	ecotoneScalar[0] = L1ScalarEcotone
	ecotoneScalar[27] = 50 // BlobBaseFeeScalar
	ecotoneScalar[31] = 100 // BaseFeeScalar

	scalars, err = DecodeScalar(ecotoneScalar)
	require.NoError(t, err)
	require.Equal(t, uint32(50), scalars.BlobBaseFeeScalar)
	require.Equal(t, uint32(100), scalars.BaseFeeScalar)
}

func TestPayloadAttributes(t *testing.T) {
	attrs := &PayloadAttributes{
		Timestamp:             Uint64Quantity(1234567890),
		SuggestedFeeRecipient: common.HexToAddress("0xabcd"),
		NoTxPool:              true,
		Transactions: []Data{
			{0x7e, 0x01, 0x02}, // Deposit tx type
			{0x00, 0x03, 0x04}, // Legacy tx
		},
	}

	// Test IsDepositsOnly (should be false - has non-deposit tx)
	require.False(t, attrs.IsDepositsOnly())

	// Test WithDepositsOnly
	depositsOnly := attrs.WithDepositsOnly()
	require.Len(t, depositsOnly.Transactions, 1)
	require.Equal(t, byte(0x7e), depositsOnly.Transactions[0][0]) // Deposit type
}
