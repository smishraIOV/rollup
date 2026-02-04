# Batcher

Standalone batch submitter for posting L2 transaction data to L1.

## Overview

The batcher reads L2 blocks from the rollup node, compresses them into channels, and submits them as transactions to L1. This makes L2 blocks "safe" - recoverable from L1 data alone.

## When to Use

Use this standalone batcher when:
- Running the batcher on a separate machine from the rollup-node
- Need fine-grained control over batcher configuration
- Running multiple batchers for redundancy

For simpler setups, consider using `rollup-node --with-batcher` instead.

## Quick Start

```bash
go run ./cmd/batcher/... \
  --l1-rpc=http://localhost:4444 \
  --l2-rpc=http://127.0.0.1:8545 \
  --rollup-rpc=http://127.0.0.1:9545 \
  --private-key=0x...
```

## Command-Line Flags

### Required Flags

| Flag | Environment Variable | Description |
|------|---------------------|-------------|
| `--l1-rpc` | `L1_RPC_URL` | L1 RPC endpoint URL |
| `--private-key` | `BATCHER_PRIVATE_KEY` | Private key for signing batch transactions |

### Connection Configuration

| Flag | Environment Variable | Default | Description |
|------|---------------------|---------|-------------|
| `--l2-rpc` | `L2_RPC_URL` | `http://127.0.0.1:8545` | L2 execution engine RPC |
| `--rollup-rpc` | `ROLLUP_RPC_URL` | `http://127.0.0.1:9545` | Rollup node RPC |

### Batch Configuration

| Flag | Environment Variable | Default | Description |
|------|---------------------|---------|-------------|
| `--poll-interval` | `BATCHER_POLL_INTERVAL` | `2s` | How often to poll for new blocks |
| `--max-channel-duration` | `BATCHER_MAX_CHANNEL_DURATION` | `0` | Max L1 blocks per channel |
| `--max-l1-tx-size` | `BATCHER_MAX_L1_TX_SIZE` | `120000` | Max batch transaction size |
| `--sub-safety-margin` | `BATCHER_SUB_SAFETY_MARGIN` | `10` | Safety margin for channel timeout |
| `--num-confirmations` | `BATCHER_NUM_CONFIRMATIONS` | `1` | L1 confirmations to wait |

### RPC Server Configuration

| Flag | Environment Variable | Default | Description |
|------|---------------------|---------|-------------|
| `--rpc-addr` | `BATCHER_RPC_ADDR` | `127.0.0.1` | Admin RPC listen address |
| `--rpc-port` | `BATCHER_RPC_PORT` | `8548` | Admin RPC port |
| `--rpc-enable-admin` | `BATCHER_RPC_ENABLE_ADMIN` | `true` | Enable admin API |

### Operational Flags

| Flag | Environment Variable | Default | Description |
|------|---------------------|---------|-------------|
| `--stopped` | `BATCHER_STOPPED` | `false` | Start in stopped state |
| `--wait-node-sync` | `BATCHER_WAIT_NODE_SYNC` | `false` | Wait for node to sync |
| `--log-level` | `BATCHER_LOG_LEVEL` | `info` | Log level |

## RSK Configuration

This batcher is pre-configured for RSK compatibility:
- Uses **calldata** for data availability (no blob support)
- Uses **legacy transactions** (no EIP-1559)
- Shorter poll intervals for RSK's block times

## Admin RPC

The batcher exposes an admin RPC on port 8548:

### Start/Stop Batching

```bash
# Stop batching
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"admin_stopBatcher","params":[],"id":1}' \
  http://127.0.0.1:8548

# Start batching  
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"admin_startBatcher","params":[],"id":1}' \
  http://127.0.0.1:8548
```

## How It Works

1. **Poll**: Batcher polls the rollup node for new unsafe L2 blocks
2. **Compress**: Blocks are compressed into frames using zlib
3. **Channel**: Frames are grouped into channels
4. **Submit**: Channels are submitted as L1 transactions
5. **Confirm**: Wait for L1 confirmation
6. **Repeat**: Continue with next batch of blocks

```
L2 Blocks → Compress → Channel → L1 Transaction
   │                                    │
   └────────────────────────────────────┘
              (makes blocks "safe")
```

## Monitoring

Watch the batcher logs for:
- `"blocks to add"` - New blocks being processed
- `"sending tx"` - Batch transaction being submitted
- `"tx confirmed"` - Batch confirmed on L1

Check sync status to see safe head advancing:
```bash
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"optimism_syncStatus","params":[],"id":1}' \
  http://127.0.0.1:9545 | jq '.result.safe_l2'
```

## Troubleshooting

### "no blocks in state"

The batcher is waiting for new L2 blocks. This is normal if:
- The sequencer isn't running
- The batcher just started and is syncing

### Transactions failing on L1

1. Check batcher account has sufficient L1 funds
2. Check L1 node is synced and accessible
3. Check gas price settings

### Safe head not advancing

1. Verify batcher is running and submitting
2. Check L1 for batch transactions
3. Verify batch transactions are being confirmed

## See Also

- [rollup-node](../rollup-node/README.md) - Run with integrated batcher using `--with-batcher`
