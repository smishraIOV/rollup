# Rollup Node

A unified command that runs both the OP Stack execution layer (op-geth) and consensus layer (op-node) as a single process, with optional integrated batch submission.

## Overview

The rollup-node simplifies running an OP Stack L2 by combining:
- **op-geth**: The execution layer (EVM, state, transactions)
- **op-node**: The consensus layer (L1 derivation, sequencing)
- **batcher** (optional): Batch submitter for posting L2 data to L1

## Prerequisites

Before running the rollup-node, you need:

1. **Deployment artifacts** from `deploy-rollup`:
   - `genesis.json` - L2 genesis configuration
   - `rollup.json` - Rollup configuration
   - `l1-chainconfig.json` - L1 chain configuration (for non-standard L1 chains)

2. **L1 RPC endpoint** - A running L1 node (e.g., RSK)

3. **Private key** (for sequencer/batcher mode) - The key that was used during deployment

## Quick Start

### Using --workdir (recommended)

Point `--workdir` at a deployment output directory to auto-discover `rollup.json`, `genesis.json`, `l1-chainconfig.json`, `op-geth-data`, and `deployment_state.json`:

```bash
go run ./cmd/oprsk-sequencer/... \
  --l1-rpc=http://localhost:4444 \
  --workdir=./deployment
```

### Follower Mode (Read-only)

Run a node that follows the L2 chain by deriving from L1:

```bash
go run ./cmd/oprsk-sequencer/... \
  --l1-rpc=http://localhost:4444 \
  --workdir=./deployment
```

Or with explicit paths instead of workdir:

```bash
go run ./cmd/oprsk-sequencer/... \
  --l1-rpc=http://localhost:4444 \
  --l1-chain-config=./deployment/l1-chainconfig.json \
  --rollup-config=./deployment/rollup.json \
  --genesis=./deployment/genesis.json \
  --datadir=./op-geth-data
```

### Sequencer Mode

Run a sequencer that produces new L2 blocks:

```bash
go run ./cmd/oprsk-sequencer/... \
  --l1-rpc=http://localhost:4444 \
  --workdir=./deployment \
  --sequencer
```

### Sequencer + Batcher Mode

Run a full sequencer with integrated batch submission to L1:

```bash
go run ./cmd/oprsk-sequencer/... \
  --l1-rpc=http://localhost:4444 \
  --workdir=./deployment \
  --sequencer \
  --with-batcher \
  --batcher-private-key=0x...
```

## Command-Line Flags

### Required Flags

| Flag | Environment Variable | Description |
| --- | --- | --- |
| `--l1-rpc` | `L1_RPC` | L1 RPC endpoint URL |
| `--rollup-config` | `ROLLUP_CONFIG` | Path to rollup.json (or use `--workdir`) |
| `--genesis` | `GENESIS` | Path to genesis.json (or use `--workdir`) |
| `--datadir` | `DATADIR` | Data directory for op-geth (or use `--workdir`) |

### Workdir

| Flag | Environment Variable | Default | Description |
| --- | --- | --- | --- |
| `--workdir` | `WORKDIR` | - | Path to deployment output directory; auto-discovers rollup.json, genesis.json, l1-chainconfig.json, op-geth-data, and deployment_state.json |

### L1 Configuration

| Flag | Environment Variable | Default | Description |
|------|---------------------|---------|-------------|
| `--l1-chain-config` | `L1_CHAIN_CONFIG` | - | Path to L1 chain config (required for non-standard L1s like RSK) |
| `--l1-beacon` | `L1_BEACON` | - | L1 Beacon API URL (optional, for PoS L1s) |

### L2 Network Configuration

| Flag | Environment Variable | Default | Description |
|------|---------------------|---------|-------------|
| `--l2-http-addr` | `L2_HTTP_ADDR` | `127.0.0.1` | L2 HTTP RPC listen address |
| `--l2-http-port` | `L2_HTTP_PORT` | `8545` | L2 HTTP RPC port |
| `--l2-ws-addr` | `L2_WS_ADDR` | `127.0.0.1` | L2 WebSocket RPC address |
| `--l2-ws-port` | `L2_WS_PORT` | `8546` | L2 WebSocket RPC port |
| `--l2-auth-addr` | `L2_AUTH_ADDR` | `127.0.0.1` | L2 Engine API address |
| `--l2-auth-port` | `L2_AUTH_PORT` | `8551` | L2 Engine API port |
| `--op-node-rpc-addr` | `OP_NODE_RPC_ADDR` | `127.0.0.1` | Op-node RPC address |
| `--op-node-rpc-port` | `OP_NODE_RPC_PORT` | `9545` | Op-node RPC port |

### Sequencer Configuration

| Flag | Environment Variable | Default | Description |
|------|---------------------|---------|-------------|
| `--sequencer` | `SEQUENCER` | `false` | Enable sequencer mode |
| `--jwt-secret` | `JWT_SECRET` | `jwt.txt` | Path to JWT secret (auto-generated if missing) |

### Batcher Configuration

