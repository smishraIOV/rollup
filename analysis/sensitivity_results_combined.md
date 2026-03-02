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
Dataset: 88 runs | 26,000+ samples

---

## Experimental Design

| Parameter | Description | Values Tested |
| --- | --- | --- |
| `gas_limit` | L2 block gas limit | 30M, 60M, 100M |
| `block_time` | L2 block time | 1s, 2s, 4s |
| `max_l1_tx_size` | Max L1 transaction size | 60KB, 120KB |
| `max_pending_tx` | Max pending transactions | 1, 3 |
| `max_channel_duration` | Max channel duration | 0, 10 |

Full grid = 144 possible combinations
Tested = 88 configurations (partial factorial)

**Targets:** P95 TPS (throughput) and total cost per transaction (RBTC)

---

<!-- _class: lead -->

# Part 1 — TPS Sensitivity

---

## TPS Distribution by Parameter

![w:900 center](charts/tps_sensitivity_boxplots.png)

Clear monotonic decline as `block_time` increases.
Weaker but visible structure for `gas_limit`.

---

## ANOVA Effect Sizes (TPS)

<div class="columns">
<div>

![w:550](charts/tps_parameter_importance.png)

</div>
<div>

| Parameter | η² | Effect Size |
| --- | --- | --- |
| **block_time** | **0.282** | Large |
| **gas_limit** | **0.115** | Medium |
| max_l1_tx_size | 0.002 | Negligible |
| max_pending_tx | 0.001 | Negligible |
| max_channel_duration | ~0 | Negligible |

Within tested ranges, only **block_time** and **gas_limit** meaningfully affect TPS. Other parameters show no statistically significant main effect.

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

- OLS R² increases from **0.284 → 0.359** with pairwise interactions
- **gas_limit × block_time** is the only significant interaction (p = 0.009)
- Optimal TPS occurs at **low block_time (1s)** combined with **30M gas_limit**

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

SHAP confirms: `block_time` has strongest negative contribution, `gas_limit` is second. Remaining parameters contribute near-zero marginal effect.

RF OOB R² < 0 — SHAP is used for interpretability, not forecasting.

---

## Highest TPS Configurations

| Rank | gas_limit | block_time | max_l1_tx_size | max_pending_tx | P95 TPS |
| --- | --- | --- | --- | --- | --- |
| 1 | 30M | 1s | 120KB | 3 | **1,424** |
| 2 | 30M | 1s | 120KB | 3 | 1,413 |
| 3 | 30M | 1s | 60KB | 3 | 1,351 |
| 4 | 30M | 1s | 60KB | 1 | 1,270 |
| 5 | 60M | 1s | 60KB | 1 | 1,234 |

Pattern: all top configs use **block_time = 1s** and **gas_limit = 30M**.
Larger `max_l1_tx_size` (120KB) and `max_pending_tx` (3) provide marginal gains only.

---

## TPS Over Time (Top 5 Configurations)

![w:900 center](charts/tps_timeseries_top5.png)

---

<!-- _class: lead -->

# Part 2 — Cost Sensitivity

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

- OLS R² = **0.029** (Adj. R² ≈ 0)
- No single parameter strongly explains cost per transaction

### With pairwise interactions

- R² jumps to **0.278** (Adj. R² = 0.123)
- Cost structure is **interaction-driven**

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
| 1 | 60M | 4s | 120KB | 1 | ~2.0e-8 |
| 2 | 100M | 4s | 120KB | 3 | ~2.0e-8 |
| 3 | 100M | 4s | 120KB | 1 | ~2.1e-8 |
| 4 | 60M | 4s | 60KB | 3 | ~2.1e-8 |
| 5 | 30M | 4s | 120KB | 3 | ~2.2e-8 |

Pattern: all cheapest configs use **block_time = 4s**. Medium–high gas_limit (60M–100M) is common. Small cost differences may fall within experimental noise.

---

<!-- _class: lead -->

# Part 3 — Trade-off Surface

---

## TPS vs Cost Trade-off

| | High TPS | Low Cost |
| --- | --- | --- |
| **block_time** | 1s | 4s |
| **gas_limit** | 30M | 60M–100M |
| **max_l1_tx_size** | 120KB | 120KB |
| **max_pending_tx** | 1–3 | 1–3 |

The trade-off surface is effectively **2-dimensional**: (block_time, gas_limit).

- **Shorter block time** increases TPS but increases cost
- **Longer block time** decreases TPS but lowers cost
- **gas_limit** modifies this boundary through interaction
- **max_l1_tx_size = 120KB** benefits both metrics marginally
- **max_pending_tx** and **max_channel_duration** have negligible impact on either

---

## Practical Recommendations

1. **Throughput priority** → `block_time = 1s`, `gas_limit = 30M` (up to 1,424 P95 TPS)
2. **Cost priority** → `block_time = 4s`, `gas_limit ≥ 60M` (~2.0e-8 RBTC/tx)
3. **Set `max_l1_tx_size = 120KB`** — benefits both TPS and cost
4. **`gas_limit` requires a trade-off decision:** 30M for peak TPS, 60M–100M for lower cost
5. **`max_pending_tx` and `max_channel_duration`** can be set freely within tested ranges
6. Always consider **gas_limit × block_time** together — it is the dominant combined effect

---

## Limitations

- Partial factorial design (88 of 144 possible combinations)
- Only 3 levels for gas_limit and block_time
- OLS explains ~28% of TPS variance (main effects); cost variance largely unexplained
- Random Forest models not predictive (negative OOB R²)
- No sustained stress testing
- Results are exploratory, not globally optimal

---

## Next Steps

1. Increase resolution of gas_limit and block_time sweeps
2. Run full factorial grid (all 144 combinations)
3. Add longer-duration stress tests
4. Bootstrap top configurations to estimate confidence intervals
5. Evaluate alternative DA modes (SpanBatch, Blob)

---

<!-- _class: lead -->

# Conclusion

Within tested ranges:

- **block_time is the dominant driver of TPS**
- **Cost is interaction-driven** (gas_limit × block_time)
- **The trade-off surface is 2D:** (block_time, gas_limit)
- Remaining parameters have negligible main effects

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
| OLS (main effects) | 0.284 |
| OLS (with interactions) | 0.359 |
| Random Forest (OOB) | -0.324 |

**OLS coefficients (standardized):**

- block_time: **-168** (p < 0.001)
- gas_limit: **-109** (p = 0.004)
- Others: not significant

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
| OLS (main effects) | 0.029 | 0.085 |
| OLS (with interactions) | 0.278 | — |
| Random Forest (OOB) | -0.35 | 0.34 |

Publishing cost is more predictable than per-tx cost.
Interactions are essential for modeling cost/tx.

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
