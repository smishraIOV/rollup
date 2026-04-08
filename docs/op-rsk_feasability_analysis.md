# OP-RSK feasibility analysis

## Executive Summary

This report assesses the feasibility of deploying an OP Stack rollup with RSK as the Layer 1 chain. The conclusion is that **it is technically feasible**: a proof-of-concept has been completed, and the core OP Stack can remain mostly untouched, with RSK-specific adaptations confined predominantly to well-defined module boundaries. This architecture preserves long-term maintainability against upstream OP Stack releases.

The main constraint is **OP Stack upgrade compatibility**. RSK can track the standard fork sequence through Delta (forks 1–4) without structural issues. However, Ecotone — the fifth fork — is a hard blocker because it requires EIP-4844 blob support, which RSK does not currently offer. All subsequent forks (Fjord, Granite, Holocene, Isthmus, Jovian, Interop) depend on Ecotone and are therefore unreachable on the standard schedule. If RSK delivers production-grade blob support, the upgrade path reopens without requiring a permanent, non-upstream protocol fork.

On cost, L2 transaction fees can reach approximately **$0.005 per transaction** with a 20-minute batching window (at rBTC:USD rate of $75,000).
Infrastructure requirements depend on how many instances we’d run the entire system on. Assuming that, at least initially, we’d run the execution and consensus (in sequencer mode) nodes on 1 instance, and batcher together with proposer nodes on another, the estemated cost are as follows based on current AWS pricing (us-east-1, on-demand, no reserved instances):
- Sequencer instance (op-geth + op-node):

  c7i-flex.2xlarge (8 vCPU, 16 GB RAM): ~$243/month
  1 TB EBS gp3 storage: $80/month
  High IOPS for chainstate (~5,000 IOPS at $0.005/IOPS-month): ~$25/month
  Subtotal: ~$350/month

- Batcher/Proposer instance:

  c7i-flex.2xlarge (8 vCPU, 16 GB RAM): ~$243/month
  100 GB EBS gp3: ~$8/month
  Standard IOPS (3,000 baseline is free): $0/month
  Subtotal: ~$250/month

- RSK L1 node instance:

  c7i-flex.2xlarge (8 vCPU, 16 GB RAM): ~$243/month
  750 GB EBS gp3: ~$60/month
  High IOPS (~5,000): ~$25/month
  Subtotal: ~$330/month

Total: ~$930–950/month or ~$11,200–11,400/year

Notes:

- This assumes on-demand, single-region (us-east-1). Other regions may be 5–20% more expensive.
- Reserved instances (1-year or 3-year commitments) could cut this by 30–40% to ~$650–750/month.
- This also does not include redundancy

Production readiness will require a dedicated development team with QA and devops for a clean re-port from upstream and ongoing maintenance.

**Recommended next steps:**

- Re-port from the upstream OP Stack codebase (rather than evolving the PoC directly) following the same adapter pattern, to ensure clean maintainability.
- Quantify operational and maintenance costs in concrete dollar terms.
- Evaluate whether RSK's roadmap can deliver EIP-4844-equivalent blob support, as this determines the ceiling of OP Stack compatibility.

---

## e Architecture Overview

The PoC was completed after several iterations. The final approach keeps the upstream OP Stack core unchanged and isolates all RSK-specific logic at module boundaries. This means that upstream updates to the derivation pipeline, sequencer, EVM execution engine, and batcher can be merged with minimal conflict.

The adaptations fall into five areas:

- **op-service/sources** — Receipt validation, transaction hash handling, and an `IsRSKChain` gate to activate RSK-specific code paths.
- **op-service/txmgr** — Legacy (type-0) transaction support, a pre-EIP-1559 gas estimation fallback, and rate-limited gas price suggestions, since RSK does not support EIP-1559.
- **op-node/rollup/derive** — Handling of nil `BaseFee` (mapped to zero) and reorg-resilient block traversal for RSK's Proof-of-Work consensus.
- **op-geth/rsk** — A new adapter package that converts receipts and transactions to RSK-native types (via `gorsk`), delegates trie root calculations to RSK's Unitrie, and detects the chain ID.
- **gorsk library** — A standalone library providing RSK primitives: the Unitrie binary trie, RSK-native block/receipt/transaction types, and an RSK-compatible gas price estimator.

**L1 contract deployment** required its own set of workarounds due to RSK's 6.8M block gas limit: the OPCM deployment was split across 13 transactions, a stub was used for `PermissionedDisputeGame`, large fault-proof contracts were skipped, and all fork activation times were set to `maxUint64` (Bedrock-only mode).

> **Note:** The PoC underwent additional modifications after the initial port. For production, it is recommended to start from the current upstream code and re-apply the adapter pattern cleanly, rather than evolving the PoC codebase directly.
> 

A comprehensive list of individual compatibility blockers and their resolutions is available in the RSK_COMPATIBILITY_BLOCKERS document.

---

## Cost Analysis

### 1. Transaction Costs

Transaction costs are driven by publishing aggregated L2 data to L1 via calldata. With an L2-to-L1 batching latency of approximately 20 minutes (the time from L2 inclusion to L1 confirmation), the cost can be brought to roughly **$0.005 per L2 transaction** at an rBTC:USD rate of $75,000.

Note that L2 transactions are not truly finalised until the challenge period has elapsed — currently 7 days on Optimism mainnet. This finality window could be shortened by introducing a validity prover such as op-succinct.

### 2. Operational Costs

Initially, the entire system (excluding the prover) can likely run on a single instance. The recommended per-node hardware specification is: 16+ GB RAM, 8+ core CPU, 1+ TB high-performance SSD (with data growing at approximately 200 GB per year based on mainnet Optimism), and 25+ MB/s network connectivity.

