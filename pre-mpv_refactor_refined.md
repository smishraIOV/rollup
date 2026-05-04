# Refactor: rebase on upstream OP Stack, re-apply RSK as adapters

## Context

The fork currently carries:

- **optimism**: ~15 Go-affecting commits ahead of upstream merge base `e28d709bc9` — a mix of invasive RSK edits, txmgr enhancements, op-node fixes, and op-batcher experiments.
- **op-geth**: 2 commits ahead of upstream — `096df4a` (adds `rsk/{chain,receipts,transactions}.go`, 139 LoC, depends on local module `gorsk`) and `ea8275a` (deletes upstream CI workflows, 593 lines).
- The patches are scattered across many upstream files (see `RSK_COMPATIBILITY_BLOCKERS.md`), so each rebase on a newer upstream is painful and risky.

Goal: rebase on the latest **release tags** (not develop) and re-apply RSK functionality so that:

- `op-geth` is **vanilla** — zero local commits.
- `optimism` carries a **thin, numbered patch series** (≤6 small patches), each a small, upstreamable extension-point change.
- Most RSK behavior lives in a new top-level Go module **`oprsk/`** (sibling of `gorsk/`) wired in at `cmd/` startup.
- The monorepo produces **per-role binaries** (op-node, op-batcher, op-proposer, op-geth) deployable to separate servers. The current monolithic `cmd/oprsk-sequencer` is retained only as a dev/experiment convenience.
- Existing functionality (deploy + sequencer + batcher + bridge) is preserved on RSK testnet and regtest.

Durability win: a future rebase on a newer optimism release becomes "patch the same 6 hooks" instead of "re-merge 15 commits across many files".

> **Verified in this planning session**: op-geth fork structure, the two divergent commits, the contents of `rsk/{chain,receipts,transactions}.go`, and the `replace gorsk => ../gorsk` directive in `op-geth/go.mod`. The optimism / gorsk / cmd / patches sections live in a parent rollup repo not present in this environment — those parts are taken from the draft and `RSK_COMPATIBILITY_BLOCKERS.md`. Implementer should re-confirm commit hashes (74d6060036, 35a9c9dff2, …) before running `git format-patch`.

---

## Target architecture

```
rollup/
├── optimism/        # submodule, pinned to op-batcher/v1.16.7 (or matching release)
│                    # + thin numbered patch series applied on top (./patches/optimism/)
├── op-geth/         # submodule, pinned to v1.101702.1 — vanilla, zero local diff
├── gorsk/           # unchanged: low-level RSK library (Unitrie, ethclient, rskblocks)
├── oprsk/           # NEW: top-level Go module, OP-Stack ⇄ RSK glue
│   ├── go.mod       # module github.com/<org>/oprsk; replace gorsk => ../gorsk
│   ├── trie/        # ex op-geth/rsk/: chain.go, receipts.go, transactions.go (+ tests)
│   ├── l1source/    # BlockVerifier + ReceiptsValidator impls (RSK-aware)
│   ├── txmgr/       # gas estimator wrapper, RSK error matchers, legacy-tx wiring
│   └── nodecfg/     # rollup-node Config builders for RSK L1
├── internal/        # unchanged: keyderive, redact (used by cmd/)
├── cmd/             # unchanged in surface; wires oprsk adapters at startup
├── go.work          # use ./optimism ./op-geth ./gorsk ./oprsk ./.
└── patches/
    └── optimism/    # numbered carry-on patch series (see below)
```

### Before / after at the seam

