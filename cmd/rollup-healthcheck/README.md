# rollup-healthcheck

Preflight health checker for OP Stack rollups on RSK. Detects common infrastructure problems -- stalled sequencers, unreachable RPCs, empty accounts, silent batcher failures -- before they waste experiment time.

## Quick Start

```bash
# Build
go build -o rollup-healthcheck ./cmd/rollup-healthcheck

# Run with an experiment config
./rollup-healthcheck --config experiment.toml

# Run with explicit flags
./rollup-healthcheck \
  --l2-rpc http://127.0.0.1:8545 \
  --l1-rpc http://127.0.0.1:7777 \
  --node-rpc http://127.0.0.1:9545 \
  --workdir ./31_12_02_2026_93122 \
  --private-key $PRIVATE_KEY
```

## Checks

| # | Check | What it does | Pass | Warn | Fail | Skip |
|---|-------|-------------|------|------|------|------|
| 1 | **L2 RPC connectivity** | Dials L2, queries `eth_chainId` + `eth_blockNumber` | Connected, returns chain ID and block | -- | Cannot connect or query fails | No `--l2-rpc` |
| 2 | **L1 RPC connectivity** | Dials L1, queries `eth_chainId` + `eth_blockNumber` | Connected, returns chain ID and block | -- | Cannot connect or query fails | No `--l1-rpc` |
| 3 | **op-node RPC connectivity** | Dials op-node RPC | Connected | -- | Cannot connect | No `--node-rpc` |
| 4 | **L2 block production** | Queries block number, waits 3x block time, queries again | Block advanced | Blocks advancing slower than expected | Block number unchanged | L2 RPC failed |
| 5 | **L1 block production** | Queries block number, waits ~35s, queries again | Block advanced | -- | Block number unchanged | L1 RPC failed |
| 6 | **op-node sync status** | Calls `optimism_syncStatus`, checks safe head lag | Lag < 10 blocks, finalized > 0 | Lag 10-99 blocks, or finalized=0 | Lag >= 100 blocks or call fails | No `--node-rpc` |
| 7 | **Batcher health** | Scans last 20 L1 blocks for txs to batch inbox | Batcher tx in last 10 blocks | Batcher tx found but > 10 blocks ago | No batcher txs found | No workdir/rollup.json |
| 8 | **Account funding (L2)** | Queries L2 balance | >= 0.01 RBTC | < 0.01 RBTC | Zero balance | No private key |
| 9 | **Account funding (L1)** | Queries L1 balance | >= 0.01 RBTC | < 0.01 RBTC | Zero balance | No private key |
| 10 | **Batcher funding (L1)** | Derives batcher address from master key, checks L1 balance | >= 0.01 RBTC | < 0.01 RBTC, or address mismatch with rollup.json | Zero balance | No private key / L1 RPC not available |
| 11 | **Proposer funding (L1)** | Derives proposer address from master key, checks L1 balance | >= 0.01 RBTC | < 0.01 RBTC | Zero balance | No private key / L1 RPC not available |
| 12 | **Transaction test** | Sends a 0-value self-transfer on L2, waits for receipt | Confirmed within 30s | -- | Not included or reverted | No private key / L2 blocks not advancing |

## Config

The tool accepts either config format with `--config`:

- **experiment.toml** (detected by `[target]` section) -- reads `l1_rpc`, `l2_rpc`, `node_rpc`, `private_key`, `workdir`
- **rollup-monitor.toml** (detected by `[general]` section) -- reads the same fields from `[general]`

CLI flags override config values. Environment variables are also supported:

| Flag | Env var |
|------|---------|
| `--l1-rpc` | `L1_RPC` |
| `--l2-rpc` | `L2_RPC` |
| `--node-rpc` | `NODE_RPC` |
| `--private-key` | `HEALTHCHECK_PRIVATE_KEY`, `EXPERIMENT_PRIVATE_KEY`, `ROLLUP_STATS_PRIVATE_KEY` |
| `--workdir` | `WORKDIR` |
| `--skip-tx-test` | `-` |

## Watch Mode

Run checks continuously with `--watch`:

```bash
./rollup-healthcheck --config experiment.toml --watch --interval 30s
```

The screen is cleared between iterations and results are refreshed. Press Ctrl+C to stop.

### System Notifications

In watch mode, a system notification is sent whenever a check **newly fails** (i.e., it was passing before but fails now). This avoids notification spam for persistent issues -- you only get alerted when something breaks, not on every poll.

- **macOS**: Uses `osascript` / Notification Center (with the "Basso" alert sound)
- **Linux**: Uses `notify-send` (requires `libnotify`)

## Exit Codes

| Code | Meaning |
|------|---------|
| 0 | All checks passed or were skipped |
| 1 | One or more checks failed |

## Example Output

```text
[PASS] L2 RPC connectivity          .. http://127.0.0.1:8545 (chain_id=42069, block=202548)
[PASS] L1 RPC connectivity          .. http://127.0.0.1:7777 (chain_id=33, block=7357904)
[PASS] op-node RPC connectivity     .. http://127.0.0.1:9545
[FAIL] L2 block production          .. block 202548 unchanged after 6s (expected 2s block time)
[PASS] L1 block production          .. 7357904 -> 7357907 (+3 in 35s)
[WARN] op-node sync status          .. unsafe=202548, safe=202503, finalized=0, lag=45 blocks (finalized at genesis)
[SKIP] Batcher health               .. no workdir configured (need rollup.json for batcher address)
[PASS] Account funding (L2)         .. 0.500000 RBTC
[PASS] Account funding (L1)         .. 1.200000 RBTC
[PASS] Batcher funding (L1)         .. 0.150000 RBTC (0x92D35a12...)
[WARN] Proposer funding (L1)        .. 0.005000 RBTC (low) (0x915e202E...)
[FAIL] Transaction test             .. tx 0x1a2b3c... not included after 30s

7 passed, 2 warnings, 2 failed, 1 skipped
```
