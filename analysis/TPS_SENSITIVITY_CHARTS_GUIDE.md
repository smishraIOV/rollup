# TPS Sensitivity Analysis — Chart Reading Guide

This document explains how to interpret each chart produced by
`tps_sensitivity_analysis.ipynb`. All charts are exported to `analysis/charts/`.

The primary metric throughout the analysis is **P95 TPS** — the 95th percentile
of observed transactions per second for each configuration. This is more robust
than peak TPS, which can be skewed by momentary single-sample spikes.

---

## 2. Per-Run Summary (table, no chart)

A sorted table of all experiment configurations ranked by P95 TPS.

| Column | Meaning |
|--------|---------|
| Label | Human-readable config description (e.g. `gas=60M, bt=1s, txsz=60K, ptx=3`) |
| P95 TPS | 95th percentile of observed TPS during steady state — the primary ranking metric |
| Mean TPS | Average TPS across all steady-state samples |
| Peak TPS | Single highest TPS sample (may be an outlier) |
| Samples | Number of measurement samples after warmup trimming |

**How to read it:** The top rows are your best-performing configurations. If P95
and Peak diverge significantly (e.g. Peak is 3x the P95), that peak is likely
a measurement artefact, not sustained throughput.

---

## 3. TPS Sensitivity per Parameter

**File:** `tps_sensitivity_boxplots.png`

One box plot per swept parameter. Each box shows the distribution of P95 TPS
across all configurations that share a particular parameter value.

**How to read it:**

- **X-axis:** discrete values of the parameter (e.g. `60000`, `120000` for
  `max_l1_tx_size`).
- **Y-axis:** P95 TPS.
- **Box:** the interquartile range (IQR, 25th–75th percentile). The line inside
  is the median.
- **Whiskers:** extend to 1.5× IQR. Points beyond are outliers.

**What to look for:**

- **Tall vs short boxes:** A tall box means high variance — the parameter
  interacts with others and its effect depends on context. A short box means
  the effect is consistent.
- **Boxes at different heights:** If one parameter value's box is clearly higher
  than another's, that value generally produces better TPS.
- **Overlapping boxes:** If boxes overlap heavily, the parameter has little
  independent effect on TPS.

---

## 4. Parameter Interaction Heatmaps

**File:** `tps_parameter_heatmaps.png`

One heatmap per pair of swept parameters. Each cell shows the mean P95 TPS for
that combination of parameter values.

**How to read it:**

- **Axes:** one parameter per axis, with its discrete values as labels.
- **Colour:** darker/warmer = higher P95 TPS.
- **Numbers in cells:** the actual mean P95 TPS value.

**What to look for:**

- **Uniform colour across a row/column:** that axis's parameter doesn't matter
  much — the other parameter is driving TPS.
- **Gradient along the diagonal:** both parameters contribute, and the best
  result is in one corner (e.g. bottom-right).
- **A single bright cell surrounded by dull ones:** there is a specific sweet-spot
  combination. This suggests a strong interaction — you can't optimise these two
  parameters independently.

---

## 5. TPS by Offered Rate

**File:** `tps_saturation_boxplot.png`

Box plot of observed TPS grouped by the offered transaction rate, across all
configurations. The offered rate is binned from the continuous `tx_rate` column.

**How to read it:**

- **X-axis:** offered rate bins (tx/s).
- **Y-axis:** observed TPS.
- **Black triangles (▲):** the ideal line where TPS equals offered rate (chain
  keeps up perfectly).

**What to look for:**

- **Boxes tracking the triangles:** at these rates the chain is not saturated —
  it processes transactions as fast as they arrive.
- **Boxes flattening below the triangles:** the chain has saturated. The gap
  between the triangle and the box median is backlog building up.
- **Where the flattening begins:** this is the effective throughput ceiling for
  the configurations tested.
- **Box width (IQR) growing:** at saturation, different configurations produce
  different TPS — this is where parameter tuning matters most.

---

## 6. Parameter Importance Ranking (ANOVA)

**File:** `tps_parameter_importance.png`

Horizontal bar chart ranking parameters by **eta-squared (η²)** from one-way
ANOVA.

**How to read it:**

- **Bars:** longer bar = the parameter explains more variance in P95 TPS.
- **η² interpretation:**
  - **> 0.14:** large effect — this parameter strongly influences TPS.
  - **0.06–0.14:** medium effect.
  - **< 0.06:** small effect — tuning this parameter has limited impact.
- **Stars (\*, \*\*, \*\*\*):** statistical significance (p < 0.05, 0.01, 0.001).

**Limitations:** ANOVA treats each parameter independently and assumes the effect
is the same across all levels. It cannot detect interactions or nonlinear effects.
That's why the regression and RF analyses follow.