```mermaid
flowchart LR
  subgraph BEFORE["Before — direct edits inside forks"]
    direction LR
    cmdA[cmd/oprsk-sequencer]
    optA["optimism/<br/>op-service/sources/*<br/>op-service/txmgr/*<br/>(direct RSK edits)"]
    gethA["op-geth/<br/>rsk/* + CI strip<br/>(2 local commits)"]
    gorskA[gorsk]
    cmdA --> optA
    cmdA --> gethA
    gethA --> gorskA
    optA --> gethA
  end

  subgraph AFTER["After — extension points + adapters"]
    direction LR
    cmdB[cmd/oprsk-sequencer]
    nodecfg[oprsk/nodecfg]
    l1src[oprsk/l1source]
    rtxmgr[oprsk/txmgr]
    rtrie[oprsk/trie]
    optB["optimism @ release tag<br/>+ ≤6 numbered patches<br/>(only opens hooks)"]
    gethB["op-geth @ release tag<br/>(vanilla)"]
    gorskB[gorsk]

    cmdB --> nodecfg
    cmdB --> rtxmgr
    cmdB --> l1src
    nodecfg --> optB
    l1src --> optB
    l1src --> rtrie
    rtxmgr --> optB
    rtxmgr --> gorskB
    rtrie --> gorskB
    optB --> gethB
  end
```

`oprsk/` imports optimism + op-geth + gorsk via `go.work`. No `replace` directive against optimism is needed — workspace mode handles it. `oprsk/go.mod` does need `replace gorsk => ../gorsk` because gorsk's `module` line has no canonical path (`module gorsk`, same arrangement as op-geth's current `go.mod` line 164).

---

## Deployment topology (MVP)

For MVP, each role runs as its own process on its own server. The monorepo emits one binary per role; the in-process all-in-one is dev-only.

```mermaid
flowchart LR
  L1["RSK L1<br/>(RSKj)"]
  subgraph SeqHost["Sequencer host"]
    seq[rsk-op-node<br/>--sequencer]
    seqGeth[op-geth]
    seq <-->|Engine API + JWT| seqGeth
  end
  subgraph BatcherHost["Batcher host"]
    bat[rsk-op-batcher]
  end
  subgraph ProposerHost["Proposer host"]
    prop[rsk-op-proposer]
  end
  subgraph RpcHost["RPC host (verifier)"]
    rpc[rsk-op-node<br/>--verifier]
    rpcGeth[op-geth]
    rpc <-->|Engine API + JWT| rpcGeth
  end
  bat -->|RPC| seq
  bat -->|RPC| seqGeth
  bat -->|tx| L1
  prop -->|RPC| seq
  prop -->|tx| L1
  rpc -->|p2p| seq
  seq -->|RPC| L1
  rpc -->|RPC| L1
```

Per-role binaries (Phase 3 deliverable):

| Binary | Path | Imports | Notes |
|---|---|---|---|
| `rsk-op-node` | `cmd/rsk-op-node/main.go` | `oprsk/nodecfg.BuildOpNodeConfig`, `oprsk/l1source` | Runs as sequencer or verifier via flag. Replaces sequencer/RPC roles in monolith. |
| `rsk-op-batcher` | `cmd/rsk-op-batcher/main.go` | `oprsk/nodecfg.BuildBatcherConfig`, `oprsk/txmgr` | Standalone batcher process. |
| `rsk-op-proposer` | `cmd/rsk-op-proposer/main.go` | `oprsk/nodecfg.BuildProposerConfig`, `oprsk/txmgr` | Standalone proposer process. Skip-incompatible-disputes (patch 0005) wired here. |
| `op-geth` | built from `op-geth/cmd/geth` | — (vanilla) | Engine API peer to `rsk-op-node`. No local wrapper needed. |
| `cmd/oprsk-sequencer` | kept as-is | all of the above | **Dev-only** all-in-one for local experiments. Not deployed in MVP. |
| `cmd/{deploy-rollup,bridge-test,forced-exit,rollup-experiment,rollup-monitor,rollup-healthcheck}` | unchanged surface | various | Operator/dev tooling, run ad-hoc. |

Key choice — **why thin Go wrappers, not vanilla upstream binaries with config files**: patches 0001/0002 expose extension points as Go function fields (`BlockVerifier`, `ReceiptsValidator`, `GasPriceEstimatorFn`) rather than CLI flags. They have to be injected at compile time. Wrappers are 30–50 LoC each and import the upstream service constructor directly.

