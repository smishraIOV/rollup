---
marp: true
theme: default
paginate: true
size: 16:9
style: |
  section { font-size: 24px; }
  img { max-height: 480px; }
  table { font-size: 20px; }
  h1 { font-size: 36px; }
  h2 { font-size: 30px; }
  .columns { display: flex; gap: 1em; }
  .columns > * { flex: 1; }
---

<!-- _class: lead -->

# Rollup Parameter Sensitivity Analysis

**Impact of tunable parameters on throughput and cost**

SingularBatch | Calldata | Bedrock
Dataset: 207 runs | 83,000+ samples | 3 experiments

---

## Experimental Design

| Parameter | Description | Values Tested |
| --- | --- | --- |
| `gas_limit` | L2 block gas limit | 30M, 60M, 100M |
| `block_time` | L2 block time | 1s, 2s, 4s |
| `max_l1_tx_size` | Max L1 transaction size | 30KB, 60KB, 120KB |
| `max_pending_tx` | Max pending transactions | 1, 3 |
| `max_channel_duration` | Max channel duration | 0, 5, 10, 20 |

Full grid (combined) = 3 × 3 × 3 × 2 × 4 = 216 possible combinations
Tested = 207 runs across two distinct experiment profiles

**Targets:** P95 TPS (throughput) and total cost per transaction (RBTC)

---

## Data Sources

| Experiment | Focus | tx_rate | Runs |
| --- | --- | --- | --- |
| `experiment_20260219_144108` | TPS saturation | 10, 100, 300, 500 | ~88 |
| `experiment_20260219_211154` | TPS saturation | 10, 100, 300, 500 | ~31 |
| `experiment_20260219_230317` | Cost sensitivity | 10, 50, 100 | ~88 |

**Note:** The TPS and cost experiments use different traffic profiles. The cost experiment operates under moderate load (not saturating), while TPS experiments ramp to saturation. This must be considered when interpreting combined analysis.

---

<!-- _class: lead -->

# Part 1 — TPS Sensitivity

---

## TPS Distribution by Parameter

![w:900 center](charts/tps_sensitivity_boxplots.png)

`block_time` shows the clearest separation.
`max_channel_duration` and `gas_limit` show visible structure.

---

## ANOVA Effect Sizes (TPS)

<div class="columns">
<div>

![w:550](charts/tps_parameter_importance.png)

</div>
<div>

| Parameter | η² | p-value | Levels |
| --- | --- | --- | --- |
| **block_time** | **0.067** | 8.76e-04 *** | 3 |
| **max_channel_duration** | **0.046** | 2.27e-02 * | 4 |
| **gas_limit** | **0.033** | 3.27e-02 * | 3 |
| max_l1_tx_size | 0.028 | 5.42e-02 | 3 |
| max_pending_tx | 0.000 | 7.70e-01 | 2 |

Effect sizes are smaller than in the 88-run analysis due to mixing saturation and moderate-load experiments. `block_time` remains dominant; `max_channel_duration` is now the second-largest effect.

</div>
</div>

---

## Interaction Effects (TPS)

<div class="columns">
<div>

![w:500](charts/tps_interaction_plot.png)

</div>
<div>

![w:500](charts/tps_parameter_heatmaps.png)

</div>
</div>

- OLS R² increases from **0.103 → 0.140** with pairwise interactions
- **gas_limit × block_time** remains the only significant interaction (p = 0.018)
- Low overall R² reflects the heterogeneous dataset (mixed load profiles)

**Durbin-Watson = 0.104** — severe positive autocorrelation; OLS p-values may be substantially inflated.

---

## OLS Coefficients (TPS)

| Parameter | Coefficient | p-value | |
| --- | --- | --- | --- |
| block_time | **-66.2** | 0.001 | *** |
| gas_limit | **-49.6** | 0.009 | ** |
| max_channel_duration | -34.2 | 0.071 | |
| max_l1_tx_size | +29.9 | 0.114 | |
| max_pending_tx | +5.4 | 0.771 | |

OLS R² = 0.103 (Adj. R² = 0.081). The model explains only ~10% of TPS variance.

Only `block_time` and `gas_limit` are statistically significant at α = 0.05. `max_channel_duration` is borderline (p = 0.071).

---

## SHAP Analysis (TPS)

<div class="columns">
<div>

![w:500](charts/tps_shap_summary.png)

</div>
<div>

![w:500](charts/tps_shap_bar.png)

</div>
</div>

SHAP confirms: `block_time` has strongest negative contribution, `gas_limit` second. `max_channel_duration` now shows non-trivial contributions in the expanded dataset.

RF OOB R² = -0.31 — SHAP is used for interpretability only, not forecasting.

---

## Highest TPS Configurations

