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

## Rollup-experiment run CSV (run metadata)

Per-run knobs and metadata columns in each experiment sample row. All rows in a run share the same values.

| Column | Type | Description |
| ------ | ---- | ----------- |
| `run_id` | int | Experiment run number |
| `clean_start` | bool | `true` if the run started with a fully drained batcher (sequencer was paused and all of pending_blocks_count, pending_blocks_bytes_current, blocks_added_count reached zero). `false` if sequencer pause or full drain failed; early samples may include pre-run data. |
| `start_unsafe_blocks` | uint64 | L2 **block height** (block number) of the unsafe head at run start. Use with `safe_l2` in post-processing: samples where `safe_l2 < start_unsafe_blocks` can contain pre-run finalizations; deltas from the first row where `safe_l2 >= start_unsafe_blocks` give run-only totals for amortized metrics. |
