package main

import (
	"bytes"
	"encoding/binary"

	"github.com/ethereum/go-ethereum/crypto"
)

const maxEmbeddedNodeSize = 44

func keccak256(data []byte) []byte {
	return crypto.Keccak256(data)
}

// RSKJ empty hash is keccak256(RLP.encodeElement(empty)) == keccak256(0x80).
var emptyTrieHash = keccak256([]byte{0x80})

// ---- RSKJ binary trie (co.rsk.trie.Trie) ----

type trieNode struct {
	sharedPath trieKeySlice
	value      []byte
	left       *trieNode
	right      *trieNode
}

func newEmptyTrieNode() *trieNode {
	return &trieNode{sharedPath: newTrieKeySlice(nil)}
}

func (n *trieNode) isEmptyTrie() bool {
	return n == nil || (len(n.value) == 0 && n.left == nil && n.right == nil)
}

func (n *trieNode) isTerminal() bool {
	return n.left == nil && n.right == nil
}

func (n *trieNode) valueLength() int {
	if n.value == nil {
		return 0
	}
	return len(n.value)
}

func (n *trieNode) hasLongValue() bool {
	return n.valueLength() > 32
}

func (n *trieNode) valueHash() []byte {
	if n.valueLength() == 0 {
		return nil
	}
	return keccak256(n.value)
}

func (n *trieNode) put(key trieKeySlice, value []byte, recursiveDelete bool) *trieNode {
	if value != nil && len(value) == 0 {
		value = nil
	}
	if n == nil {
		n = newEmptyTrieNode()
	}
	return n.internalPut(key, value, recursiveDelete)
}

func (n *trieNode) internalPut(key trieKeySlice, value []byte, recursiveDelete bool) *trieNode {
	common := key.commonPath(n.sharedPath)
	if common.length() < n.sharedPath.length() {
		if value == nil {
			return n
		}
		return n.split(common).put(key, value, recursiveDelete)
	}

	if n.sharedPath.length() >= key.length() {
		if recursiveDelete {
			return &trieNode{sharedPath: n.sharedPath}
		}
		if n.isEmptyTrie() && value == nil {
			return nil
		}
		return &trieNode{
			sharedPath: n.sharedPath,
			value:      cloneBytes(value),
			left:       n.left,
			right:      n.right,
		}
	}

	if n.isEmptyTrie() {
		return &trieNode{sharedPath: key, value: cloneBytes(value)}
	}

	pos := key.get(n.sharedPath.length())
	var child *trieNode
	if pos == 0 {
		child = n.left
	} else {
		child = n.right
	}
	if child == nil {
		child = newEmptyTrieNode()
	}

	subKey := key.slice(n.sharedPath.length()+1, key.length())
	newChild := child.put(subKey, value, recursiveDelete)

	if newChild == child {
		return n
	}

	var newLeft, newRight *trieNode
	if pos == 0 {
		newLeft = newChild
		newRight = n.right
	} else {
		newLeft = n.left
		newRight = newChild
	}

	if value == nil && newLeft == nil && newRight == nil {
		return nil
	}

	return &trieNode{
		sharedPath: n.sharedPath,
		value:      n.value,
		left:       newLeft,
		right:      newRight,
	}
}

func (n *trieNode) split(common trieKeySlice) *trieNode {
	commonLen := common.length()
	childShared := n.sharedPath.slice(commonLen+1, n.sharedPath.length())
	child := &trieNode{
		sharedPath: childShared,
		value:      n.value,
		left:       n.left,
		right:      n.right,
	}

	pos := n.sharedPath.get(commonLen)
	var left, right *trieNode
	if pos == 0 {
		left = child
	} else {
		right = child
	}

	return &trieNode{
		sharedPath: common,
		value:      nil,
		left:       left,
		right:      right,
	}
}

func (n *trieNode) isEmbeddable() bool {
	return n.isTerminal() && n.messageLength() <= maxEmbeddedNodeSize
}

func (n *trieNode) messageLength() int {
	return len(n.toMessage())
}

