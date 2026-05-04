# Operator Guide

How to deploy the RSK rollup binaries on production servers.

## Binaries

Three release binaries, each meant to run on its own host (or container):

| Binary | Role | Talks to |
|---|---|---|
| `oprsk-sequencer` | L2 execution + consensus in one process (op-geth + op-node bundled) | L1 RSK node, peers via p2p |
| `oprsk-batcher` | Posts L2 transaction batches to L1 | Sequencer L2 RPC, L1 RSK node |
| `oprsk-proposer` | Posts L2 output roots to L1 | Sequencer L2 RPC, L1 RSK node |

Each release attaches `<binary>-linux-amd64` and `<binary>-linux-arm64` plus matching `.sha256` files.

## Download

```bash
VERSION=v0.1.0
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
BIN=oprsk-sequencer    # or oprsk-batcher, oprsk-proposer

curl -fL -o "$BIN" \
  "https://github.com/jurajpiar/rollup/releases/download/$VERSION/$BIN-linux-$ARCH"
curl -fL -o "$BIN.sha256" \
  "https://github.com/jurajpiar/rollup/releases/download/$VERSION/$BIN-linux-$ARCH.sha256"
sha256sum -c "$BIN.sha256"
chmod +x "$BIN"
sudo mv "$BIN" /usr/local/bin/
```

## Sequencer (`oprsk-sequencer`)

Bundles op-geth and op-node in a single process. Configured via a TOML file.

**Required on disk:**
- `rollup-node.toml` — main config (see `rollup-node.example.toml` in the repo)
- `jwt.hex` — 32-byte hex secret used internally for the engine API. Generate once: `openssl rand -hex 32 > jwt.hex && chmod 600 jwt.hex`
- A datadir (defaults to `./datadir`); persistent volume on the host

**Run:**
```
oprsk-sequencer --config /etc/oprsk/rollup-node.toml
```

**systemd unit** (`/etc/systemd/system/oprsk-sequencer.service`):
```ini
[Unit]
Description=oprsk sequencer
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=oprsk
ExecStart=/usr/local/bin/oprsk-sequencer --config /etc/oprsk/rollup-node.toml
Restart=on-failure
RestartSec=5s
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
```

## Batcher (`oprsk-batcher`)

CLI-flag-driven (no TOML). Required:
- L1 RSK RPC URL (`--l1-eth-rpc`)
- Sequencer L2 RPC URL (`--l2-eth-rpc`)
- L1 signer private key (`--private-key`) or signer endpoint (`--signer.endpoint` + cert)
- Rollup config path (`--rollup-rpc` to fetch from sequencer, or local rollup.json)

Run `oprsk-batcher --help` for the full flag list. All upstream `op-batcher` flags are honored; RSK-specific runtime overrides (legacy tx, RSK gas estimator, no throttling) are wired in automatically.

**systemd unit** (`/etc/systemd/system/oprsk-batcher.service`):
```ini
[Unit]
Description=oprsk batcher
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=oprsk
EnvironmentFile=/etc/oprsk/batcher.env
ExecStart=/usr/local/bin/oprsk-batcher
Restart=on-failure
RestartSec=5s

[Install]
WantedBy=multi-user.target
```

`/etc/oprsk/batcher.env` — set every flag as an `OP_BATCHER_*` environment variable (upstream's flag → env mapping). Permissions `0600`, owned by `oprsk:oprsk`. Do not commit private keys to systemd unit files.

## Proposer (`oprsk-proposer`)

Same shape as the batcher: CLI flags, env-var-friendly. Required:
- L1 RPC, L2 RPC
- Output oracle contract address (`--l2oo-address` or `--game-factory-address`)
- L1 signer

```ini
[Unit]
Description=oprsk proposer
After=network-online.target

[Service]
Type=simple
User=oprsk
EnvironmentFile=/etc/oprsk/proposer.env
ExecStart=/usr/local/bin/oprsk-proposer
Restart=on-failure
RestartSec=5s

[Install]
WantedBy=multi-user.target
```

## Networking & ports

| Port | Process | Purpose |
|---|---|---|
| `8545` | sequencer | L2 JSON-RPC (HTTP) — public read endpoint |
| `8546` | sequencer | L2 JSON-RPC (WS) |
| `30303` | sequencer | execution-layer p2p (TCP/UDP) |
| `9222` | sequencer | rollup p2p (TCP/UDP) |
| `7300` | sequencer | metrics (Prometheus) |
| `8551` | sequencer (internal only) | engine API; **do not expose** |
| `7301` | batcher | metrics |
| `7302` | proposer | metrics |

The sequencer's `8551` engine API is process-internal (op-node ↔ op-geth) and must not be reachable externally. Defaults bind to `127.0.0.1`.

## Logs and metrics

- **Logs:** structured JSON or logfmt to stdout/stderr. `journalctl -u oprsk-sequencer -f` for systemd.
- **Metrics:** Prometheus scrape targets on the ports above. `/metrics` endpoint, no auth — gate at the firewall.

## Upgrades

Each binary is self-contained. Upgrade procedure:

1. `systemctl stop <unit>`
2. Replace `/usr/local/bin/<binary>` with the new release
3. `systemctl start <unit>`

The sequencer is the only one with persistent state (the datadir). Schema migrations between minor versions are handled automatically on startup; major version bumps may require a chain re-sync — check the release notes.

## Troubleshooting

- **Sequencer won't start:** check `jwt.hex` exists and is `0600`. Check the L1 RPC is reachable and synced.
- **Batcher errors with "nonce too low":** another batcher is running with the same key, or the previous batcher crashed mid-batch. Check L1 for pending txs; let them confirm before restart.
- **Proposer errors with "invalid output":** sequencer is behind on L1 derivation. Check sequencer logs for `pipeline reset` or unsafe-head lag.
