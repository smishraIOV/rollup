package main

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
)

type rpcTx struct {
	Hash             string  `json:"hash"`
	Nonce            string  `json:"nonce"`
	GasPrice         string  `json:"gasPrice"`
	Gas              string  `json:"gas"`
	To               *string `json:"to"`
	Value            string  `json:"value"`
	Input            string  `json:"input"`
	V                string  `json:"v"`
	R                string  `json:"r"`
	S                string  `json:"s"`
	Type             string  `json:"type"`
	TransactionIndex string  `json:"transactionIndex"`
}

type legacyTxFields struct {
	Nonce    *big.Int
	GasPrice *big.Int
	Gas      *big.Int
	To       *common.Address
	Value    *big.Int
	Input    []byte
	V        *big.Int
	R        *big.Int
	S        *big.Int
}

const (
	bridgeAddress     = "0x0000000000000000000000000000000001000006"
	remascAddress     = "0x0000000000000000000000000000000001000008"
	hdWalletUtilsAddr = "0x0000000000000000000000000000000001000009"
	blockHeaderAddr   = "0x0000000000000000000000000000000001000010"
	environmentAddr   = "0x0000000000000000000000000000000001000011"
	ecRecoverAddr     = "0x0000000000000000000000000000000000000001"
	sha256Addr        = "0x0000000000000000000000000000000000000002"
	ripemd160Addr     = "0x0000000000000000000000000000000000000003"
	identityAddr      = "0x0000000000000000000000000000000000000004"
	modExpAddr        = "0x0000000000000000000000000000000000000005"
	altBn128AddAddr   = "0x0000000000000000000000000000000000000006"
	altBn128MulAddr   = "0x0000000000000000000000000000000000000007"
	altBn128PairAddr  = "0x0000000000000000000000000000000000000008"
	blake2fAddr       = "0x0000000000000000000000000000000000000009"
)

var bridgeMethodSelectors = map[string]string{
	"0xc5a99990": "updateCollections",
}

var precompileTypeLabels = map[string]string{
	strings.ToLower(bridgeAddress):     "bridge",
	strings.ToLower(remascAddress):     "remasc",
	strings.ToLower(hdWalletUtilsAddr): "hdWalletUtils",
	strings.ToLower(blockHeaderAddr):   "blockHeader",
	strings.ToLower(environmentAddr):   "environment",
	strings.ToLower(ecRecoverAddr):     "ecrecover",
	strings.ToLower(sha256Addr):        "sha256",
	strings.ToLower(ripemd160Addr):     "ripemd160",
	strings.ToLower(identityAddr):      "identity",
	strings.ToLower(modExpAddr):        "modexp",
	strings.ToLower(altBn128AddAddr):   "altbn128Add",
	strings.ToLower(altBn128MulAddr):   "altbn128Mul",
	strings.ToLower(altBn128PairAddr):  "altbn128Pairing",
	strings.ToLower(blake2fAddr):       "blake2f",
}

func encodeLegacyTx(tx rpcTx) ([]byte, error) {
	if tx.Type != "" && tx.Type != "0x0" {
		return nil, fmt.Errorf("unsupported tx type %q (hash %s)", tx.Type, tx.Hash)
	}
	return encodeRskjLegacyTx(tx)
}

func txTypeLabel(tx rpcTx) string {
	if tx.To == nil {
		return "contract creation"
	}
	if label, ok := precompileTypeLabels[strings.ToLower(*tx.To)]; ok {
		return label
	}
	if tx.Input == "" || tx.Input == "0x" {
		if mustHexToBig(tx.Value).Sign() > 0 {
			return "transfer"
		}
		return "contract call"
	}
	return "contract call"
}

func txMethodLabel(tx rpcTx) string {
	if isRemascTx(tx) {
		return "processMinersFees"
	}
	if tx.To != nil && strings.EqualFold(*tx.To, bridgeAddress) && len(tx.Input) >= 10 {
		selector := strings.ToLower(tx.Input[:10])
		if name, ok := bridgeMethodSelectors[selector]; ok {
			return name
		}
	}
	if tx.Input == "" || tx.Input == "0x" {
		return "-"
	}
	if len(tx.Input) >= 10 {
		return tx.Input[:10]
	}
	return tx.Input
}

func isRemascTx(tx rpcTx) bool {
	return tx.To != nil && strings.EqualFold(*tx.To, remascAddress)
}

// RSKJ-compatible legacy tx encoding (Transaction.rlpEncode + RLP.encode*).
func encodeRskjLegacyTx(tx rpcTx) ([]byte, error) {
	nonceBytes := quantityToBytes(tx.Nonce)
	if len(nonceBytes) == 1 && nonceBytes[0] == 0 {
		nonceBytes = nil
	}
	nonceEnc := rlpEncodeElement(nonceBytes)

	gasPriceEnc := rlpEncodeCoinNonNullZero(mustHexToBig(tx.GasPrice))
	gasLimitBytes := quantityToBytes(tx.Gas)
	if isRemascTx(tx) && len(gasLimitBytes) == 0 {
		gasLimitBytes = []byte{0}
	}
	gasLimitEnc := rlpEncodeElement(gasLimitBytes)
	toEnc := rlpEncodeRskAddress(tx.To)
	valueEnc := rlpEncodeCoinNullZero(mustHexToBig(tx.Value))
	dataEnc := rlpEncodeElement(mustHexToBytes(tx.Input))

	var vEnc, rEnc, sEnc []byte
	if isRemascTx(tx) {
		// Remasc txs have empty signature fields in RSKJ.
		vEnc = rlpEncodeElement(nil)
		rEnc = rlpEncodeElement(nil)
		sEnc = rlpEncodeElement(nil)
	} else {
		vEnc = rlpEncodeByte(byte(mustHexToBig(tx.V).Uint64()))
		rEnc = rlpEncodeElement(trimLeadingZeros(mustHexToBytes(tx.R)))
		sEnc = rlpEncodeElement(trimLeadingZeros(mustHexToBytes(tx.S)))
	}

	return rlpEncodeList(nonceEnc, gasPriceEnc, gasLimitEnc, toEnc, valueEnc, dataEnc, vEnc, rEnc, sEnc), nil
}

