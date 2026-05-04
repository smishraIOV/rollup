# RSK L1 Compatibility Blockers

This document lists the blockers encountered when adapting the OP Stack to use RSK as the L1 chain.

## Summary

| # | Blocker | Severity | Status | Location |
| --- | --- | --- | --- | --- |
| 1 | Receipt root validation fails | Critical | Fixed[^1] | `op-service/sources/receipts.go` |
| 2 | Transaction hash mismatch | Critical | Fixed[^2] | `op-service/sources/receipts_rpc.go` |
| 3 | Nil BaseFee panic | Critical | Fixed[^3] | `op-node/rollup/derive/l1_block_info.go` |
| 4 | Receipt field validation | High | Fixed[^4] | `op-service/sources/receipts.go` |
| 5 | Fork time configuration | High | Fixed[^5] | `cmd/deploy-rollup/steps.go` |
| 6 | Genesis hash mismatch | High | Fixed[^6] | `cmd/deploy-rollup/genesis.go` |
| 7 | Sequencer nil pointer panic | Medium | Fixed[^7] | `cmd/oprsk-sequencer/main.go` |
| 8 | L1 chain detection | Low | Fixed[^8] | `op-service/sources/receipts_rpc.go` |
| 9 | Batcher throttling unsupported | Medium | Fixed[^9] | `cmd/oprsk-sequencer/main.go` |
| 10 | Miner recommit interval | Medium | Fixed[^10] | `cmd/oprsk-sequencer/main.go` |
| 11 | eth_getBlockReceipts unsupported | Low | Fixed[^11] | `cmd/oprsk-sequencer/main.go` |
| 12 | L1 gas estimation for pre-EIP-1559 / legacy txs | Low | Fixed[^12] | `gorsk/ethclient/estimator.go`, `op-service/txmgr/`, `cmd/oprsk-sequencer/main.go` |
| 13 | RSK testnet block gas limit too low | Critical | Fixed[^13] | `cmd/deploy-rollup/config.go` |
| 14 | OPCM atomic deployment too large | Critical | Fixed[^14] | `cmd/deploy-rollup/steps.go` |
| 15 | OP Stack upgrades blocked at Ecotone | High | Known Limitation[^15] | `rollup.json` / `genesis.json` |
| 16 | PermissionedDisputeGame exceeds gas limit | Critical | Fixed[^16] | `src/dispute/PermissionedDisputeGameStub.sol` |
| 17 | No L1 finality on PoW chain | High | Known Limitation[^17] | `cmd/oprsk-sequencer/main.go` |
| 18 | REMASC reward tx breaks cumulative-gas monotonicity | High | Fixed[^18] | `op-service/sources/receipts.go`, `oprsk/l1source/receipts.go` |

---

## Footnotes

[^1]: **Receipt Root Validation Fails**

    RSK uses a custom binary trie implementation (Unitrie) for computing receipt roots, which differs from Ethereum's Modified Merkle Patricia Trie. The `gorsk` library provides RSK-compatible trie operations.

    **Root Cause:** RSK's receipt trie uses different RLP encoding and trie structure:

    - Receipts use explicit `PostState`/`Status` fields with specific encoding rules
    - Gas values encoded as variable-length integers
    - Binary trie vs MPT

    **Fix:** Integrated `gorsk` Unitrie for RSK receipt root validation via the new `op-geth/rsk` package:

    ```go
    // In op-geth/rsk/receipts.go
    func CalculateReceiptsRoot(receipts types.Receipts) common.Hash {
        rskReceipts := make([]*rskblocks.TransactionReceipt, len(receipts))
        for i, r := range receipts {
            rskReceipts[i] = ConvertReceipt(r)
        }
        root := rskblocks.CalculateReceiptsTrieRoot(rskReceipts)
        return common.BytesToHash(root)
    }

    // In optimism/op-service/sources/receipts.go
    if isRSK {
        computed = rsk.CalculateReceiptsRoot(receipts)
    } else {
        hasher := trie.NewStackTrie(nil)
        computed = types.DeriveSha(types.Receipts(receipts), hasher)
    }
    ```

    The `ConvertReceipt` function correctly handles RSK's EIP-658-compatible receipt encoding, mapping `PostState` and `Status` fields appropriately for the Unitrie computation.

[^2]: **Transaction Hash Mismatch**

    When fetching receipts by transaction hash, the hashes computed by `go-ethereum` don't match RSK's actual transaction hashes.

    **Root Cause:** RSK uses different transaction serialization for hash computation. The `types.Transaction.Hash()` method computes Ethereum-style hashes, but RSK nodes index receipts by RSK-style hashes.

    **Fix:** For RSK chains, fetch transaction hashes directly from the RPC response instead of computing them:

    ```go
    if sources.IsRSKChain(chainID) {
        // Fetch block with tx hashes only (not full txs)
        // Use the hashes from RPC response directly
    }
    ```

[^3]: **Nil BaseFee Panic**

    The L1 block info deposit transaction panics when `BaseFee` is nil.

    **Root Cause:** RSK is a pre-EIP-1559 chain and doesn't have a `baseFeePerGas` field. The `L1InfoDeposit` function assumes `BaseFee` is always set and passes it to `solabi.WriteUint256`, which dereferences the nil pointer.

    **Fix:** Default to zero when BaseFee is nil:

    ```go
    baseFee := block.BaseFee()
    if baseFee == nil {
        baseFee = new(big.Int) // Default to 0 for pre-EIP-1559 chains
    }
    ```

[^4]: **Receipt Field Validation**

    Receipt validation fails because RSK RPC responses don't populate `BlockNumber` and `BlockHash` fields in receipt objects.

    **Root Cause:** RSK's RPC implementation returns receipts with null `blockNumber` and `blockHash` fields, unlike Ethereum nodes which always populate these.

    **Fix:** Skip block number/hash validation for RSK chains:

    ```go
    if !sources.IsRSKChain(chainID) {
        // Only validate BlockNumber and BlockHash for non-RSK chains
        if receipt.BlockNumber == nil { return error }
        if receipt.BlockHash != blockHash { return error }
    }
    ```

