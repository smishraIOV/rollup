# RSK L1 Compatibility Blockers

This document lists the blockers encountered when adapting the OP Stack to use RSK as the L1 chain.

## Summary

| # | Blocker | Severity | Status | Location |
|---|---------|----------|--------|----------|
| 1 | Receipt root validation fails | Critical | Workaround[^1] | `op-service/sources/receipts.go` |
| 2 | Transaction hash mismatch | Critical | Fixed[^2] | `op-service/sources/receipts_rpc.go` |
| 3 | Nil BaseFee panic | Critical | Fixed[^3] | `op-node/rollup/derive/l1_block_info.go` |
| 4 | Receipt field validation | High | Fixed[^4] | `op-service/sources/receipts.go` |
| 5 | Fork time configuration | High | Fixed[^5] | `cmd/deploy-rollup/steps.go` |
| 6 | Genesis hash mismatch | High | Fixed[^6] | `cmd/deploy-rollup/genesis.go` |
| 7 | Sequencer nil pointer panic | Medium | Fixed[^7] | `cmd/rollup-node/main.go` |
| 8 | L1 chain detection | Low | Fixed[^8] | `op-service/sources/receipts_rpc.go` |
| 9 | Batcher throttling unsupported | Medium | Fixed[^9] | `cmd/rollup-node/main.go` |
| 10 | Miner recommit interval | Medium | Fixed[^10] | `cmd/rollup-node/main.go` |
| 11 | eth_getBlockReceipts unsupported | Low | Workaround[^11] | op-node fallback |
| 12 | SuggestGasPrice interface change | Low | Fixed[^12] | `gorsk/ethclient/*.go` |

---

## Footnotes

[^1]: **Receipt Root Validation Fails**

    RSK uses a custom binary trie implementation (Unitrie) for computing receipt roots, which differs from Ethereum's Modified Merkle Patricia Trie. The `gorsk` library provides RSK-compatible trie operations, but integrating it proved complex.

    **Root Cause:** RSK's receipt trie uses different RLP encoding and trie structure:
    - Receipts use explicit `PostState`/`Status` fields with specific encoding rules
    - Gas values encoded as variable-length integers
    - Binary trie vs MPT

    **Current Workaround:** Receipt root validation is skipped for RSK chains (chain ID 30, 31, 33). This is acceptable for trusted L1 RPCs but should be properly fixed for production.

    ```go
    // In validateReceiptsWithChainID
    if sources.IsRSKChain(chainID) {
        return block.ReceiptHash(), nil // Skip validation for RSK
    }
    ```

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

    **Workaround:** The op-node automatically falls back to `eth_getTransactionReceipt` (batched) when `eth_getBlockReceipts` is unavailable. This is logged as a warning but doesn't affect functionality:

    ```
    WARN failed to use selected RPC method for receipt fetching, 
         temporarily falling back to alternatives
         failed_method=eth_getBlockReceipts
         fallback=eth_getTransactionReceipt (batched)
    ```

[^12]: **SuggestGasPrice Interface Change**

    The `txmgr.ETHBackend` interface uses `SuggestGasTipCap` instead of `SuggestGasPrice`.

    **Root Cause:** The Optimism monorepo's `txmgr.ETHBackend` interface was updated for EIP-1559 compatibility. The `gorsk` code was using the old `SuggestGasPrice` method which no longer exists on the interface.

    **Fix:** Update `gorsk/ethclient/estimator.go` and `gorsk/ethclient/txmgr.go` to use `SuggestGasTipCap`:

    ```go
    // SuggestGasTipCap maps to eth_gasPrice for RSK clients
    gasPrice, err := backend.SuggestGasTipCap(ctx)
    ```

---

## Files Modified

### optimism/op-service/sources/
- `receipts.go` - Receipt validation with RSK chain detection
- `receipts_rpc.go` - Lazy L1 chain ID fetching, RSK tx hash handling
- `eth_client.go` - Minor adjustments for RSK compatibility

### optimism/op-node/rollup/derive/
- `l1_block_info.go` - Nil BaseFee handling

### cmd/deploy-rollup/
- `steps.go` - Fork time configuration (max uint64)
- `genesis.go` - Consistent genesis hash computation

### cmd/rollup-node/
- `main.go` - ConfigPersistence fix, batcher integration, miner config, throttling disabled

### gorsk/ethclient/
- `estimator.go` - Use SuggestGasTipCap for RSK gas estimation
- `txmgr.go` - Use SuggestGasTipCap for deployer gas estimation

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

---

## Recommendations for Production

1. **Receipt Root Validation**: Implement proper RSK trie validation using `gorsk` instead of skipping
2. **Trusted L1 RPC**: Until receipt validation is fixed, only use trusted L1 RPC endpoints
3. **Fork Configuration**: Monitor for any issues with disabled forks; may need adjustment for specific features
4. **Testing**: ~~Comprehensive testing of deposit/withdrawal flows with RSK L1~~ Deposit flow tested ✓
5. **Withdrawal Testing**: Test withdrawal flow (L2 → L1) with RSK L1
