package eth

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"reflect"
	"sort"
	"strings"

	"gorsk/rskblocks"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/holiman/uint256"
)

// BlockLabel represents named block references (latest, safe, finalized)
type BlockLabel string

const (
	// Unsafe is the absolute head of the chain
	Unsafe BlockLabel = "latest"
	// Safe is the justified checkpoint
	Safe BlockLabel = "safe"
	// Finalized is the finalized checkpoint
	Finalized BlockLabel = "finalized"
)

func (label BlockLabel) Arg() any { return string(label) }

func (BlockLabel) CheckID(id BlockID) error {
	return nil
}

// BlockID identifies a block by hash and number
type BlockID struct {
	Hash   common.Hash `json:"hash"`
	Number uint64      `json:"number"`
}

func (id BlockID) String() string {
	return fmt.Sprintf("%s:%d", id.Hash.String(), id.Number)
}

func (id BlockID) TerminalString() string {
	return fmt.Sprintf("%s:%d", id.Hash.TerminalString(), id.Number)
}

func ReceiptBlockID(r *types.Receipt) BlockID {
	return BlockID{Number: r.BlockNumber.Uint64(), Hash: r.BlockHash}
}

func HeaderBlockID(h *types.Header) BlockID {
	return BlockID{Number: h.Number.Uint64(), Hash: h.Hash()}
}

// L1BlockRef references an L1 (RSK) block
type L1BlockRef struct {
	Hash       common.Hash `json:"hash"`
	Number     uint64      `json:"number"`
	ParentHash common.Hash `json:"parentHash"`
	Time       uint64      `json:"timestamp"`
}

func (id L1BlockRef) String() string {
	return fmt.Sprintf("%s:%d", id.Hash.String(), id.Number)
}

func (id L1BlockRef) TerminalString() string {
	return fmt.Sprintf("%s:%d", id.Hash.TerminalString(), id.Number)
}

func (id L1BlockRef) ID() BlockID {
	return BlockID{
		Hash:   id.Hash,
		Number: id.Number,
	}
}

func (id L1BlockRef) ParentID() BlockID {
	n := id.ID().Number
	if n > 0 {
		n -= 1
	}
	return BlockID{
		Hash:   id.ParentHash,
		Number: n,
	}
}

// BlockRef is a Block Ref independent of L1 or L2
type BlockRef = L1BlockRef

func BlockRefFromHeader(h *types.Header) *BlockRef {
	return &BlockRef{
		Hash:       h.Hash(),
		Number:     h.Number.Uint64(),
		ParentHash: h.ParentHash,
		Time:       h.Time,
	}
}

// L2BlockRef references an L2 block with L1 origin info
type L2BlockRef struct {
	Hash           common.Hash `json:"hash"`
	Number         uint64      `json:"number"`
	ParentHash     common.Hash `json:"parentHash"`
	Time           uint64      `json:"timestamp"`
	L1Origin       BlockID     `json:"l1origin"`
	SequenceNumber uint64      `json:"sequenceNumber"`
}

func (id L2BlockRef) String() string {
	return fmt.Sprintf("%s:%d", id.Hash.String(), id.Number)
}

func (id L2BlockRef) TerminalString() string {
	return fmt.Sprintf("%s:%d", id.Hash.TerminalString(), id.Number)
}

func (id L2BlockRef) BlockRef() BlockRef {
	return BlockRef{
		Hash:       id.Hash,
		Number:     id.Number,
		ParentHash: id.ParentHash,
		Time:       id.Time,
	}
}

func (id L2BlockRef) ID() BlockID {
	return BlockID{
		Hash:   id.Hash,
		Number: id.Number,
	}
}

func (id L2BlockRef) ParentID() BlockID {
	n := id.ID().Number
	if n > 0 {
		n -= 1
	}
	return BlockID{
		Hash:   id.ParentHash,
		Number: n,
	}
}

// ChainID represents a chain identifier (up to 256 bits)
type ChainID uint256.Int

var _ slog.LogValuer = ChainID(uint256.Int{})

func ChainIDFromBig(chainID *big.Int) ChainID {
	return ChainID(*uint256.MustFromBig(chainID))
}