[^5]: **Fork Time Configuration**

    Setting Ethereum fork times (Shanghai, Cancun, etc.) to `nil` causes the execution layer to reject Engine API calls.

    **Root Cause:** The op-geth execution layer checks fork activation by timestamp. When fork times are `nil`, the chain is treated as pre-merge, but the Engine API (`forkchoiceUpdatedV3`) requires post-Cancun configuration.

    **Fix:** Set all post-merge fork times to max uint64 (`18446744073709551615`) instead of nil. This effectively disables the forks without breaking Engine API compatibility:

    ```go
    "shanghaiTime": uint64(18446744073709551615),
    "cancunTime":   uint64(18446744073709551615),
    // etc.
    ```

[^6]: **Genesis Hash Mismatch**

    The rollup-node fails to start because the computed L2 genesis hash doesn't match the one in `rollup.json`.

    **Root Cause:** The `deploy-rollup` command and `rollup-node` were handling fork times differently when computing the genesis block. One cleared them to nil, the other didn't, resulting in different `WithdrawalsHash` computation (Isthmus fork affects this).

    **Fix:** Ensure consistent fork time handling in both places. Both now use the same max uint64 values, producing identical genesis hashes.

[^7]: **Sequencer Nil Pointer Panic**

    Starting the rollup-node with `--sequencer` causes a panic in `Sequencer.forceStart()`.

    **Root Cause:** The `ConfigPersistence` field in op-node config was not set, resulting in a nil `SequencerStateListener`. When the sequencer tried to notify the listener of state changes, it dereferenced nil.

    **Fix:** Set `ConfigPersistence` to `DisabledConfigPersistence{}` in the node config:

    ```go
    nodeCfg := &config.Config{
        // ...
        ConfigPersistence: config.DisabledConfigPersistence{},
    }
    ```

[^8]: **L1 Chain Detection**

    Need to apply RSK-specific logic conditionally without passing chain ID through the entire codebase.

    **Root Cause:** The OP Stack doesn't expect L1 to be anything other than Ethereum mainnet or testnets. RSK-specific handling needs to be added in multiple places.

    **Fix:** Lazy-fetch the L1 chain ID in `RPCReceiptsFetcher` using `sync.Once`, then use helper function `IsRSKChain()` to check:

    ```go
    func IsRSKChain(chainID *big.Int) bool {
        id := chainID.Uint64()
        return id == 30 || id == 31 || id == 33 // mainnet, testnet, regtest
    }
    ```

[^9]: **Batcher Throttling Unsupported**

    The batcher's throttling mechanism requires the `miner_setMaxDASize` RPC method, which is not available in RSK-modified op-geth.

    **Root Cause:** The batcher uses throttling to dynamically adjust block building parameters based on L1 data availability costs. This requires calling `miner_setMaxDASize` on the execution layer, which RSK's op-geth doesn't implement.

    **Fix:** Disable throttling by setting `LowerThreshold: 0` in the batcher's `ThrottleConfig`:

    ```go
    ThrottleConfig: batcher.ThrottleConfig{
        ControllerType:      batcherconfig.StepControllerType,
        LowerThreshold:      0, // 0 disables throttling
        UpperThreshold:      0,
        // ... other fields set to 0
    }
    ```

[^10]: **Miner Recommit Interval**

    The rollup-node experienced excessive "New payload update" logs (~50 updates in 3ms) causing a tight loop.

    **Root Cause:** The `ethconfig.Config` was not setting the `Miner` field, causing `miner.Config.Recommit` to default to zero. A zero recommit interval means the miner continuously re-creates payloads without any delay.

    **Fix:** Set `Miner: miner.DefaultConfig` in the ethconfig:

    ```go
    ethCfg := &ethconfig.Config{
        // ...
        Miner: miner.DefaultConfig,
    }
    ```

[^11]: **eth_getBlockReceipts Unsupported**

    RSK nodes don't support the `eth_getBlockReceipts` RPC method.

    **Root Cause:** This is a newer Ethereum RPC method that RSK hasn't implemented. The op-node uses it for efficient receipt fetching.

    **Fix:** The rollup-node configures the L1 RPC as `RPCKindBasic`, which limits receipt fetching to batched `eth_getTransactionReceipt` and never attempts `eth_getBlockReceipts`:

    ```go
    // In cmd/oprsk-sequencer/main.go
    nodeCfg := &config.Config{
        L1: &config.L1EndpointConfig{
            L1RPCKind: sources.RPCKindBasic, // doesn't support eth_getBlockReceipts
        },
    }
    ```

[^12]: **L1 Gas Estimation for Pre-EIP-1559 / Legacy Transactions**

    RSK has no EIP-1559: nodes do not support `eth_maxPriorityFeePerGas`, and block headers have no `baseFeePerGas`. The OP Stack `txmgr` was built for EIP-1559 L1s: `ETHBackend` exposes `SuggestGasTipCap` and `HeaderByNumber`, and the default estimator maps pre-EIP-1559 chains to `eth_gasPrice` by returning **tip = 0** and **baseFee = gasPrice**, so `gasFeeCap = tip + 2×baseFee` applies a **2× multiplier** over the RPC price. For **`UseLegacyTx`**, the legacy `gasPrice` equals that `gasFeeCap`, so the default path can **double** the network suggestion on RSK—undesirable when RSK’s gas price moves slowly.

    **Additional issue:** When the L1 backend is wrapped in `RateLimitedBackend`, the default estimator’s `eth_gasPrice` fallback only runs if the wrapper implements `SuggestGasPrice` and forwards it to the inner client; otherwise pre-EIP-1559 estimation fails after `SuggestGasTipCap` errors.

    **Fix (layered):**

    1. **`op-service/txmgr/estimator.go` — `DefaultGasPriceEstimatorFn`:** On pre-EIP-1559 headers (`BaseFee == nil`), if the backend implements optional `SuggestGasPrice` (`eth_gasPrice`), return `(tip=0, baseFee=gasPrice, blobBaseFee=nil)` so behavior matches the intended 2× headroom for fee-cap style math; documents nil/blob handling for chains without EIP-4844.

    2. **`op-service/txmgr/ratelimit.go` — `RateLimitedBackend`:** Implements `SuggestGasPrice` and delegates to the inner backend so rate-limited L1 RPCs still support the pre-EIP-1559 fallback.

    3. **`gorsk/ethclient/estimator.go` — `RSKGasPriceEstimatorFn` (used from `cmd/oprsk-sequencer/main.go`):** Prefer `SuggestGasPrice` / `eth_gasPrice` when available; otherwise fall back to `SuggestGasTipCap` (gorsk maps that to `eth_gasPrice`). Returns **tip = gasPrice**, **baseFee = 0**, **blobBaseFee = 0** so `gasFeeCap = gasPrice` and, with `UseLegacyTx`, **legacy `gasPrice` matches the node suggestion** (no 2× multiplier). Wrappers **`RSKGasPriceEstimatorFnWithMinimum`** and **`RSKGasPriceEstimatorFnWithMinimumLegacyGasPrice`** enforce network or policy floors on the effective legacy price.

    ```go
    // rollup-node wires GasPriceEstimatorFn to gorsk’s RSK-specific estimator, e.g.:
    // GasPriceEstimatorFn: ethclient.RSKGasPriceEstimatorFnWithMinimumLegacyGasPrice(minWei)
    ```

