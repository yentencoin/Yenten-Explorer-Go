# Development stages

Status legend: `TODO` · `IN PROGRESS` · `DONE` · `BLOCKED`.

Each stage lists sub-tasks, dependencies, acceptance criteria and the tests that
verify it. Status reflects verified, executed results (see `DEVELOPMENT_LOG.md`).

---

## Stage 1 — Sources and format verification — `DONE`

Sub-tasks: clone Yenten Core 6.0.4; record network constants, header hashing
(Yespower + SHA256d switch), merkle, transaction serialization, CompactSize vs
VARINT, address versions, blk record format, `blocks/index` and `hashes/` LevelDB
formats; download and inspect the official `yenten_block_data_standard.7z`.

Acceptance: `docs/CHAIN_FORMAT.md` pins all facts with source references and test
vectors. Archive structure confirmed (`blocks/blk00000..00017.dat`,
`blocks/index/`, `chainstate/`, `hashes/`); noted that `blocks/index` is
incomplete near the tip (24 missing heights).

Tests: Yespower genesis vector; block-hash switch; CompactSize/VARINT roundtrips.

## Stage 2 — blk reader + parser + block hash — `DONE`

Sub-tasks: bounds-checked `blk*.dat` reader (magic, size, zero-run skip, partial
trailing record); header/tx/script/witness parser with exact byte consumption;
TXID (non-witness) and witness hash; merkle; block identity and PoW hashers;
address extraction (P2PKH/P2SH/P2PK/multisig/OP_RETURN/segwit) without inventing
addresses; base58check and bech32.

Acceptance: parses real blocks across epochs with matching hashes, merkle and tx
counts; 12/12 sampled blocks (heights 1750000, 2250000, 2332xxx) hash-match the
index; full slice (0–130246) parses.

Tests: `internal/chain/*_test.go`, `internal/blkfile/*_test.go`,
`internal/script/*_test.go`, `internal/yespower/*_test.go`.

## Stage 3 — Bootstrap manager + offline chain recovery — `DONE`

Sub-tasks: `.7z` inspect/extract with size verification and progress; read-only
`blocks/index` adapter (CDiskBlockIndex + obfuscation); read-only `hashes/` cache
adapter; active-chain reconstruction from `blk*.dat` header graph by cumulative
work (forks resolved by work, ties by time/hash), never by record order.

Acceptance: recovers the full 2,332,484-block active chain from all 18 files in
~23s (with `hashes/` cache) and the tip matches the archive's own index entry;
produces a valid genesis→tip chain on a subset with forks.

Tests: `internal/indexer/indexer_test.go::TestChainRecoverySynthetic`; full
recovery run (dev log).

## Stage 4 — Pebble schema, primary indexing, checkpoint, crash recovery — `DONE`

Sub-tasks: versioned binary key/value schema; store wrapper (single process owns
Pebble); atomic per-block batch (block + tx/input/output + UTXO + address + undo +
tip); intra-block UTXO overlay; bulk `NoSync` + flush; idempotent re-apply;
persisted indexer state.

Acceptance: indexes a real 130k-block slice at ~1,300 blocks/s; reused tip re-apply
is a no-op; restart preserves a consistent tip; no partial block after crash.

Tests: `TestIndexerBasicAndUTXO`, `TestCrashRecoveryConsistency`.

## Stage 5 — UTXO, address history, undo/Reorg — `DONE`

Sub-tasks: UTXO create/spend including intra-block dependencies; address metadata
(received/sent/balance/txcount/first/last); reverse-iterated, cursor-paginated
history; undo record; rollback via undo; reorg depth guard.

Acceptance: balances and UTXO totals conserve; rollback restores exact prior state
and removes the reverted block's effects; competing branch applies after rollback.

Tests: `TestIndexerBasicAndUTXO`, `TestReorgUndoBalance`.

## Stage 6 — P2P live sync + optional RPC — `DONE` (P2P experimental)

Sub-tasks: embedded P2P client (version/verack, getheaders/headers, getdata/block,
ping/pong, timeouts, reconnect over peer list, payload/checksum/magic validation);
RPC client (getblockchaininfo/getbestblockhash/getblockhash/getblock raw, cookie
auth, pruned rejection); both adapt to the indexer Source interface.

