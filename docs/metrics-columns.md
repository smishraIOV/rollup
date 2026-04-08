# Metrics CSV Column Reference

Columns exported in the rollup-monitor stats CSV and the rollup-experiment run CSV.

---

## Rollup-monitor stats CSV

Columns in the monitor’s stats export.

## Core Identifiers

| Column | Type | Description |
| ------ | ---- | ----------- |
| `timestamp` | ISO 8601 timestamp (local timezone) |
| `l2_block` | L2 block number being processed |
| `l1_block` | Latest known L1 block number |
| `latest_l1_block` | Latest L1 block (alias) |
| `latest_l2_block` | Latest L2 block (alias) |

## Throughput Metrics

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `tps` | `user_tx_count / block_time_s` | Instantaneous TPS per L2 block |
| `tps_rolling` | `sum(tx_counts) / window_duration` | Rolling window TPS (default 30s) |
| `tps_simulator` | `confirmed_txs / window_duration` | TPS from simulator confirmations |
| `tps_window_s` | configured value | Rolling TPS window duration |
| `theoretical_max_tps` | `gas_limit / (block_time × 21000)` | Theoretical max for chain config |

## Transaction Cost Metrics

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `l2_tx_cost_rbtc` | `avg(tx_costs) / 1e18` | Average tx cost per L2 block |
| `l2_tx_cost_min_rbtc` | `min(tx_costs) / 1e18` | Minimum tx cost in block |
| `l2_tx_cost_max_rbtc` | `max(tx_costs) / 1e18` | Maximum tx cost in block |

### Per-Transaction Cost

```text
tx_cost = (effectiveGasPrice × gasUsed) + L1Fee
```

- `effectiveGasPrice`: Gas price from receipt (or tx.GasPrice fallback)
- `gasUsed`: Gas consumed (from receipt)
- `L1Fee`: OP Stack L1 data fee (from receipt, if present)

## Transaction Speed and Count

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `l2_tx_speed_s` | `receipt_time - send_time` | Tx latency (simulator only) |
| `l2_tx_count` | count of non-deposit txs | User txs in L2 block |
| `l1_tx_count` | count of txs | Transactions in L1 block |

## Batcher Metrics

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `posting_freq_s` | `current_post_time - last_post_time` | Time between batcher L1 posts |
| `batcher_post_cost_rbtc` | `(gasPrice × gasUsed + L1Fee) / 1e18` | Cost per batcher L1 tx |
| `batcher_data_size_bytes` | `len(tx.Data())` | Calldata size per batcher post |
| `compression_ratio` | `compr_ratio_sum / compr_ratio_count` | Cumulative avg compression |
| `compression_ratio_delta` | per-channel delta | Per-channel compression ratio |
| `batcher_pending_blocks` | from Prometheus | L2 blocks waiting to be batched |
| `batcher_pending_bytes` | from Prometheus | Bytes pending in pipeline |
| `batcher_l1_basefee_gwei` | from Prometheus | L1 base fee (gwei) |
| `batcher_balance_rbtc` | from Prometheus | Batcher L1 balance |
| `batcher_channel_timeouts` | delta from Prometheus | Channel timeout events |
| `batcher_tx_failed` | delta from Prometheus | Failed batcher txs |
| `batcher_gas_bumps` | from Prometheus | Gas bump count |

## Batch Composition (per completed channel)

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `l2_blocks_per_batch` | decoded from calldata | L2 blocks in completed batch |
| `l2_txs_per_batch` | decoded from calldata | L2 txs in completed batch |
| `l1_txs_per_batch` | count of L1 posts | L1 txs to post the batch |
| `l2_to_l1_throughput` | `l2_txs / latency_s` | L2 txs/s reaching L1 finality |
| `l2_to_l1_latency` | `l1_confirm_time - earliest_l2_time` | Time from L2 to L1 confirm |