**Deployment artifacts** (post-Phase 6, can be a follow-up PR):

- One `Dockerfile.<role>` per role under `deploy/`, each a multi-stage build that compiles only the relevant `cmd/rsk-*` binary.
- Per-role config templates under `deploy/configs/{sequencer,batcher,proposer,rpc}/`.
- Future redundancy (post-MVP): the wrappers are stateless w.r.t. role count, so adding standby instances is config-only.

---

## Carry-on patch series (target end state — `patches/optimism/*.patch`)

Six small **RSK-supporting** patches that open extension points (each upstreamable as a standalone PR):

| # | Patch | Sourced from | What it adds | What moves to oprsk/ |
|---|---|---|---|---|
| 0001 | `eth-client-pluggable-validators.patch` | RSK edits in `op-service/sources/{receipts,types,receipts_rpc}.go` | `BlockVerifier` and `ReceiptsValidator` function-typed fields on `EthClientConfig` with default impls preserving Ethereum behavior | RSK-aware impls live in `oprsk/l1source/` |
| 0002 | `txmgr-pluggable-gas.patch` | `74d6060036` + `35a9c9dff2` + `c56f66f325` + `1281c8038c` (squashed) | `UseLegacyTx` flag, `GasPriceEstimatorFn` config field, optional `gasPriceSuggester` interface, blob/tip nil guards in metrics | RSK estimator wrapper in `oprsk/txmgr/` |
| 0003 | `txmgr-rate-limited-backend.patch` | `472c87304d` (new-file portion) | `op-service/txmgr/ratelimit.go` — generic `RateLimitedBackend` wrapper that delegates `SuggestGasPrice` so pre-EIP-1559 fallback works | — (file lives in optimism, no adapter needed) |
| 0004 | `derive-pre-eip1559-and-reorg.patch` | `96c487eb6c` + `5729a02972` | Nil-baseFee guard in `l1_block_info.go`; reorg-resilient receipt fetch in `l1_traversal{,_managed}.go` | — (defensive code, generic) |
| 0005 | `disputegame-skip-incompatible.patch` | `2d4d913e53` (Go portion) | `op-proposer/contracts/disputegamefactory.go` skips games with incompatible ABI rather than failing | — |
| 0006 | `txmgr-revert-aware-retry-and-rsk-errors.patch` | `60212eab1a` + `472c87304d` (retry portion) | RSK error matchers (`gas price not enough to bump`) + revert-aware retry pacing keyed on configurable L1 block time | RSK matcher set re-exported from `oprsk/txmgr/` |

**Non-RSK carry-on patches** (kept separately, tagged "general OP-stack improvements"):

7. `carry-on-safedb-restore-safe-head.patch` — op-node safedb restore (`13cd1ddb54` + `ca3100f99d`).
8. `carry-on-batcher-isactive-admin-rpc.patch` — op-batcher `IsActive` admin RPC (`e0a508479c` + revert `26597bf467` squashed if kept).
9. `carry-on-build-warnings-relax.patch` — `6856a3cb2f` (only if needed for the chosen release tag).

**Audit before re-applying:** patches 7–9 may be obsolete on the chosen release tag — drop any upstream has already addressed.

Solidity changes (OPCM split deploy, `PermissionedDisputeGameStub`, `OPCMStandardValidatorStub`) are out of scope here but get a reserved slot at `patches/contracts/` for a follow-up PR.

---

## What moves where

