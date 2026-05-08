# bridge-test

End-to-end bridge demo for the OP Stack on RSK. Three modes:

- **`deposit`** (default) — sends RBTC from L1 to the OptimismPortal,
  watches op-node derive the deposit and op-geth credit the L2 balance.
- **`withdraw`** — initiates an L2→L1 withdrawal, waits for the proposer
  to post a covering dispute game, builds the proof, calls
  `proveWithdrawalTransaction`, waits for finalization preconditions, and
  calls `finalizeWithdrawalTransaction`. Each step prints what it's doing
  and surfaces revert reasons.
- **`roundtrip`** — `deposit` followed by `withdraw` with the same amount.

Designed for demos: linear stdout, no TUI, every long-running phase prints
progress so an operator can tell whether something is making progress or
genuinely stuck.

## Flags

| Flag | Env | Default | Description |
|---|---|---|---|
| `--mode` | `BRIDGE_TEST_MODE` | `deposit` | `deposit` \| `withdraw` \| `roundtrip` |
| `--l1-rpc` | `BRIDGE_TEST_L1_RPC` | `http://127.0.0.1:4444` | L1 RPC URL |
| `--l2-rpc` | `BRIDGE_TEST_L2_RPC` | `http://127.0.0.1:8545` | L2 (op-geth) RPC URL |
| `--portal` | `BRIDGE_TEST_PORTAL` | — | OptimismPortalProxy address on L1 |
| `--dgf` | `BRIDGE_TEST_DGF` | — | DisputeGameFactoryProxy address on L1 (required for `withdraw` / `roundtrip`) |
| `--private-key` | `BRIDGE_TEST_PRIVATE_KEY` | Anvil acct #0 key | Sender private key (with or without `0x` prefix) |
| `--amount` | `BRIDGE_TEST_AMOUNT` | `10000000000000000` | Bridge amount in wei |

Defaults bind to `127.0.0.1` explicitly so macOS doesn't resolve `localhost`
to IPv6 first and intercept traffic via the batcher's IPv6 listener.

## Withdrawal flow notes

The `withdraw` mode does **not** call `resolveClaim` / `resolve` itself —
that work is handled by [`oprsk-challenger`](../oprsk-challenger), which
sweeps the DGF on a configurable interval (default 25s) and resolves
expired games + claims back the bonded WETH. Run `oprsk-challenger`
alongside the proposer or the `[5/6]` step will hang indefinitely waiting
for game resolution that never happens.

Both `prove` and `finalize` use a fixed `gasLimit=500_000` and
`gasPrice=0.5 gwei` because RSK's `eth_estimateGas` reverts on the
portal's complex calls even when the on-chain execution would succeed.

## Example: `--mode=roundtrip`

```text
$ go run ./cmd/bridge-test/... \
    --mode=roundtrip \
    --l1-rpc=http://127.0.0.1:4444 \
    --l2-rpc=http://127.0.0.1:8545 \
    --portal=0x8EdecECD5Cb2951DDCa9Cd79199beFDB360cd568 \
    --dgf=0xa1569eA837B0EA4981Bedad04a877A920a2C0037 \
    --private-key=0c06818f82e04c564290b32ab86b25676731fc34e9a546108bf109194c8e3aae \
    --amount=20

Mode:           roundtrip
Sender:         0x7986b3DF570230288501EEa3D890bd66948C9B79
L1 RPC:         http://127.0.0.1:4444  (chain 33)
L2 RPC:         http://127.0.0.1:8545  (chain 200233)
Portal:         0x8EdecECD5Cb2951DDCa9Cd79199beFDB360cd568
DGF:            0xa1569eA837B0EA4981Bedad04a877A920a2C0037
L1 balance:     999999998997999642710535999960 wei (999999998997.9996 RBTC)
L2 balance:     251999999867445505168 wei (252.0000 RBTC)

=== DEPOSIT ===
Sending 20 wei to portal 0x8EdecECD5Cb2951DDCa9Cd79199beFDB360cd568
L1 tx: 0x34f14fb5907ed068a7e478e535678daaf8dc49569a345f2840e4a5a42ee74fcf
L1 mined at block 9070, gas 122627
Waiting for L2 to credit deposit (5s ticks, 5min budget)...
  check 1: L2 balance unchanged
  check 2: L2 balance unchanged

Deposit credited: +20 wei (L2 balance now 251999999867445505188 wei)

=== DEPOSIT COMPLETE — proceeding to withdrawal ===

=== WITHDRAW ===

[1/6] initiating withdrawal of 20 wei on L2...
    L2 tx hash: 0xa95743c1169be16edd64f8c991703b46f36203be96e7144730c4004470ebf2b3
    L2 tx mined at block 80791 (gas 57724)

[2/6] waiting for a dispute game covering L2 #80791...
    waiting: latest game claims L2 #80728, need L2 #80791
    waiting: latest game claims L2 #80728, need L2 #80791
    [...26 polls @5s each as the proposer catches up...]
    waiting: latest game claims L2 #80728, need L2 #80791
    found game covering L2 #80791 (game claims up to L2 #80800)

[3/6] building withdrawal proof...
    output index = 200, withdrawal-proof nodes = 3

[4/6] sending proveWithdrawalTransaction on L1...
    L1 tx hash: 0x8c84677bea43005826ab78007194f5e4b03173a11d8fd1f9714dffd9907db257
    proved at L1 #9110 (gas 243215)

[5/6] waiting for finalization preconditions (withdrawalHash=0x1af5e46535537fb9fc71b459c6613161c895b28e2a84e6b9788c51046bb64391)...
    attempt 1: VM Exception while processing transaction: transaction reverted
    attempt 2: VM Exception while processing transaction: transaction reverted
    [...39 more poll attempts @10s each while maxClockDuration + delays elapse...]
    attempt 41: VM Exception while processing transaction: transaction reverted
    withdrawal is now finalizable

[6/6] sending finalizeWithdrawalTransaction on L1...
    L1 tx hash: 0x4f6f322f7187557932c26fd667c71a316c14c3382c2a9fe2de6908047f836549
    finalized at L1 #9214 (gas 126491), L1 balance delta: -63245499999980 wei

=== WITHDRAW SUCCESS ===
```

### What you see and why it takes that long

- **Step 2 polling** (~26 × 5 s ≈ 2 min in the example): the proposer
  posts games on its `proposal_interval` (default 2 min). The withdrawal
  L2 block has to land inside the next game's claim range before the
  proof can be built.
- **Step 5 polling** (~41 × 10 s ≈ 7 min in the example): the portal's
  `checkWithdrawal` reverts until **all three** preconditions are met:
  `proofMaturityDelay` (60 s after `proveWithdrawalTransaction`), game
  resolved by oprsk-challenger after `maxClockDuration` (300 s on RSK
  testnet), and `disputeGameFinalityDelay` (60 s after game resolution).
  The reverts during this phase are expected — they're the on-chain way
  of saying "not ready yet". The output prints them so you can see
  forward progress isn't stalled.
- **Negative L1 balance delta** (`-63245499999980 wei` ≈ 0.0000632 RBTC):
  the L1 balance went down because finalize gas (`126491 × 500 Mwei =
  63245500000000 wei`) exceeds the bridged value (`20 wei`). For larger
  bridge amounts the delta will be positive (received funds minus gas).

End-to-end the demo took roughly **9 minutes** from `initiateWithdrawal`
to `WITHDRAW SUCCESS`. The lower bound on RSK testnet with the configured
delays is around **6–7 minutes**; longer in practice because of poll
granularity and the proposer's interval.