Review fixes (2026-11-28): real header cache + Bitcoin block locator (exponential
+ genesis) + connectivity validation; GetBlocks order/dedup/unknown-hash + ctx
cancel; `CommonAncestor` for P2P and RPC; reorg enforces undo window + guard;
PoW + expected nBits (DarkGravityWaveYTN port) + chainwork-based tip selection;
config refuses `p2p` with `verify_pow=false`.

Acceptance: handshake negotiates version/height; headers/block messages parse;
invalid magic/checksum/oversize rejected; RPC parses and rejects pruned nodes;
multi-packet sync continues; out-of-order/duplicate/unknown blocks handled;
transient peer errors back off; PoW/nBits/chainwork enforced.

**v1.1.0:** real multi-peer pool (`max_peers` concurrent connections, per-conn
request serialization, parallel dialing), misbehavior quarantine vs transient
backoff, block downloads distributed across peers, header-level fork detection
with cumulative-chainwork comparison and safe Reorg, corrected `PowLimit` and
early-epoch nBits, transactional header cache, wired `dial_retries`/`enable_live`.

**Caveat:** P2P validates structure (PoW, difficulty schedule, connectivity,
median-time-past, merkle via indexer, chainwork) but does **not** reimplement full
Yenten script/consensus validation; treat P2P as a data source, not a trustless
consensus node. Header selection currently follows one peer's validated branch per
poll (multi-peer header voting is future work); block downloads already use
multiple peers.

Tests: `internal/p2p/wire_test.go`, `internal/p2p/source_test.go`,
`internal/rpc/rpc_test.go`, `internal/consensus/*_test.go`.

## Stage 7 — HTTP server, pages, API, protection, SEO — `DONE`

Sub-tasks: `net/http` server with in-process TLS; pages (home, blocks, block, tx,
address, richlist, about/faq/terms/privacy, search); read-only JSON API; bounded
token-bucket rate limits per route class; global concurrency caps; expensive-op
semaphore; request/body/header limits and timeouts; adaptive CAPTCHA with
HMAC cookie, TTL, attempt cap, single-use, replay protection; SEO allowlist +
robots.txt + sitemap + verified-bot detection (reverse+forward DNS).

Acceptance: all pages 200; API returns correct data; rate limit returns 429 with
Retry-After; escalation yields a challenge; wrong/expired/replayed/tampered
challenge tokens fail; only allowlisted pages are indexable; robots/sitemap match
policy; health leaks nothing.

Tests: `internal/httpapi/*_test.go`, `internal/captcha/*_test.go`,
`internal/ratelimit/*_test.go`, `internal/seo/*_test.go`.

## Stage 8 — Caching, metrics, TLS, systemd, docs — `DONE`

Sub-tasks: bounded response cache with TTL/invalidation; metrics endpoint
(localhost only); health check; systemd unit with hardening; config example;
README/INSTALL/CHAIN_FORMAT/SCHEMA/DEVELOPMENT_LOG/PROJECT_STATUS/IMPROVEMENTS.

Acceptance: graceful shutdown drains HTTP, cancels indexer, flushes, closes
Pebble; metrics exposed on localhost; service runs under systemd.

Tests: full `go test ./...`; `go vet ./...`; end-to-end run (dev log).

## Environment-limited / follow-ups

- arm64 binary: requires aarch64 C cross-toolchain (Yespower is CGO). Native
  build on target is documented; cross-compile needs the toolchain installed.
- Load test at scale: full-chain indexing into Pebble was validated on a 130k
  slice + full recovery; the complete 2.3M index was not materialized in this
  environment due to disk limits. See `IMPROVEMENTS.md` (P1).

## Post-review fixes (2026-11-28) — `DONE`

All P0/P1/P2 review items implemented and tested (see `DEVELOPMENT_LOG.md` for the
per-item cause/fix and `PROJECT_STATUS.md` for the verified status). Schema bumped
to **v3**; a v2 database must be reindexed (`-reset-index`). Acceptance gate:
`go test ./...`, `go vet ./...`, `go test -race ./...` all pass (14 packages);
ApplyBlock→Reorg→ApplyBlock restores Pebble state; multiple txs of one address in
one block roll back correctly; P2P continues after multiple packets and recovers
from a brief disconnect; stats match a recompute after reorg; address history
pagination has no duplicates/gaps; `MaxConns`/`MaxBodyBytes`/`ExpensiveSlots` and
the byte-bounded cache are enforced.
