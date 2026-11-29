# Yenten Block Explorer Go

A self-contained, public **block explorer for Yenten (YTN)** written in Go. It
indexes the Yenten blockchain into an embedded Pebble database and serves a web
site and a read-only JSON API over HTTPS directly from the Go process — no Nginx,
and **no running `yentend` required**.

The explorer imports the official Yenten 6.0.4 bootstrap archive
(`yenten_block_data_standard.7z`), reconstructs the active chain from `blk*.dat`
(without trusting record order), builds its own transaction/UTXO/address indexes,
and can follow the chain live through an embedded P2P client (optional RPC is a
secondary source/verifier).

**Repository:** <https://github.com/yentencoin/Yenten-Explorer-Go>

**Prebuilt binaries:** [Releases](https://github.com/yentencoin/Yenten-Explorer-Go/releases) —
`linux/amd64` and `linux/arm64`, built on Ubuntu 20.04 (glibc 2.31), so they run
on Ubuntu 20.04 and newer.

## Why Yenten Block Explorer Go

- **Much faster than other explorers.** A lean single-process Go implementation
  with an embedded Pebble database — no external database, web server or
  `yentend` in the hot path.
- **Lower memory usage.** Bounded caches and streaming block import keep the
  resident set small even while indexing millions of blocks.
- **Minimal disk footprint.** The compact on-disk schema adds little over the
  raw `blk*.dat` files, and there is no separate SQL/NoSQL server.
- **Simple to install and run.** One binary plus a JSON config; prebuilt
  `linux/amd64` and `linux/arm64` releases, or `./scripts/setup.sh` for a
  one-shot install.
- **Near-instant synchronization.** Blocks are read directly from `blk*.dat`
  and processed in multiple threads, so the initial import finishes very
  quickly.

## Features

- **Independent indexing** from official block data; builds its own tx index, so
  the `txindex` wallet archive is not needed.
- **Verified chain format**: block header hashing (SHA256d after the 2023-01-30
  hard fork, Yespower before), merkle roots, CompactSize/varint, scripts,
  addresses — checked against real blocks across epochs (see `docs/CHAIN_FORMAT.md`).
- **Active-chain recovery** from `blk*.dat` using the header graph and cumulative
  work, with an optional fast path through the archive's `hashes/` cache and a
  read-only `blocks/index` LevelDB adapter. Never assumes file order is chain order.
- **UTXO set, address history, balances, rich list**, undo data and automatic
  **reorg** handling.
- **Crash-safe**: each block's data and the chain tip are committed atomically; a
  crash never leaves a torn tip, and the tail is cleanly re-indexed.
- **Multi-peer P2P client** (version/verack, getheaders/headers, getdata/block,
  ping/pong) for live sync without `yentend`. Up to `max_peers` concurrent
  connections; misbehaving peers are quarantined, transient failures back off and
  fail over, and block downloads are distributed across peers. Headers are fully
  validated (connectivity, Yespower PoW, DarkGravityWave nBits, median-time-past)
  and forks are resolved by **cumulative chainwork** with a safe common-ancestor
  reorg bounded by `reorg_depth_guard`/`undo_window`. **P2P requires
  `verify_pow=true` and is a data source, not a full script/consensus validator.**
- **Polished web UI + JSON API** using `net/http` and Go templates; CSS/JS/
  templates embedded with `embed.FS`. Light theme by default with a dark toggle,
  gold accent, KPI cards, inline-SVG activity sparklines (from already-loaded
  data), copy-to-clipboard and a LIVE/SNAPSHOT status pill.
- **Two-tier load protection**: always-on token-bucket rate limits, global
  concurrency caps and expensive-op semaphores; an adaptive, self-hosted visual
  **CAPTCHA** only after escalation, granting a signed, short-lived, still-bounded
  elevated quota.
- **SEO policy**: a central allowlist; only home/informational pages and the rich
  list are indexable, everything else is `noindex`. Verified crawlers are detected
  by reverse+forward DNS, not User-Agent.
- **HTTPS in-process**, systemd unit, structured logs, metrics, health checks.

## Architecture at a glance

```
                 +-------------------+        +---------------------+
 official .7z -> | bootstrap manager |        |  Yenten P2P network |
                 +---------+---------+        +----------+----------+
                           |                             |
                    blk*.dat (+index, hashes)     embedded P2P client
                           |                             |
                    +------v-----------------------------v------+
                    |            indexer (single process)        |
                    |  parse -> active chain -> UTXO/address/undo |
                    +----------------------+----------------------+
                                           |  atomic Pebble batches
                                    +------v------+
                                    |   Pebble    |  (one directory, one process)
                                    +------+------+ 
                                           |
                              +------------v-------------+
                              |  httpapi (net/http+TLS)   |
                              |  pages | JSON API | limits |
                              +---------------------------+
```

Indexer and HTTP server run as goroutines in **one process**; a single Pebble
directory is opened by exactly one process. Chain format and key schema are
documented in [`docs/CHAIN_FORMAT.md`](docs/CHAIN_FORMAT.md) and
[`docs/SCHEMA.md`](docs/SCHEMA.md).

## Quick start

The fastest path uses the helper scripts in [`scripts/`](scripts/README.md):

```bash
git clone https://github.com/yentencoin/Yenten-Explorer-Go yenten-explorer
cd yenten-explorer

# One-shot: check deps, build, download+extract official archive, make config.
./scripts/setup.sh

# Run in the background, check, stop.
./scripts/start.sh
./scripts/status.sh
./scripts/stop.sh
```

Manual equivalent:

```bash
# 1. Build (Go 1.26+; CGO enabled for the vendored Yespower code).
go build -o yenten-explorer ./cmd/explorer

# 2. Download the official bootstrap archive (~1.9 GB) from the 6.0.4 release.
mkdir -p data
curl -L -o data/yenten_block_data_standard.7z \
  https://github.com/yentencoin/yenten/releases/download/6.0.4/yenten_block_data_standard.7z

# 3. Extract blk*.dat (+ blocks/index) into data/blocks.
./yenten-explorer -bootstrap data/yenten_block_data_standard.7z -blocks-dir data/blocks

# 4. Configure and run (see deploy/config.example.json).
cp deploy/config.example.json config.json
# edit data_dir/blocks_dir, set a strong captcha_secret
./yenten-explorer -config config.json
```

For full installation, TLS, systemd, backup/restore, update and diagnostics, read
**[`INSTALL.md`](INSTALL.md)**. Helper scripts are documented in
[`scripts/README.md`](scripts/README.md).

## Configuration example

Live-source settings (public Yenten peers and a local Yenten Core RPC endpoint).
See [`deploy/config.example.json`](deploy/config.example.json) for every option.

```jsonc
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
},

"rpc": {
  "url": "http://127.0.0.1:9982/",
  "user": "111",
  "password": "222",
  "cookie_file": "",
  "timeout": "15s"
}
```

Set `"source_mode": "p2p"` to live-sync without `yentend`, or
`"source_mode": "rpc"` to use a local Yenten Core node. The peers above are
public examples; the RPC credentials are placeholders — replace them, or prefer
`cookie_file`/environment variables.

## Documentation

All project documentation lives in the repository root (stable paths):

| File | Contents |
|------|----------|
| [`README.md`](README.md) | This file: purpose, features, architecture, quick start, status. |
| [`INSTALL.md`](INSTALL.md) | Full Linux install: bootstrap, config, run, systemd, TLS, update, backup, restore, diagnostics, `yentend`-free and optional RPC modes. |
| [`DEVELOPMENT_STAGES.md`](DEVELOPMENT_STAGES.md) | All development stages, sub-tasks, acceptance criteria, tests, and status. |
| [`DEVELOPMENT_LOG.md`](DEVELOPMENT_LOG.md) | Chronological log: dates, changes, commands, real test results, decisions. |
| [`PROJECT_STATUS.md`](PROJECT_STATUS.md) | Done / in progress / blocked, current stage, known defects, next tasks. |
| [`IMPROVEMENTS.md`](IMPROVEMENTS.md) | Deferred ideas grouped by priority (P0–P3). |
| [`docs/CHAIN_FORMAT.md`](docs/CHAIN_FORMAT.md) | Block/tx/hash format and test vectors. |
| [`docs/SCHEMA.md`](docs/SCHEMA.md) | Pebble key/value schema. |
| [`scripts/README.md`](scripts/README.md) | Helper scripts: build, setup, run, systemd, bootstrap. |

## Project status

The project builds and passes its test suite (`go test ./...`), indexes the real
archive-derived chain (verified active-chain recovery of the full 2,332,484-block
chain, and full indexing of a real 130k-block slice at ~1,300 blocks/s), serves
all pages and API endpoints, and applies the two-tier protection and SEO policy.
See [`PROJECT_STATUS.md`](PROJECT_STATUS.md) for the precise, current list of
completed and outstanding work (including environment-limited items such as
producing an arm64 binary without an arm64 C toolchain).

## License

The vendored Yespower C sources retain their original licenses (see files under
`internal/yespower/csrc/`). The Go code is provided as-is for operating a Yenten
explorer.