func (n *trieNode) referenceSize() uint64 {
	var external uint64
	if n.hasLongValue() {
		external = uint64(n.valueLength())
	}
	return n.childrenSize() + external + uint64(n.messageLength())
}

func (n *trieNode) childrenSize() uint64 {
	if n.isTerminal() {
		return 0
	}
	var leftSize, rightSize uint64
	if n.left != nil {
		leftSize = n.left.referenceSize()
	}
	if n.right != nil {
		rightSize = n.right.referenceSize()
	}
	return leftSize + rightSize
}

// RSKIP-107 serialization (Trie.internalToMessage)
func (n *trieNode) toMessage() []byte {
	var buf bytes.Buffer

	flags := byte(0b01000000)
	if n.hasLongValue() {
		flags |= 0b00100000
	}
	if n.sharedPath.length() > 0 {
		flags |= 0b00010000
	}
	if n.left != nil {
		flags |= 0b00001000
		if n.left.isEmbeddable() {
			flags |= 0b00000010
		}
	}
	if n.right != nil {
		flags |= 0b00000100
		if n.right.isEmbeddable() {
			flags |= 0b00000001
		}
	}

	buf.WriteByte(flags)

	if serialized := serializeSharedPath(n.sharedPath); serialized != nil {
		buf.Write(serialized)
	}

	serializeChild(&buf, n.left)
	serializeChild(&buf, n.right)

	if !n.isTerminal() {
		buf.Write(encodeVarInt(n.childrenSize()))
	}

	if n.hasLongValue() {
		buf.Write(n.valueHash())
		buf.Write(encodeUint24(n.valueLength()))
	} else if n.valueLength() > 0 {
		buf.Write(n.value)
	}

	return buf.Bytes()
}

func serializeChild(buf *bytes.Buffer, child *trieNode) {
	if child == nil {
		return
	}
	if child.isEmbeddable() {
		serialized := child.toMessage()
		buf.WriteByte(byte(len(serialized)))
		buf.Write(serialized)
		return
	}
	buf.Write(child.hash())
}

func encodeUint24(v int) []byte {
	return []byte{byte(v >> 16), byte(v >> 8), byte(v)}
}

// Orchid (pre-RSKIP107) serialization (Trie.toMessageOrchid(false))
func (n *trieNode) toMessageOrchid() []byte {
	const arity = 2
	var buf bytes.Buffer

	buf.WriteByte(byte(arity))

	flags := byte(0)
	if n.hasLongValue() {
		flags |= 2
	}
	buf.WriteByte(flags)

	bits := byte(0)
	if n.left != nil {
		bits |= 0b01
	}
	if n.right != nil {
		bits |= 0b10
	}
	buf.Write([]byte{0x00, bits}) // uint16 big-endian

	lshared := n.sharedPath.length()
	buf.Write([]byte{byte(lshared >> 8), byte(lshared)})

	if lshared > 0 {
		buf.Write(n.sharedPath.encode())
	}

	if n.left != nil {
		buf.Write(n.left.hashOrchid())
	}
	if n.right != nil {
		buf.Write(n.right.hashOrchid())
	}
	if n.valueLength() > 0 {
		if n.hasLongValue() {
			buf.Write(n.valueHash())
		} else {
			buf.Write(n.value)
		}
	}

	return buf.Bytes()
}

func (n *trieNode) hash() []byte {
	if n.isEmptyTrie() {
		return emptyTrieHash
	}
	return keccak256(n.toMessage())
}

func (n *trieNode) hashOrchid() []byte {
	if n.isEmptyTrie() {
		return emptyTrieHash
	}
	return keccak256(n.toMessageOrchid())
}

// ---- trie key slice helpers ----

type trieKeySlice struct {
	expandedKey []byte
	offset      int
	limit       int
}

func newTrieKeySlice(expanded []byte) trieKeySlice {
	return trieKeySlice{expandedKey: expanded, offset: 0, limit: len(expanded)}
}

func (t trieKeySlice) length() int {
	return t.limit - t.offset
}

