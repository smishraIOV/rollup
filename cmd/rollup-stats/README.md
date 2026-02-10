# rollup-stats

CLI that runs all rollup experiments and prints a combined report. For an interactive menu to run individual tests, use **rollup-tui** (`go run ./cmd/rollup-tui/`). All L2 fees are reported in **RBTC**.

## Usage

**Observe-only** (no sending; uses existing chain data):

```bash
go run ./cmd/rollup-stats/ \
  --l1-rpc https://public-node.testnet.rsk.co \
  --l2-rpc http://127.0.0.1:8545 \
  --workdir 31_05_02_2026_93112
```

**Automated** (sends sample L2 txs and measures speed + cost):

```bash
go run ./cmd/rollup-stats/ \
  --l1-rpc https://public-node.testnet.rsk.co \
  --l2-rpc http://127.0.0.1:8545 \
  --workdir 31_05_02_2026_93112 \
  --sample-txs 5 \
  --private-key <HEX_KEY_WITH_L2_RBTC>
```

The key must hold L2 RBTC (e.g. from a prior bridge). The tool sends 0-value txs to self, waits for inclusion, then reports tx speed (avg + p95) and tx cost in RBTC.

The workdir must contain `rollup.json` and `l1.json` (same layout as deploy-rollup output).

## Flags

| Flag | Description |
|------|-------------|
| `--l1-rpc` | L1 (RSK) RPC URL (required) |
| `--l2-rpc` | L2 execution RPC URL (required) |
| `--workdir` | Directory with rollup.json and l1.json (required) |
| `--sample-txs` | Number of L2 txs to send for speed/cost (0 = observe-only). With `--private-key`, sends txs and reports speed + cost automatically. |
| `--private-key` | Hex private key with L2 RBTC; used when `--sample-txs` > 0. Env: `ROLLUP_STATS_PRIVATE_KEY` |
| `--blocks` | Number of L2 blocks to scan for TPS and tx cost (default 200) |
| `--compression` | Report max data compression ratio (sample payload; intended for regtest) |

## Metrics

- **Tx cost** – Average L2 cost per tx (gas + L1 fee) in RBTC, from recent blocks.
- **Max TPS** – Maximum transactions per second over the scanned L2 blocks.
- **Bridging cost (RBTC)** – L1 gas cost of depositing native RBTC (OptimismPortal).
- **Bridging cost (USDRIF)** – L1 gas cost of bridging ERC20 (L1StandardBridge).
- **Exit cost (without dispute)** – Estimated L1 cost for prove + finalize withdrawal (2× avg portal tx with value 0).
- **L1 rollup data cost** – Total L1 cost of batcher txs to the batch inbox (sequencer publishing).
- **L2 fees** – All L2 fee outputs are in RBTC (native token).
- **Max data compression** – Optional; compression ratio on sample payload (use `--compression`; best on regtest).