---

## 7a. OLS Regression Coefficients

**File:** `tps_ols_coefficients.png`

Horizontal bar chart of **standardised OLS coefficients**.

**How to read it:**

- **Bar direction:**
  - **Blue (positive):** increasing this parameter increases P95 TPS.
  - **Red (negative):** increasing this parameter decreases P95 TPS.
- **Bar length:** a 1 standard-deviation increase in the parameter changes P95
  TPS by the coefficient value (in tx/s).
- **Stars:** statistical significance.
- **R² in the title:** how much total variance OLS explains. R² = 0.35 means
  the linear model captures 35% of the variance; the rest is noise or nonlinear
  effects.

**What to look for:**

- **Counterintuitive signs:** if a parameter you expect to help TPS has a
  negative coefficient, the effect is likely nonlinear or confounded. For
  example, `gas_limit` might show negative because larger blocks only help when
  the offered rate is high enough to fill them — at low rates, larger blocks add
  overhead with no benefit.
- **Small bars with no stars:** the parameter has no statistically significant
  linear effect. It may still matter nonlinearly (check PDPs and SHAP).

---

## 7b. Interaction Effects

**File:** `tps_interaction_plot.png`

Line plot showing the most statistically significant interaction between two
parameters.

**How to read it:**

- **X-axis:** values of parameter A.
- **Lines:** one line per value of parameter B, showing mean P95 TPS.
- **Parallel lines:** no interaction — A's effect is the same regardless of B.
- **Crossing or diverging lines:** strong interaction — A's effect depends on
  B's value.

**What to look for:**

- **Lines fanning out:** B amplifies A's effect. For example, `max_pending_tx`
  might only matter when `gas_limit` is high.
- **Lines crossing:** there's a crossover point. One value of B is better at
  low A, but worse at high A. This means the optimal B depends on A.
- **The p-value in the title:** lower = stronger statistical evidence that this
  interaction is real.

---

## 7c. OLS vs Random Forest Importance

**File:** `tps_importance_comparison.png`

Side-by-side horizontal bar chart comparing normalised parameter importance from
OLS (linear) and Random Forest (nonlinear).

**How to read it:**

- Both methods are normalised to [0, 1] so the most important parameter = 1.0.
- **Blue bars:** OLS standardised |coefficient|, normalised.
- **Green bars:** Random Forest feature importance (mean decrease in impurity),
  normalised.

**What to look for:**

| OLS rank | RF rank | Interpretation |
|----------|---------|----------------|
| High | High | Strong linear effect. OLS captures it well. |
| Low | High | **Nonlinear or threshold effect.** RF detects splits that a straight line misses (e.g. the parameter only matters above a certain value). |
| High | Low | Possibly spurious linear correlation, or a real but small effect swamped by other features in RF's tree splits. |
| Low | Low | Parameter doesn't matter much either way. |

---

## 8a. 1D Partial Dependence Plots

**File:** `tps_pdp_1d.png`

One subplot per parameter. Shows the **marginal effect** of that parameter on
P95 TPS, averaged over all other parameters' values.

**How to read it:**

- **X-axis:** parameter value.
- **Y-axis:** predicted P95 TPS (partial dependence).
- **Shaded band (if present):** confidence interval from the forest's trees.

**Line shapes and their meaning:**

| Shape | Meaning |
|-------|---------|
| Straight diagonal | Linear effect — matches OLS |
| Flat line | Parameter has negligible effect |
| Step / elbow | **Threshold effect** — no effect until a critical value, then a jump |
| Curve that flattens | **Diminishing returns** — early gains taper off |
| U-shape / inverted-U | **Sweet spot** — there is an optimal value |

**Why it matters:** If the line is not straight, OLS is missing part of the
story. The shape tells you *how* to tune: a step means "above X is fine, don't
bother going higher"; diminishing returns means "the first increment is cheap
and valuable, further increases cost more for less gain."

---

## 8b. 2D Partial Dependence Plots

**File:** `tps_pdp_2d.png`

Contour maps for all pairs of parameters, showing the combined marginal effect
on P95 TPS.

**How to read it:**

- **Axes:** one parameter per axis.
- **Contour lines / colour:** predicted P95 TPS.
- **Darker / warmer regions:** higher TPS.

**What to look for:**

- **Parallel, evenly-spaced contours:** no interaction between the two
  parameters. Each contributes independently.
- **Contours that bend, converge, or diverge:** the two parameters interact.
  The effect of one depends on the other's value.
- **A "hot corner":** the optimal combination. If it's in one corner (e.g.
  high gas_limit + low block_time), both parameters pull in the same direction
  and you should maximise/minimise them together.