## Batcher Cumulative Totals

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `total_batcher_cost_rbtc` | `sum(batcher_post_costs)` | Cumulative batcher L1 costs |
| `total_batcher_data_bytes` | `sum(batcher_data_sizes)` | Cumulative bytes posted |
| `total_batcher_posts` | count | Cumulative batcher L1 txs |
| `total_batcher_blocks` | count | L1 blocks with batcher txs |

## Bridge Metrics

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `deposits` | `deposit_txs - 1` | User deposits (excludes system deposit) |
| `withdrawals` | count to L2ToL1MessagePasser | Withdrawals initiated |
| `total_deposits` | `sum(deposits)` | Cumulative deposits |
| `total_withdrawals` | `sum(withdrawals)` | Cumulative withdrawals |
| `last_deposit_cost_rbtc` | last observed | Cost of last deposit |
| `exit_cost_rbtc` | last observed | Cost to withdraw from L2 |

## Sync Status

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `safe_head_lag` | `unsafe_l2 - safe_l2` | Gap between heads (blocks) |
| `unsafe_l2` | from op-node syncStatus | Latest unsafe L2 block |
| `safe_l2` | from op-node syncStatus | Latest safe L2 block |

## Cumulative Counters

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `total_l2_txs` | `sum(l2_tx_counts)` | Total user txs processed |
| `total_l2_txs_finalized` | `sum(l2_txs_per_batch)` | Total L2 txs confirmed on L1 |

## Pending Transactions and Balances

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `l1_pending_txs` | `pending_nonce - confirmed_nonce` | Pending txs on L1 |
| `l2_pending_txs` | `pending_nonce - confirmed_nonce` | Pending txs on L2 |
| `l1_balance_rbtc` | `balance / 1e18` | Account balance on L1 |
| `l2_balance_rbtc` | `balance / 1e18` | Account balance on L2 |
| `txpool_pending` | from txpool_status RPC | Executable txs in L2 mempool |
| `txpool_queued` | from txpool_status RPC | Non-executable txs in mempool |

## Derivation Health (Prometheus)

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `deriv_errors_delta` | `current - previous` | Derivation errors since poll |
| `pipeline_resets_delta` | `current - previous` | Pipeline resets since poll |
| `seq_errors_delta` | `current - previous` | Sequencing errors since poll |
| `l1_head_latency_s` | from Prometheus | Seconds behind L1 head |

## Proposer Metrics (Prometheus)

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `proposed_seq_num` | from Prometheus | Latest proposed sequence number |
| `proposer_balance_rbtc` | from Prometheus | Proposer L1 balance |

---

## Rollup-experiment run CSV

Columns in each `experiment_run_<id>.csv` and `combined.csv`, in canonical order from `ExperimentSampleCSVHeader()`.

### Knobs and run metadata

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `run_id` | generated by runner | Experiment run identifier. |
| `t_seconds` | `now - run_start_time` | Elapsed wall-clock seconds since run start. |
| `tx_rate` | from configured curve / `rate_runs` | Active simple-tx send rate at sample time (tx/s). |
| `tx_value` | from configured curve | Value per simple tx (RBTC). |
| `accounts` | configured value | Number of derived traffic accounts used by simulator. |
| `deposit_rbtc_rate_s` | from configured curve | L1->L2 RBTC deposit attempt rate (ops/s). |
| `deposit_rbtc_value` | from configured curve | Value per RBTC deposit (RBTC). |
| `deposit_erc20_rate_s` | from configured curve | L1->L2 ERC20 deposit attempt rate (ops/s). |
| `deposit_erc20_value` | from configured curve | Value per ERC20 deposit (token base units or configured amount semantics). |
| `withdraw_rbtc_rate_s` | from configured curve | L2->L1 RBTC withdrawal attempt rate (ops/s). |
| `withdraw_rbtc_value` | from configured curve | Value per RBTC withdrawal (RBTC). |
| `withdraw_erc20_rate_s` | from configured curve | L2->L1 ERC20 withdrawal attempt rate (ops/s). |
| `withdraw_erc20_value` | from configured curve | Value per ERC20 withdrawal (token base units or configured amount semantics). |
| `max_l1_tx_size` | run config | Batcher knob for max L1 tx size. |
| `max_channel_duration` | run config | Batcher knob for max channel duration. |
| `max_blocks_per_span_batch` | run config | Batcher knob for span batch block cap (effective only for span batch mode). |
| `max_pending_tx` | run config | Batcher txmgr max pending tx setting. |
| `gas_limit` | run config | L2 gas limit target used for the run. |
| `block_time` | run config / rollup config | L2 block time used for the run (seconds). |
| `clean_start` | set by run orchestration | `true` if run started after successful sequencer pause + full batcher drain; else `false`. |
| `start_unsafe_blocks` | sampled at run start | Unsafe L2 block number at run start; useful for filtering pre-run finalized totals. |