func rlpEncodeRskAddress(to *string) []byte {
	if to == nil || isZeroAddress(*to) {
		return rlpEncodeElement(nil)
	}
	addr := common.HexToAddress(*to)
	return rlpEncodeElement(addr.Bytes())
}

func rlpEncodeCoinNonNullZero(value *big.Int) []byte {
	if value == nil {
		return rlpEncodeElement(nil)
	}
	if value.Sign() == 0 {
		return []byte{0}
	}
	return rlpEncodeElement(trimLeadingZeros(value.Bytes()))
}

func rlpEncodeCoinNullZero(value *big.Int) []byte {
	if value == nil || value.Sign() == 0 {
		return rlpEncodeByte(0)
	}
	return rlpEncodeCoinNonNullZero(value)
}

func rlpEncodeElement(data []byte) []byte {
	if len(data) == 0 {
		return []byte{0x80}
	}
	if len(data) == 1 && data[0] == 0 {
		return []byte{0x00}
	}
	if len(data) == 1 && data[0] < 0x80 {
		return []byte{data[0]}
	}
	if len(data) < 56 {
		return append([]byte{0x80 + byte(len(data))}, data...)
	}
	lenBytes := lengthToBytes(len(data))
	prefix := 0xB7 + byte(len(lenBytes))
	out := append([]byte{prefix}, lenBytes...)
	return append(out, data...)
}

func rlpEncodeList(elements ...[]byte) []byte {
	totalLen := 0
	for _, el := range elements {
		totalLen += len(el)
	}
	payload := make([]byte, 0, totalLen)
	for _, el := range elements {
		payload = append(payload, el...)
	}
	if totalLen < 56 {
		return append([]byte{0xC0 + byte(totalLen)}, payload...)
	}
	lenBytes := lengthToBytes(totalLen)
	prefix := 0xF7 + byte(len(lenBytes))
	out := append([]byte{prefix}, lenBytes...)
	return append(out, payload...)
}

func lengthToBytes(length int) []byte {
	if length == 0 {
		return []byte{0}
	}
	var tmp [8]byte
	n := 0
	for length > 0 {
		tmp[7-n] = byte(length & 0xFF)
		length >>= 8
		n++
	}
	return tmp[8-n:]
}

func quantityToBytes(s string) []byte {
	if s == "" || s == "0x" || s == "0x0" {
		return nil
	}
	return trimLeadingZeros(mustHexToBytes(s))
}

func trimLeadingZeros(data []byte) []byte {
	i := 0
	for i < len(data) && data[i] == 0 {
		i++
	}
	return data[i:]
}

func isZeroAddress(addr string) bool {
	return strings.EqualFold(addr, "0x0000000000000000000000000000000000000000")
}

func mustHexToBig(s string) *big.Int {
	if s == "" || s == "0x" || s == "0x0" {
		return big.NewInt(0)
	}
	bi := new(big.Int)
	bi.SetString(strings.TrimPrefix(s, "0x"), 16)
	return bi
}

func mustHexToBytes(s string) []byte {
	if s == "" || s == "0x" || s == "0x0" {
		return []byte{}
	}
	b, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	if err != nil {
		panic(fmt.Sprintf("hex decode %q: %v", s, err))
	}
	return b
}

func mustHexToAddressPtr(s *string) *common.Address {
	if s == nil || *s == "" || *s == "0x" {
		return nil
	}
	addr := common.HexToAddress(*s)
	return &addr
}

// RLP.encodeInt from RSKJ (org.ethereum.util.RLP.encodeInt)
func rlpEncodeInt(v int) []byte {
	if (v & 0xFF) == v {
		return rlpEncodeByte(byte(v))
	}
	if (v & 0xFFFF) == v {
		return rlpEncodeShort(uint16(v))
	}
	if (v & 0xFFFFFF) == v {
		return []byte{0x80 + 3, byte(v >> 16), byte(v >> 8), byte(v)}
	}
	return []byte{0x80 + 4, byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
}

func rlpEncodeShort(v uint16) []byte {
	if (v & 0xFF) == v {
		return rlpEncodeByte(byte(v))
	}
	return []byte{0x80 + 2, byte(v >> 8), byte(v)}
}

func rlpEncodeByte(b byte) []byte {
	if b == 0 {
		return []byte{0x80}
	}
	if b <= 0x7f {
		return []byte{b}
	}
	return []byte{0x80 + 1, b}
}