func ChainIDFromUInt64(i uint64) ChainID {
	return ChainID(*uint256.NewInt(i))
}

func ChainIDFromString(id string) (ChainID, error) {
	if strings.HasPrefix(id, "0x") {
		return ParseHexChainID(id)
	}
	return ParseDecimalChainID(id)
}

func ChainIDFromBytes32(b [32]byte) ChainID {
	val := new(uint256.Int).SetBytes(b[:])
	return ChainID(*val)
}

func ParseDecimalChainID(chainID string) (ChainID, error) {
	v, err := uint256.FromDecimal(chainID)
	if err != nil {
		return ChainID{}, err
	}
	return ChainID(*v), nil
}

func ParseHexChainID(chainID string) (ChainID, error) {
	v, err := uint256.FromHex(chainID)
	if err != nil {
		return ChainID{}, err
	}
	return ChainID(*v), nil
}

func (id ChainID) LogValue() slog.Value {
	return slog.StringValue(id.String())
}

func (id ChainID) String() string {
	return ((*uint256.Int)(&id)).Dec()
}

func (id ChainID) Bytes32() [32]byte {
	return (*uint256.Int)(&id).Bytes32()
}

func (id ChainID) IsUint64() bool {
	return (*uint256.Int)(&id).IsUint64()
}

func (id ChainID) Uint64() (v uint64, ok bool) {
	return (*uint256.Int)(&id).Uint64(), id.IsUint64()
}

func (id ChainID) ToBig() *big.Int {
	return (*uint256.Int)(&id).ToBig()
}

func (id ChainID) MarshalText() ([]byte, error) {
	return []byte(id.String()), nil
}

func (id *ChainID) UnmarshalText(data []byte) error {
	var x uint256.Int
	err := x.UnmarshalText(data)
	if err != nil {
		return err
	}
	*id = ChainID(x)
	return nil
}

func (id ChainID) Cmp(other ChainID) int {
	return (*uint256.Int)(&id).Cmp((*uint256.Int)(&other))
}

func SortChainID(ids []ChainID) {
	sort.Slice(ids, func(i, j int) bool {
		return ids[i].Cmp(ids[j]) < 0
	})
}

// Bytes types for various sizes
type Bytes65 [65]byte

func (b *Bytes65) UnmarshalJSON(text []byte) error {
	return hexutil.UnmarshalFixedJSON(reflect.TypeOf(b), text, b[:])
}

func (b *Bytes65) UnmarshalText(text []byte) error {
	return hexutil.UnmarshalFixedText("Bytes65", text, b[:])
}

func (b Bytes65) MarshalText() ([]byte, error) {
	return hexutil.Bytes(b[:]).MarshalText()
}

func (b Bytes65) String() string {
	return hexutil.Encode(b[:])
}

type Bytes32 [32]byte

func (b *Bytes32) UnmarshalJSON(text []byte) error {
	return hexutil.UnmarshalFixedJSON(reflect.TypeOf(b), text, b[:])
}

func (b *Bytes32) UnmarshalText(text []byte) error {
	return hexutil.UnmarshalFixedText("Bytes32", text, b[:])
}

func (b Bytes32) MarshalText() ([]byte, error) {
	return hexutil.Bytes(b[:]).MarshalText()
}

func (b Bytes32) String() string {
	return hexutil.Encode(b[:])
}

type Bytes8 [8]byte

func (b *Bytes8) UnmarshalJSON(text []byte) error {
	return hexutil.UnmarshalFixedJSON(reflect.TypeOf(b), text, b[:])
}

func (b *Bytes8) UnmarshalText(text []byte) error {
	return hexutil.UnmarshalFixedText("Bytes8", text, b[:])
}

func (b Bytes8) MarshalText() ([]byte, error) {
	return hexutil.Bytes(b[:]).MarshalText()
}

func (b Bytes8) String() string {
	return hexutil.Encode(b[:])
}

type Bytes256 [256]byte

func (b *Bytes256) UnmarshalJSON(text []byte) error {
	return hexutil.UnmarshalFixedJSON(reflect.TypeOf(b), text, b[:])
}

func (b *Bytes256) UnmarshalText(text []byte) error {
	return hexutil.UnmarshalFixedText("Bytes256", text, b[:])
}

