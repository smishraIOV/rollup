# Compression Analysis Report

## Overview

**29 experiment runs** comprising **34,800 total samples** (29,580 steady-state after trimming 15% warmup). Data availability: **Calldata**. Batch type: **SingularBatch**.

The experiments sweep **block time**, **gas limit**, **max L1 tx size**, and **transaction rate** to measure how the OP-stack batcher compresses L2 transaction data before posting to L1.

## Experiment Matrix

| Run | Block Time | Gas Limit | Max L1 Tx Size | Tx Rate Range | Samples |
| ---: | ----------: | ---------: | --------------: | -------------: | -------: |
| 1 | 2s | 30M | 120K | 2–10 tx/s | 1020 |
| 2 | 2s | 30M | 60K | 2–10 tx/s | 1020 |
| 3 | 2s | 30M | 60K | 2–10 tx/s | 1020 |
| 4 | 2s | 30M | 120K | 2–10 tx/s | 1020 |
| 5 | 2s | 30M | 120K | 2–10 tx/s | 1020 |
| 6 | 2s | 21M | 120K | 2–10 tx/s | 1020 |
| 7 | 2s | 30M | 120K | 2–10 tx/s | 1020 |
| 8 | 2s | 60M | 120K | 2–10 tx/s | 1020 |
| 9 | 1s | 21M | 120K | 2–10 tx/s | 1020 |
| 10 | 1s | 30M | 120K | 2–10 tx/s | 1020 |
| 11 | 1s | 60M | 120K | 2–10 tx/s | 1020 |
| 12 | 4s | 21M | 120K | 2–10 tx/s | 1020 |
| 13 | 4s | 30M | 120K | 2–10 tx/s | 1020 |
| 14 | 4s | 60M | 120K | 2–10 tx/s | 1020 |
| 15 | 4s | 21M | 120K | 1–221 tx/s | 1020 |
| 16 | 4s | 30M | 120K | 1–240 tx/s | 1020 |
| 17 | 4s | 60M | 120K | 1–292 tx/s | 1020 |
| 18 | 4s | 21M | 120K | 16–32 tx/s | 1020 |
| 19 | 4s | 30M | 120K | 15–34 tx/s | 1020 |
| 20 | 4s | 60M | 120K | 16–33 tx/s | 1020 |
| 21 | 4s | 21M | 120K | 100–100 tx/s | 1020 |
| 22 | 4s | 30M | 120K | 100–100 tx/s | 1020 |
| 23 | 4s | 60M | 120K | 100–100 tx/s | 1020 |
| 24 | 1s | 21M | 120K | 100–100 tx/s | 1020 |
| 25 | 1s | 30M | 120K | 100–100 tx/s | 1020 |
| 26 | 1s | 60M | 120K | 100–100 tx/s | 1020 |
| 27 | 1s | 21M | 120K | 2–10 tx/s | 1020 |
| 28 | 1s | 30M | 120K | 2–10 tx/s | 1020 |
| 29 | 1s | 60M | 120K | 2–10 tx/s | 1020 |

## Key Findings

1. **Compression ratio** across all runs: mean **0.573**, median 0.590, range 0.447–0.628. Roughly 43% of raw L2 data is eliminated by zlib/channel compression before L1 posting.
2. **Best compression** (0.4482): Run 3: gas=30M, bt=2s, txsz=60K, ptx=3. **Worst** (0.6266): Run 14: gas=60M, bt=4s, txsz=120K, ptx=2.
3. **Data per transaction**: compressed 0.281 KB/tx (median 0.137), raw 0.471 KB/tx (median 0.241). Per-tx values decrease at higher tx rates due to batcher saturation — the batcher hits its L1 posting ceiling and cannot keep up, diluting cumulative data across more transactions.
4. **Absolute batcher post size**: compressed 108.9 KB (median 115.6), raw 188.1 KB (median 191.6). Post sizes are remarkably stable across tx rates; the batcher fills each L1 transaction to near its `max_l1_tx_size` limit.
5. **`max_l1_tx_size` effect**: smaller L1 tx size (60K) yields the best (lowest) compression ratio (0.4560), likely because smaller frames force more frequent posting with less padding.
6. **Block time effect**: 1s → CR 0.5623, 2s → CR 0.5463, 4s → CR 0.5984. Shorter block times produce slightly better compression, consistent with more frequent, smaller batches compressing more efficiently.

## Charts

### Raw vs Compressed Data per Transaction

![Raw vs Compressed Data per Transaction](charts/compression_raw_vs_compressed_timeseries.png)

Scatter + rolling mean of compressed and raw KB/tx over time for each run. The gap between the two lines is the compression saving.

### Raw vs Compressed Data per Batcher Post (absolute KB)

![Raw vs Compressed Data per Batcher Post (absolute KB)](charts/compression_raw_vs_compressed_absolute.png)

Same view as above but in absolute KB per batcher post rather than per-transaction. Shows that post sizes stay near the `max_l1_tx_size` ceiling regardless of tx rate.

### Batcher Saturation Diagnostic

![Batcher Saturation Diagnostic](charts/compression_batcher_saturation.png)

Left: cumulative batcher data vs time/rate — a flattening curve signals the batcher is at its L1 posting ceiling. Right: pending bytes/blocks backlog.

### Compression Ratio over Time

![Compression Ratio over Time](charts/compression_ratio_vs_tx_rate.png)

Per-channel (or cumulative) compression ratio over time for each run.

### Compression Ratio vs Raw Data per Batch

![Compression Ratio vs Raw Data per Batch](charts/compression_ratio_vs_raw_per_batch.png)

Whether larger raw batches compress better or worse.

### Compression Ratio by Configuration

