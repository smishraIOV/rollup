# RBTC Bridge Test Results

**Date**: February 5, 2026  
**Test Environment**: Local RSK devnet + OP Chain rollup

## Overview

Successfully tested bridging RBTC from L1 (RSK) to L2 (OP Chain) using the OptimismPortal deposit mechanism.

## Test Configuration

| Parameter | Value |
|-----------|-------|
| L1 RPC | `http://localhost:4444` |
| L2 RPC | `http://localhost:8545` |
| Op-Node RPC | `http://localhost:9545` |
| L1 Chain ID | 33 |
| L2 Chain ID | 100001 |
| OptimismPortal (L1) | `0xD5E5b6619C9c790C0eF7363be4F5CEB146B0191E` |

## Test Account

- **Address**: `0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266`
- **Private Key**: `0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80` (Anvil test account #0)

## Test Process

### 1. Pre-Deposit State

```
L1 Balance: 9,989,979,000,000,000,000 wei (~9.99 RBTC)
L2 Balance: 0 wei (0 RBTC)
```

### 2. Deposit Transaction

Sent a simple ETH transfer to the OptimismPortal contract, which triggers the `receive()` function and creates a deposit to the sender's address on L2.

**Transaction Details:**
- **To**: `0xD5E5b6619C9c790C0eF7363be4F5CEB146B0191E` (OptimismPortal)
- **Value**: 10,000,000,000,000,000 wei (0.01 RBTC)
- **Gas Limit**: 200,000
- **Gas Price**: 60,000,000 wei (RSK minimum)
- **Tx Hash**: `0x03ae3cb74ecfc6eca055021dad73e3ec7427fc09d7b8e0cfbe85924f11dcb996`

### 3. L1 Confirmation

```
L1 Block: #25,829
Gas Used: 122,626
Status: Success (1)
```

### 4. L2 Processing

The L2 node was behind the L1 head when the deposit was made. It took approximately 58 minutes for the L2 to derive and process the L1 block containing the deposit.

**Sync Progress:**
- Initial L1 Origin: 22,424
- Target L1 Block: 25,829
- Gap: 3,405 blocks
- Processing Rate: ~1 L1 block per second
- Total Time: ~58 minutes

### 5. Post-Deposit State

```
L2 Balance: 10,000,000,000,000,000 wei (0.01 RBTC)
```

## Results

| Metric | Value |
|--------|-------|
| **Bridge Status** | SUCCESS |
| **Amount Bridged** | 0.01 RBTC |
| **L1 Gas Used** | 122,626 |
| **L1 to L2 Latency** | ~58 minutes (due to sync backlog) |

## Bridge Mechanism

The bridge uses the standard Optimism deposit flow:

1. User sends transaction to OptimismPortal on L1
2. Portal emits `TransactionDeposited` event
3. Op-node derives deposit from L1 block receipts
4. Op-geth executes the deposit as a system transaction on L2
5. User receives funds on L2

```
┌─────────┐     ┌──────────────────┐     ┌─────────┐
│   User  │────>│ OptimismPortal   │────>│  L1     │
│         │     │ (L1 Contract)    │     │  Block  │
└─────────┘     └──────────────────┘     └────┬────┘
                                              │
                                              │ (derive)
                                              v
┌─────────┐     ┌──────────────────┐     ┌─────────┐
│   User  │<────│    Op-Node       │<────│  L2     │
│  (L2)   │     │  (Derivation)    │     │  Block  │
└─────────┘     └──────────────────┘     └─────────┘
```

## Test Tool

A bridge test tool was created at `cmd/bridge-test/main.go` that automates the entire process:

```bash
# Build and run
go build -o ./bin/bridge-test ./cmd/bridge-test/
./bin/bridge-test
```

The tool:
1. Connects to L1 and L2 RPCs
2. Checks pre-deposit L2 balance
3. Sends deposit transaction to OptimismPortal
4. Waits for L1 confirmation
5. Polls L2 balance until deposit appears
6. Reports success/failure

## Notes

- RSK requires a minimum gas price (60,000,000 wei / 0.06 gwei)
- The L2 RPC requires specific host header handling (use `127.0.0.1` not `localhost`)
- Deposit latency depends on L2 sync state relative to L1 head
- When L2 is fully synced, deposits should appear within 1-2 L1 blocks (~30-60 seconds)

## Conclusion

The RBTC bridge from RSK (L1) to the OP Chain rollup (L2) is fully functional. The OptimismPortal contract correctly processes deposits and the op-node successfully derives and executes them on L2.