func (b Bytes256) MarshalText() ([]byte, error) {
	return hexutil.Bytes(b[:]).MarshalText()
}

func (b Bytes256) String() string {
	return hexutil.Encode(b[:])
}

type Uint64Quantity = hexutil.Uint64
type Uint256Quantity = hexutil.U256
type Data = hexutil.Bytes

type BytesMax32 []byte

func (b *BytesMax32) UnmarshalJSON(text []byte) error {
	if len(text) > 64+2+2 {
		return fmt.Errorf("input too long, expected at most 32 hex-encoded, 0x-prefixed, bytes: %x", text)
	}
	return (*hexutil.Bytes)(b).UnmarshalJSON(text)
}

func (b *BytesMax32) UnmarshalText(text []byte) error {
	if len(text) > 64+2 {
		return fmt.Errorf("input too long, expected at most 32 hex-encoded, 0x-prefixed, bytes: %x", text)
	}
	return (*hexutil.Bytes)(b).UnmarshalText(text)
}

func (b BytesMax32) MarshalText() ([]byte, error) {
	return (hexutil.Bytes)(b).MarshalText()
}

func (b BytesMax32) String() string {
	return hexutil.Encode(b)
}

// BlockInfo interface for RSK block information
// RSK-specific: No BlobBaseFee, ExcessBlobGas, BlobGasUsed, WithdrawalsRoot, ParentBeaconRoot
type BlockInfo interface {
	Hash() common.Hash
	ParentHash() common.Hash
	Coinbase() common.Address
	Root() common.Hash // state-root
	NumberU64() uint64
	Time() uint64
	MixDigest() common.Hash
	BaseFee() *big.Int // In RSK, this is minimumGasPrice
	ReceiptHash() common.Hash
	GasUsed() uint64
	GasLimit() uint64

	// RSK-specific: these return nil as RSK doesn't support blobs or withdrawals
	BlobBaseFee(chainConfig *params.ChainConfig) *big.Int
	ExcessBlobGas() *uint64
	BlobGasUsed() *uint64
	ParentBeaconRoot() *common.Hash
	WithdrawalsRoot() *common.Hash

	// HeaderRLP returns the RLP of the block header
	HeaderRLP() ([]byte, error)
	Header() *types.Header
}

func InfoToL1BlockRef(info BlockInfo) L1BlockRef {
	return L1BlockRef{
		Hash:       info.Hash(),
		Number:     info.NumberU64(),
		ParentHash: info.ParentHash(),
		Time:       info.Time(),
	}
}

type NumberAndHash interface {
	Hash() common.Hash
	NumberU64() uint64
}

func ToBlockID(b NumberAndHash) BlockID {
	return BlockID{
		Hash:   b.Hash(),
		Number: b.NumberU64(),
	}
}

// rskBlockInfo implements BlockInfo for RSK blocks
type rskBlockInfo struct {
	hash   common.Hash
	header *types.Header
}

var _ BlockInfo = (*rskBlockInfo)(nil)

func (h *rskBlockInfo) Hash() common.Hash {
	return h.hash
}

func (h *rskBlockInfo) ParentHash() common.Hash {
	return h.header.ParentHash
}

func (h *rskBlockInfo) Coinbase() common.Address {
	return h.header.Coinbase
}

func (h *rskBlockInfo) Root() common.Hash {
	return h.header.Root
}

func (h *rskBlockInfo) NumberU64() uint64 {
	return h.header.Number.Uint64()
}

func (h *rskBlockInfo) Time() uint64 {
	return h.header.Time
}

func (h *rskBlockInfo) MixDigest() common.Hash {
	return h.header.MixDigest
}

// BaseFee returns minimumGasPrice for RSK (mapped to header.BaseFee)
func (h *rskBlockInfo) BaseFee() *big.Int {
	return h.header.BaseFee
}

// BlobBaseFee returns nil - RSK doesn't support blobs
func (h *rskBlockInfo) BlobBaseFee(chainConfig *params.ChainConfig) *big.Int {
	return nil
}

// ExcessBlobGas returns nil - RSK doesn't support blobs
func (h *rskBlockInfo) ExcessBlobGas() *uint64 {
	return nil
}