| Current location | New location | Rationale |
|---|---|---|
| `op-geth/rsk/{chain,receipts,transactions}.go` (139 LoC) | `oprsk/trie/{chain,receipts,transactions}.go` | Imports only public op-geth APIs (`core/types`, `common`) + `gorsk/rskblocks` — no fork needed. Mechanical move. |
| Direct edits in `op-service/sources/{receipts,types,receipts_rpc}.go` | `oprsk/l1source/` (RSK-aware `BlockVerifier` + `ReceiptsValidator`), wired via patch 0001 | Replaces ~280 LoC of invasive edits with ~30 LoC patch + adapter package. |
| Direct edits in `op-service/txmgr/{cli,estimator,txmgr}.go` | Patches 0002 + 0006; RSK estimator wrapper in `oprsk/txmgr/` | Most is already structured as optional injection — consolidate. |
| `op-service/txmgr/ratelimit.go` (new file) | Stays in optimism via patch 0003 | New-file-only; upstream PR-able as-is. |
| `op-node/rollup/derive/l1_block_info.go` (nil baseFee) | Patch 0004 | Defensive nil guard; truly upstreamable. |
| `op-node/rollup/derive/l1_traversal*.go` (reorg) | Patch 0004 | Generic improvement. |
| `op-proposer/contracts/disputegamefactory.go` | Patch 0005 | Defensive skip. |
| RSK-specific overrides in `cmd/oprsk-sequencer/main.go` (BeaconCheckIgnore, AllowNonFinalized, RPCKindBasic, conf depths, batcher gas wiring, ~365 LoC) | `oprsk/nodecfg/Builder` | Centralizes "what RSK needs" into one tested package. |
| `op-geth` chore commit `ea8275a` (CI strip, 593 lines) | **Drop** | Not needed once op-geth is a pinned vanilla submodule; the parent's own CI lives elsewhere. (Confirm with user before dropping if any local CI depends on the absence of `.github/workflows/op-geth.yml`.) |

---

## Phase flow

```mermaid
flowchart TB
  P0["Phase 0<br/>snapshot + freeze"] --> P1
  P1["Phase 1<br/>extract patches/optimism/*.patch<br/>(against current state)"] --> P2
  P2["Phase 2<br/>build oprsk/ module<br/>(against current forks)"] --> P3
  P3["Phase 3<br/>rewire cmd/ → oprsk/<br/>existing forks unchanged"] --> P4
  P3 -.smoke test.-> SMOKE1["regtest deposit OK?<br/>(no behavior change gate)"]
  SMOKE1 --> P4
  P4["Phase 4<br/>rebase op-geth → vanilla v1.101702.1"] --> P5
  P5["Phase 5<br/>rebase optimism → release tag<br/>apply patch series"] --> P6
  P6["Phase 6<br/>wire oprsk/l1source via patch 0001<br/>full E2E verify"] --> P7
  P7["Phase 7<br/>cleanup, docs, branches"]
```

The key insight is that **Phase 3 ends with a regression-free state** even though no rebase has happened — that's the gate. Everything after Phase 3 only changes what the submodules point at; the cmd/ surface is stable.

### Phase 0 — Snapshot & freeze

- Branch `refactor/upstream-rebase` from current `main`.
- Tag current commit as `pre-refactor-snapshot`.
- No code changes.

### Phase 1 — Extract patch series from current edits

Mechanical, before any rebase. For each target patch:

- `git -C optimism format-patch <commits-or-range>` → `patches/optimism/000N-*.patch`.
- Re-edit each patch to be the **minimal extension-point change** — config fields with safe defaults, **not** the chain-specific dispatch. Chain-specific behavior lives in `oprsk/`.
- The "minimal" rewrite for **patch 0001** is the only non-mechanical step (the others are largely already isolated commits). Budget ~1 day.
- Sanity-check: `for p in patches/optimism/*.patch; do git -C optimism am --3way "$p"; done` against current `optimism` HEAD must replay cleanly and reproduce the fork's behavior.

Outcome: `patches/optimism/` contains the target patch series and reconstructs the current fork.

### Phase 2 — Build `oprsk/` module

Build against the **current** (pre-rebase) optimism + op-geth fork so we can integration-test before any rebase risk.

