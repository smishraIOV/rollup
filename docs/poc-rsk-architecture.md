# PoC architecture — OP Stack rollup on RSK

## Runtime architecture

How the PoC runs: RSK as L1, Bedrock-style L2 with unified `rollup-node`, calldata DA.

```mermaid
flowchart TB
  subgraph users["Users"]
    UA[L2 dApps / wallets]
    UB[Bridge users]
  end

  subgraph l2["L2 rollup"]
    subgraph rollupnode["rollup-node process"]
      OPNODE[op-node]
      OPGETH[op-geth]
      OPNODE <-->|Engine API JWT| OPGETH
    end
    BATCHER[op-batcher]
    PROPOSER[op-proposer]
  end

  subgraph rsk["RSK L1"]
    RSKRPC[RSK JSON-RPC]
    subgraph contracts["OP Stack contracts"]
      INBOX[BatchInbox address DA]
      SYSCFG[SystemConfig]
      PORTAL[OptimismPortal]
      DGF[DisputeGameFactory]
    end
  end

  %% Normal L2 usage
  UA -->|L2 JSON-RPC txs| OPGETH

  %% Deposit
  UB -->|depositTransaction RBTC| PORTAL
  PORTAL -->|TransactionDeposited event| RSKRPC
  OPNODE -->|derive deposits| RSKRPC
  OPNODE -->|inject deposit tx| OPGETH

  %% Batch posting & derivation
  BATCHER -->|post frames calldata| INBOX
  BATCHER -->|pull unsafe blocks| OPGETH
  OPNODE -->|derive batches| RSKRPC
  OPNODE -->|read SystemConfig| SYSCFG

  %% Output roots
  PROPOSER -->|propose output root| DGF

  INBOX --> RSKRPC
```

### Data flow

1. **User txs** arrive at **op-geth** via L2 JSON-RPC.
2. **op-node sequencer** builds **unsafe** L2 blocks via Engine API.
3. **op-batcher** posts compressed frames as **calldata** to **BatchInbox** on RSK.
4. **op-node derivation** reads RSK blocks, extracts batches → blocks become **safe**.
5. **Deposits**: user calls `OptimismPortal.depositTransaction()` on RSK; op-node reads the event and injects deposit tx into L2.

---

### Withdrawal flow

Shows both **regular withdrawal** (user-initiated on L2) and **forced exit** (censorship-resistant via L1 deposit).

#### Regular withdrawal (L2 → L1)

```mermaid
sequenceDiagram
  participant User_L2 as User (L2)
  participant L2MP as L2ToL1MessagePasser
  participant Proposer as op-proposer
  participant DGF as DisputeGameFactory
  participant Portal as OptimismPortal
  participant User_L1 as User (L1)

  User_L2->>L2MP: 1. initiateWithdrawal(target, value, data)
  Note over L2MP: stores withdrawal hash in state

  Proposer->>DGF: 2. create(outputRoot) periodically

  User_L1->>Portal: 3. proveWithdrawal(proof, outputRoot)
  Portal-->>DGF: verify outputRoot exists

  Note over User_L1: wait dispute window (~7 days)

  User_L1->>Portal: 4. finalizeWithdrawal()
  Portal->>User_L1: release RBTC / execute msg
```

#### Forced exit (censorship-resistant)

If the sequencer censors L2 transactions, users can force inclusion via L1:

```mermaid
sequenceDiagram
  participant User_L1 as User (L1)
  participant Portal as OptimismPortal
  participant OpNode as op-node derivation
  participant OpGeth as op-geth
  participant L2MP as L2ToL1MessagePasser

  User_L1->>Portal: 1. depositTransaction(to=L2MP, data=initiateWithdrawal(...))
  Note over Portal: emits TransactionDeposited

  OpNode->>OpNode: 2. derive deposit from L1 block
  OpNode->>OpGeth: inject deposit tx (MUST include)

  OpGeth->>L2MP: 3. execute initiateWithdrawal
  Note over L2MP: withdrawal hash stored

  Note over User_L1: 4. normal prove + finalize path follows
```