func (h *rskBlockInfo) ReceiptHash() common.Hash {
	return h.header.ReceiptHash
}

func (h *rskBlockInfo) GasUsed() uint64 {
	return h.header.GasUsed
}

// BlobGasUsed returns nil - RSK doesn't support blobs
func (h *rskBlockInfo) BlobGasUsed() *uint64 {
	return nil
}

func (h *rskBlockInfo) GasLimit() uint64 {
	return h.header.GasLimit
}

// ParentBeaconRoot returns nil - RSK doesn't have beacon chain
func (h *rskBlockInfo) ParentBeaconRoot() *common.Hash {
	return nil
}

func (h *rskBlockInfo) HeaderRLP() ([]byte, error) {
	return rlp.EncodeToBytes(h.header)
}

func (h *rskBlockInfo) Header() *types.Header {
	return h.header
}

// WithdrawalsRoot returns nil - RSK doesn't support withdrawals
func (h *rskBlockInfo) WithdrawalsRoot() *common.Hash {
	return nil
}

func (h *rskBlockInfo) MarshalJSON() ([]byte, error) {
	return h.header.MarshalJSON()
}

func (h *rskBlockInfo) UnmarshalJSON(input []byte) error {
	return h.header.UnmarshalJSON(input)
}

// HeaderBlockInfo returns h as a BlockInfo implementation for RSK
func HeaderBlockInfo(h *types.Header) BlockInfo {
	return &rskBlockInfo{hash: h.Hash(), header: h}
}

// HeaderBlockInfoTrusted returns a BlockInfo with trusted pre-cached block-hash
func HeaderBlockInfoTrusted(hash common.Hash, h *types.Header) BlockInfo {
	return &rskBlockInfo{hash: hash, header: h}
}

// BlockToInfo converts a types.Block to BlockInfo
func BlockToInfo(b *types.Block) BlockInfo {
	return &rskBlockInfo{hash: b.Hash(), header: b.Header()}
}

// ExecutionPayload represents an RSK execution payload
// RSK-specific: No blob fields, no withdrawals
type ExecutionPayload struct {
	ParentHash    common.Hash     `json:"parentHash"`
	FeeRecipient  common.Address  `json:"feeRecipient"`
	StateRoot     Bytes32         `json:"stateRoot"`
	ReceiptsRoot  Bytes32         `json:"receiptsRoot"`
	LogsBloom     Bytes256        `json:"logsBloom"`
	PrevRandao    Bytes32         `json:"prevRandao"`
	BlockNumber   Uint64Quantity  `json:"blockNumber"`
	GasLimit      Uint64Quantity  `json:"gasLimit"`
	GasUsed       Uint64Quantity  `json:"gasUsed"`
	Timestamp     Uint64Quantity  `json:"timestamp"`
	ExtraData     BytesMax32      `json:"extraData"`
	BaseFeePerGas Uint256Quantity `json:"baseFeePerGas"` // minimumGasPrice in RSK
	BlockHash     common.Hash     `json:"blockHash"`
	Transactions  []Data          `json:"transactions"`

	// RSK-specific field
	MinimumGasPrice *Uint256Quantity `json:"minimumGasPrice,omitempty"`
}

func (p *ExecutionPayload) ID() BlockID {
	return BlockID{Hash: p.BlockHash, Number: uint64(p.BlockNumber)}
}

func (p *ExecutionPayload) String() string {
	return fmt.Sprintf("payload(%s)", p.ID())
}

func (p *ExecutionPayload) ParentID() BlockID {
	n := uint64(p.BlockNumber)
	if n > 0 {
		n -= 1
	}
	return BlockID{Hash: p.ParentHash, Number: n}
}

func (p *ExecutionPayload) BlockRef() BlockRef {
	return BlockRef{
		Hash:       p.BlockHash,
		Number:     uint64(p.BlockNumber),
		ParentHash: p.ParentHash,
		Time:       uint64(p.Timestamp),
	}
}