| Rank | gas_limit | block_time | max_l1_tx_size | max_pending_tx | max_ch_dur | P95 TPS |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | 30M | 1s | 120KB | 3 | 0 | **1,424** |
| 2 | 30M | 1s | 120KB | 3 | 10 | 1,413 |
| 3 | 30M | 1s | 60KB | 3 | 10 | 1,351 |
| 4 | 30M | 1s | 60KB | 1 | 10 | 1,270 |
| 5 | 60M | 1s | 60KB | 1 | 0 | 1,234 |

Pattern: all top configs use **block_time = 1s** and **gas_limit = 30M** (from the saturation experiment).
Other parameters vary across top configs, confirming their secondary role.

---

## TPS Over Time (Top 5 Configurations)

![w:900 center](charts/tps_timeseries_top5.png)

---

<!-- _class: lead -->

# Part 2 — Cost Sensitivity

⚠️ Cost analysis results below are from the 88-run subset only.
Re-execution of the cost notebook with the full 207-run dataset is pending.

---

## Cost Distribution by Parameter

![w:900 center](charts/cost_sensitivity_boxplots.png)

Cost does not show strong single-parameter separation.
Interactions dominate structure.

---

## Main Effects vs Interactions (Cost)

<div class="columns">
<div>

![w:550](charts/cost_parameter_importance.png)

</div>
<div>

### Main effects alone

- OLS R² = **0.030** (Adj. R² ≈ 0)
- No single parameter strongly explains cost per transaction

### With pairwise interactions

- R² jumps to **0.280** (Adj. R² = 0.126)
- Cost structure is **interaction-driven**
- Low Adj. R² indicates the model explains only ~13% of cost variance after penalizing for complexity

⚠️ *Pending re-analysis with 207-run dataset*

</div>
</div>

---

## Interaction Details (Cost)

<div class="columns">
<div>

![w:550](charts/cost_interaction_plot.png)

</div>
<div>

| Term | Coef | p-value | Direction |
| --- | --- | --- | --- |
| gas_limit × block_time | -1.35e-6 | 0.005 ** | Reduces cost |
| gas_limit (main) | +1.50e-6 | 0.016 * | Increases cost |
| block_time × max_ch_dur | +6.6e-7 | 0.046 * | Increases cost |

**gas_limit × block_time** is the dominant interaction: higher gas limit combined with longer block times lowers cost per tx.

⚠️ *Pending re-analysis with 207-run dataset*

</div>
</div>

---

## SHAP Analysis (Cost)

<div class="columns">
<div>

![w:500](charts/cost_shap_summary.png)

</div>
<div>

![w:500](charts/cost_shap_bar.png)

</div>
</div>

Feature contributions are more distributed than for TPS. `gas_limit` and `block_time` still dominate, but remaining parameters have small non-zero contributions.

---

## Cost Breakdown: L2 Execution vs L1 Publishing

![w:900 center](charts/cost_breakdown_stacked.png)

---

## Cheapest Configurations

| Rank | gas_limit | block_time | max_l1_tx_size | max_pending_tx | Mean cost/tx (RBTC) |
| --- | --- | --- | --- | --- | --- |
| 1 | 100M | 4s | 120KB | 3 | ~2.10e-8 |
| 2 | 60M | 4s | 120KB | 1 | ~2.10e-8 |
| 3 | 100M | 4s | 120KB | 3 | ~2.10e-8 |
| 4 | 30M | 2s | 60KB | 1 | ~2.19e-8 |
| 5 | 60M | 1s | 60KB | 3 | ~2.31e-8 |

Pattern: cheapest configs with near-zero L1 costs all use **block_time ≥ 2s**. Configs using `block_time = 1s` can also be cheap if they achieve high throughput (good L1 cost amortization).

⚠️ *Rankings may change after re-analysis with 207-run dataset*

---

<!-- _class: lead -->

# Part 3 — Trade-off Surface

---

## TPS vs Cost Trade-off

| | High TPS | Low Cost |
| --- | --- | --- |
| **block_time** | 1s | 2s–4s |
| **gas_limit** | 30M | 60M–100M |
| **max_channel_duration** | varies | varies |
| **max_l1_tx_size** | varies | varies |
| **max_pending_tx** | 1–3 | 1–3 |

The trade-off surface is primarily **2-dimensional**: (block_time, gas_limit).

- **Shorter block time** increases TPS but may increase per-tx cost
- **Longer block time** decreases TPS but lowers per-tx cost
- **gas_limit** modifies this boundary through its interaction with block_time
- **max_channel_duration** shows a meaningful ANOVA effect (η² = 0.046) in the expanded dataset — may warrant further investigation
- **max_l1_tx_size** and **max_pending_tx** remain secondary

---

## Practical Recommendations

1. **Throughput priority** → `block_time = 1s`, `gas_limit = 30M` (up to 1,424 P95 TPS)
2. **Cost priority** → `block_time ≥ 2s`, `gas_limit ≥ 60M` (~2.1e-8 RBTC/tx)
3. **`gas_limit` requires a trade-off decision:** 30M for peak TPS, 60M–100M for lower cost
4. **`max_channel_duration`** — now shows a statistically significant effect on TPS (p = 0.023); investigate further before fixing a value
5. **`max_l1_tx_size`** — borderline significant (p = 0.054); no strong basis for preferring one value
6. **`max_pending_tx`** can be set freely within tested ranges
7. Always consider **gas_limit × block_time** together — it is the dominant combined effect