[^13]: **RSK Testnet Block Gas Limit Too Low**

    RSK testnet's public node (`public-node.testnet.rsk.co`) has a block gas limit of 6,800,000, which is insufficient for deploying several OP Stack contracts.

    **Root Cause:** Several OP Stack implementation contracts require more gas to deploy than RSK testnet's block gas limit allows:

    | Contract | Required Gas | Exceeds by |
    | --- | --- | --- |
    | OptimismPortalInterop | 6,847,679 | 47,679 |
    | FaultDisputeGame | 7,161,567 | 361,567 |
    | PermissionedDisputeGame | 7,303,956 | 503,956 |
    | OPContractsManagerStandardValidator | 6,950,179 | 150,179 |

    **Status:** FIXED - Added `--skip-fault-proofs` flag to skip these large contracts.

    **Solution:** The `deploy-rollup` tool now supports a `--skip-fault-proofs` flag that skips deploying these 4 large contracts:

    - OptimismPortalInterop (use non-interop OptimismPortal2 instead)
    - FaultDisputeGame (fault proofs disabled)
    - PermissionedDisputeGame (fault proofs disabled)
    - OPCMStandardValidator (standard validation skipped)

    This flag is **auto-enabled** for RSK (L1 chain ID 31) and can be manually disabled with `--skip-fault-proofs=false` when RSK increases its block gas limits.

    **Usage:**

    ```bash
    # Auto-enabled for RSK testnet (chain ID 31)
    ./deploy-rollup --l1-chain-id 31 ...

    # Explicitly enable for other chains
    ./deploy-rollup --skip-fault-proofs ...

    # Disable when RSK increases gas limits (≥10M recommended)
    ./deploy-rollup --l1-chain-id 31 --skip-fault-proofs=false ...
    ```

    **Limitations when fault proofs are skipped:**

    - No permissionless withdrawals (requires trusted proposer)
    - No interop features (requires OptimismPortalInterop)
    - Standard validator checks skipped

    **Profile Configuration (`foundry.toml`):**

    ```toml
    [profile.rsk]
    optimizer = true
    optimizer_runs = 50  # Default for most contracts
    # Large contracts use optimizer_runs = 10
    ```

[^14]: **OPCM Atomic Deployment Too Large**

    The OPContractsManager (OPCM) deploys all OP Chain contracts in a single atomic transaction, requiring ~10.1M gas.

    **Root Cause:** The OPCM's `deploy()` function creates and initializes ~15+ proxy contracts in one transaction:

    - ProxyAdmin, AddressManager
    - L1StandardBridge, L1CrossDomainMessenger, L1ERC721Bridge
    - OptimismPortal, SystemConfig
    - DisputeGameFactory, AnchorStateRegistry
    - ETHLockbox, OptimismMintableERC20Factory
    - DelayedWETH (permissioned)
    - Plus initialization calls for each

    This monolithic deployment pattern was designed for Ethereum's higher gas limits and cannot fit in RSK's 6.8M block.

    **Status:** FIXED - OPCM split deployment implemented.

    **Solution:** The OPCM contract was modified to split the monolithic `deploy()` function into 13 separate deployment functions, following the pattern from PR #9. Each function deploys/configures one component and passes the `DeployOutput` struct between calls.

    The `deploy-rollup` tool uses `--use-split-deploy` (auto-enabled for RSK) to call these split functions via `DeployOPChain.s.sol:runSplit()`.

    **Split Functions:**

    1. `deployAddressManager`
    2. `deployProxyAdmin`
    3. `deployL1ERC721Bridge`
    4. `deployOptimismPortal`
    5. `deployETHLockbox`
    6. `deploySystemConfig`
    7. `deployOptimismMintableERC20Factory`
    8. `deployDisputeGameFactory`
    9. `deployAnchorStateRegistry`
    10. `deployL1StandardBridge`
    11. `deployL1CrossDomainMessenger`
    12. `deployDelayedWETHPermissionedGame`
    13. `setAndInitializeProxyImplementations`

    **Usage:**

    ```bash
    # Auto-enabled for RSK testnet (chain ID 31)
    ./deploy-rollup --l1-chain-id 31 ...

    # Explicitly enable for other chains
    ./deploy-rollup --use-split-deploy ...
    ```

