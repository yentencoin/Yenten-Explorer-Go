# Installation and operation

This guide covers a full Linux installation of Yenten Explorer, including the
`yentend`-free bootstrap workflow and the optional RPC mode.

## 1. Requirements

- Linux x86-64 (build natively for arm64 on the target; see §10).
- Go 1.26 or newer **with CGO enabled** (the vendored Yespower C code needs a C
  compiler: `gcc`/`cc`).
- Disk: the extracted `blocks/` tree needs ~3 GB; the Pebble index grows with
  chain size (plan for several GB+ and monitor).
- RAM: 512 MB minimum; 1–2 GB recommended during import.
- Outbound HTTPS for the archive download, and outbound TCP (port 9981) for P2P
  live sync. Inbound is only needed for the HTTP server.

Install build deps (Debian/Ubuntu):

```bash
sudo apt-get update
sudo apt-get install -y build-essential pkg-config ca-certificates curl
```

## 2. Build

Prebuilt `linux/amd64` and `linux/arm64` archives are published on the
[Releases](https://github.com/yentencoin/Yenten-Explorer-Go/releases) page. They
are built on Ubuntu 20.04 (glibc 2.31) and run on Ubuntu 20.04 and newer, so you
can skip the build step and unpack a release instead.

```bash
git clone https://github.com/yentencoin/Yenten-Explorer-Go yenten-explorer
cd yenten-explorer
CGO_ENABLED=1 go build -trimpath -o yenten-explorer ./cmd/explorer
sudo install -m 0755 yenten-explorer /usr/local/bin/yenten-explorer
```

Verify: `yenten-explorer -version`.

## 3. Download and extract the official bootstrap (no `yentend` needed)

Use only the official 6.0.4 **standard** archive (not the txindex archive):

```bash
sudo useradd --system --home /var/lib/yenten-explorer --shell /usr/sbin/nologin yenten-explorer
sudo mkdir -p /var/lib/yenten-explorer
sudo chown yenten-explorer:yenten-explorer /var/lib/yenten-explorer

sudo -u yenten-explorer curl -L -o /var/lib/yenten-explorer/yenten_block_data_standard.7z \
  https://github.com/yentencoin/yenten/releases/download/6.0.4/yenten_block_data_standard.7z
```

If an official checksum is published for the archive, verify it before extracting:

```bash
sha256sum /var/lib/yenten-explorer/yenten_block_data_standard.7z
# compare with the value published on the release page; do not invent one
```

Extract `blk*.dat` and `blocks/index` (chainstate is intentionally not extracted):

```bash
sudo -u yenten-explorer /usr/local/bin/yenten-explorer \
  -bootstrap /var/lib/yenten-explorer/yenten_block_data_standard.7z \
  -blocks-dir /var/lib/yenten-explorer/blocks
```

The extractor prints per-file progress and verifies uncompressed sizes. It
detects the `blocks/` subtree automatically. The optional `hashes/` cache is used
if present next to `blocks/` (as `../hashes`) to speed up offline chain recovery;
if absent, recovery recomputes Yespower hashes (slower but correct).

> Note: the official 6.0.4 `blocks/index` LevelDB shipped in the archive is
> incomplete near the tip. The explorer does not rely on it for chain selection;
> it reconstructs the active chain from `blk*.dat` by cumulative work. If you want
> the fastest recovery, also extract the archive's `hashes/` directory next to
> `blocks/`.

## 4. Configuration

Copy the example and edit it:

```bash
sudo mkdir -p /etc/yenten-explorer
sudo cp deploy/config.example.json /etc/yenten-explorer/config.json
sudo chmod 0640 /etc/yenten-explorer/config.json
```

Key settings:

- `data_dir` — root data directory (Pebble lives in `data_dir/pebble`).
- `source_mode` — `archive` (offline import + serve snapshot until a live source
  is added), `p2p` (live via embedded P2P client), or `rpc` (live via Yenten Core
  RPC).
- `blocks_dir` — where `blk*.dat` live (default `data_dir/blocks`).
- `http.bind_addr` — defaults to `127.0.0.1:8080`. Set `0.0.0.0:8080` to expose.
- `http.tls_cert_file` / `http.tls_key_file` — enable in-process HTTPS.
- `http.captcha_secret` — **set a long random secret** so elevation cookies survive
  restarts. Generate: `openssl rand -hex 32`.
- `p2p.peers` — initial peers (`host:9981`). Empty is fine for archive mode.
- `rpc.*` — only for RPC mode / cross-checking.
- `trusted_proxies` — CIDR list of trusted reverse proxies (e.g. Cloudflare). When
  empty, `X-Forwarded-For` is never trusted.

Secrets can be provided by environment variables instead of the file (they
override the file and are never logged):

```
YENTEN_EXPLORER_RPC_PASSWORD, YENTEN_EXPLORER_RPC_USER, YENTEN_EXPLORER_RPC_URL,
YENTEN_EXPLORER_RPC_COOKIEFILE, YENTEN_EXPLORER_CAPTCHA_SECRET,
YENTEN_EXPLORER_HTTP_BIND, YENTEN_EXPLORER_P2P_PEERS, YENTEN_EXPLORER_DATA_DIR, ...
```

## 5. Run

Foreground (first run performs the initial import; watch progress in logs):

```bash
sudo -u yenten-explorer /usr/local/bin/yenten-explorer -config /etc/yenten-explorer/config.json
```

The server logs the listening address. During initial import it runs in a
"syncing" phase; pages that depend on the tip show the current indexed height.
When caught up, the phase becomes "live". In `archive` mode the site presents a
**snapshot** with the last-imported height/time until a live source is configured.

## 6. systemd

```bash
sudo cp deploy/systemd/yenten-explorer.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now yenten-explorer
sudo systemctl status yenten-explorer
journalctl -u yenten-explorer -f      # structured logs; rotation handled by journald
```

The unit hardens the service (`ProtectSystem=strict`, `ReadWritePaths` limited to
the data dir, etc.). Stop/restart is graceful: HTTP is drained, the indexer is
cancelled, the checkpoint is flushed, and Pebble is closed (SIGTERM).

## 7. TLS

Provide cert/key and restart:

```jsonc
"http": { "tls_cert_file": "/etc/letsencrypt/live/example.org/fullchain.pem",
          "tls_key_file":  "/etc/letsencrypt/live/example.org/privkey.pem" }
```

The Go process terminates TLS itself; Nginx is not used. For certificate renewal,
reload/restart the service after renewal (systemd unit can depend on a renewal
timer). If you front the server with Cloudflare, add Cloudflare's ranges to
`trusted_proxies` and keep the origin reachable only by Cloudflare.

## 8. Modes without `yentend`

- **archive**: extract the official `.7z` and index it; serves a clearly labelled
  snapshot. To follow the chain afterwards, switch `source_mode` to `p2p` (the
  explorer recovers history from the already-extracted `blocks/` if present, then
  live-syncs new blocks through the embedded P2P client). No wallet install needed.
- **p2p**: live sync through the built-in multi-peer Go P2P client; no `yentend`
  required. Requires `indexer.verify_pow=true` and at least one `p2p.peers` entry.
  Key `p2p` settings:
  - `max_peers` (1..64, default 8): simultaneous outbound connections. Headers are
    validated on one chain per poll; block downloads are spread across peers.
  - `dial_retries` (1..50, default 5): dial attempts per peer (with exponential
    backoff) before moving on.
  - `enable_live` (default false): `true` keeps polling and checking for
    forks/reorgs after catch-up; `false` performs a one-shot catch-up then stops
    polling (HTTP keeps serving the last checkpoint; the next start resumes).
  - `connect_timeout` / `read_timeout`: dial/handshake and per-message timeouts.

  On a fork, the explorer validates the alternative branch and compares cumulative
  work; it reorgs only if the branch is strictly heavier and the depth is within
  `reorg_depth_guard` and the undo window. Deeper forks are refused with a clear
  diagnostic and the database is left unchanged.

  Example `p2p` peers (public Yenten mainnet seeds; replace them if you prefer):

  ```jsonc
  "source_mode": "p2p",
  "p2p": {
    "peers": [
      "51.81.87.15:9981",
      "81.177.48.147:9981",
      "46.250.248.103:9981",
      "95.216.18.84:9981",
      "213.199.39.178:9981",
      "13.140.227.104:9981",
      "31.220.93.115:9981",
      "162.55.84.48:9981",
      "67.38.23.57:9981"
    ],
    "max_peers": 8
  }
  ```

## 9. Optional RPC mode

If you already run a Yenten Core node, you can use it as the live source and as a
cross-check:

```jsonc
"source_mode": "rpc",
"rpc": {
  "url": "http://127.0.0.1:9982/",
  "cookie_file": "/home/yenten/.yenten/.cookie",
  "timeout": "15s"
}
```

Or with user/password (example placeholders — replace them):

```jsonc
"source_mode": "rpc",
"rpc": {
  "url": "http://127.0.0.1:9982/",
  "user": "111",
  "password": "222",
  "cookie_file": "",
  "timeout": "15s"
}
```

The explorer requires the node **not** to be pruning and to have local blocks
(pruned nodes are rejected as a block source). RPC stays on localhost/private
network — **never expose the RPC port publicly**, and never publish RPC through the
explorer's public API. RPC credentials are read from the config file or env and are
not logged.

## 10. arm64 build

The Yespower implementation requires CGO, so cross-compilation needs an aarch64 C
cross-toolchain (e.g. `gcc-aarch64-linux-gnu`):

```bash
sudo apt-get install -y gcc-aarch64-linux-gnu
CGO_ENABLED=1 GOOS=linux GOARCH=arm64 CC=aarch64-linux-gnu-gcc \
  go build -trimpath -o yenten-explorer-arm64 ./cmd/explorer
```

If a cross-toolchain is unavailable, build natively on the arm64 host
(`go build ./cmd/explorer`). The Go code is architecture-independent; only Yespower
is C.

## 11. Update

1. Stop the service: `sudo systemctl stop yenten-explorer`.
2. Back up (see §12).
3. Replace the binary and rebuild; run `go test ./...` from source before deploy.
4. Start the service. Indexing resumes from the last committed checkpoint.

On a newer official chain snapshot, re-extract into a fresh `blocks/` directory,
point `blocks_dir` at it, and let the explorer reconcile (it re-derives the active
chain and applies only missing blocks; reorg logic handles a differing tip).

### Schema changes (reindex)

The on-disk schema is versioned (`M:version`, currently **3**). When a new build
bumps the schema, an existing Pebble directory is **rejected** with a clear
message (`store: schema version mismatch … run yenten-explorer -reset-index`).
Reindex from scratch:

```bash
sudo systemctl stop yenten-explorer
sudo -u yenten-explorer /usr/local/bin/yenten-explorer -reset-index -config /etc/yenten-explorer/config.json
sudo systemctl start yenten-explorer
```

`-reset-index` deletes only the Pebble index directory (`data_dir/pebble`); it
does **not** touch `blocks/` or `hashes/`. The chain is then re-indexed from the
extracted block files.

### Pruning undo data

Undo is needed only for shallow reorgs and is kept for `indexer.undo_window`
blocks (default 5000, must be ≥ `indexer.reorg_depth_guard`). To reclaim space
from an older/larger window, preview then prune:

```bash
# Preview (no deletion):
yenten-explorer -config config.json -prune-undo -dry-run
# Apply:
yenten-explorer -config config.json -prune-undo
```

Deleting keys does not immediately shrink SST files; Pebble reclaims the space
during compaction over time. The command deliberately does **not** trigger a
manual compaction (which would cause a large temporary disk spike) — ensure free
space first.

## 12. Backup and restore

The Pebble directory is the source of truth. Make a **consistent** backup with the
service stopped (or via Pebble checkpoint):

```bash
# Cold backup (simplest, recommended).
sudo systemctl stop yenten-explorer
sudo tar -C /var/lib/yenten-explorer -czf yenten-explorer-backup-$(date +%F).tgz pebble config.json
sudo systemctl start yenten-explorer
```

Restore: stop the service, replace the `pebble` directory from the archive, start
the service. The extractor is idempotent and skips already-extracted, size-matching
files, so you can also re-extract from the official `.7z` at any time. Re-indexing
is deterministic and crash-safe.

## 13. Diagnostics

- Health: `curl -fsS http://127.0.0.1:8080/healthz` (no secrets/paths leaked).
- Metrics (localhost only): `curl http://127.0.0.1:8080/metrics`.
- Logs: `journalctl -u yenten-explorer` (structured key=value fields).
- Common issues:
  - "hashes/ cache unavailable": recovery recomputes Yespower; slower but correct.
    Extract the archive's `hashes/` next to `blocks/` to speed it up.
  - "missing UTXO … (out-of-order or pruned source)": the block source is not
    providing full history in order. Use the archive or a non-pruned RPC node.
  - High memory: lower `pebble.cache_bytes` and `pebble.memtable_bytes`.
  - Rate-limit complaints: raise `http.rate_per_second`/`burst` or tune
    `escalate_after`; CAPTCHA and global caps remain enforced by design.
