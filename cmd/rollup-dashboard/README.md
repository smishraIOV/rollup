# Rollup Dashboard

Interactive TUI for running and managing a rollup node. Combines subprocess management, live log viewing, health monitoring, and batcher configuration in a single terminal interface.

## Overview

The dashboard:

- **Starts and manages** the `rollup-node` as a child process
- **Streams logs** with filtering by level (TRACE..CRIT) and component (EXECUTION, CONSENSUS, BATCHER, PROPOSER)
- **Monitors health** of all layers (L1, L2, op-node, batcher, proposer) via RPC and Prometheus
- **Edits batcher settings** and applies them by restarting the node

## Prerequisites

1. A built `rollup-node` binary (or `go run`-able source)
2. A rollup-node TOML config file (e.g. `rollup-node.toml`)
3. Deployment artifacts referenced by the config (`rollup.json`, `genesis.json`, etc.)

## Quick Start

```bash
# Using a TOML config (recommended)
go run ./cmd/rollup-dashboard/... --config rollup-node.toml

# With an explicit binary path
go run ./cmd/rollup-dashboard/... \
  --rollup-node-bin ./rollup-node \
  --config ./rollup-node.toml

# Auto-discover: if rollup-node.toml exists in the current directory,
# it is picked up automatically
go run ./cmd/rollup-dashboard/...
```

## Command-Line Flags

| Flag | Env Var | Default | Description |
| --- | --- | --- | --- |
| `--config`, `-c` | `ROLLUP_NODE_CONFIG` | auto-discover | Path to rollup-node TOML config file |
| `--rollup-node-bin` | `ROLLUP_NODE_BIN` | `rollup-node` | Path to rollup-node binary |
| `--log-buffer` | - | `10000` | Log ring buffer capacity (number of lines kept in memory) |

## TUI Layout

```text
┌──────────────────────────────────────────────────────┐
│ HEALTH BAR: L1/L2 block#, sync status, liveness     │
├──────────────────────────────────────────────────────┤
│ LOG PANE (expandable, ~60% height)                   │
│ [level filter: 1-TRACE 2-DEBUG 3-INFO ...]           │
│ [context filter: e-EXEC c-CONS b-BATCH p-PROP]      │
│                                                      │
├──────────────────────────────────────────────────────┤
│ BATCHER SETTINGS (collapsible, Tab to toggle)        │
│ ▸ Max L1 Tx Size:  120000                            │
│   Compression Algo: zlib                             │
├──────────────────────────────────────────────────────┤
│ [?] help  [Tab] switch pane  [l] expand log  [q] quit│
└──────────────────────────────────────────────────────┘
```

## Keyboard Shortcuts

### General

| Key | Action |
| --- | --- |
| `?` | Toggle help overlay |
| `Tab` | Switch focus between Log and Settings panes |
| `l` | Expand/collapse log to full screen |
| `q` / `Ctrl+C` | Quit (sends SIGINT to rollup-node) |

### Log Pane

| Key | Action |
| --- | --- |
| `1`-`6` | Toggle log level filter (1=TRACE, 2=DEBUG, 3=INFO, 4=WARN, 5=ERROR, 6=CRIT) |
| `e` | Toggle EXECUTION logs |
| `c` | Toggle CONSENSUS logs |
| `b` | Toggle BATCHER logs |
| `p` | Toggle PROPOSER logs |
| `g` | Toggle GENERAL (dashboard) logs |
| `j` / `↓` | Scroll down |
| `k` / `↑` | Scroll up |
| `PgDn` / `PgUp` | Page scroll |
| `G` / `End` | Jump to bottom (latest) |
| `Home` | Jump to top (oldest) |

### Settings Pane

| Key | Action |
| --- | --- |
| `↑` / `↓` | Select field |
| `Enter` | Edit selected field |
| `Space` | Cycle option (for enum fields like compressor, compression_algo) |
| `Esc` | Cancel edit |
| `A` | Apply settings: saves TOML and restarts rollup-node |
| `Tab` | Collapse settings and return to log pane |

