# rollup-tui

Terminal UI for running rollup experiments and tests. Pick an experiment from the list, press Enter to run it, and see the result in the panel below.

## Usage

Set env (or use defaults: testnet L1, localhost L2, no workdir), then run:

**Bash / Zsh:**
```bash
export L1_RPC_URL="https://public-node.testnet.rsk.co"
export L2_RPC_URL="http://127.0.0.1:8545"
export WORKDIR="31_05_02_2026_93112"
export ROLLUP_STATS_PRIVATE_KEY="<hex_key_with_L2_RBTC>"   # optional, needed for "Send sample txs"
go run ./cmd/rollup-tui/
```

**Fish:**
```fish
set -x L1_RPC_URL "https://public-node.testnet.rsk.co"
set -x L2_RPC_URL "http://127.0.0.1:8545"
set -x WORKDIR "31_05_02_2026_93112"
set -x ROLLUP_STATS_PRIVATE_KEY "<hex_key_with_L2_RBTC>"   # optional
go run ./cmd/rollup-tui/
```

**Keys:** ↑↓ move • Enter run selected experiment • **b** refresh L1/L2 account balances • **PgUp/PgDn** scroll output • **q** or **Ctrl+C** quit (even while an experiment is running)

## Experiments

- **Send sample txs (speed + cost)** – Sends 5 L2 txs (0-value to self), measures inclusion time and cost. Requires `ROLLUP_STATS_PRIVATE_KEY` with L2 RBTC.
- **Tx cost (from chain)** – Average L2 tx cost from recent blocks.
- **Max TPS** – Max transactions per second over scanned blocks.
- **Bridging cost RBTC / USDRIF** – L1 gas cost of deposits (from recent txs).
- **Exit cost (without dispute)** – L1 cost for prove + finalize withdrawal.
- **L1 rollup data cost** – Cost of batcher txs to batch inbox.
- **Compression ratio** – Sample zlib compression ratio.
- **Run all** – Runs all of the above and prints combined output.

All fee outputs are in **RBTC**.

**Account panel:** The line under config shows the address (from `ROLLUP_STATS_PRIVATE_KEY`) and L1/L2 balances in RBTC. Press **b** to refresh balances. Use the menu to run **Account: Deposit RBTC L1→L2** (sends 0.01 RBTC from L1 to L2 via the bridge) or **Account: Withdraw RBTC L2→L1** (initiates withdrawal on L2; you must prove + finalize on L1 after the challenge period to complete).

**Log file:** All experiment and account action output is appended to `rollup-tui.log` in the workdir (or current directory if workdir is not set). Use it for future reference.