### Time and chain state measurements

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `timestamp` | sample wall-clock timestamp | ISO8601 UTC timestamp for the row. |
| `l2_block` | from monitor metrics | Latest observed L2 block number. |
| `l1_block` | from monitor metrics | Latest observed L1 block number. |
| `tps` | `l2_tx_count / block_time_window` | Instantaneous/short-window L2 TPS from monitor. |
| `l2_tx_cost_rbtc` | `avg(tx_cost_wei) / 1e18` | Mean L2 tx cost in RBTC. |
| `l2_tx_cost_min_rbtc` | `min(tx_cost_wei) / 1e18` | Minimum L2 tx cost in RBTC. |
| `l2_tx_cost_max_rbtc` | `max(tx_cost_wei) / 1e18` | Maximum L2 tx cost in RBTC. |
| `l2_tx_speed_s` | `receipt_time - send_time` | Mean tx latency in seconds (simulated txs). |
| `l2_tx_count` | count | Number of relevant L2 txs in the sampling window/block. |
| `l1_tx_count` | count | Number of L1 txs in the sampling window/block. |
| `posting_freq_s` | `current_post_ts - previous_post_ts` | Time between batcher L1 post events. |
| `deposits` | count | Deposits observed in sample scope. |
| `withdrawals` | count | Withdrawals observed in sample scope. |
| `total_l2_txs` | cumulative count | Total L2 txs observed since run start. |
| `total_deposits` | cumulative count | Total deposits since run start. |
| `total_withdrawals` | cumulative count | Total withdrawals since run start. |
| `safe_head_lag` | `unsafe_l2 - safe_l2` | Unsafe/safe head distance in blocks. |
| `unsafe_l2` | from op-node sync status | Current unsafe L2 head block number. |
| `safe_l2` | from op-node sync status | Current safe L2 head block number. |