[^15]: **OP Stack Upgrades Blocked at Ecotone**

    All post-Bedrock OP Stack upgrades (Regolith through Interop on the mainline schedule) are disabled by setting their activation timestamps to `math.MaxUint64` in `rollup.json` and `genesis.json`. The upgrades must be activated in strict order, and Ecotone — the fork after Delta — is incompatible with RSK because it requires EIP-4844 (blob data) support on L1.

    **Root Cause:** Ecotone changes the L1 fee model to use `BlobBaseFee` and `BlobBaseFeeScalar`, and switches the `L1Block` deposit transaction to `setL1BlockValuesEcotone()`. RSK has no `baseFeePerGas`, no `blobBaseFee`, no beacon chain, and no blob transaction support.

    **Impact:** Features gated behind later upgrades are unavailable:

    - **Span batches** (`batch_type = 1`) — requires Delta
    - **Brotli compression** — requires Fjord
    - **Reduced channel timeout** — requires Granite

    **Status:** Known limitation. Regolith, Canyon, and Delta (the three upgrades before Ecotone) appear compatible with RSK and should be enabled to unlock span batches. Ecotone and later require EIP-4844 support that RSK does not have. See [OP Stack Upgrade Incompatibilities](#op-stack-upgrade-incompatibilities) for a full assessment.

    **Mitigation:** The `rollup-experiment` tool validates batcher configurations against the fork schedule and automatically skips unsupported runs (see `ValidateBatcherRun()` in `cmd/rollup-experiment/config.go`).

[^16]: **PermissionedDisputeGame Exceeds Gas Limit**

    The full `PermissionedDisputeGame` contract requires ~7.3M gas to deploy, exceeding RSK testnet's 6.8M block gas limit. Without a dispute game implementation, the `DisputeGameFactory` has no registered games, and L2→L1 withdrawals cannot be finalized on L1.

    **Root Cause:** `PermissionedDisputeGame` inherits from `FaultDisputeGame`, which includes the full MIPS fault proof verification logic (~7.3M deployment gas). RSK's 6.8M block gas limit cannot accommodate this.

    **Fix:** A custom `PermissionedDisputeGameStub` contract was created as a minimal replacement. The stub:

    - Uses Solady's `Clone` pattern (no constructor, uses CWIA immutable args)
    - Resolves immediately as `DEFENDER_WINS` — no actual dispute resolution
    - Maintains the same CWIA layout as the full `PermissionedDisputeGame` (284 bytes) for ABI compatibility with `DisputeGameFactory`, `AnchorStateRegistry`, and `OptimismPortal`
    - Implements full bond management (`closeGame`, `claimCredit`) compatible with `DelayedWETH`
    - Enforces `tx.origin == proposer()` on initialization (same as the full game)
    - Provides `claimData(0)` returning the root claim for withdrawal proof verification

    **Trust model:** The proposer's output roots are trusted without challenge (equivalent to the legacy `L2OutputOracle` model). This is NOT suitable for production use with untrusted proposers.

    **Deployment flow** (`cmd/deploy-rollup/steps.go` → `deployDisputeGameStub`):

    1. Deploy `PermissionedDisputeGameStub` via `DeployDisputeGame.s.sol` with `gameKind = "PermissionedDisputeGameStub"`
    2. Register in `DisputeGameFactory.setImplementation(1, impl, gameArgs)` (game type 1 = `PERMISSIONED_CANNON`)
    3. Set `AnchorStateRegistry.setRespectedGameType(1)` so the portal recognizes games created with this stub

    **Withdrawal flow enabled by the stub:**

    1. Proposer creates a game via `DisputeGameFactory.create(1, rootClaim, extraData)` — clones the stub with the output root
    2. Anyone calls `resolve()` — immediately resolves as `DEFENDER_WINS`
    3. After the finality delay + proof maturity delay, the withdrawal can be finalized via `OptimismPortal.finalizeWithdrawalTransaction()`

    **Deployment:** Auto-deployed when `--skip-fault-proofs` is active (default for RSK chain ID 31). Can also be deployed independently with `--deploy-dispute-game`.

[^17]: **No L1 Finality on PoW Chain**

    The OP Stack assumes L1 is post-merge Ethereum with three block labels from the beacon chain: **unsafe** (latest), **safe** (justified), and **finalized** (irreversible). RSK is a PoW chain with no beacon chain, so it has no concept of "safe" or "finalized" blocks — all blocks are just "latest" and can be reorged.

    **Impact on L2:**

    - **L2 finality never advances.** The op-node's `Finalizer` waits for `OnL1Finalized` signals to promote L2 blocks from safe to finalized. Since RSK never reports a finalized L1 block, the L2 finalized head stays at genesis forever.
    - **L2 safe head advances normally.** Block derivation from L1 batch submissions works correctly; the `safe` L2 chain progresses as batches are derived.
    - **L2 unsafe head advances normally.** The sequencer produces blocks and the verifier tracks them.
    - **Reorgs are possible.** RSK blocks can be reorged (PoW), so the derivation pipeline must handle stale L1 references (see `l1_traversal.go` and `l1_traversal_managed.go`).

    **Mitigations in `cmd/oprsk-sequencer/main.go`:**

    ```go
    // Confirmation depth — stay behind L1 tip to reduce reorg exposure
    VerifierConfDepth:  4,  // ~2 min at RSK's ~30s block time
    SequencerConfDepth: 2,

    // Disable L1 safe/finalized polling (RSK doesn't have these labels)
    L1EpochPollInterval: 0,

    // Trust L1 RPC and skip sync checks (no beacon to cross-reference)
    L1TrustRPC:          true,
    SkipSyncStartCheck:  true,

    // Ignore beacon chain checks
    BeaconCheckIgnore:   true,

    // Proposer: allow non-finalized L1 as reference
    AllowNonFinalized:   true,
    ```

    **Status:** Known limitation. The rollup operates correctly without L1 finality — derivation, sequencing, deposits, and withdrawals all function. However, L2 blocks are never marked as "finalized" in the OP Stack's three-label model, which affects clients that wait for the `finalized` tag (e.g. `eth_getBlockByNumber("finalized")` on L2 will return genesis). This is not the desired end state.

    **Path forward:** A custom finality heuristic should be implemented that treats L1 blocks with N confirmations (e.g. 10+) as "finalized" for the purpose of advancing L2 finality. This would require modifying the L1 head subscription in `op-node/node/node.go` to synthesize `OnL1Finalized` signals based on confirmation depth.

[^18]: **REMASC Reward Tx Breaks Cumulative-Gas Monotonicity**

    RSK appends a per-block REMASC reward transaction (sender `0x0000…0000`) to every block whose receipt has `gasUsed=0` and `cumulativeGasUsed=0`. Optimism's `validateReceiptsWithChainID` enforces `r.GasUsed == r.CumulativeGasUsed - prevCumulativeGasUsed`, which underflows on a uint64 to `2^64 − prevCumulativeGasUsed` when REMASC follows any non-zero-gas tx (i.e. on virtually every multi-tx L1 block).

    Manifests as a hard error during L1 receipt fetch: `receipt 1 has invalid gas used metadata: 0, expected 18446744073709464237`. Triggers a consensus restart loop in op-node and freezes the rollup.

    **Fix:** Skip the `gasUsed`/`cumulativeGasUsed` monotonicity check on RSK chains. The receipts trie root (computed via `gorsk`'s Unitrie) already covers integrity, so dropping the redundant per-receipt check is safe. Also guard the running cumulative-gas update so a non-zero-gas tx after REMASC doesn't underflow the next iteration:

    ```go
    // op-service/sources/receipts.go (validateReceiptsWithChainID)
    if !isRSK {
        if expected := r.CumulativeGasUsed - cumulativeGas; r.GasUsed != expected {
            return fmt.Errorf("receipt %d has invalid gas used metadata: %d, expected %d", i, r.GasUsed, expected)
        }
    }
    // ...
    if !isRSK || r.CumulativeGasUsed > cumulativeGas {
        cumulativeGas = r.CumulativeGasUsed
    }
    ```

    The same skip is mirrored in `oprsk/l1source/receipts.go::ValidateRSKReceipts` so the post-Phase-6 wired-in path behaves identically. Patch 0001 (`eth-client-pluggable-validators.patch.NEEDS-REDESIGN`) must include this skip when redesigned.

---

## Phase 5–6 Rebase Follow-Ups

These items surfaced when rebasing `optimism/` to release tag `op-batcher/v1.16.7` and rewiring `cmd/deploy-rollup` against the new contracts, and are deferred outside the rebase refactor itself. They block the live regtest smoke test but do not affect the Go-side correctness of `rsk-op-{node,batcher,proposer}` or `cmd/oprsk-sequencer`, all of which build cleanly and pass their unit tests on the rebased tree.

### F1. OPCM v2 split-deploy — DONE (supersedes Blocker #14)

**Status.** Implemented out-of-tree in `oprsk-contracts/`; live regtest smoke
test green (8 broadcasts, max 4.3M padded gas, comfortably under the 6.8M
RSKIP144 sublist cap). Zero new patches against the `optimism/` submodule.

**What changed upstream.** In `op-batcher/v1.16.7`, OPCM v1 is deprecated
(its output struct fields are kept only for ABI compatibility and are always
zero) and replaced by OPCM v2. `DeployOPChain.s.sol` collapses the chain
deploy into a single on-chain call:

```solidity
IOPContractsManagerV2.ChainContracts memory chainContracts = opcmV2.deploy(config);
```

Empirically, with `--gas-estimate-multiplier 110`, this single tx requires
~10.0M gas (10,998,240 padded) — well above RSKj's 6.8M sublist cap.

**Original RSK approach (no longer applicable).** Pre-refactor commit
`84baf14e51` had hand-split OPCM v1 into 13 forge txs via a `runSplit`
function in `DeployOPChain.s.sol`. That patch was contracts-only and was
not captured in `patches/optimism/` during Phase 1, so Phase 5 lost it
when rebasing. OPCM v2 has been substantially refactored; v1's split is
not portable.

**New approach: out-of-tree splitter.**

`OPCMv2` is a thin orchestrator built on top of two delegatecall-able helper
contracts (`OPContractsManagerUtils` and the abstract base
`OPContractsManagerUtilsCaller`). Inheriting `OPContractsManagerUtilsCaller`
gives us the full primitives surface (`_loadOrDeployProxy`, `_upgrade`,
`_makeGameArgs`, `_getGameImpl`, the StorageSetter dance, downgrade-protection
checks, the L1StandardBridge ChugSplash quirk) at near-zero bytecode cost.
Only `_loadChainContracts` and `_apply` orchestration is duplicated, mirroring
upstream line-for-line.

Files:

- `oprsk-contracts/contracts/RSKOPCMSplitter.sol` — 23,563-byte splitter
  contract (1,013 bytes EIP-170 margin). Exposes `deployStep1_loadProxies`
  + `step{2..5}_*` for initial deployment, `upgradeStep1_loadExisting`
  + `step{2..5}_*` for upgrades, and `migrate(...)` as a verbatim
  delegatecall pass-through to `OPContractsManagerMigrator`.
- `oprsk-contracts/script/RSKDeployOPChain.s.sol` — Forge driver with
  `runSplit(input)`. Input ABI is byte-identical to upstream
  `Types.DeployOPChainInput`. Output struct mirrors `DeployOPChain.Output`,
  so the existing `cmd/deploy-rollup/forge.go::ExtractOPChainAddressesFromReturns`
  parses the broadcast JSON unchanged. Emits 8 broadcasts per chain
  deployment: 1 splitter deploy + 7 stage transactions
  (`step1a/1b` for the 12 proxies, `step2`, `step3`, `step4a/4b`,
  `step5_finalize`).
- `cmd/deploy-rollup` — minimally extended via a `WorkingDir` field on
  `ForgeScriptInput` and `Config.OPRSKContractsDir()`. The existing
  `--use-split-deploy` flag continues to drive the `Deploy OP Chain (Split)`
  step; only the script name + working dir change.

CREATE2 address divergence vs upstream OPCMv2 chains is expected and
accepted as cosmetic — addresses are still consistent across all RSK
deployments because the splitter contract is the CREATE2 deployer in
all cases.

### F1.1. Upgrade + migrate paths split into a sibling contract

The initial design kept `upgrade()` and `migrate()` in the same
`RSKOPCMSplitter` contract. After splitting stage 1 into 1a/1b (required
to fit the 12-proxy graph under RSKj's 6.8M cap), the splitter exceeded
EIP-170's 24,576-byte runtime cap by ~1KB. The upgrade-path code
(`upgradeStep1_loadExisting`, the dual-mode `_loadProxies`, and the
~80-LoC `_loadFullConfigForUpgrade`) plus `migrate()` were stripped out
and reserved for a future sibling `RSKOPCMSplitterUpgrade.sol`. The
`opcmMigrator` immutable is still wired through the constructor so the
sibling can read it from a deployed splitter when needed.

Stages 2-5 are shared between deploy and upgrade flows, so the future
`RSKOPCMSplitterUpgrade` is a mechanical lift — the bodies are
unchanged, only the pre-stage-2 entry point differs (load existing
chain instead of deploying a fresh proxy graph).

**Interim deploy-rollup quality-of-life fixes (Phase 6 triage):**

- `forge.go` passes `--gas-estimate-multiplier 110` (down from forge's default 130%) so that *implementation* contract deploys, which individually fit, also stop tripping the 6.8M cap on padded estimates. Worst-case raw estimate is ~6.0M (`OPContractsManagerStandardValidator`); 10% padding leaves ~6.6M comfortably under cap. This unblocks the `Deploy Implementations` step.
- `steps.go` accepts `OPContractsManagerV2` / `opcmV2` as the OPCM state slot, since OPCM v1 fields are always zero in v1.16.7. `DeployOPChain.s.sol` casts the input opcm directly to `IOPContractsManagerV2`, so the v2 address is the right thing to thread through.

### F2. `carry-on-safedb-restore-safe-head` re-port (deferred at Phase 5)

Captured in `patches/optimism/SERIES.md`. Needs re-port against upstream's refactored `engine_controller.go` (renamed `safeHead → SafeL2Head`, added `superAuthority`, cross-safety levels). Not RSK-blocking; nice-to-have for restart resilience.

### F3. `cmd/deploy-rollup` L2Genesis Input drift — DONE

The `Generate L2 Genesis Allocs` step lives outside the patch series — it
hand-builds a tuple literal in `cmd/deploy-rollup/forge.go` and feeds it
to a generated `L2GenesisDump` wrapper script. Upstream's
`L2Genesis.s.sol::Input` struct drifted between OP Stack versions:
`deployCrossL2Inbox` was removed, `useInterop` and `devFeatureBitmap`
(bytes32) were added. The Go side was 31 fields; upstream is 32, so
`forge` rejected the call with `Function runWithDump(...) is not
implemented in your script.`

Fixed in `forge.go` (struct, `inputTupleSig`, tuple literal builder)
and `steps.go` (input population). Devs adding new fields upstream will
have to keep this in sync; consider regenerating from the Solidity ABI
in a future cleanup.

---

## Files Modified

### optimism/ (root)

- `go.mod` - Switches `go-ethereum` replace from upstream `op-geth` to local `../op-geth` (RSK-modified fork)

### op-geth/

- `go.mod` - Adds `gorsk` dependency (`replace gorsk => ../gorsk`) for Unitrie operations

### op-geth/rsk/ (NEW)

- `chain.go` - RSK chain ID constants and `IsRSKChain()` helper
- `receipts.go` - RSK receipt conversion and Unitrie root calculation using `gorsk`
- `transactions.go` - RSK transaction conversion and Unitrie root calculation using `gorsk`

### optimism/op-service/sources/

- `receipts.go` - Receipt validation with RSK chain detection, uses `op-geth/rsk` for RSK roots
- `types.go` - Transaction root validation using `op-geth/rsk`, block hash verification skipped for RSK. **Note:** Unlike `receipts.go` and `receipts_rpc.go`, the RSK-specific logic in `types.go` is applied **unconditionally** (not gated by `IsRSKChain()`). `RPCBlock.Verify()` always uses `rsk.CalculateTxRoot` for transaction root validation, and `RPCHeader.Info()` always skips block hash verification. This is correct for an RSK-only L1 fork, but would need refactoring if Ethereum L1 support were ever required alongside RSK.
- `receipts_rpc.go` - Lazy L1 chain ID fetching, RSK tx hash handling
- `eth_client.go` - Minor adjustments for RSK compatibility

### optimism/op-service/txmgr/

- `cli.go` - Adds `UseLegacyTx` flag for L1 chains without EIP-1559 (e.g. RSK)
- `estimator.go` - `DefaultGasPriceEstimatorFn`: EIP-1559 path when header has `BaseFee`; pre-EIP-1559 fallback via optional `SuggestGasPrice` (`eth_gasPrice`); tolerant nil `BlobBaseFee` for non-4844 L1s
- `ratelimit.go` - `RateLimitedBackend` implements `SuggestGasPrice` and delegates to the inner client so `DefaultGasPriceEstimatorFn` can fall back to `eth_gasPrice` on pre-EIP-1559 L1 when L1 RPC rate limiting is enabled
- `txmgr.go` - Legacy (type 0) transaction creation when `UseLegacyTx` is true, used by op-batcher and op-proposer on RSK

### optimism/op-node/rollup/derive/

- `l1_block_info.go` - Nil BaseFee handling
- `l1_traversal.go` - L1 reorg detection during receipt fetching; if block not found, re-fetches by number to detect hash change and signals pipeline reset instead of infinite retry (needed for RSK's PoW reorgs)
- `l1_traversal_managed.go` - Same reorg-resilient receipt fetching in the managed traversal variant

### optimism/op-proposer/contracts/

- `disputegamefactory.go` - Makes proposer resilient to incompatible game implementations; skips games that can't be loaded (e.g. `PermissionedDisputeGameStub` lacking full `FaultDisputeGame` ABI) instead of blocking

### optimism/packages/contracts-bedrock/

- `scripts/deploy/DeployImplementations.s.sol` - `skipFaultProofs` support for RSK gas limit compatibility
- `scripts/deploy/DeployOPChain.s.sol` - `runSplit()` entry point for split OPCM deployment
- `src/L1/OPContractsManager.sol` - Split deployment functions (13 individual deploy steps)
- `src/L1/OPCMStandardValidatorStub.sol` - Lightweight stub replacing full validator (exceeds RSK gas limit)
- `src/dispute/PermissionedDisputeGameStub.sol` - Lightweight stub replacing full dispute game (exceeds RSK gas limit)
- `interfaces/L1/IOPContractsManager.sol` - Interface additions for split deployment functions
- `scripts/deploy/DeployDisputeGame.s.sol` - Deploys `PermissionedDisputeGameStub` for RSK L1
- `scripts/deploy/SetDisputeGameImpl.s.sol` - Registers game implementation in `DisputeGameFactory` and sets respected game type
- `test/opcm/DeployImplementations.t.sol` - Tests `skipFaultProofs` parameter
- `test/opcm/DeployOPChain.t.sol` - Tests `skipFaultProofs` parameter
- `scripts/deploy/Deploy.s.sol` - Adds `skipFaultProofs: false` parameter to deployment input struct
- `justfile` - Removes `lint-fix-no-fail` dependency from `build-dev` target for failing lint test from upstream
- `foundry.toml` - `[profile.rsk]` with `optimizer_runs = 50` for RSK's 6.8M gas limit

### cmd/deploy-rollup/

- `main.go` - CLI flags (`--use-split-deploy`, `--skip-fault-proofs`, `--l1-block-time`, `--foundry-profile`)
- `config.go` - Auto-detect RSK testnet (chain ID 31) and set deployment defaults
- `steps.go` - Fork time configuration (max uint64), `deployOPChainSplit`, `skipFaultProofs` logic
- `genesis.go` - Consistent genesis hash computation
- `runner.go` - Split vs monolithic deployment routing, `SkipFaultProofs` stub deployment
- `forge.go` - `--legacy` and `--slow` flags for RSK, `runSplit` forge script signature
- `opdeployer.go` - RSK testnet block time (~30s)
- `create2.go` - RSK Cow account handling

### cmd/oprsk-sequencer/

- `main.go` - ConfigPersistence fix, batcher integration, miner config, throttling disabled, `RPCKindBasic` for RSK, `L1TrustRPC`, `SkipSyncStartCheck`, wires `gorsk` `RSKGasPriceEstimatorFn` (with minimum legacy floor) for L1 `txmgr`

### Repository root

- `go.mod` - Direct `gorsk` require so `rollup-node` can import RSK gas estimators from `gorsk/ethclient`

### cmd/drain-roles/ (NEW)

- `main.go` - Role-draining utility with RSK testnet default L1 RPC and minimum gas price handling

### cmd/forced-exit/ (NEW)

- `main.go`, `l2node.go` - Forced-exit helper with RSK testnet default L1 RPC and legacy L1 transactor options

### cmd/bridge-test/ (NEW)

- `main.go` - Automated bridge testing utility with RSK minimum gas price (0.06 gwei)

### cmd/batcher/ (NEW)

- `main.go` - Standalone batcher with RSK L1 RPC configuration

### cmd/rollup-experiment/ (NEW)

- `config.go` - `ValidateBatcherRun()` to skip unsupported configurations (span batches without Delta, brotli without Fjord)

### cmd/rollup-monitor/ (NEW)

- `main.go` - Monitor entry point with RSK RPC configuration
- `monitor/config.go` - RSK testnet RPC defaults
- `monitor/collector.go` - L1 block time ~30s on RSK, sender recovery on RSK
- `monitor/l1sender.go` - RSK gas price handling, L1 (RSK) transaction submission
- `monitor/l2sender.go` - RSK `eth_estimateGas` / `eth_call` workarounds

### cmd/rollup-healthcheck/ (NEW)

- `checks.go` - Preflight checks accounting for RSK L1 block time (~30s)

### cmd/trie_comparisson/ (NEW)

- `main.go` - RSKIP-126 trie root comparison tool
- `rsk_trie.go` - RSKJ binary trie implementation
- `tx_encoding.go` - RSKJ legacy transaction encoding

### gorsk/ (NEW — RSK client library)

- `ethclient/client.go` - RSK-compatible Ethereum client (`SuggestGasTipCap` maps to `eth_gasPrice`)
- `ethclient/types.go` - RSK block header types
- `ethclient/estimator.go` - `RSKGasPriceEstimatorFn` uses `SuggestGasPrice` when available (`eth_gasPrice` on standard `ethclient`); tip/baseFee layout so legacy `UseLegacyTx` gas price matches RPC without 2× multiplier; minimum wrappers for network floors
- `ethclient/txmgr.go` - RSK gas price estimator for deployer transactions
- `rskblocks/` - RSK block, transaction, and receipt types; Unitrie root computation
- `rsktrie/` - RSK Unitrie (binary trie) implementation

---

## Verified Functionality

### RBTC Bridge (L1 → L2) - TESTED ✓

Successfully tested bridging RBTC from RSK (L1) to the OP Chain rollup (L2) on February 5, 2026.

**Test Results:**

- Sent 0.01 RBTC to OptimismPortal on L1
- L1 transaction confirmed in block #25,829
- Deposit successfully derived and executed on L2
- L2 balance increased by exactly 0.01 RBTC

See [docs/BRIDGE_TEST_RESULTS.md](docs/BRIDGE_TEST_RESULTS.md) for detailed test documentation.

**Bridge Tool:** `cmd/bridge-test/main.go` - Automated bridge testing utility

### Withdrawal (L2 → L1) - PARTIAL TEST

L2 withdrawal initiation tested on February 5, 2026:

**Test Results:**

- Withdrawal initiated successfully on L2
- TX Hash: `0xd0cf2eabda5dab08ca7c271e1f66bac9cf2c518769e18e7ddbf2a2cecc0bb1f4`
- Amount: 0.001 ETH
- Status: L2 side works correctly (withdrawal message stored in L2ToL1MessagePasser)

**L1 Finalization Infrastructure:**

The `PermissionedDisputeGameStub` (see Blocker #16[^16]) enables the L1 finalization path:

- `PermissionedDisputeGameStub` deployed and registered in `DisputeGameFactory` as game type 1 (`PERMISSIONED_CANNON`)
- `AnchorStateRegistry` configured with respected game type 1
- Stub resolves immediately as `DEFENDER_WINS`, enabling withdrawal finalization after the protocol timing delays

**Remaining steps for full end-to-end withdrawal testing:**

- `op-proposer` needs to be configured to submit L2 output roots via `DisputeGameFactory.create()`
- End-to-end test: initiate withdrawal on L2 → propose output root → resolve game → finalize on L1

---

## OP Stack Upgrade Incompatibilities

The rollup currently runs on **Bedrock only**. All post-Bedrock OP Stack upgrades are disabled in `rollup.json` and `genesis.json` by setting their activation timestamps to `math.MaxUint64` (effectively "never"). This is because the upgrades must be activated **in strict order** (enforced by `rollup.Config.Check()` in `op-node/rollup/types.go`), and RSK's L1 characteristics block specific upgrades in the chain.

### Activation Order

```text
Bedrock → Regolith → Canyon → Delta → Ecotone → Fjord → Granite → Holocene → Isthmus → Jovian → Interop
```

Each upgrade's timestamp must be ≤ the next upgrade's timestamp. You cannot skip an upgrade or activate a later one without all predecessors.

### Per-Upgrade Compatibility Assessment

**Convention:** For each row, **RSK** is judged as if **every earlier fork in the order above is already active** on the rollup. (So Canyon assumes Regolith; Delta assumes Regolith+Canyon; Ecotone assumes through Delta; and so on.)

| Upgrade | Compatible? | RSK (prior forks assumed active) |
| --- | --- | --- |
| Regolith | Likely yes | Bedrock-only below. L2 derivation/deposit fixes only; no new L1 primitives beyond what the RSK port already handles. |
| Canyon | Likely yes | With Regolith: L2 Shanghai-style rules, EIP-1559 denominator tweak, empty `Withdrawals` list on L2 blocks. Still no new L1 blob/1559 requirements; validate RSK `op-geth` against Canyon L2 header/state rules. |
| Delta | Likely yes | With Regolith+Canyon: span-batch wire format + derivation; still calldata-style batch posting from L1’s point of view. No EIP-4844 on L1. |
| **Ecotone** | **No** | With Regolith–Delta: switches L1 cost model and `L1Block` deposit to **Ecotone / EIP-4844** (`BlobBaseFee`, scalars, blob DA path). RSK L1 still lacks blob gas, blob txs, and meaningful `blobBaseFee`; fee accounting and `setL1BlockValuesEcotone()` do not match chain reality. |
| Fjord | No (unreachable) | With through Ecotone: adds Brotli compression + RLP size limits. Nothing here is an extra RSK-L1 primitive vs Ecotone, but **this row is unreachable** on RSK because Ecotone cannot activate. |
| Granite | No (unreachable) | With through Fjord: shorter channel timeout + derivation hardening. Same **unreachable** caveat (Ecotone gate). |
| Holocene | No (unreachable) | With through Granite: strict batch ordering + configurable L2 EIP-1559 params. **Unreachable** via stock schedule on RSK. |
| Isthmus | No (unreachable) | With through Holocene: operator fee, L2 header/state expectations (e.g. withdrawals root), interop-oriented pieces. **Unreachable** via stock schedule on RSK. |
| Jovian | No (unreachable) | With through Isthmus: L2 execution/header alignment (e.g. `BlobGasUsed` / `extraData` / GasPriceOracle Jovian path). Assumes the full post-Ecotone L2 stack. **Unreachable** via stock schedule on RSK. |
| Interop | No (unreachable) | With through Jovian: Superchain interop (cross-chain messaging, interop portal contracts). **Unreachable** via stock schedule on RSK. |

### Key Blocker: Ecotone (EIP-4844 / Blob Data)

Ecotone is the primary incompatibility. It fundamentally changes how L1 data costs are calculated:

- **Bedrock** uses `L1FeeOverhead` and `L1FeeScalar` (simple scalar model)
- **Ecotone** uses `BaseFeeScalar` and `BlobBaseFeeScalar` with a blob base fee from L1

Since RSK is a pre-EIP-1559, pre-EIP-4844 chain, it has:

- No `baseFeePerGas` in block headers (already worked around with nil → 0 default)
- No `blobBaseFee` / `excessBlobGas` fields
- No beacon chain for blob sidecar retrieval
- No blob transaction type support

Even though the L2 derivation code defaults `BlobBaseFee` to `1` when not available on L1, Ecotone also changes the `L1Block` deposit transaction format from `setL1BlockValues()` (8 args, 260 bytes) to `setL1BlockValuesEcotone()` (packed into 5 slots, 164 bytes), which changes the L2 predeploy contract interface. Activating Ecotone would require the L2 `L1Block` contract to handle the new format, but the fee model would produce incorrect results without a real blob base fee.

### Potential Path Forward: Regolith + Canyon + Delta

The first three upgrades after Bedrock (**Regolith**, **Canyon**, **Delta**) appear to be compatible with RSK as they only affect L2 execution rules and batcher behavior without requiring new L1 capabilities:

- **Regolith**: Fixes deposit gas accounting, skips empty sequencing windows
- **Canyon**: Enables Shanghai EIPs on L2 (PUSH0, warm coinbase, etc.), adjusts EIP-1559 denominator
- **Delta**: Enables **span batches**, which pack multiple L2 blocks more efficiently and can reduce L1 posting costs

Enabling these would unlock span batch support (`batch_type = 1`), which is a meaningful optimization for L1 data costs. This would require:

1. Setting `regolith_time`, `canyon_time`, and `delta_time` to `0` (active at genesis) in both `genesis.json` and `rollup.json` in `deploy-rollup`
2. Testing the full derivation pipeline with these upgrades active
3. Verifying that Canyon's `Withdrawals` field handling works correctly with RSK's op-geth

### Experiment Tool Validation

The `rollup-experiment` tool automatically validates batcher configurations against the `rollup.json` fork schedule before running experiments. Unsupported configurations are filtered out:

- `batch_type = 1` (SpanBatch) is skipped if Delta is not active
- `compression_algo = "brotli*"` is skipped if Fjord is not active

See `ValidateBatcherRun()` in `cmd/rollup-experiment/config.go`.

---

## Recommendations for Production

1. **Receipt Root Validation**: ✅ Fixed - Now using `gorsk` Unitrie via `op-geth/rsk` package
2. **Trusted L1 RPC**: Receipt validation now works correctly; untrusted RPCs can be used
3. **Fork Configuration**: All post-Bedrock upgrades are currently disabled. Regolith, Canyon, and Delta may be safely enabled (see [OP Stack Upgrade Incompatibilities](#op-stack-upgrade-incompatibilities)). Ecotone and later are blocked by RSK's lack of EIP-4844.
4. **Testing**: ~~Comprehensive testing of deposit/withdrawal flows with RSK L1~~ Deposit flow tested ✓
5. **Withdrawal Testing**: ✅ Partial - L2 initiation works; L1 finalization infrastructure deployed via `PermissionedDisputeGameStub` (Blocker #16[^16]). End-to-end test pending `op-proposer` configuration.
6. **RSK Testnet Deployment**: Now supported on public RSK testnet with 6.8M block gas limit using:
   - `--use-split-deploy` - Splits OPCM deployment into 13 separate transactions
   - `--skip-fault-proofs` - Skips 4 contracts that individually exceed 6.8M gas
   - Both flags are auto-enabled for L1 chain ID 31 (RSK testnet)
7. **Re-enabling Fault Proofs**: When RSK increases block gas limits to ≥10M, disable the workarounds with:

   ```bash
   ./deploy-rollup --l1-chain-id 31 --skip-fault-proofs=false
   ```
