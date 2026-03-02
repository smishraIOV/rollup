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

**How tunable parameters affect throughput and cost**

SingularBatch | Calldata | Bedrock

---

## Experiment Setup

**88 runs | 26,000+ samples | 5 swept parameters**

| Parameter | Description | Values tested |
|-----------|-------------|---------------|
| `gas_limit` | L2 block gas limit | 30M, 60M, 100M |
| `block_time` | L2 block time | 1s, 2s, 4s |
| `max_l1_tx_size` | Max L1 transaction size | 60KB, 120KB |
| `max_pending_tx` | Max pending transactions | 1, 3 |
| `max_channel_duration` | Max channel duration | 0, 10 |

**Targets:** P95 TPS (throughput) and total cost per transaction (RBTC)

---

<!-- _class: lead -->

# Part 1: TPS Sensitivity

---

## TPS Distribution by Parameter

![w:900 center](charts/tps_sensitivity_boxplots.png)

---

## Parameter Importance (ANOVA)

<div class="columns">
<div>

![w:550](charts/tps_parameter_importance.png)

</div>
<div>

### Key findings

| Parameter | η² | Effect size |
|-----------|-----|-------------|
| **block_time** | **0.282** | Large |
| **gas_limit** | **0.115** | Medium |
| max_l1_tx_size | 0.002 | Negligible |
| max_pending_tx | 0.001 | Negligible |
| max_channel_duration | 0.000 | Negligible |

Only **block_time** and **gas_limit** meaningfully affect TPS.

</div>
</div>

---

## Key Interaction: gas_limit x block_time

<div class="columns">
<div>

![w:500](charts/tps_interaction_plot.png)

</div>
<div>

![w:500](charts/tps_parameter_heatmaps.png)

</div>
</div>

- Adding interactions to OLS raises R² from **0.284 to 0.359**
- **gas_limit x block_time** is the only significant interaction (p = 0.009)
- The effect of gas limit depends on block time (and vice versa)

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

SHAP confirms: **block_time** and **gas_limit** dominate feature contributions.
The remaining three parameters have near-zero SHAP values.

---

## Best Configurations for TPS

| Rank | gas_limit | block_time | max_l1_tx_size | max_pending_tx | P95 TPS |
|------|-----------|------------|----------------|----------------|---------|
| 1 | 30M | 1s | 120KB | 3 | **1,424** |
| 2 | 30M | 1s | 120KB | 3 | 1,413 |
| 3 | 30M | 1s | 60KB | 3 | 1,351 |
| 4 | 30M | 1s | 60KB | 1 | 1,270 |
| 5 | 60M | 1s | 60KB | 1 | 1,234 |

**Pattern:** All top configs use **block_time = 1s** and **gas_limit = 30M**.
Larger `max_l1_tx_size` (120KB) and `max_pending_tx` (3) provide marginal gains.

---

## TPS Over Time (Top 5 Configurations)

![w:900 center](charts/tps_timeseries_top5.png)

---

<!-- _class: lead -->

# Part 2: Cost Sensitivity

---

## Cost Distribution by Parameter

![w:900 center](charts/cost_sensitivity_boxplots.png)

---

## Parameter Importance (Cost)

<div class="columns">
<div>

![w:550](charts/cost_parameter_importance.png)

</div>
<div>

### Key findings

- No single parameter has a large main effect on cost
- **Interactions dominate:** OLS R² jumps from **0.030 to 0.280** when adding pairwise interaction terms
- **gas_limit x block_time** is the dominant interaction (p = 0.005): increasing both together *reduces* cost/tx
- **block_time x max_channel_duration** (p = 0.046): increasing both *increases* cost/tx

</div>
</div>

---

## Interaction Effects on Cost

<div class="columns">
<div>

![w:550](charts/cost_interaction_plot.png)

</div>
<div>

### OLS interaction coefficients

| Term | Coef | p-value | Effect |
| --- | --- | --- | --- |
| gas_limit x block_time | -1.35e-6 | 0.005 ** | Reduces cost |
| gas_limit (main) | +1.50e-6 | 0.016 * | Increases cost |
| block_time x max_ch_dur | +6.6e-7 | 0.046 * | Increases cost |
| gas_limit x max_ch_dur | -7.4e-7 | 0.058 | Reduces cost |

Adj. R² = 0.126 (with interactions)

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

SHAP reveals a more distributed feature importance for cost compared to TPS,
though **gas_limit** and **block_time** remain the top contributors.

---

## Cost Breakdown: L2 Execution vs L1 Publishing

![w:900 center](charts/cost_breakdown_stacked.png)

---

## Cheapest Configurations

| Rank | gas_limit | block_time | max_l1_tx_size | max_pending_tx | Mean cost/tx (RBTC) |
|------|-----------|------------|----------------|----------------|---------------------|
| 1 | 100M | 4s | 120KB | 3 | ~2.10e-8 |
| 2 | 60M | 4s | 120KB | 1 | ~2.10e-8 |
| 3 | 100M | 4s | 120KB | 3 | ~2.10e-8 |
| 4 | 30M | 2s | 60KB | 1 | ~2.19e-8 |
| 5 | 60M | 1s | 60KB | 3 | ~2.31e-8 |

**Pattern:** The 3 cheapest configs all use **block_time = 4s**, but configs 4--5
use 2s and 1s respectively. Higher gas_limit (60M--100M) is common but not universal.

---

<!-- _class: lead -->

# Part 3: Combined Insights

---

## TPS vs Cost Trade-off

| | Best for TPS | Best for Cost |
|---|---|---|
| **block_time** | 1s | 4s |
| **gas_limit** | 30M | 60M--100M |
| **max_l1_tx_size** | 120KB | 120KB |
| **max_pending_tx** | 3 | 1--3 |

- **block_time** creates a direct trade-off: shorter block times maximize throughput but increase cost
- **gas_limit** pulls in opposite directions: lower gas_limit aids TPS, higher gas_limit aids cost
- **max_l1_tx_size = 120KB** benefits both metrics
- **max_pending_tx** and **max_channel_duration** have negligible impact on either metric

---

## Practical Recommendations

1. **Start with block_time = 1s** if throughput is the priority (up to 1,424 P95 TPS)
2. **Use block_time = 4s** if cost minimization matters more (~2.1e-8 RBTC/tx)
3. **Set max_l1_tx_size = 120KB** -- benefits both TPS and cost
4. **gas_limit** requires a trade-off decision:
   - 30M for peak TPS
   - 60M--100M for lower cost
5. **max_pending_tx** and **max_channel_duration** can be set to any tested value with minimal impact
6. The **gas_limit x block_time interaction** is the dominant combined effect -- always consider them together

---

## Limitations and Next Steps

### Limitations
- OLS explains only ~28% of TPS variance and ~3% of cost variance (main effects)
- Random Forest models overfit on this dataset (negative OOB R²) -- useful for SHAP/PDP but not prediction
- Only 88 unique parameter combinations tested; finer sweeps could reveal more structure

### Suggested next steps
- Expand the parameter grid (more gas_limit and block_time values)
- Test under sustained high load to stress-test the TPS vs cost boundary
- Investigate SpanBatch and Blob DA modes for comparison
- Run longer experiments to reduce noise in cost measurements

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
|-------|-----|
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
|-------|--------------|---------------|
| OLS (main effects) | 0.030 | 0.085 |
| OLS (with interactions) | 0.280 | -- |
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
