# Bridge dapp — agent requirements pack

Minimal context for building a **React wallet/dapp** + **backend** that bridges **RBTC** and **ERC-20** **L1 ↔ L2** on this OP Stack rollup (RSK regtest POC).

**Stack assumption:** OP Stack **fault proofs** + **OptimismPortal2** + **PermissionedDisputeGame**.

**Architecture assumption:**

- **Backend** builds proofs, checks readiness, encodes L1 calldata (no proof math in the browser).
- **User wallet** signs **all** txs and **pays gas** on both chains (deposits, L2 initiate, L1 prove / resolve / finalize).
- **Optional later:** backend **relayer** mode to submit L1 steps for users ([10-backend-api.md](./10-backend-api.md#optional-relayer-mode)).

## What you need (summary)

| Requirement | Who | Purpose |
|-------------|-----|---------|
| **L1 RPC** | Browser + backend | User txs; backend `eth_call` / receipts |
| **L2 RPC** | Browser + backend | Initiate withdraw; backend `eth_getProof` |
| **op-node RPC** | Backend | `optimism_syncStatus` readiness |
| **Contract ABIs** | Browser + backend | Encode txs, parse events |
| **Deployment addresses** | Config | `l1.json` + L2 predeploys + tokens |
| **User wallet (L1 + L2)** | Browser | **All** bridge + withdrawal txs |
| **Proof math** | Backend only | Port `withdraw-l1` / `op-node/withdrawals` |

**Not in browser:** `eth_getProof`, proof bundle construction.

## Document map

| File | Contents |
|------|----------|
| [00-prerequisites.md](./00-prerequisites.md) | Infra, RPC quirks, wallet + backend |
| [01-networks-and-addresses.md](./01-networks-and-addresses.md) | Chain IDs, RPC URLs, contract table |
| [02-flows-overview.md](./02-flows-overview.md) | Four bridge directions + state machine |
| [03-l1-to-l2-deposits.md](./03-l1-to-l2-deposits.md) | RBTC + ERC-20 deposit txs (browser) |
| [04-l2-to-l1-withdrawals.md](./04-l2-to-l1-withdrawals.md) | Initiate on L2 (browser) + readiness |
| [05-l1-prove-and-finalize.md](./05-l1-prove-and-finalize.md) | L1 steps (user signs; backend prepares) |
| [06-proof-math.md](./06-proof-math.md) | Hashes, `getProof`, gas limits (backend) |
| [07-abis-and-artifacts.md](./07-abis-and-artifacts.md) | ABI paths, function/event checklist |
| [08-ui-and-polling.md](./08-ui-and-polling.md) | React UX, L1 chain switch, step confirmations |
| [09-reference-code.md](./09-reference-code.md) | Go tools to wrap |
| [**10-backend-api.md**](./10-backend-api.md) | **HTTP API (prepare tx → user signs → confirm)** |
| [deployment-example.json](./deployment-example.json) | Example addresses |

## Verified flows (regtest)

See `shree-notes.md` — same on-chain steps; manual runs use the user’s key for every L1 tx (`withdraw-l1 --key`).

## First implementation slice (recommended)

1. **Backend:** readiness + `GET /withdrawals/{id}/tx/{step}` encoders ([10-backend-api.md](./10-backend-api.md)).
2. **Frontend:** wallet connect (L1 + L2), L1→L2 RBTC deposit.
3. **Frontend:** L2→L1 — `bridgeETHTo` → register job → **wallet signs each L1 step** (prove, resolve, finalize).
4. **Frontend:** ERC-20 deposit/withdraw same pattern.
