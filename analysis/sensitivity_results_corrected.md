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

**Impact of tunable parameters on throughput (TPS) and cost**

Dataset: 88 runs | 26,000+ samples  
Targets: P95 TPS and total cost per transaction (RBTC)

---

## Experimental Design

| Parameter | Description | Values Tested |
|------------|-------------|---------------|
| `gas_limit` | L2 block gas limit | 30M, 60M, 100M |
| `block_time` | L2 block time | 1s, 2s, 4s |
| `max_l1_tx_size` | Max L1 transaction size | 60KB, 120KB |
| `max_pending_tx` | Max pending transactions | 1, 3 |
| `max_channel_duration` | Max channel duration | 0, 10 |

Full grid = 144 possible combinations  
Tested = 88 configurations (partial factorial)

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

| Parameter | η² | Effect Size |
|------------|------|-------------|
| **block_time** | **0.282** | Large |
| **gas_limit** | **0.115** | Medium |
| max_l1_tx_size | 0.002 | Negligible |
| max_pending_tx | 0.001 | Negligible |
| max_channel_duration | ~0 | Negligible |

Within tested ranges, TPS is dominated by:

- **block_time**
- **gas_limit**

Other parameters show no statistically meaningful main effect.

---

## Interaction Effects (TPS)

Adding pairwise interactions:

- OLS R² increases from **0.284 → 0.359**
- Significant interaction:  
  **gas_limit × block_time (p = 0.009)**

Interpretation:

The impact of gas limit depends on block time.  
Optimal TPS occurs at **low block_time (1s)** combined with **30M gas_limit**.

---

## SHAP Analysis (TPS)

![w:900 center](charts/tps_shap_summary.png)

SHAP confirms:

- `block_time` has strongest negative contribution
- `gas_limit` is second
- Remaining parameters contribute near-zero marginal effect

Model predictive strength is limited (RF OOB R² < 0),  
so SHAP is used for interpretability rather than forecasting.

---

## Highest TPS Configurations

| Rank | gas_limit | block_time | max_l1_tx_size | max_pending_tx | P95 TPS |
|------|------------|------------|----------------|----------------|----------|
| 1 | 30M | 1s | 120KB | 3 | 1,424 |
| 2 | 30M | 1s | 120KB | 3 | 1,413 |
| 3 | 30M | 1s | 60KB | 3 | 1,351 |
| 4 | 30M | 1s | 60KB | 1 | 1,270 |
| 5 | 60M | 1s | 60KB | 1 | 1,234 |

Pattern:

- All top TPS configs use **1s block time**
- Lower gas_limit (30M) performs best in this regime
- Other parameters provide marginal adjustments only

---

<!-- _class: lead -->

# Part 2 — Cost Sensitivity

---

## Cost Distribution by Parameter

![w:900 center](charts/cost_sensitivity_boxplots.png)

Cost does not show strong single-parameter separation.  
Interactions dominate structure.

---

## Main Effects (Cost)

OLS (main effects only):

- R² = **0.029**
- Adjusted R² ≈ 0

No single parameter strongly explains cost per transaction.

---

## Interaction Model (Cost)

Including pairwise interactions:

- R² = **0.278**
- Adjusted R² = **0.123**

Significant terms:

| Term | Coef | p-value | Direction |
|------|------|---------|-----------|
| gas_limit × block_time | -1.35e-6 | 0.005 | Reduces cost |
| gas_limit (main) | +1.50e-6 | 0.016 | Increases cost |
| block_time × max_channel_duration | +6.6e-7 | 0.046 | Increases cost |

Interpretation:

Cost structure is **interaction-driven**, primarily by  
`gas_limit × block_time`.

Higher gas limit combined with longer block times lowers cost per tx.

---

## SHAP Analysis (Cost)

![w:900 center](charts/cost_shap_summary.png)

Compared to TPS:

- Feature contributions are more distributed
- `gas_limit` and `block_time` still dominate
- Remaining parameters have small but non-zero contributions

Model predictive power remains limited.

---

## Cheapest Configurations

| Rank | gas_limit | block_time | max_l1_tx_size | max_pending_tx | Mean cost/tx |
|------|------------|------------|----------------|----------------|---------------|
| 1 | 60M | 4s | 120KB | 1 | ~2.0e-8 |
| 2 | 100M | 4s | 120KB | 3 | ~2.0e-8 |
| 3 | 100M | 4s | 120KB | 1 | ~2.1e-8 |
| 4 | 60M | 4s | 60KB | 3 | ~2.1e-8 |
| 5 | 30M | 4s | 120KB | 3 | ~2.2e-8 |

Pattern:

- All cheapest configs use **4s block time**
- Medium–high gas_limit (60M–100M) common
- max_l1_tx_size = 120KB frequently present

Note: Small cost differences may fall within experimental noise.

---

<!-- _class: lead -->

# Part 3 — Trade-off Surface

---

## TPS vs Cost Trade-off

| | High TPS | Low Cost |
|---|---|---|
| block_time | 1s | 4s |
| gas_limit | 30M | 60M–100M |
| max_l1_tx_size | 120KB (marginal gain) | 120KB (weak signal) |

Core dynamic:

- **Shorter block time increases TPS but increases cost**
- **Longer block time decreases TPS but lowers cost**
- gas_limit modifies this boundary through interaction

The trade-off surface is effectively 2D:

> (block_time, gas_limit)

---

## Practical Implications

If priority is throughput:

→ block_time = 1s  
→ gas_limit = 30M  

If priority is cost efficiency:

→ block_time = 4s  
→ gas_limit ≥ 60M  

Other parameters can be chosen for operational flexibility within tested ranges.

---

## Limitations

- Partial factorial (88 / 144 combinations)
- Only 3 levels for gas_limit and block_time
- Cost variance largely unexplained (high noise)
- RF models not predictive (negative OOB R²)
- No sustained stress testing

Results are exploratory, not globally optimal.

---

## Next Steps

1. Increase resolution of gas_limit and block_time sweeps
2. Run full factorial grid
3. Add longer-duration stress tests
4. Bootstrap top configurations to estimate confidence intervals
5. Evaluate alternative DA modes (e.g., SpanBatch, Blob)

---

<!-- _class: lead -->

# Conclusion

Within tested ranges:

- **block_time is the dominant driver of TPS**
- **Cost is interaction-driven**
- **gas_limit × block_time defines the trade-off boundary**
- Remaining parameters have negligible main effects

Parameter tuning should be framed as a throughput–cost trade-off decision, not a single optimum search.