# OP Stack Rollup on RSK

A complete solution for deploying and running Optimism-style rollups using RSK as the L1 chain. This repository provides:

- **`deploy-rollup`**: A Go CLI tool for deploying OP Stack contracts to RSK
- **`rollup-node`**: A unified binary that runs both execution (op-geth) and consensus (op-node) layers
- **`rollup-healthcheck`**: Preflight health checker for running rollups (RPC, block production, batcher, funding)
- **`rollup-monitor`**: Real-time TUI dashboard for monitoring rollup health, metrics, and traffic simulation
- **`rollup-experiment`**: Automated experiment runner for benchmarking batcher configurations
- **`op-geth/rsk`**: RSK-specific trie and RLP validation using the gorsk library

## Table of Contents

- [Prerequisites](#prerequisites)
- [Quick Start](#quick-start)
- [Deployment](#deployment)
- [Running the Rollup](#running-the-rollup)
- [Monitoring](#monitoring)
- [Experiments](#experiments)
- [Testing](#testing)
- [Endpoints Reference](#endpoints-reference)
- [Troubleshooting](#troubleshooting)
- [RSK Compatibility](#rsk-compatibility)

## Prerequisites

### Required Software

- **Go** 1.23+ ([install](https://go.dev/doc/install))
- **Foundry** ([install](https://book.getfoundry.sh/getting-started/installation)) - `forge` and `cast` must be in PATH
- **just** ([install](https://github.com/casey/just#installation)) - for building contracts (optional)

### Network Requirements

- Access to an RSK node (testnet or regtest):
  - RSK Testnet: `https://public-node.testnet.rsk.co`
  - RSK Regtest: `http://localhost:4444` (local node)
- Funded account with RBTC for deployment and operations (at least 5 RBTC recommended)

### Clone and Initialize

```bash
git clone <repository-url>
cd rollup
git submodule update --init --depth 1
```

## Quick Start

### 1. Build the Tools

```bash
# Build deploy-rollup
go build -o bin/deploy-rollup ./cmd/deploy-rollup

# Build rollup-node
go build -o bin/rollup-node ./cmd/rollup-node

# Build monitoring tools (optional)
go build -o bin/rollup-monitor ./cmd/rollup-monitor
go build -o bin/withdraw-l1 ./cmd/withdraw-l1
go build -o bin/rollup-experiment ./cmd/rollup-experiment
```

### 2. Deploy to RSK Testnet

```bash
./bin/deploy-rollup \
  --l1-chain-id 31 \
  --l2-chain-id 93111 \
  --rpc-url https://public-node.testnet.rsk.co \
  --private-key $PRIVATE_KEY \
  --eoa-address $EOA_ADDRESS
```

### 3. Run the Rollup

```bash
./bin/rollup-node \
  --l1-rpc=https://public-node.testnet.rsk.co \
  --l1-chain-config=./31_*_93111/l1-chainconfig.json \
  --rollup-config=./31_*_93111/rollup.json \
  --genesis=./31_*_93111/genesis.json \
  --datadir=./31_*_93111/op-geth-data \
  --jwt-secret=./jwt.txt \
  --sequencer \
  --with-batcher \
  --batcher-private-key=$BATCHER_KEY
```

## Deployment

The `deploy-rollup` tool deploys the complete OP Stack contract suite in 6 steps:

1. **Deploy Superchain** - SuperchainConfig, ProtocolVersions, ProxyAdmin
2. **Deploy Implementations** - All implementation contracts including OPCM
3. **Deploy OP Chain** - All proxy contracts via OPCM
4. **Generate L2 Allocs** - L2 genesis allocations
5. **Generate Genesis** - genesis.json and rollup.json configuration
6. **Extract Configs** - Output configuration files

### RSK-Specific Flags (Auto-Enabled)

| Flag | Description | Auto-Enabled |
|------|-------------|--------------|
| `--use-split-deploy` | Splits OPCM deployment into 13 transactions | RSK chain ID 31 |
| `--skip-fault-proofs` | Skips large contracts exceeding 6.8M gas | RSK chain ID 31 |

These flags are automatically enabled for RSK testnet (chain ID 31) due to its 6.8M block gas limit.

### Full Example (RSK Testnet)

```bash
./bin/deploy-rollup \
  --l1-chain-id 31 \
  --l2-chain-id 93111 \
  --rpc-url https://public-node.testnet.rsk.co \
  --private-key $PRIVATE_KEY \
  --eoa-address $EOA_ADDRESS \
  --verbose
```

### Full Example (RSK Regtest)

```bash
./bin/deploy-rollup \
  --l1-chain-id 33 \
  --l2-chain-id 200133 \
  --rpc-url http://localhost:4444 \
  --private-key $PRIVATE_KEY \
  --eoa-address $EOA_ADDRESS \
  --deploy-create2 \
  --verbose
```

Use `--deploy-create2` for private networks (regtest) that don't have the CREATE2 factory pre-deployed.

### Output Files

After deployment, a work directory is created (e.g., `31_05_02_2026_93111/`) containing:

| File | Description |
|------|-------------|
| `genesis.json` | L2 genesis configuration |
| `rollup.json` | Rollup configuration for op-node |
| `l1-chainconfig.json` | L1 chain configuration |
| `l1.json` | L1 contract addresses |
| `deploy-config.json` | Full deployment configuration |
| `deployment_state.json` | Deployed contract addresses and state |

### Resumability

Deployments are resumable. If interrupted, simply re-run the same command - already-deployed contracts are detected and skipped automatically.

## Running the Rollup

The `rollup-node` combines op-geth (execution) and op-node (consensus) into a single process with optional integrated batch submission.

### Follower Mode (Read-only)

```bash
./bin/rollup-node \
  --l1-rpc=https://public-node.testnet.rsk.co \
  --l1-chain-config=./WORKDIR/l1-chainconfig.json \
  --rollup-config=./WORKDIR/rollup.json \
  --genesis=./WORKDIR/genesis.json \
  --datadir=./WORKDIR/op-geth-data \
  --jwt-secret=./jwt.txt
```

### Sequencer Mode

```bash
./bin/rollup-node \
  --l1-rpc=https://public-node.testnet.rsk.co \
  --l1-chain-config=./WORKDIR/l1-chainconfig.json \
  --rollup-config=./WORKDIR/rollup.json \
  --genesis=./WORKDIR/genesis.json \
  --datadir=./WORKDIR/op-geth-data \
  --jwt-secret=./jwt.txt \
  --sequencer
```

### Sequencer + Batcher Mode (Recommended)

```bash
./bin/rollup-node \
  --l1-rpc=https://public-node.testnet.rsk.co \
  --l1-chain-config=./WORKDIR/l1-chainconfig.json \
  --rollup-config=./WORKDIR/rollup.json \
  --genesis=./WORKDIR/genesis.json \
  --datadir=./WORKDIR/op-geth-data \
  --jwt-secret=./jwt.txt \
  --sequencer \
  --with-batcher \
  --batcher-private-key=$BATCHER_KEY
```

### Key Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--l1-rpc` | - | L1 RPC endpoint URL (required) |
| `--l1-chain-config` | - | Path to L1 chain config (required for RSK) |
| `--rollup-config` | - | Path to rollup.json (required) |
| `--genesis` | - | Path to genesis.json (required) |
| `--datadir` | - | Data directory for op-geth (required) |
| `--jwt-secret` | `jwt.txt` | Path to JWT secret (auto-generated) |
| `--sequencer` | `false` | Enable sequencer mode |
| `--with-batcher` | `false` | Enable integrated batcher |
| `--batcher-private-key` | - | Private key for batch transactions |
| `--l2-http-port` | `8545` | L2 HTTP RPC port |
| `--l2-ws-port` | `8546` | L2 WebSocket RPC port |
| `--op-node-rpc-port` | `9545` | Op-node RPC port |

## Monitoring

The `rollup-monitor` tool provides a real-time TUI dashboard for monitoring rollup health and metrics.

```bash
go build -o bin/rollup-monitor ./cmd/rollup-monitor

./bin/rollup-monitor \
  --l1-rpc=https://public-node.testnet.rsk.co \
  --l2-rpc=http://127.0.0.1:8545 \
  --node-rpc=http://127.0.0.1:9545 \
  --workdir=./WORKDIR
```

### Features

- Real-time charts: TPS, gas usage, compression ratio, posting frequency
- Batcher pipeline monitoring: pending blocks, L1 fee pressure
- Safe/unsafe head tracking with ETA for sync completion
- Traffic simulation for load testing
- CSV export of all metrics

### Traffic Simulation

Generate test traffic directly from the monitor:

```bash
./bin/rollup-monitor \
  --l2-rpc=http://127.0.0.1:8545 \
  --private-key=$PRIVATE_KEY \
  --traffic-rate=10  # tx/sec
```

## Experiments

The `rollup-experiment` tool runs automated benchmarks across different batcher configurations.

```bash
go build -o bin/rollup-experiment ./cmd/rollup-experiment

./bin/rollup-experiment --config experiment.toml --output ./results
```

### Configuration

Create an experiment config (see `experiment.example.toml`):

```toml
[target]
l1_rpc = "https://public-node.testnet.rsk.co"
l2_rpc = "http://127.0.0.1:8545"
node_rpc = "http://127.0.0.1:9545"
private_key = "your_private_key"

# Control batcher via RPC (recommended for embedded batcher)
batcher_rpc_url = "http://127.0.0.1:8548"

[simulation]
length = "20m"
accounts = 10

[simulation.simple_tx]
rate = 100  # tx/sec

[batcher]
max_l1_tx_size = [60000, 120000]  # sweep these values
max_channel_duration = 0

[run_start_conditions]
pending_blocks = 500  # wait for batcher to drain before each run
safe_lag = "any"
timeout = "5m"
```

### Batcher Control Modes

**RPC Mode** (recommended): Control an existing batcher via admin RPC:

```toml
[target]
batcher_rpc_url = "http://127.0.0.1:8548"
batcher_config_path = "/path/to/rollup-node.toml"  # optional: write config before start
```

**Subprocess Mode**: Spawn a standalone batcher binary:

```toml
[target]
batcher_bin = "./bin/batcher"
```

### Run Start Conditions

Ensure consistent state between runs by waiting for conditions:

```toml
[run_start_conditions]
pending_blocks = 500   # wait until batcher queue <= 500 blocks
safe_lag = "any"       # or set a number to wait for safe head
timeout = "5m"
on_first_run = false   # also check before first run
flush_batcher = true   # periodically flush to speed up draining
```

Between runs, the sequencer is paused and the batcher is drained. If the sequencer pause succeeds, all three conditions are checked: `pending_blocks_count`, `pending_blocks_bytes_current`, and `blocks_added_count` must all be zero. If the sequencer pause fails, only `blocks_added_count = 0` is required (ensuring the current channel is posted).

Each CSV row includes a `clean_start` column indicating whether the run started with a fully drained batcher. Runs with `clean_start=false` may have early samples affected by pre-run data.

### Subcommands

**Remove specific runs:**

```bash
# Delete runs 3 and 5, regenerate report
rollup-experiment remove-runs --dir ./results 3 5

# Dry run (preview only)
rollup-experiment remove-runs --dir ./results -n 3 5
```

**Drain derived accounts:**

```bash
rollup-experiment drain --config experiment.toml
```

### Output

Each experiment produces:
- `experiment_run_N.csv` - Per-run metrics
- `combined.csv` - All runs merged
- `report.md` - Markdown summary with statistics

## Testing

### Deposits (L1 → L2)

Deposits bridge RBTC from RSK (L1) to your rollup (L2).

**Step 1: Get the OptimismPortal address**

```bash
# From your deployment directory
PORTAL=$(jq -r '.OptimismPortalProxy' ./WORKDIR/l1.json)
echo "OptimismPortal: $PORTAL"
```

**Step 2: Check your L1 balance**

```bash
cast balance $YOUR_ADDRESS --rpc-url https://public-node.testnet.rsk.co
```

**Step 3: Send RBTC to the portal**

```bash
# Deposit 0.01 RBTC to L2
cast send $PORTAL \
  --value 0.01ether \
  --rpc-url https://public-node.testnet.rsk.co \
  --private-key $PRIVATE_KEY \
  --legacy
```

**Step 4: Wait for derivation**

The deposit will be derived and executed on L2 within a few L1 blocks (~30-60 seconds on testnet). Watch the rollup-node logs for:

```
INFO [consensus] Derived deposit from L1
```

**Step 5: Verify L2 balance**

```bash
# Check balance on L2 (should show deposited amount)
cast balance $YOUR_ADDRESS --rpc-url http://127.0.0.1:8545
```

Or via curl:

```bash
curl -s -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"eth_getBalance","params":["'$YOUR_ADDRESS'","latest"],"id":1}' \
  http://127.0.0.1:8545 | jq -r '.result' | xargs printf "%d\n"
```

### Withdrawals (L2 → L1)

RBTC withdrawals use **`L2StandardBridge.bridgeETHTo`** on L2, then **`withdraw-l1`** on L1 (prove → resolve dispute game → finalize) while **`rollup-node`** runs with batcher + proposer.

```bash
go build -o bin/withdraw-l1 ./cmd/withdraw-l1

./bin/withdraw-l1 complete \
  --l2-withdrawal-tx 0x<BRIDGE_ETH_TO_TX> \
  --workdir ./WORKDIR \
  --l1-rpc http://localhost:4444 \
  --l2-rpc http://127.0.0.1:8545 \
  --key $PRIVATE_KEY
```

Full walkthrough with a verified example (tx hashes, pitfalls, resume flags): **[shree-notes.md](shree-notes.md)** — section *L2 → L1 RBTC withdrawal (normal path)*.

Emergency path (sequencer down): **`cmd/forced-exit`** — not for normal operation.

### Bridge Test Tool

An automated bridge test utility is available:

```bash
go run ./cmd/bridge-test/... \
  --l1-rpc=https://public-node.testnet.rsk.co \
  --l2-rpc=http://127.0.0.1:8545 \
  --portal=$PORTAL \
  --private-key=$PRIVATE_KEY \
  --amount=0.01
```

## Endpoints Reference

When running, the following endpoints are available:

| Service | Endpoint | Description |
|---------|----------|-------------|
| L2 HTTP RPC | `http://127.0.0.1:8545` | Standard Ethereum JSON-RPC |
| L2 WebSocket | `ws://127.0.0.1:8546` | WebSocket subscriptions |
| L2 Engine API | `http://127.0.0.1:8551` | Engine API (internal, JWT auth) |
| Op-node RPC | `http://127.0.0.1:9545` | Rollup-specific RPC |
| Batcher RPC | `http://127.0.0.1:8548` | Batcher admin API (if enabled) |

### Useful RPC Calls

```bash
# Check L2 block number
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"eth_blockNumber","params":[],"id":1}' \
  http://127.0.0.1:8545

# Check sync status
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"optimism_syncStatus","params":[],"id":1}' \
  http://127.0.0.1:9545

# Get L2 chain ID
curl -X POST -H "Content-Type: application/json" \
  --data '{"jsonrpc":"2.0","method":"eth_chainId","params":[],"id":1}' \
  http://127.0.0.1:8545
```

## Troubleshooting

### Deployment Issues

**"transaction's gas limit is higher than the block's gas limit"**
- Your RSK node's block gas limit is too low
- For testnet: This is expected; `--skip-fault-proofs` should auto-enable
- For regtest: Increase block gas limit in node configuration

**"CREATE2 Deployer not found"**
- Use the `--deploy-create2` flag for private networks

**Deployment Interrupted**
- Simply re-run the same command; it will resume from where it left off

### Runtime Issues

**"database contains incompatible genesis"**
- Delete the datadir and restart: `rm -rf ./WORKDIR/op-geth-data`

**"expected L2 genesis hash to match"**
- Ensure rollup.json and genesis.json are from the same deployment

**Sequencer not producing blocks**
1. Verify `--sequencer` flag is set
2. Check that the L1 node is synced and accessible

**Batcher not submitting batches**
1. Verify `--with-batcher` and `--batcher-private-key` are set
2. Check that the batcher account has funds on L1
3. Check logs for "blocks to add" and "sending tx" messages

**"expected receipt root X but computed Y"**
- This should not occur with the latest code; if it does, ensure you're using the updated `optimism` and `op-geth` submodules that include the RSK Unitrie fix

### Connection Issues

**Connection refused on L2 RPC**
- The node may still be initializing; wait for "Rollup node started successfully!" in logs

**L1 sync stalled**
- Check L1 RPC connectivity: `curl $L1_RPC_URL`
- Verify L1 node is synced

## RSK Compatibility

This repository includes several modifications to support RSK as the L1 chain:

- **Unitrie Validation**: RSK uses a binary trie (Unitrie) instead of Ethereum's MPT. The `op-geth/rsk` package provides correct receipt and transaction root calculation using the `gorsk` library.

- **Block Hash Verification**: RSK uses RSKIP92 encoding for block hashes, which differs from Ethereum. Block hash verification is skipped for RSK.

- **Pre-EIP-1559 Support**: RSK doesn't support EIP-1559. All transactions use legacy gas pricing.

- **Split Deployment**: The OPCM deployment is split into 13 separate transactions to fit within RSK's block gas limit.

- **Fault Proofs**: Currently skipped due to contract size exceeding RSK's block gas limit.

For detailed information on all compatibility blockers and their solutions, see [RSK_COMPATIBILITY_BLOCKERS.md](RSK_COMPATIBILITY_BLOCKERS.md).

## Project Structure

```
.
├── cmd/
│   ├── deploy-rollup/      # Contract deployment tool
│   ├── rollup-node/        # Unified rollup node
│   ├── rollup-healthcheck/ # Preflight health checker
│   ├── rollup-monitor/     # Real-time TUI dashboard
│   ├── rollup-experiment/  # Automated experiment runner
│   ├── batcher/            # Standalone batcher
│   └── bridge-test/        # Bridge testing utility
├── analysis/               # Jupyter notebooks and charts
├── op-geth/                # Execution layer (submodule, RSK-modified)
│   └── rsk/                # RSK-specific trie validation
├── optimism/               # Optimism monorepo (submodule, RSK-modified)
├── gorsk/                  # RSK Go library (submodule)
└── docs/                   # Additional documentation
```

## License

This project uses dependencies from the Optimism and Ethereum ecosystems. Refer to individual component licenses.