- `oprsk/go.mod`: `module github.com/<org>/oprsk` + `replace gorsk => ../gorsk` (mirroring op-geth's current arrangement).
- `oprsk/trie/`: copy from `op-geth/rsk/`, change package path. Add unit tests round-tripping known RSK testnet headers (re-use `gorsk/rskblocks/*_test.go` fixtures). The `ConvertReceipt` PostState/Status logic at `op-geth/rsk/receipts.go:41-64` is the subtle bit — assert it explicitly in a table-driven test.
- `oprsk/l1source/`:
  - `BlockVerifier` impl using `oprsk/trie.CalculateTxRoot`, skipping block-hash recompute (per blocker [^4][^8]).
  - `ReceiptsValidator` impl using `oprsk/trie.CalculateReceiptsRoot`, skipping per-receipt block num/hash checks (per blocker [^4]).
  - `IsRSK(chainID uint64) bool` re-exported from `oprsk/trie` (chain.go has the constants — already there).
- `oprsk/txmgr/`:
  - Lightly wrap `gorsk/ethclient.RSKGasPriceEstimatorFnWithMinimumLegacyGasPrice`.
  - RSK error matcher set (`rskAlreadyPublishedErrs` from current `cmd/oprsk-sequencer/main.go`).
- `oprsk/nodecfg/`:
  - `BuildL1EndpointConfig(rpcURL, chainID) *config.L1EndpointConfig`
  - `BuildRollupConfigOverrides(*rollup.Config) *rollup.Config` (VerifierConfDepth, AllowNonFinalized, BeaconCheckIgnore)
  - `BuildBatcherConfig(...)`, `BuildProposerConfig(...)` (UseLegacyTx, NetworkTimeout, ThrottleConfig disabled, GasPriceEstimatorFn wired)

Outcome: `go test ./oprsk/...` passes; `oprsk/` builds against pre-rebase forks.

### Phase 3 — Rewire `cmd/` to use `oprsk/` and split per-role binaries

**3a. Wire existing cmd/ to oprsk/** (no behavior change):

- `cmd/oprsk-sequencer/main.go`: replace inline RSK overrides with `oprsk/nodecfg/Builder.*` calls (~300 LoC removed). Kept as dev-only all-in-one.
- `cmd/batcher/`, `cmd/forced-exit/`, `cmd/bridge-test/`: switch to `oprsk/txmgr` for estimator + matchers.
- `cmd/rollup-monitor/`, `cmd/rollup-healthcheck/`: import RSK chain-id constants from `oprsk/trie`.
- All `cmd/` imports of `github.com/ethereum/go-ethereum/rsk` → `github.com/<org>/oprsk/trie`.
- Add `oprsk` to `go.work` `use` list.

Gate: `./bin/rollup-node` regtest deposit smoke test passes identically to Phase 0. **No-behavior-change gate** — do not proceed until smoke is green.

**3b. Carve out per-role binaries**:

- `cmd/rsk-op-node/main.go`: thin wrapper that calls `oprsk/nodecfg.BuildOpNodeConfig`, injects `oprsk/l1source` validators, then invokes upstream `opnode.Service`. ~50 LoC. Honors `--sequencer` / `--verifier` flag.
- `cmd/rsk-op-batcher/main.go`: thin wrapper around upstream `batcher.BatcherService` with `oprsk/nodecfg.BuildBatcherConfig` (UseLegacyTx, GasPriceEstimatorFn, ThrottleConfig disabled).
- `cmd/rsk-op-proposer/main.go`: thin wrapper around upstream `proposer.ProposerService` with `oprsk/nodecfg.BuildProposerConfig`. Patch 0005 (skip-incompatible-disputes) is exercised here.
- Verify each binary boots and the regtest E2E (sequencer + batcher + bridge) works with the **three split processes** running on localhost — same outcome as the monolithic cmd, but using the production binary surface.

Outcome: `cmd/` builds; both monolithic dev-cmd and the three per-role binaries pass regtest E2E.

### Phase 4 — Rebase op-geth to vanilla

- `git -C op-geth fetch origin && git -C op-geth checkout v1.101702.1`.
- The release tag does not contain `rsk/` (the directory only existed via the local `096df4a` commit, which is no longer on the checked-out tag). Confirm: `ls op-geth/rsk` should fail.
- Decide on chore commit `ea8275a`: drop unless local CI depends on the deletions; default = drop.
- Confirm `optimism/go.mod` `replace github.com/ethereum/go-ethereum => ../op-geth` still resolves.
- `go build ./...` from root.

Outcome: op-geth is a zero-diff submodule.

### Phase 5 — Rebase optimism to release tag + apply patch series

- `git -C optimism fetch origin && git -C optimism checkout op-batcher/v1.16.7`.
- `for p in patches/optimism/0*.patch; do git -C optimism am --3way "$p"; done`.
- Resolve conflicts (expect them in 0001 + 0006 if upstream touched the relevant files since `e28d709bc9`).
- Run optimism unit tests for touched packages: `op-service/sources`, `op-service/txmgr`, `op-node/rollup/derive`, `op-proposer/contracts`.

Outcome: optimism on a release tag with a clean numbered patch series.

### Phase 6 — Wire `oprsk/l1source` and verify

- Update `cmd/rsk-op-node/main.go` (and dev-only `cmd/oprsk-sequencer/main.go`) to inject `oprsk/l1source` impls into `EthClientConfig` (the extension points opened by patch 0001).
- `go test ./oprsk/...`.
- End-to-end smoke on regtest, **using the per-role split** (3 separate processes: rsk-op-node + rsk-op-batcher + op-geth on localhost): deploy → sequencer + batcher → deposit RBTC L1→L2 → verify L2 balance increase.
- Repeat the smoke once with `cmd/oprsk-sequencer` (dev all-in-one) to confirm parity.
- 5-minute load test with `cmd/rollup-experiment` against the split topology to catch pipeline regressions.

### Phase 7 — Cleanup

- Delete `op-geth/rsk/` from the fork branch (the dir is gone on the release tag, but stale local branches may still hold it).
- Update `RSK_COMPATIBILITY_BLOCKERS.md` to reference new patch numbers and adapter file paths.
- Update `README.md` "Project Structure" for the new `oprsk/` layout.
- Reset op-geth and optimism submodule branches so they no longer have diverged state (e.g. delete `rsk/minimal` once unforked).

---

## Critical files to read or modify

**Read first** (during Phase 1 to design patch 0001):

- `optimism/op-service/sources/eth_client.go:35` (`EthClientConfig` — where to add hooks)
- `optimism/op-service/sources/types.go:158` (`RPCBlock.Verify` — what hook 1 replaces)
- `optimism/op-service/sources/receipts.go:22-184` (validation chain — what hook 2 replaces)
- `optimism/op-service/sources/receipts_rpc.go:80-96` (lazy chainID — pattern to keep)
- `op-geth/rsk/receipts.go:41-64` (PostState/Status fix — preserve in `oprsk/trie/` tests)

**Modify** (Phase 2):

- New: `oprsk/{go.mod,trie/*.go,l1source/*.go,txmgr/*.go,nodecfg/*.go}`
- New: `patches/optimism/*.patch`

**Modify** (Phase 3):

- `cmd/oprsk-sequencer/main.go` (~1800 → ~1200 LoC)
- `cmd/batcher/main.go`, `cmd/forced-exit/main.go`, `cmd/bridge-test/main.go`
- `cmd/rollup-monitor/monitor/{config,collector,l1sender}.go`
- `cmd/rollup-healthcheck/checks.go`
- Root `go.mod`, `go.work`: add `oprsk` to `use` list.

---

## Reused utilities (don't reinvent)

- `gorsk/rskblocks.CalculateReceiptsTrieRoot`, `GetTxTrieRoot` — used by `oprsk/trie/`.
- `gorsk/ethclient.RSKGasPriceEstimatorFnWithMinimumLegacyGasPrice` — used by `oprsk/txmgr/`.
- `gorsk/ethclient.Client.SuggestGasTipCap` (already maps to `eth_gasPrice`) — `ETHBackend` impl for legacy chains.
- `internal/keyderive`, `internal/redact` — keep as-is.
- Existing `cmd/deploy-rollup` split-OPCM + `--skip-fault-proofs` logic — untouched.

---

## Verification

Per-phase exit criteria — each must pass before proceeding:

| Phase | Gate |
|---|---|
| 1 | `git am patches/optimism/*.patch` to current `optimism` HEAD applies cleanly. |
| 2 | `go test ./oprsk/...` passes; `oprsk/trie` round-trips RSK testnet fixtures. |
| 3 | `go build ./cmd/...` succeeds; **regtest deposit smoke test passes** vs Phase 0 baseline. |
| 4 | `go build ./...` succeeds with vanilla op-geth. |
| 5 | Patch series applies to release tag; optimism unit tests pass for touched packages. |
| 6 | Full E2E with **split per-role processes** (rsk-op-node + rsk-op-batcher + op-geth as separate procs): deploy → sequencer + batcher → deposit RBTC → verify L2 balance. Then repeat with monolithic `cmd/oprsk-sequencer` for parity. `cmd/rollup-experiment` 5-min run produces no errors. |
| 7 | `git -C optimism diff op-batcher/v1.16.7..HEAD --stat` shows ≤6 RSK patches + ≤3 carry-on patches, total <500 LoC. `git -C op-geth diff v1.101702.1..HEAD` is empty. |

End-to-end smoke commands (run from repo root after Phase 6):

```bash
go build -o bin/deploy-rollup ./cmd/deploy-rollup
go build -o bin/rollup-node   ./cmd/oprsk-sequencer
go build -o bin/bridge-test   ./cmd/bridge-test

# Regtest smoke (assumes local RSKj on :4444)
./bin/deploy-rollup --l1-chain-id 33 --l2-chain-id 200133 \
    --rpc-url http://localhost:4444 --private-key $PRIVATE_KEY \
    --eoa-address $EOA_ADDRESS --deploy-create2

./bin/rollup-node --l1-rpc=http://localhost:4444 \
    --l1-chain-config=./33_*/l1-chainconfig.json \
    --rollup-config=./33_*/rollup.json \
    --genesis=./33_*/genesis.json \
    --datadir=./33_*/op-geth-data \
    --jwt-secret=./jwt.txt --sequencer --with-batcher \
    --batcher-private-key=$BATCHER_KEY &

./bin/bridge-test --l1-rpc=http://localhost:4444 \
    --l2-rpc=http://127.0.0.1:8545 \
    --portal=$(jq -r '.OptimismPortalProxy' ./33_*/l1.json) \
    --private-key=$PRIVATE_KEY --amount=0.01
```

---

## Risks and mitigations

- **Patch 0001 (pluggable validators) needs interface design judgement.** Read `op-service/sources/eth_client.go` carefully and prototype in Phase 1 before committing. Fallback: a more localized hook (just inject `TxRootCalculator func` and `BlockHashVerifier func`) instead of full validator interfaces.
- **Upstream release-tag drift.** Patches written in Phase 1 against current state may need re-rolling in Phase 5 against the release tag. That's the whole point — budget time for it.
- **Solidity patches are out of scope here.** PermissionedDisputeGameStub, OPCM split deploy, and other contract changes are tracked separately in `patches/contracts/`. Phase 6 verification can use a pre-deployed regtest chain if Solidity changes aren't ready.
- **Non-RSK carry-on patches (safedb, batcher IsActive) may be obsolete on the release tag.** Audit before re-applying; drop any that upstream has addressed.
- **`gorsk` has no canonical module path.** Both `op-geth/go.mod` (line 164) and the new `oprsk/go.mod` need `replace gorsk => ../gorsk`. If `gorsk` is later given a real module path (e.g. `github.com/<org>/gorsk`), both `replace` directives can be dropped.
- **Dropping `ea8275a` may re-enable upstream CI on the op-geth submodule.** This is fine if the parent rollup repo's CI is the source of truth, but confirm before checkout of vanilla v1.101702.1.