![Compression Ratio by Configuration](charts/compression_ratio_by_config.png)

Box plots showing how `max_l1_tx_size` and `max_channel_duration` affect compression.

### Raw Data per Batcher Post (bar chart)

![Raw Data per Batcher Post (bar chart)](charts/compression_raw_data_per_l1_block.png)

Horizontal bar chart of mean raw KB per batcher post by run.

## Summary Table

| Run | CR (mean) | Compressed KB/tx | Raw KB/tx | Raw KB/post | Samples |
| :--- | ---------: | ----------------: | ---------: | -----------: | -------: |
| Run 1: gas=30M, bt=2s, txsz=120K, ptx=1 | 0.5076 | 0.1374 | 0.2707 | 229.9 | 1020 |
| Run 2: gas=30M, bt=2s, txsz=60K, ptx=1 | 0.4637 | 0.1243 | 0.2686 | 124.6 | 1020 |
| Run 3: gas=30M, bt=2s, txsz=60K, ptx=3 | 0.4482 | 0.1099 | 0.2455 | 129.3 | 1020 |
| Run 4: gas=30M, bt=2s, txsz=120K, ptx=1 | 0.5579 | 0.2836 | 0.5089 | 208.8 | 1020 |
| Run 5: gas=30M, bt=2s, txsz=120K, ptx=2 | 0.5905 | 0.1839 | 0.3119 | 197.5 | 1020 |
| Run 6: gas=21M, bt=2s, txsz=120K, ptx=2 | 0.5957 | 0.0526 | 0.0883 | 196.2 | 1020 |
| Run 7: gas=30M, bt=2s, txsz=120K, ptx=2 | 0.6006 | 0.2303 | 0.3841 | 194.5 | 1020 |
| Run 8: gas=60M, bt=2s, txsz=120K, ptx=2 | 0.6057 | 0.2399 | 0.3964 | 192.6 | 1020 |
| Run 9: gas=21M, bt=1s, txsz=120K, ptx=2 | 0.5723 | 0.0358 | 0.0626 | 204.0 | 1020 |
| Run 10: gas=30M, bt=1s, txsz=120K, ptx=2 | 0.6002 | 0.4105 | 0.6849 | 194.6 | 1020 |
| Run 11: gas=60M, bt=1s, txsz=120K, ptx=2 | 0.6103 | 0.8061 | 1.3215 | 191.1 | 1020 |
| Run 12: gas=21M, bt=4s, txsz=120K, ptx=2 | 0.6223 | 0.3119 | 0.5015 | 187.1 | 1020 |
| Run 13: gas=30M, bt=4s, txsz=120K, ptx=2 | 0.6247 | 1.0892 | 1.7438 | 186.4 | 1020 |
| Run 14: gas=60M, bt=4s, txsz=120K, ptx=2 | 0.6266 | 1.6052 | 2.5628 | 186.0 | 1020 |
| Run 15: gas=21M, bt=4s, txsz=120K, ptx=1 | 0.5998 | 0.0613 | 0.1022 | 180.8 | 1020 |
| Run 16: gas=30M, bt=4s, txsz=120K, ptx=1 | 0.5931 | 0.2076 | 0.3499 | 186.0 | 1020 |
| Run 17: gas=60M, bt=4s, txsz=120K, ptx=1 | 0.5894 | 0.3525 | 0.5974 | 180.6 | 1020 |
| Run 18: gas=21M, bt=4s, txsz=120K, ptx=1 | 0.5907 | 0.4508 | 0.7638 | 194.8 | 1020 |
| Run 19: gas=30M, bt=4s, txsz=120K, ptx=1 | 0.5942 | 0.3737 | 0.6293 | 191.5 | 1020 |
| Run 20: gas=60M, bt=4s, txsz=120K, ptx=1 | 0.5966 | 0.3734 | 0.6261 | 190.0 | 1020 |
| Run 21: gas=21M, bt=4s, txsz=120K, ptx=1 | 0.5904 | 0.0532 | 0.0900 | 186.4 | 1020 |
| Run 22: gas=30M, bt=4s, txsz=120K, ptx=1 | 0.5809 | 0.0781 | 0.1343 | 186.8 | 1020 |
| Run 23: gas=60M, bt=4s, txsz=120K, ptx=1 | 0.5725 | 0.1482 | 0.2585 | 193.0 | 1020 |
| Run 24: gas=21M, bt=1s, txsz=120K, ptx=1 | 0.5544 | 0.1380 | 0.2488 | 200.1 | 1020 |
| Run 25: gas=30M, bt=1s, txsz=120K, ptx=1 | 0.5525 | 0.1359 | 0.2459 | 201.4 | 1020 |
| Run 26: gas=60M, bt=1s, txsz=120K, ptx=1 | 0.5502 | 0.1424 | 0.2587 | 189.4 | 1020 |
| Run 27: gas=21M, bt=1s, txsz=120K, ptx=1 | 0.5415 | 0.0000 | 0.0000 | 0.0 | 1020 |
| Run 28: gas=30M, bt=1s, txsz=120K, ptx=1 | 0.5415 | 0.0000 | 0.0000 | 0.0 | 1020 |
| Run 29: gas=60M, bt=1s, txsz=120K, ptx=1 | 0.5415 | 0.0000 | 0.0000 | 0.0 | 1020 |

## Methodology

- Each run samples metrics every ~1 s for 1,200 data points (~20 min).
- The first **15%** of samples are discarded as warmup.
- **Compression ratio** = `compressed_size / raw_size` (lower is better).
- **KB/tx** = cumulative batcher data / total L2 transactions at each sample.
- Batcher uses **zlib** (channel compression) with **SingularBatch** and **Calldata** DA.
- All experiments run on a local devnet with controlled tx generation.
