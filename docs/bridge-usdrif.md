# Bridging USDRIF to L2

This doc spells out contract addresses and sample calls to bridge the USDRIF ERC-20 from L1 to your OP Stack L2 rollup. Addresses are taken from your **workdir** (the directory that contains `l1.json`, `rollup.json`, etc., e.g. the one you use with rollup-stats / rollup-tui).

## Address reference

| What | Source | Example / note |
|------|--------|-----------------|
| **L1 Standard Bridge** | Workdir `l1.json` → `L1StandardBridgeProxy` | Run `./scripts/bridge-usdrif-addresses.sh <workdir>` or read `l1.json` |
| **L1 USDRIF** | Your L1 deployment | Set `L1_USDRIF`; not in this repo |
| **L2 USDRIF** | Created once on L2 via factory (see Step 1) | Deterministic from (L1 token, name, symbol, decimals) |
| **L2 OptimismMintableERC20Factory** | OP Stack L2 predeploy | `0x4200000000000000000000000000000000000012` |
| **L2 Standard Bridge** | OP Stack L2 predeploy | `0x4200000000000000000000000000000000000010` |

## Step 1: Create L2 USDRIF token (one-time)

On **L2**, call the OptimismMintableERC20Factory predeploy:

- **Contract:** `0x4200000000000000000000000000000000000012` (OptimismMintableERC20Factory)
- **Method:** `createOptimismMintableERC20(address l1Token, string name, string symbol)`  
  Or, if USDRIF is not 18 decimals:  
  `createOptimismMintableERC20WithDecimals(l1Token, name, symbol, decimals)`.

Example with [cast](https://book.getfoundry.sh/cast/) (replace `<L1_USDRIF>`, `<L2_RPC>`):

```bash
# 18 decimals (default)
cast send 0x4200000000000000000000000000000000000012 \
  "createOptimismMintableERC20(address,string,string)" \
  "<L1_USDRIF>" "USDRIF" "USDRIF" \
  --rpc-url <L2_RPC> --private-key <KEY>

# Or with 6 decimals (e.g. USD-like)
cast send 0x4200000000000000000000000000000000000012 \
  "createOptimismMintableERC20WithDecimals(address,string,string,uint8)" \
  "<L1_USDRIF>" "USDRIF" "USDRIF" 6 \
  --rpc-url <L2_RPC> --private-key <KEY>
```

The L2 token address is deterministic (CREATE2 salt from `l1Token`, `name`, `symbol`, `decimals`). You can compute it off-chain or read it from the `OptimismMintableERC20Created` event.

## Step 2: Approve L1 Standard Bridge

On **L1**, approve the L1 Standard Bridge to spend USDRIF. Use the bridge address from your workdir `l1.json` → `L1StandardBridgeProxy`.

```bash
# Set from workdir/l1.json key L1StandardBridgeProxy
L1_BRIDGE="0x..."   # or use: L1_BRIDGE=$(jq -r '.L1StandardBridgeProxy' <workdir>/l1.json)
L1_USDRIF="0x..."   # your L1 USDRIF contract
AMOUNT="1000000"    # amount in token base units (e.g. 6 decimals => 1 USDRIF = 1000000)

cast send "$L1_USDRIF" "approve(address,uint256)" "$L1_BRIDGE" "$AMOUNT" \
  --rpc-url <L1_RPC> --private-key <KEY>
```

## Step 3: Deposit USDRIF (L1 → L2)

On **L1**, call the L1 Standard Bridge:

- **Contract:** `L1StandardBridgeProxy` (from `l1.json`)
- **Method:** `depositERC20To(address l1Token, address l2Token, address to, uint256 amount, uint32 minGasLimit, bytes extraData)`

```bash
L1_BRIDGE="0x..."   # from l1.json L1StandardBridgeProxy
L1_USDRIF="0x..."   # L1 USDRIF address
L2_USDRIF="0x..."   # L2 USDRIF address (from Step 1)
TO="0x..."          # recipient on L2
AMOUNT="1000000"    # base units
MIN_GAS_LIMIT=200000

cast send "$L1_BRIDGE" \
  "depositERC20To(address,address,address,uint256,uint32,bytes)" \
  "$L1_USDRIF" "$L2_USDRIF" "$TO" "$AMOUNT" $MIN_GAS_LIMIT 0x \
  --rpc-url <L1_RPC> --private-key <KEY>
```

After the sequencer processes the deposit, the recipient will see the USDRIF balance on L2 (minted by the L2 Standard Bridge).

## Withdraw USDRIF (L2 → L1)

1. On **L2**, initiate withdrawal via the L2 Standard Bridge (`0x4200000000000000000000000000000000000010`) for the L2 USDRIF token (amount + L1 recipient).
2. After the challenge period, on **L1** call **L1 Standard Bridge**  
   `finalizeERC20Withdrawal(l1Token, l2Token, from, to, amount, extraData)`  
   to release tokens to `to` on L1.

## Helper script

From the repo root, run:

```bash
./scripts/bridge-usdrif-addresses.sh <workdir>
```

This prints `L1StandardBridgeProxy` from `<workdir>/l1.json` and example variable assignments for use with the commands above.

## Troubleshooting

### "Address: call to non-contract" when calling `depositERC20To`

This revert means something in the path has **no contract code**: either (1) the L1 Standard Bridge (the `to` of the tx), or (2) the L1 token when the bridge calls it for `transferFrom`. Check both on the **exact L1 RPC** you use.

**1. Verify the L1 Standard Bridge exists on your L1:**

```bash
# Use the bridge address from your workdir l1.json and your L1 RPC
L1_BRIDGE="0x365BE2ecD78aa2f58eB596F8F4Ef35dC6a5EF8Ff"   # e.g. from 31_05_02_2026_93113/l1.json
cast code $L1_BRIDGE --rpc-url https://public-node.testnet.rsk.co
```

- If the output is `0x` (empty), the **bridge is not deployed** at that address on that chain. Your workdir’s `l1.json` may be for a different L1 or a deployment that never ran on this RPC. Use a workdir whose L1 contracts were deployed to the same chain as your `--rpc-url`, or deploy the rollup (L1 contracts) to that chain first.

**2. Verify the L1 USDRIF token exists on your L1:**

```bash
cast code <L1_USDRIF> --rpc-url <L1_RPC>
```

- If the output is `0x`, there is **no contract** at the L1 USDRIF address. Deploy USDRIF on that L1 or use the correct token address for that chain.

**Also confirm:**

- L1 Standard Bridge address comes from the **same deployment** as the chain you’re calling (same workdir, same network).
- The L1 token is standard ERC-20 and you have called `approve(L1_BRIDGE, amount)` before `depositERC20To`.