### Batcher and pipeline measurements

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `batcher_post_cost_rbtc` | `(gas_used * effective_gas_price + l1_fee) / 1e18` | Cost of latest/representative batcher post tx in RBTC. |
| `batcher_l1_gas_spend_wei` | `gas_used * effective_gas_price` | L1 gas spend (wei) for batcher post tx. |
| `batcher_l1_gas_price_wei` | from tx receipt | Effective L1 gas price (wei) for batcher post tx. |
| `batcher_data_size_bytes` | `len(tx_data)` | Batcher calldata size in bytes. |
| `compression_ratio` | `channel_compr_ratio_sum / channel_compr_ratio_count` | Running compression ratio. |
| `compression_ratio_delta` | per completed channel delta | Per-channel compression ratio update. |
| `txpool_pending` | from `txpool_status` | Pending executable L2 tx count. |
| `txpool_queued` | from `txpool_status` | Queued non-executable L2 tx count. |
| `batcher_pending_blocks` | Prometheus `pending_blocks_count{stage="added"}` (fallback unlabeled) | Live pending L2 blocks in batcher pipeline. |
| `batcher_pending_bytes` | Prometheus `pending_blocks_bytes_current` | Pending bytes in batcher pipeline. |
| `batcher_l1_basefee_gwei` | Prometheus `txmgr_basefee_wei / 1e9` | L1 base fee in gwei. |
| `batcher_balance_rbtc` | Prometheus `_balance` | Batcher account balance in RBTC. |
| `batcher_channel_timeouts` | Prometheus `channel_total{stage="timed_out"}` | Channel timeout counter/delta as recorded by monitor. |
| `batcher_tx_failed` | Prometheus `batcher_tx_total{stage="failed"}` | Failed batcher tx counter/delta as recorded by monitor. |
| `batcher_gas_bumps` | Prometheus `txmgr_tx_gas_bump` | Number of gas bumps by txmgr. |
| `total_batcher_posts` | cumulative count | Total batcher posts to L1. |
| `total_batcher_blocks` | cumulative count | Total L1 blocks containing batcher posts. |
| `total_batcher_cost_rbtc` | cumulative sum | Cumulative batcher L1 posting cost in RBTC. |
| `total_batcher_data_bytes` | cumulative sum | Cumulative batcher posted calldata bytes. |
| `total_l2_txs_finalized` | cumulative count | Total L2 txs finalized/confirmed through L1 posting pipeline. |
| `l2_blocks_per_batch` | decoded per closed channel | Number of L2 blocks represented per batch/channel event. |
| `l2_txs_per_batch` | decoded per closed channel | Number of L2 txs represented per batch/channel event. |
| `l1_txs_per_batch` | count | L1 txs used to post a batch/channel. |
| `l2_to_l1_throughput` | `l2_txs / l2_to_l1_latency` | Effective finalized throughput from L2 to L1 (tx/s). |
| `l2_to_l1_latency` | `l1_confirm_ts - earliest_l2_ts` | End-to-end latency from L2 inclusion to L1 confirmation. |
| `channel_open_l1_blocks` | count | Number of L1 blocks a channel remained open (monitor-derived). |

### Derived columns (computed in `runner.emitSample`)

| Column | Formula | Description |
| ------ | ------- | ----------- |
| `amortized_l1_cost_per_l2_tx` | `total_batcher_cost_rbtc / total_l2_txs` (when `total_l2_txs >= 1` and cost > 0, else 0) | Average L1 posting cost allocated per L2 tx. |
| `total_tx_cost_rbtc` | `l2_tx_cost_rbtc + amortized_l1_cost_per_l2_tx` | End-to-end mean tx cost estimate (L2 execution + amortized L1 posting). |
| `total_tx_cost_min_rbtc` | `l2_tx_cost_min_rbtc + amortized_l1_cost_per_l2_tx` | Min-variant total cost estimate. |
| `total_tx_cost_max_rbtc` | `l2_tx_cost_max_rbtc + amortized_l1_cost_per_l2_tx` | Max-variant total cost estimate. |
| `compressed_data_per_tx_kb` | `(total_batcher_data_bytes / total_l2_txs) / 1024` (when `total_l2_txs >= 1`, bytes > 0, and `compression_ratio_delta > 0`, else 0) | Compressed data footprint per tx (KB). |
| `raw_data_per_tx_kb` | `compressed_data_per_tx_kb / compression_ratio_delta` (under same guard, else 0) | Estimated raw (pre-compression) data per tx (KB). |
| `normalized_tps` | `l2_to_l1_throughput / tx_rate` (when `tx_rate >= 1`, else 0) | Realized finalized throughput normalized by requested simple-tx rate. |
| `data_throughput_bytes_per_s` | `total_batcher_data_bytes / t_seconds` (when `t_seconds > 0`, bytes > 0, and `total_l2_txs >= 1`, else 0) | Average calldata throughput since run start (bytes/s). |