// CheckEqual compares two execution payloads
func (p *ExecutionPayload) CheckEqual(o *ExecutionPayload) error {
	if p == nil || o == nil {
		if p == o {
			return nil
		}
		return fmt.Errorf("one of the payloads is nil: p=%v, o=%v", p, o)
	}
	if p.ParentHash != o.ParentHash {
		return fmt.Errorf("ParentHash mismatch: %v != %v", p.ParentHash, o.ParentHash)
	}
	if p.FeeRecipient != o.FeeRecipient {
		return fmt.Errorf("FeeRecipient mismatch: %v != %v", p.FeeRecipient, o.FeeRecipient)
	}
	if p.StateRoot != o.StateRoot {
		return fmt.Errorf("StateRoot mismatch: %v != %v", p.StateRoot, o.StateRoot)
	}
	if p.ReceiptsRoot != o.ReceiptsRoot {
		return fmt.Errorf("ReceiptsRoot mismatch: %v != %v", p.ReceiptsRoot, o.ReceiptsRoot)
	}
	if p.LogsBloom != o.LogsBloom {
		return fmt.Errorf("LogsBloom mismatch")
	}
	if p.PrevRandao != o.PrevRandao {
		return fmt.Errorf("PrevRandao mismatch: %v != %v", p.PrevRandao, o.PrevRandao)
	}
	if p.BlockNumber != o.BlockNumber {
		return fmt.Errorf("BlockNumber mismatch: %v != %v", p.BlockNumber, o.BlockNumber)
	}
	if p.GasLimit != o.GasLimit {
		return fmt.Errorf("GasLimit mismatch: %v != %v", p.GasLimit, o.GasLimit)
	}
	if p.GasUsed != o.GasUsed {
		return fmt.Errorf("GasUsed mismatch: %v != %v", p.GasUsed, o.GasUsed)
	}
	if p.Timestamp != o.Timestamp {
		return fmt.Errorf("timestamp mismatch: %v != %v", p.Timestamp, o.Timestamp)
	}
	if p.BaseFeePerGas != o.BaseFeePerGas {
		return fmt.Errorf("BaseFeePerGas mismatch: %v != %v", p.BaseFeePerGas, o.BaseFeePerGas)
	}
	if p.BlockHash != o.BlockHash {
		return fmt.Errorf("BlockHash mismatch: %v != %v", p.BlockHash, o.BlockHash)
	}
	if !bytes.Equal(p.ExtraData, o.ExtraData) {
		return fmt.Errorf("ExtraData mismatch")
	}
	if len(p.Transactions) != len(o.Transactions) {
		return fmt.Errorf("transactions length mismatch: %d != %d", len(p.Transactions), len(o.Transactions))
	}
	for i := range p.Transactions {
		if !bytes.Equal(p.Transactions[i], o.Transactions[i]) {
			return fmt.Errorf("transaction[%d] mismatch", i)
		}
	}
	return nil
}

// ExecutionPayloadEnvelope wraps an execution payload
type ExecutionPayloadEnvelope struct {
	ExecutionPayload *ExecutionPayload `json:"executionPayload"`
}

func (env *ExecutionPayloadEnvelope) ID() BlockID {
	return env.ExecutionPayload.ID()
}

func (env *ExecutionPayloadEnvelope) String() string {
	return fmt.Sprintf("envelope(%s)", env.ID())
}

// CheckBlockHash recomputes the block hash for RSK and returns if it matches
func (env *ExecutionPayloadEnvelope) CheckBlockHash(rskConfig rskblocks.BlockHashConfig) (actual common.Hash, ok bool) {
	payload := env.ExecutionPayload

	// Build RSK block header input for hash computation
	input := &rskblocks.BlockHeaderInput{
		ParentHash:      payload.ParentHash,
		UnclesHash:      types.EmptyUncleHash, // RSK doesn't have uncles in OP context
		Coinbase:        payload.FeeRecipient,
		StateRoot:       common.Hash(payload.StateRoot),
		TxTrieRoot:      common.Hash{}, // Would need to compute from transactions
		ReceiptTrieRoot: common.Hash(payload.ReceiptsRoot),
		LogsBloom:       [256]byte(payload.LogsBloom),
		Difficulty:      big.NewInt(0), // PoS
		Number:          big.NewInt(int64(payload.BlockNumber)),
		GasLimit:        big.NewInt(int64(payload.GasLimit)),
		GasUsed:         big.NewInt(int64(payload.GasUsed)),
		Timestamp:       big.NewInt(int64(payload.Timestamp)),
		ExtraData:       payload.ExtraData,
		PaidFees:        big.NewInt(0),
		MinimumGasPrice: (*uint256.Int)(&payload.BaseFeePerGas).ToBig(),
	}

	blockHash := rskblocks.ComputeBlockHash(input, rskConfig)
	return blockHash, blockHash == payload.BlockHash
}

