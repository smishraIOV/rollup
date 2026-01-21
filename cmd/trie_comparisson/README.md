# Trie Comparison Notes

This document summarizes the exact differences between the Ethereum tx trie and the RSKJ tx trie used by the comparison tool.

## Tool overview

`trie_comparisson` fetches an L1 block, re-encodes its transactions, computes
the Ethereum MPT and RSKJ binary tx roots, and compares them to the header
`transactionsRoot`.

## Data Model Differences

### 1) Trie structure
- **Ethereum**: Hexary Merkle Patricia Trie (MPT), nibbles as path.
- **RSKJ**: Binary trie with shared-path compression and custom node serialization.

```mermaid
graph TD
  A[Tx index key] -->|RLP index| B[Key bytes]
  B -->|MPT hexary| C[Ethereum tx trie root]
  B -->|Binary path| D[RSKJ tx trie root]
```

### 2) Trie hashing
- **Ethereum**: MPT node hashing per geth.
- **RSKJ**: `keccak256(Trie.toMessage)` for RSKIP-107, or `keccak256(Trie.toMessageOrchid)` for legacy.

### 3) Empty trie hash
- **RSKJ binary trie** uses `keccak256(0x80)` (RLP empty element), same as Ethereum’s empty trie hash.

## Transaction Encoding Differences

### 1) Field encoding rules (go-ethereum vs RSKJ legacy)
**go-ethereum generic RLP (legacy tx):**
- Encodes numeric fields as minimal big‑endian; `0x0` becomes `RLP(0x00)` (single zero byte).
- Encodes empty byte slices as `RLP(0x80)`.
- Encodes `to` as 20‑byte address, or empty element for contract creation.

**RSKJ legacy tx encoding:**
- Uses RSKJ-specific `RLP.encode*` helpers and treats some zero values differently.
- **Nonce**: `0x0` encoded as empty element (`0x80`).
- **Gas price**: `0x0` encoded as single zero byte (`0x00`).
- **Gas limit**: normal element encoding.
- **To address**: zero address encoded as empty element (`0x80`).
- **Value**: `0x0` encoded as single zero byte (`0x00`).
- **Data**: empty data encoded as empty element (`0x80`).
- **Signature**: RLP-encoded `v/r/s` with RSKJ rules (chainId folded into `v`).

### 2) Remasc transaction special case
Remasc is unsigned and encoded as **legacy fields with empty v/r/s**. It also uses a **single zero byte** for gas limit:
- `gasLimit = 0x00` → `RLP(0x00)` (not `RLP(empty)`).

```mermaid
flowchart LR
  A[RPC tx fields] --> B[RSKJ legacy encoder]
  B --> C[Remasc?]
  C -->|yes| D[6 fields + empty v/r/s]
  C -->|no| E[9 fields with v/r/s]
  D --> F[Tx RLP bytes]
  E --> F
```

## Why mismatches happen
If any tx is encoded with Ethereum RLP rules (or if Remasc uses empty gasLimit), the computed RSKJ root will differ from the header’s `transactionsRoot`.

## Running the tool

Run by block number:
```bash
go run ./cmd/trie_comparisson --rpc http://localhost:7777 --block-number 7244
```

Run by block hash:
```bash
go run ./cmd/trie_comparisson --rpc http://localhost:7777 --block-hash 0x...
```

Enable debug JSON output:
```bash
DEBUG=true go run ./cmd/trie_comparisson --rpc http://localhost:7777 --block-number 7244
```