Four node roles are required: execution, consensus, batcher, and prover.

> **TODO:** Translate these hardware requirements into estimated monthly/annual hosting costs for the target deployment environment.
> 

### 3. Maintenance Costs

Bringing the codebase to production and maintaining it will require a dedicated team at RootstockLabs, including development, QA, and devops resources.

> **TODO:** Estimate team size and associated cost range.
> 

---

## Throughput Analysis

The main throughput bottleneck is L1 ingestion capacity, governed by two constraints: the maximum calldata size per transaction and RSK's ~25-second L1 block time.

Maximum TPS is determined by how many compressed L2 transactions can fit within that block window. That itself depends on the transaction size.

Using the current average TPS on mainnet Rootstock (0.042), we were able to get up to 125 into L1 every ~45 minutes under the target cost.
Maintaining the target cost, we were able to increase the 

### Key Tunable Parameters

Three parameters have the most direct impact on throughput and latency:

- **`max_pending_tx`** — How many L1 transactions the batcher can have in-flight simultaneously. A value of 1 means the batcher waits for each L1 confirmation before submitting the next batch; higher values increase throughput.
- **`max_l1_tx_size`** — Effectively the maximum channel size under the default 1-channel-per-frame-per-transaction configuration. Controls how much L2 data is packed into each L1 transaction.
- **`max_channel_duration`** — The maximum time (in L1 blocks) to wait before closing a partially-filled channel and submitting it. A hard upper bound (`channel_timeout`) is set in the `SystemConfig` contract, currently at 300 L1 blocks.

### Parameters Not Yet Available

- **`data_availability_type`** — Blob support (EIP-4844) is not available on RSK; only calldata is supported.
- **`batch_type`** — SpanBatch encoding requires the Delta fork activation (not yet enabled).
- **`compression_algo`** — Only `zlib` is currently supported; `brotli` requires Fjord activation.

---

## OP Stack Fork Compatibility

### Compatible (Bedrock through Delta)

RSK can plausibly support the first four OP Stack forks:

**Bedrock** is the baseline and the reference for the current port. All RSK-specific work (Unitrie roots, legacy transactions, nil BaseFee, deploy gas workarounds) targets this fork.

**Regolith** introduces derivation and deposit-path fixes that are L2-facing and require no new L1 primitives. It should be compatible once Bedrock is stable.

**Canyon** moves L2 execution toward Shanghai-style rules (PUSH0, warm coinbase) and adds an empty withdrawals list to L2 blocks. It still does not require L1 blobs or L1 EIP-1559. Minor validation is needed around op-geth header handling under Canyon's L2 rules.

**Delta** adds span batch encoding for more efficient packing of multiple L2 blocks. From L1's perspective this is still calldata batch posting, so no new L1 capabilities are required.

### Blocked (Ecotone and Beyond)

**Ecotone** is the structural break. It introduces EIP-4844 blob data availability, a dual-scalar L1 fee model (base fee + blob base fee), and new L1Block deposit semantics. RSK lacks blob transactions, blob gas, and a meaningful `blobBaseFee`, making Ecotone incompatible under the stock design.

**All subsequent forks** — Fjord, Granite, Holocene, Isthmus, Jovian, and Interop — depend on Ecotone in the official activation sequence. They are unreachable without either RSK-native blob support or a maintained, non-upstream protocol fork.

**If RSK delivers production-grade EIP-4844-equivalent blob support** (blob transactions, a blob fee market, and compatible RPC semantics), the Ecotone blocker is removed and the upgrade path can continue toward Fjord and beyond on the standard sequence — subject to validation and adapter work, but without requiring a permanent fork.

---

## Open Issues

- **Proposer state tracking** — The proposer occasionally loses track of previously submitted proposals after a restart, resulting in a `GameAlreadyExists` error from the `DisputeGameFactory` contract. Root causes include proposer restarts, duplicate proposal attempts, and race conditions. This needs to be resolved before production.

---

## Appendix: Detailed Fork Reference

For engineering reference, the full per-fork breakdown of changes and RSK compatibility assessment is provided below.

| Fork | Key Changes | RSK Compatibility |
| --- | --- | --- |
| Bedrock | Baseline OP Stack rollup: Engine API, L1 inbox calldata derivation, deposits, singular batch format | Reference port — feasible with current RSK-specific adaptations |
| Regolith | Derivation/deposit-path fixes, deposit gas accounting | Compatible — no new L1 primitives |
| Canyon | Shanghai-style L2 execution (PUSH0, warm coinbase), empty withdrawals list, L2 fee adjustments | Compatible — validate op-geth header handling |
| Delta | Span batch encoding for efficient multi-block packing | Compatible — calldata-only, no EIP-4844 needed |
| Ecotone | EIP-4844 blobs, dual-scalar fee model, new L1Block semantics | **Not compatible** — RSK lacks blob support |
| Fjord | Brotli compression, stricter RLP/channel limits, fee-path updates | Blocked — depends on Ecotone |
| Granite | Shorter channel timeout, derivation hardening | Blocked — depends on Ecotone |
| Holocene | Stricter batch ordering, configurable L2 EIP-1559 params | Blocked — depends on Ecotone |
| Isthmus | Operator fee dimensions, L2 withdrawals-root, interop surfaces | Blocked — depends on Ecotone |
| Jovian | L2 hardfork: GasPriceOracle changes, BlobGasUsed header, extraData encoding | Blocked — depends on Ecotone |
| Interop | Superchain cross-chain messaging and interop contracts | Blocked — depends on Ecotone; large scope |