**Key guarantee**: derivation *must* include L1 deposits — the sequencer cannot censor them. This makes the withdrawal path a censorship-resistant exit even when the sequencer is uncooperative.

---

## Port implementation

How the OP Stack was adapted to use RSK as L1, leveraging modularity to keep changes at integration boundaries and maintain upstream compatibility.

```mermaid
flowchart TB
  subgraph upstream["Upstream OP Stack — unchanged core"]
    direction TB
    DER[op-node derivation pipeline]
    SEQ[op-node sequencer]
    ENG[op-geth EVM execution]
    BATCH[op-batcher channel builder]
  end

  subgraph boundaries["RSK adaptations at module boundaries"]
    direction TB

    subgraph sources["op-service/sources"]
      RCV[Receipt validation]
      TXH[Tx hash handling]
      CHK[IsRSKChain gate]
    end

    subgraph txmgr["op-service/txmgr"]
      LEG[UseLegacyTx type-0 path]
      EST[Gas estimator pre-1559 fallback]
      RL[RateLimitedBackend SuggestGasPrice]
    end

    subgraph derive["op-node/rollup/derive"]
      BF[Nil BaseFee → 0]
      REORG[PoW reorg-resilient traversal]
    end

    subgraph opgethRsk["op-geth/rsk — new adapter pkg"]
      CONV[Receipt/Tx → gorsk types]
      ROOT[Unitrie root calc delegates to gorsk]
      DETECT[Chain ID detection]
    end
  end

  subgraph gorsk["gorsk library — RSK primitives"]
    UT[rsktrie Unitrie binary trie]
    BLK[rskblocks Block Receipt Tx types]
    GEST[ethclient RSKGasPriceEstimatorFn]
  end

  subgraph deploy["deploy-rollup — L1 contract deploy"]
    SPLIT[Split OPCM 13-tx deploy]
    STUB[PermissionedDisputeGameStub]
    SKIP[Skip large fault-proof contracts]
    FORKS[Fork times → maxUint64 Bedrock only]
  end

  subgraph rskl1["RSK L1 constraints"]
    GAS[6.8 M block gas]
    LEGACY[No EIP-1559 / 4844]
    POW[PoW no finality labels]
  end

  %% Upstream uses boundaries
  DER --> sources
  DER --> derive
  BATCH --> txmgr
  ENG --- opgethRsk

  %% Boundaries delegate to gorsk
  opgethRsk --> gorsk
  txmgr --> GEST

  %% Deploy addresses L1 constraints
  deploy --> rskl1

  %% Sources/txmgr/derive address L1 constraints
  sources -.->|"Unitrie roots"| rskl1
  txmgr -.->|"legacy gas"| rskl1
  derive -.->|"nil BaseFee, reorgs"| rskl1
```

## Design principles

1. **Keep core derivation/execution untouched.** Changes live in adapter layers (`op-service/sources`, `op-service/txmgr`, `op-geth/rsk`) that the core calls through interfaces.
2. **Gate RSK logic with `IsRSKChain()`.** Ethereum-L1 code paths remain the default; RSK-specific branches activate only when the L1 chain ID is 30/31/33.
3. **Delegate RSK primitives to `gorsk`.** Unitrie, RLP differences, and gas estimation for legacy txs live in an external library so op-geth/optimism stay thin.

## What we changed and why

### 1. Receipt and transaction root validation (`op-service/sources`, `op-geth/rsk`)

RSK uses a **binary Unitrie** instead of Ethereum's Modified Merkle Patricia Trie. Roots computed by go-ethereum mismatch RSK block headers.

**Adaptation:**