func (t trieKeySlice) get(i int) byte {
	return t.expandedKey[t.offset+i]
}

func (t trieKeySlice) slice(from, to int) trieKeySlice {
	return trieKeySlice{
		expandedKey: t.expandedKey,
		offset:      t.offset + from,
		limit:       t.offset + to,
	}
}

func (t trieKeySlice) commonPath(other trieKeySlice) trieKeySlice {
	maxCommon := t.length()
	if other.length() < maxCommon {
		maxCommon = other.length()
	}
	for i := 0; i < maxCommon; i++ {
		if t.get(i) != other.get(i) {
			return t.slice(0, i)
		}
	}
	return t.slice(0, maxCommon)
}

func (t trieKeySlice) rebuildSharedPath(implicitByte byte, child trieKeySlice) trieKeySlice {
	length := t.length()
	childLen := child.length()
	newLen := length + 1 + childLen

	newExpanded := make([]byte, newLen)
	copy(newExpanded, t.expandedKey[t.offset:t.offset+length])
	newExpanded[length] = implicitByte
	copy(newExpanded[length+1:], child.expandedKey[child.offset:child.offset+childLen])

	return newTrieKeySlice(newExpanded)
}

func (t trieKeySlice) encode() []byte {
	return encodeBinaryPath(t.expandedKey[t.offset:t.limit])
}

func encodeBinaryPath(path []byte) []byte {
	lpath := len(path)
	encodedLen := lpath/8 + func() int {
		if lpath%8 == 0 {
			return 0
		}
		return 1
	}()

	encoded := make([]byte, encodedLen)
	nbyte := 0
	for k := 0; k < lpath; k++ {
		offset := k % 8
		if k > 0 && offset == 0 {
			nbyte++
		}
		if path[k] == 0 {
			continue
		}
		encoded[nbyte] |= 0x80 >> offset
	}
	return encoded
}

func expandKeyToBits(key []byte) []byte {
	expanded := make([]byte, len(key)*8)
	for i := 0; i < len(key); i++ {
		for b := 0; b < 8; b++ {
			if (key[i]>>(7-b))&1 == 1 {
				expanded[i*8+b] = 1
			}
		}
	}
	return expanded
}

func serializeSharedPath(path trieKeySlice) []byte {
	lshared := path.length()
	if lshared == 0 {
		return nil
	}

	encoded := encodeBinaryPath(path.expandedKey[path.offset:path.limit])
	var buf bytes.Buffer

	switch {
	case 1 <= lshared && lshared <= 32:
		buf.WriteByte(byte(lshared - 1))
	case 160 <= lshared && lshared <= 382:
		buf.WriteByte(byte(lshared - 128))
	default:
		buf.WriteByte(255)
		buf.Write(encodeVarInt(uint64(lshared)))
	}

	buf.Write(encoded)
	return buf.Bytes()
}

func encodeVarInt(value uint64) []byte {
	switch {
	case value < 0xfd:
		return []byte{byte(value)}
	case value <= 0xffff:
		b := []byte{0xfd, 0, 0}
		binary.LittleEndian.PutUint16(b[1:], uint16(value))
		return b
	case value <= 0xffffffff:
		b := []byte{0xfe, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(b[1:], uint32(value))
		return b
	default:
		b := []byte{0xff, 0, 0, 0, 0, 0, 0, 0, 0}
		binary.LittleEndian.PutUint64(b[1:], value)
		return b
	}
}

func rskjTxTrieRoot(txs [][]byte, useRskip126 bool) []byte {
	root := newEmptyTrieNode()
	for idx, tx := range txs {
		key := rlpEncodeInt(idx)
		root = root.put(newTrieKeySlice(expandKeyToBits(key)), tx, false)
	}
	if useRskip126 {
		return root.hash()
	}
	return root.hashOrchid()
}

func cloneBytes(value []byte) []byte {
	if value == nil {
		return nil
	}
	out := make([]byte, len(value))
	copy(out, value)
	return out
}