---

## On the gas_limit–TPS Relationship

The OLS model reports a **negative** coefficient for `gas_limit` on P95 TPS (-49.6, p = 0.009), which may seem counterintuitive since higher gas limits allow more computation per block.

Possible explanations:
- Higher gas limits increase per-block execution time, reducing how quickly blocks finalize
- The P95 TPS metric captures sustained throughput, where heavier blocks may create bottlenecks
- The `gas_limit × block_time` interaction (p = 0.018) shows the relationship is non-linear

This does not mean higher gas limits are always worse for throughput — it means that under the tested conditions, the throughput penalty from heavier blocks outweighed the capacity benefit.

---

## Limitations

- 207 runs drawn from **two distinct experimental designs** with different traffic profiles (saturation vs. moderate load), which dilutes parameter signal and inflates noise
- New parameter levels (`max_l1_tx_size = 30KB`, `max_channel_duration = [5, 20]`) appear only in the cost experiment, creating imbalanced coverage
- OLS explains only **~10% of TPS variance** (main effects) in the combined dataset; cost analysis is pending re-execution
- **Durbin-Watson = 0.104** for TPS OLS — severe positive autocorrelation in residuals, likely inflating p-value significance
- Random Forest models not predictive (negative OOB R² for TPS)
- No sustained stress testing
- Results are exploratory, not globally optimal

---

## Next Steps

1. **Separate analyses by experiment type** — analyze TPS sensitivity using only saturation experiments, cost sensitivity using only moderate-load experiments
2. Increase resolution of gas_limit and block_time sweeps
3. Fill coverage gaps to complete the combined 216-combination grid
4. Re-execute cost notebook with full 207-run dataset
5. Address residual autocorrelation (e.g., GLS, clustered standard errors, or block-level aggregation)
6. Investigate the newly significant `max_channel_duration` effect
7. Bootstrap top configurations to estimate confidence intervals
8. Evaluate alternative DA modes (SpanBatch, Blob)

---

<!-- _class: lead -->

# Conclusion

Within tested ranges:

- **block_time is the dominant driver of TPS** (η² = 0.067, p < 0.001)
- **max_channel_duration emerged as the second-largest effect** (η² = 0.046, p = 0.023) in the expanded dataset
- **Cost is interaction-driven** (gas_limit × block_time)
- **The trade-off surface is primarily 2D:** (block_time, gas_limit)
- Overall model fit is low (R² ≈ 10%), suggesting substantial unmeasured factors or heterogeneity from mixing experiment types

Parameter tuning should be framed as a **throughput–cost trade-off decision**, not a single-optimum search.

---

<!-- _class: lead -->

# Appendix

---

## Model Details: TPS

<div class="columns">
<div>

![w:500](charts/tps_ols_coefficients.png)

</div>
<div>

| Model | R² |
| --- | --- |
| OLS (main effects) | 0.103 |
| OLS (with interactions) | 0.140 |
| Random Forest (OOB) | -0.313 |

**OLS coefficients (standardized):**

- block_time: **-66.2** (p = 0.001)
- gas_limit: **-49.6** (p = 0.009)
- max_channel_duration: -34.2 (p = 0.071)
- Others: not significant

**Durbin-Watson:** 0.104 (severe positive autocorrelation)

</div>
</div>

---

## Model Details: Cost

<div class="columns">
<div>

![w:500](charts/cost_ols_coefficients.png)

</div>
<div>

| Model | R² (cost/tx) | R² (pub cost) |
| --- | --- | --- |
| OLS (main effects) | 0.030 | 0.085 |
| OLS (with interactions) | 0.280 | — |
| Random Forest (OOB) | -0.35 | 0.34 |

Publishing cost is more predictable than per-tx cost.
Interactions are essential for modeling cost/tx.

**Adj. R² (interactions):** 0.126 — low explained variance.

⚠️ *Based on 88-run subset; pending re-analysis*

</div>
</div>

---

## Partial Dependence Plots

<div class="columns">
<div>

### TPS

![w:500](charts/tps_pdp_1d.png)

</div>
<div>

### Cost

![w:500](charts/cost_pdp_1d.png)

</div>
</div>

PDPs show the marginal effect of each parameter, holding others constant.

---

## SHAP Dependence: block_time

<div class="columns">
<div>

### TPS

![w:500](charts/tps_shap_dep_block_time.png)

</div>
<div>

### Cost

![w:500](charts/cost_shap_dep_block_time.png)

</div>
</div>

---

## SHAP Dependence: gas_limit

<div class="columns">
<div>

### TPS

![w:500](charts/tps_shap_dep_gas_limit.png)

</div>
<div>

### Cost

![w:500](charts/cost_shap_dep_gas_limit.png)

</div>
</div>