- `op-geth/rsk/receipts.go` converts `types.Receipt` → `rskblocks.TransactionReceipt` and calls `gorsk` Unitrie root.
- `op-service/sources/receipts.go` gates: if `IsRSKChain`, use `rsk.CalculateReceiptsRoot`; else normal `DeriveSha`.
- Same pattern for transaction roots in `types.go`.

### 2. Transaction hash lookup (`op-service/sources/receipts_rpc.go`)

RSK serializes transactions differently for hashing. `types.Transaction.Hash()` returns Ethereum-style hashes; RSK nodes index by RSK-style hashes.

**Adaptation:** For RSK, fetch tx hashes directly from the RPC response instead of recomputing.

### 3. Legacy L1 transactions (`op-service/txmgr`)

RSK is pre-EIP-1559: no `baseFeePerGas`, no tip cap, no blob fee. The OP Stack's default estimator assumes EIP-1559 and would double the gas price via the `gasFeeCap = tip + 2×baseFee` formula.

**Adaptation:**

- `UseLegacyTx` flag creates **type-0** transactions.
- `estimator.go` falls back to `eth_gasPrice` when `BaseFee == nil`.
- `gorsk/ethclient/estimator.go` provides `RSKGasPriceEstimatorFn` that returns `tip = gasPrice, baseFee = 0` so legacy `gasPrice` matches the node suggestion (no 2× multiplier).

### 4. Nil `BaseFee` panic (`op-node/rollup/derive/l1_block_info.go`)

`L1InfoDeposit` dereferences `block.BaseFee()` unconditionally.

**Adaptation:** Default to `big.NewInt(0)` when nil.

### 5. PoW reorg handling (`op-node/rollup/derive/l1_traversal*.go`)

RSK is PoW; blocks can be reorged. The traversal retried receipts forever when a block vanished.

**Adaptation:** Detect hash mismatch after re-fetch by number; signal pipeline reset instead of spinning.

### 6. No L1 finality labels (`cmd/oprsk-sequencer/main.go`)

RSK has no beacon chain; there are no `safe` or `finalized` L1 labels.

**Adaptation:** Disable epoch polling, set confirmation depths, trust L1 RPC, allow non-finalized references for proposer.

### 7. Contract deployment gas limits (`cmd/deploy-rollup`, `contracts-bedrock`)

RSK testnet has a 6.8 M block gas limit. Several OP Stack contracts exceed that.

**Adaptations:**

- **Split OPCM deploy** into 13 individual transactions (`OPContractsManager` split functions).
- **Stub contracts** (`PermissionedDisputeGameStub`, `OPCMStandardValidatorStub`) replace large fault-proof contracts.
- **Skip fault proofs** flag omits `FaultDisputeGame`, `PermissionedDisputeGame`, `OptimismPortalInterop`.
- Auto-enabled for L1 chain ID 31.

### 8. Fork activation (`cmd/deploy-rollup/steps.go`, `genesis.go`)

Post-Bedrock forks (Regolith → Isthmus) depend on EIP-4844 from Ecotone onward, which RSK lacks.

**Adaptation:** Set all fork timestamps to `math.MaxUint64` (Bedrock only). Regolith/Canyon/Delta may be enabled later; Ecotone+ blocked.

## What `gorsk` provides

| Package | Purpose |
| ------- | ------- |
| `rsktrie` | Binary Unitrie implementation (RSKIP-107) |
| `rskblocks` | RSK-specific `Block`, `Receipt`, `Transaction` types and root calculation |
| `ethclient` | RSK-compatible `Client` (`SuggestGasTipCap` → `eth_gasPrice`), `RSKGasPriceEstimatorFn` for txmgr |

## Upstream maintainability

- **No patches inside core derivation/execution.** All RSK logic is in small adapter files or behind `IsRSKChain` guards.
- **Upstream rebases** require merging adapter changes, not resolving conflicts in core algorithms.
- **gorsk is external.** OP Stack depends on it via `go.mod replace`; updates to Unitrie or RSK fee logic don't touch optimism/.