// BlockAsPayload converts an RSK block to an ExecutionPayload
func BlockAsPayload(bl *types.Block) (*ExecutionPayload, error) {
	baseFee, overflow := uint256.FromBig(bl.BaseFee())
	if overflow {
		return nil, fmt.Errorf("invalid base fee in block: %s", bl.BaseFee())
	}
	opaqueTxs := make([]Data, len(bl.Transactions()))
	for i, tx := range bl.Transactions() {
		otx, err := tx.MarshalBinary()
		if err != nil {
			return nil, fmt.Errorf("tx %d failed to marshal: %w", i, err)
		}
		opaqueTxs[i] = otx
	}
	if baseFee == nil {
		return nil, fmt.Errorf("base fee was nil")
	}

	payload := &ExecutionPayload{
		ParentHash:    bl.ParentHash(),
		FeeRecipient:  bl.Coinbase(),
		StateRoot:     Bytes32(bl.Root()),
		ReceiptsRoot:  Bytes32(bl.ReceiptHash()),
		LogsBloom:     Bytes256(bl.Bloom()),
		PrevRandao:    Bytes32(bl.MixDigest()),
		BlockNumber:   Uint64Quantity(bl.NumberU64()),
		GasLimit:      Uint64Quantity(bl.GasLimit()),
		GasUsed:       Uint64Quantity(bl.GasUsed()),
		Timestamp:     Uint64Quantity(bl.Time()),
		ExtraData:     bl.Extra(),
		BaseFeePerGas: Uint256Quantity(*baseFee),
		BlockHash:     bl.Hash(),
		Transactions:  opaqueTxs,
	}

	return payload, nil
}

func BlockAsPayloadEnv(bl *types.Block) (*ExecutionPayloadEnvelope, error) {
	payload, err := BlockAsPayload(bl)
	if err != nil {
		return nil, err
	}
	return &ExecutionPayloadEnvelope{
		ExecutionPayload: payload,
	}, nil
}

// SystemConfig represents the rollup system configuration for RSK
type SystemConfig struct {
	BatcherAddr       common.Address `json:"batcherAddr"`
	Overhead          Bytes32        `json:"overhead"`
	Scalar            Bytes32        `json:"scalar"`
	GasLimit          uint64         `json:"gasLimit"`
	EIP1559Params     Bytes8         `json:"eip1559Params"`
	OperatorFeeParams Bytes32        `json:"operatorFeeParams"`
	MinBaseFee        uint64         `json:"minBaseFee"`
}

// EcotoneScalars for fee calculation
type EcotoneScalars struct {
	BlobBaseFeeScalar uint32
	BaseFeeScalar     uint32
}

const (
	L1ScalarBedrock = byte(0)
	L1ScalarEcotone = byte(1)
)

func (sysCfg *SystemConfig) EcotoneScalars() (EcotoneScalars, error) {
	return DecodeScalar(sysCfg.Scalar)
}

func DecodeScalar(scalar [32]byte) (EcotoneScalars, error) {
	switch scalar[0] {
	case L1ScalarBedrock:
		return EcotoneScalars{
			BlobBaseFeeScalar: 0,
			BaseFeeScalar:     binary.BigEndian.Uint32(scalar[28:32]),
		}, nil
	case L1ScalarEcotone:
		return EcotoneScalars{
			BlobBaseFeeScalar: binary.BigEndian.Uint32(scalar[24:28]),
			BaseFeeScalar:     binary.BigEndian.Uint32(scalar[28:32]),
		}, nil
	default:
		return EcotoneScalars{}, fmt.Errorf("unexpected system config scalar: %x", scalar)
	}
}