- **A "ridge" along a diagonal:** the parameters are substitutes — increasing
  either achieves a similar outcome.

---

## 9a. SHAP Beeswarm (Summary) Plot

**File:** `tps_shap_summary.png`

Each dot is one experiment configuration. For each parameter (y-axis), dots show
how much that parameter pushed the predicted P95 TPS away from the average.

**How to read it:**

- **X-axis:** SHAP value (contribution to predicted TPS). Positive = pushed TPS
  up; negative = pushed TPS down.
- **Dot colour:** feature value (red = high, blue = low).
- **Parameters are sorted** by overall importance (most impactful at top).

**What to look for:**

- **Clean colour gradient (blue left, red right):** the effect is linear and
  monotonic. Higher parameter value → higher TPS.
- **Reversed gradient (red left, blue right):** the effect is negative. Higher
  parameter value → lower TPS.
- **Mixed/scattered colours:** the effect is nonlinear or depends on other
  parameters. For example, if both red and blue dots appear on the right side,
  the parameter sometimes helps and sometimes doesn't — it interacts with
  something else.
- **Dots clustered at zero:** the parameter has little effect for most configs.
  A few dots far from zero indicate threshold or conditional effects.

---

## 9b. SHAP Bar Plot

**File:** `tps_shap_bar.png`

Bar chart of mean absolute SHAP value per parameter — a global importance
ranking.

**How to read it:** Identical interpretation to the ANOVA importance chart
(section 6), but derived from the Random Forest model rather than ANOVA.
Longer bar = larger average impact on P95 TPS. This is the most reliable
single-number importance metric because it accounts for nonlinear effects and
interactions.

---

## 9c. SHAP Dependence Plots

**Files:** `tps_shap_dep_<parameter>.png` (one per parameter)

Scatter plot of SHAP value vs parameter value for every configuration, coloured
by the parameter that interacts most strongly.

**How to read it:**

- **X-axis:** the parameter's actual value.
- **Y-axis:** the SHAP contribution for that sample (how much this parameter
  pushed TPS up/down for that specific config).
- **Colour:** the value of the strongest interacting parameter (chosen
  automatically by the SHAP library).

**What to look for:**

- **Points forming a straight line:** the effect is linear. OLS captures it.
- **Points forming a step or curve:** nonlinear effect. The shape tells you
  the nature (threshold, diminishing returns, etc.).
- **Colour separation (e.g. red dots above, blue dots below at the same
  x-value):** the coloured parameter modifies this parameter's effect. This
  is a direct visualisation of an interaction.

**Example:** In a `gas_limit` dependence plot coloured by `block_time`: if at
gas_limit=60M red dots (high block_time) cluster below zero and blue dots (low
block_time) cluster above zero, it means high gas_limit only helps when
block_time is low.

---

## 10. Best Configurations (table, no chart)

Table of the top 10 configurations sorted by P95 TPS, showing all parameter
values and summary statistics. Use this as the direct output — "given these
experiments, here are the best parameter combinations."

---

## 11. TPS Over Time

**File:** `tps_timeseries_top5.png`

Two stacked time-series panels for the top 5 configurations.

**Top panel:**
- **X-axis:** experiment time (seconds).
- **Y-axis:** observed TPS.
- One line per configuration.

**Bottom panel:**
- **Y-axis:** offered tx_rate (tx/s) — the load being applied.

**How to read it:**

- **Ramp-up phase:** TPS rises as the offered rate increases. Lines should
  roughly track the bottom panel if the chain is keeping up.
- **Plateau:** TPS stops rising even as offered rate continues to increase.
  This is the saturation point — the chain's maximum throughput.
- **Dips or spikes:** may indicate batcher restarts, L1 congestion, or
  measurement artefacts. Occasional spikes above the plateau are usually
  "catch-up" bursts where backlogged transactions get included.
- **Lines diverging at saturation:** shows which configuration sustains higher
  throughput under load. The top line at the plateau is the best config.

---

## General Tips

1. **Start with section 6 or 9b** (ANOVA or SHAP bar) to see which parameters
   matter most. Focus your attention on those.
2. **Check section 7c** (OLS vs RF) for disagreements. Parameters where the
   two methods disagree are worth investigating further in the PDPs and SHAP
   dependence plots.
3. **Use section 8** (PDPs) to understand the *shape* of each important
   parameter's effect — this tells you how to tune it.
4. **Use section 9c** (SHAP dependence) to identify *interactions* — if
   colour separation is visible, you need to tune those parameters together.
5. **Section 10** gives you the bottom line: the best parameter combinations
   found so far. But if the analysis reveals unexplored sweet spots (e.g. a PDP
   shows TPS still rising at the highest tested value), consider extending the
   sweep range and re-running.