| Flag | Environment Variable | Default | Description |
|------|---------------------|---------|-------------|
| `--with-batcher` | `WITH_BATCHER` | `false` | Enable integrated batcher |
| `--batcher-private-key` | `BATCHER_PRIVATE_KEY` | - | Private key for batch transactions |
| `--batcher-poll-interval` | `BATCHER_POLL_INTERVAL` | `2s` | How often to poll for new blocks |
| `--batcher-max-channel-duration` | `BATCHER_MAX_CHANNEL_DURATION` | `0` | Max L1 blocks per channel (0 = disabled) |

## Endpoints

When running, the following endpoints are available:

| Service | Endpoint | Description |
|---------|----------|-------------|
| L2 HTTP RPC | `http://127.0.0.1:8545` | Standard Ethereum JSON-RPC |
| L2 WebSocket | `ws://127.0.0.1:8546` | WebSocket subscriptions |
| L2 Engine API | `http://127.0.0.1:8551` | Engine API (internal) |
| Op-node RPC | `http://127.0.0.1:9545` | Rollup-specific RPC |
| Batcher RPC | `http://127.0.0.1:8548` | Batcher admin API (if enabled) |

## RPC Methods

### Standard Ethereum RPC (port 8545)

All standard Ethereum JSON-RPC methods are available:
- `eth_blockNumber`, `eth_getBlockByNumber`, `eth_getBlockByHash`
- `eth_sendRawTransaction`, `eth_getTransactionReceipt`
- `eth_call`, `eth_estimateGas`
- etc.

### Rollup RPC (port 9545)

OP Stack specific methods:
- `optimism_syncStatus` - Get sync status including safe/finalized heads
- `optimism_outputAtBlock` - Get output root at a specific block
- `admin_startSequencer` / `admin_stopSequencer` - Control sequencer

### Batcher Admin RPC (port 8548)

When batcher is enabled:
- `admin_startBatcher` / `admin_stopBatcher` - Control batch submission

## Examples

### Check L2 Block Number

```bash
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"eth_blockNumber","params":[],"id":1}' \
  http://127.0.0.1:8545
```

### Check Sync Status

```bash
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"optimism_syncStatus","params":[],"id":1}' \
  http://127.0.0.1:9545
```

### Send a Transaction

```bash
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"eth_sendRawTransaction","params":["0x..."],"id":1}' \
  http://127.0.0.1:8545
```

## Sync Status Explained

The `optimism_syncStatus` response includes:

- **unsafe_l2**: Latest block produced by sequencer (not yet on L1)
- **safe_l2**: Latest block with data posted to L1
- **finalized_l2**: Latest block that's finalized on L1
- **head_l1**: Current L1 head being tracked

In sequencer mode:
- `unsafe_l2` advances as blocks are produced
- `safe_l2` advances as batches are submitted and confirmed on L1
- `finalized_l2` advances as L1 finalizes

## Troubleshooting

### "database contains incompatible genesis"

The datadir was initialized with a different genesis. Delete the datadir and restart:
```bash
rm -rf ./op-geth-data
```

### "expected L2 genesis hash to match"

The rollup.json contains a different genesis hash than what's computed from genesis.json. Ensure both files are from the same deployment.

### Sequencer not producing blocks

1. Ensure `--sequencer` flag is set
2. Check that the sequencer private key matches the one configured in the rollup

### Batcher not submitting batches

1. Ensure `--with-batcher` and `--batcher-private-key` are set
2. Check that the batcher account has funds on L1
3. Check batcher logs for errors

### Connection refused on L2 RPC

The node may still be initializing. Wait for "Rollup node started successfully!" in the logs.

## Architecture

```
┌─────────────────────────────────────────────────────────────┐
│                      rollup-node                            │
│                                                             │
│  ┌─────────────────┐    ┌─────────────────┐                │
│  │     op-geth     │◄───│     op-node     │                │
│  │  (Execution)    │    │   (Consensus)   │                │
│  │                 │    │                 │                │
│  │  - EVM          │    │  - L1 Derivation│                │
│  │  - State        │    │  - Sequencing   │                │
│  │  - Mempool      │    │  - P2P (future) │                │
│  └────────┬────────┘    └────────┬────────┘                │
│           │                      │                          │
│           ▼                      ▼                          │
│  ┌─────────────────┐    ┌─────────────────┐                │
│  │   L2 RPC        │    │  Rollup RPC     │                │
│  │  :8545/:8546    │    │     :9545       │                │
│  └─────────────────┘    └─────────────────┘                │
│                                                             │
│  ┌─────────────────┐ (optional)                            │
│  │     batcher     │───────────────────────► L1            │
│  │     :8548       │    (batch submission)                 │
│  └─────────────────┘                                       │
│                                                             │
└─────────────────────────────────────────────────────────────┘
           │
           ▼
    ┌─────────────┐
    │     L1      │
    │   (RSK)     │
    └─────────────┘
```

## See Also

- [deploy-rollup](../deploy-rollup/README.md) - Deploy a new rollup
- [batcher](../batcher/README.md) - Standalone batcher (alternative to --with-batcher)