func EncodeScalar(scalars EcotoneScalars) (scalar [32]byte) {
	scalar[0] = L1ScalarEcotone
	binary.BigEndian.PutUint32(scalar[24:28], scalars.BlobBaseFeeScalar)
	binary.BigEndian.PutUint32(scalar[28:32], scalars.BaseFeeScalar)
	return scalar
}

func (sysCfg SystemConfig) MarshalJSON() ([]byte, error) {
	type sysCfgMarshaling SystemConfig
	return json.Marshal(sysCfgMarshaling(sysCfg))
}

// OperatorFeeParams for fee calculation
type OperatorFeeParams struct {
	Scalar   uint32
	Constant uint64
}

func (sysCfg *SystemConfig) OperatorFee() OperatorFeeParams {
	return DecodeOperatorFeeParams(sysCfg.OperatorFeeParams)
}

func DecodeOperatorFeeParams(scalar [32]byte) OperatorFeeParams {
	return OperatorFeeParams{
		Scalar:   binary.BigEndian.Uint32(scalar[20:24]),
		Constant: binary.BigEndian.Uint64(scalar[24:32]),
	}
}

func EncodeOperatorFeeParams(params OperatorFeeParams) (scalar [32]byte) {
	binary.BigEndian.PutUint32(scalar[20:24], params.Scalar)
	binary.BigEndian.PutUint64(scalar[24:32], params.Constant)
	return scalar
}

// PayloadAttributes for RSK - no withdrawals, no beacon root
type PayloadAttributes struct {
	Timestamp             Uint64Quantity  `json:"timestamp"`
	PrevRandao            Bytes32         `json:"prevRandao"`
	SuggestedFeeRecipient common.Address  `json:"suggestedFeeRecipient"`
	Transactions          []Data          `json:"transactions,omitempty"`
	NoTxPool              bool            `json:"noTxPool,omitempty"`
	GasLimit              *Uint64Quantity `json:"gasLimit,omitempty"`
	EIP1559Params         *Bytes8         `json:"eip1559Params,omitempty"`
	MinBaseFee            *uint64         `json:"minBaseFee,omitempty"`
}

// IsDepositsOnly returns whether all transactions are deposit type
func (a *PayloadAttributes) IsDepositsOnly() bool {
	for _, tx := range a.Transactions {
		if len(tx) == 0 || tx[0] != types.DepositTxType {
			return false
		}
	}
	return true
}

// WithDepositsOnly returns a clone with only deposit transactions
func (a *PayloadAttributes) WithDepositsOnly() *PayloadAttributes {
	clone := *a
	depositTxs := make([]Data, 0, len(a.Transactions))
	for _, tx := range a.Transactions {
		if len(tx) > 0 && tx[0] == types.DepositTxType {
			depositTxs = append(depositTxs, tx)
		}
	}
	clone.Transactions = depositTxs
	return &clone
}

// Execution status types
type ExecutePayloadStatus string

const (
	ExecutionValid             ExecutePayloadStatus = "VALID"
	ExecutionInvalid           ExecutePayloadStatus = "INVALID"
	ExecutionSyncing           ExecutePayloadStatus = "SYNCING"
	ExecutionAccepted          ExecutePayloadStatus = "ACCEPTED"
	ExecutionInvalidBlockHash  ExecutePayloadStatus = "INVALID_BLOCK_HASH"
	ExecutionInvalidTerminalBlock ExecutePayloadStatus = "INVALID_TERMINAL_BLOCK"
)

type PayloadStatusV1 struct {
	Status          ExecutePayloadStatus `json:"status"`
	LatestValidHash *common.Hash         `json:"latestValidHash,omitempty"`
	ValidationError *string              `json:"validationError,omitempty"`
}

type ForkchoiceState struct {
	HeadBlockHash      common.Hash `json:"headBlockHash"`
	SafeBlockHash      common.Hash `json:"safeBlockHash"`
	FinalizedBlockHash common.Hash `json:"finalizedBlockHash"`
}

type ForkchoiceUpdatedResult struct {
	PayloadStatus PayloadStatusV1 `json:"payloadStatus"`
	PayloadID     *[8]byte        `json:"payloadId"`
}