## Batcher Settings

The following batcher fields can be edited at runtime:

| Field | Description | Default |
| --- | --- | --- |
| `max_l1_tx_size` | Max batch tx size in bytes | `120000` |
| `max_channel_duration` | Max L1 blocks before sealing (0 = unlimited) | `0` |
| `sub_safety_margin` | L1 blocks subtracted from channel timeout | `10` |
| `max_pending_transactions` | Max in-flight L1 txs | `1` |
| `poll_interval` | How often to poll L2 for new blocks | `2s` |
| `compressor` | Compressor type: shadow, ratio, none | `shadow` |
| `compression_algo` | Algorithm: zlib, brotli, brotli-9, etc. | `zlib` |
| `target_num_frames` | Target frames per channel | `1` |
| `approx_compr_ratio` | Approximate compression ratio (for ratio compressor) | `0.4` |
| `batch_type` | 0 = SingularBatch, 1 = SpanBatch | `0` |
| `data_availability_type` | calldata, blobs, or auto | `calldata` |

When you press `A` to apply, the dashboard:

1. Writes the updated `[batcher]` section to the TOML config file
2. Sends SIGINT to the running rollup-node
3. Restarts the rollup-node with the updated config
4. Resumes health monitoring once the node is back up

## Health Bar Glossary

The health bar at the top of the TUI shows live rollup state. Press `?` in the dashboard for the built-in glossary.

### Block heads

| Label | Meaning |
| --- | --- |
| L1 | Latest L1 (RSK) block seen by the node |
| L2 / unsafe | L2 chain tip -- the latest block the sequencer has produced |
| safe | Highest L2 block fully derived from L1 batch data |
| finalized | Highest L2 block derived from finalized L1 data |
| lag | `unsafe - safe`: blocks sequenced but not yet confirmed via L1 |

The invariant is always `finalized <= safe <= unsafe`.

### Block lifecycle

```text
Sequencer produces block  ──►  unsafe head (chain tip)
Batcher posts batch to L1 ──►  derivation re-derives it  ──►  safe head
L1 block becomes finalized ──►  finalized head
```

### Process & pipeline

| Label | Meaning |
| --- | --- |
| node / batcher / proposer | Process liveness (UP/DOWN) |
| deriv | Derivation pipeline state: `active` (processing batches) or `idle` |
| L1lag | Seconds between the latest L1 block timestamp and wall-clock time |

### Batcher metrics

| Label | Meaning |
| --- | --- |
| pending | Blocks the batcher has queued but not yet posted to L1 |
| bumps | Gas-price bumps the batcher performed on stuck L1 transactions |
| bal | Batcher's L1 account balance (funds the L1 tx fees) |

### Proposer metrics

| Label | Meaning |
| --- | --- |
| proposed | Latest L2 output root sequence number submitted on-chain |
| bal | Proposer's L1 account balance |

## Health Monitoring

The health bar polls the following endpoints (derived automatically from the rollup-node TOML):

| Source | Data |
| --- | --- |
| L2 RPC (`:8545`) | Latest L2 block number |
| L1 RPC | Latest L1 block number |
| op-node RPC (`:9545`) | Sync status (unsafe/safe/finalized L2 heads) |
| Node Prometheus | Process liveness, derivation state, L1 latency |
| Batcher Prometheus | Pending blocks/bytes, gas bumps, balance |
| Proposer Prometheus | Proposed sequence number, balance |

## See Also

- [rollup-node](../rollup-node/README.md) -- The node binary this dashboard wraps
- [rollup-monitor](../rollup-monitor/) -- Standalone monitoring TUI (connects to an already-running node)
- [rollup-experiment](../rollup-experiment/) -- Automated experiment runner with batcher parameter sweeps
