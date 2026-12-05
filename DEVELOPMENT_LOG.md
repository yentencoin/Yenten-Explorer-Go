# Development log

Chronological journal. Dates are UTC. Commands and results are real; nothing here
is claimed unless executed. Do not edit past entries — append new ones.

---

## 2026-11-28

### Sources and format verification (Stage 1)

- Cloned Yenten Core at tag `6.0.4` (`ff429b1`). Recorded network magic
  `ad 5a eb 9f`, port 9981, protocol 70016, COIN 1e8, genesis
  `00001828…cdccab`/merkle `92874e72…f9672a`, address versions (P2PKH 78 → `Y…`,
  P2SH 10), bech32 `ytn`.
- Determined block identity hash: SHA256d for `time > 1675036800`, else Yespower;
  PoW hash always Yespower with params by `time > 1553904000`. Confirmed exact
  `yespower_hash` wrapper logic in `crypto/yespower/yespower.c`.
- Inspected official archive `yenten_block_data_standard.7z` (1,932,806,823 B):
  `blocks/blk00000..00017.dat`, `blocks/index/` (LevelDB, incomplete near tip),
  `chainstate/`, `hashes/` (header→hash cache). Extracted `blocks/` (3.0 GB) and
  `hashes/` (269 MB) to `/tmp/yenten-data`.
- Vendored unmodified Yespower C sources into `internal/yespower/csrc/` with CGO
  bridge files.
- Files: `internal/yespower/*`, `docs/CHAIN_FORMAT.md`.

Result: Yespower genesis PoW hash matches
`00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab`.

### blk reader + parser + hash (Stage 2)

- Implemented `internal/chain` (cursor, CompactSize, header/tx/script/witness
  parser, SHA256d+Yespower hashers, merkle), `internal/blkfile` (record reader
  with zero-run skip + partial-trailing tolerance), `internal/script`
  (classification, base58check, bech32).
- Fixed two bugs found by tests: base58 encode/decode conversion (rewrote to
  standard big-endian algorithm) and witness-path byte consumption.

Commands/results:
- `go test ./internal/chain/ ./internal/script/ ./internal/yespower/ ./internal/blkfile/`
  → ok. Genesis block reconstructs with correct hash+merkle; BIP173 bech32 vector
  passes.
- Verified parser against real blocks (scratch): heights 1,100,1000,700000,
  1000000,1500000,2000000,2332400,2332483 → hash/merkle/txcount/consumed all
  true.

### Bootstrap manager + offline recovery (Stage 3)

- Implemented `internal/bootstrap` (sevenzip inspect/extract, size verification,
  progress), `internal/coreindex` (read-only `blocks/index` CDiskBlockIndex + VARINT
  + obfuscation, and `hashes/` adapter).
- Discovered the archive's `blocks/index` is **incomplete**: 2,332,485 entries but
  24 missing heights near height 23,324,334, breaking prev-hash walk. Decision:
  do not trust `blocks/index` for chain selection; reconstruct active chain from
  `blk*.dat` by cumulative work, using `hashes/` to avoid recomputing Yespower.
- Implemented `internal/indexer/recovery.go` (header graph + heavy-work DFS).
- Verified block hash decoding: 12/12 sampled blocks match coreindex; 80-byte
  offset at `nDataPos` confirmed.

Commands/results:
- Full recovery over all 18 files with `hashes/`:
  `scan done 23.08s unique 2332509; active chain len=2332484;
  genesis=00001828…; tip=7c7f8bb3…7930e0` — tip matches coreindex entry.

### Pebble schema + indexer + UTXO + reorg (Stages 4–5)

- Implemented `internal/schema` (keys/values), `internal/store` (Pebble wrapper),
  `internal/indexer` (atomic block apply, UTXO, address history, undo, reorg,
  sync loop), `internal/consensus` (subsidy, compact targets, PoW, work).
- Found and fixed an **intra-block dependency** case: block 465 tx5 spends an
  output created by tx3 in the same block. Added a per-block UTXO overlay; UTXOs
  spent within the same block are excluded from persisted set and undo
  `CreatedOutpoints`.
- Performance: profiled 91% time in CGO Yespower. Root cause: `ParseBlock`
  recomputed the block-identity (Yespower) hash for every block. Added
  `ParseBlockKnownHash` so the indexer uses the recovery-provided hash. Result:
  ~120 → ~1,300 blocks/s (10x).

Commands/results:
- `go test ./internal/indexer/` → ok (`TestIndexerBasicAndUTXO`,
  `TestReorgUndoBalance`, `TestCrashRecoveryConsistency`,
  `TestChainRecoverySynthetic`).
- Real 2-file slice (130,247 blocks) full index: `height 130246 of 130247 in
  1m40s rate 1302 blk/s`, no errors.

### P2P + RPC (Stage 6)

- Implemented `internal/p2p` (wire framing + client + Source) and `internal/rpc`
  (JSON-RPC client + Source, pruned rejection).
- Tests: `go test ./internal/p2p/ ./internal/rpc/` → ok (handshake, headers,
  bad magic/checksum/oversize, blockchaininfo, best hash, pruned rejection).

### HTTP + protection + SEO (Stages 7–8)

- Implemented `internal/httpapi` (server, middleware chain, page handlers, API,
  challenge handlers, escalation tracker, response cache), `internal/captcha`,
  `internal/ratelimit`, `internal/seo`, `internal/metrics`, `internal/query`.
- Fixed template collision (all page templates defined `content`): switched to
  per-page template sets (`layout.html` + one page each).
- Moved embed assets under `internal/httpapi/web/` so `embed.FS` paths resolve.
- End-to-end smoke test against the 2-file real slice on `127.0.0.1:18080`:
  - `/`, `/blocks`, `/block/100`, `/richlist`, `/about`, `/faq`, `/terms`,
    `/privacy`, `/search?q=100` → all `200`.
  - API: tip, block 100 (with transactions), tx (real Yenten address
    `YWk15AwNsfnn81uv6GRHgepiCLK2Rw1cTb`), search resolves block/tx/address.
  - robots.txt + sitemap.xml correct; X-Robots-Tag index/noindex correct.
  - CAPTCHA: challenge page 200; wrong answer 400; tampered cookie ignored.

Commands/results (final):
- `go test ./...` → all 12 packages ok (61 test functions).
- `go vet ./...` → clean.
- `go build -o yenten-explorer ./cmd/explorer` → amd64 ELF, ~35.9 MB.

### Documentation

- Wrote README, INSTALL, DEVELOPMENT_STAGES, DEVELOPMENT_LOG, PROJECT_STATUS,
  IMPROVEMENTS, docs/CHAIN_FORMAT, docs/SCHEMA, deploy config + systemd unit.

### Open items

- arm64 cross-build needs an aarch64 C toolchain (not installed here); native
  build documented.
- Full 2.3M-block materialized index not produced here (disk-limited); recovery of
  the full chain and indexing of a large real slice were both verified.

### Final verification pass

- `go test -count=1 -p 4 ./...` → all 12 packages ok (no cache).
- `go test -race -count=1 ./internal/indexer/ ./internal/ratelimit/
  ./internal/httpapi/ ./internal/captcha/` → ok (race detector clean).
- `go vet ./...` → clean; `gofmt -l internal cmd` → empty.
- `go build ./cmd/explorer` → amd64 ELF ~35.9 MB.
- End-to-end on the real 130,247-block slice (127.0.0.1:18080): all pages 200;
  tip/block/tx/address/richlist/search APIs return real data; rich list computed
  top address `YejFaoNhNUhTyHvop9zxeCdeoWx6uTrMU9` (238,342.67 YTN).
- SIGTERM graceful shutdown drains HTTP, cancels indexer, flushes, closes Pebble
  ("shutdown: complete"). Restart resumed instantly from checkpoint at
  height 130246 (no re-index), confirming checkpoint persistence.
- Removed dead helpers and stray keep-alive `var _` stubs; re-ran build/tests.

Statistics: 61 test functions across 12 packages; ~10.8k lines of Go; docs complete.

### Helper scripts + duration config fix (follow-up)

- Added `scripts/` with: `common.sh` (shared vars/functions), `build.sh`,
  `build-all.sh` (amd64+arm64 to `dist/` + SHA-256), `test.sh` (`--race`/`--all`/
  `--cover`), `fetch-bootstrap.sh` (official standard `.7z`, resumable, `--check`
  SHA-256), `bootstrap.sh` (extract), `init-config.sh` (config + secret),
  `run.sh`, `start.sh` (background + PID/log), `stop.sh` (graceful),
  `status.sh` (process + health + log tail), `install-systemd.sh`,
  `clean.sh`, and `scripts/README.md`.
- **Bug found & fixed during script testing**: config JSON used duration strings
  (`"10s"`) but fields were `time.Duration`, which does **not** unmarshal from
  JSON strings — `start.sh` failed with `cannot unmarshal string into … time.Duration`.
  Added `config.Duration` type (`internal/config/duration.go`) accepting `"10s"`
  or numeric nanoseconds and marshaling back to strings; converted all duration
  fields/defaults and callers (`.Std()` where a `time.Duration` is required).
- Verified scripts end-to-end against the real 2-file (130,247-block) slice:
  `build.sh --strip` → 23.6 MB binary; `init-config.sh` generated a valid config;
  `start.sh` → `status.sh` (health `{"status":"ok","height":…}`, background
  aggregates updated) → `stop.sh` (graceful, "остановлен").
- Commands/results: `bash -n scripts/*.sh` all OK; `go test -count=1 ./...` all
  12 packages ok; `./scripts/build.sh --strip` OK; full start/status/stop cycle OK.
- Docs: updated `README.md` quick start, `readme_full_ru.md` (quick start, repo
  structure, docs table), and added `scripts/README.md`.

### DB size optimization: v2 schema, Zstd, pruned undo

Investigated DB growth. At 615,857 blocks the v1 database was 3.5 GB, and a
per-prefix scan showed **undo (`X:`) = 56.7% (3.56 GB)** because full JSON undo
was stored for every block, plus separate `I:`/`O:` input/output keys (7M+ keys)
and per-in/out address history.

Implemented (schema v2):
- **Zstd on all LSM levels** via
  `Options.ApplyCompressionSettings(UniformDBCompressionSettings(sstable.ZstdCompression))`
  (Pebble v2.1.7 API). Confirmed `compression=ZSTD` on all 7 levels in OPTIONS.
- **Removed `I:`/`O:`**: transactions stored once as raw bytes under `T:`;
  inputs/outputs decoded from `T:` on demand. Added `C:` (txid+blockhash →
  height+txpos) for inclusion and kept `L:` (block tx list in order).
- **Address IDs**: `A:version‖hash160 → id`, `a:id → version‖hash160`,
  `V:id → aggregate`, `R:id‖~height‖~txpos → received+sent`. P2PKH (78), P2SH
  (10), witness-v0 (0) kept distinct. One history entry per (address, tx);
  multiple ins/outs aggregated; txid resolved via `L:`, amounts from `T:`.
- **Rolling undo window** (`indexer.undo_window`, default 5000): undo older than
  the window is deleted in the block batch. Added `-prune-undo` and
  `-reset-index` commands.
- Store: `GetRawTx`, `GetTxInclusion`, `GetAddrAgg`, `GetAddrIdentity`,
  `LookupAddrID`; `chain.ParseTx`; `script.DecodeAddress`/`AddressFromIdentity`.

Real-data validation (fresh v2 index of 130,246 real blocks, 2 blk files,
`hashes/` cache): 736 MB on disk (~5,925 B/block), 8.96M keys, Zstd active.
Correctness verified: block 100, coinbase tx, a 722-input spend tx (input
values+addresses resolved from `T:`), address page (balance 0, received/sent
100 YTN, 3 txs, newest-first history), search, rich list. `go test ./...` → 12
packages ok; `go vet` clean.

Projection to full 2,332,483 blocks: ~12.9 GB on disk (vs ~13.3 GB v1), but the
v1 figure grows **unbounded** because undo is now capped at ~34 MB (5000 blocks)
instead of ~13 GB. Structural key reduction (no I:/O:) accounts for the per-block
saving; Zstd ratio is ~0.9x on this high-entropy binary data.

Note: v1 databases are incompatible (schema version bump 1→2). Run
`yenten-explorer -reset-index` before re-indexing.

## 2026-11-28 — Correctness fixes (P0/P1/P2 review)

Addressed a review of indexing correctness, Reorg/P2P, queries and HTTP limits.
Schema bumped v2 -> v3 (reindex required). Each item below was implemented and
covered by tests; `go test ./...`, `go vet ./...`, `go test -race ./...` all pass
(14 packages).

### P0 correctness

1. **Undo per-address aggregation** (`indexer.go`, `reorg.go`, `schema/values.go`).
   Cause: one `AddressDelta` per (address, tx) meant rollback wrote the same
   `V:` key multiple times, keeping only the last delta; `LastHeight` was set to
   `height-1`. Fix: aggregate to **one delta per addressID per block** (sum
   Received/Sent/Balance/TxCount) while keeping the list of every `(height,
   txpos)` history key; store pre-block `FirstHeight`/`LastHeight` + `IsNew` in
   the delta and restore them exactly. Tests: `TestUndoMultiTxSameAddress`,
   `TestUndoMultiInOutSameTx`, `TestUndoLastHeightFarBack`,
   `TestUndoNewAddressRemoved`.

2. **P2P Source header cache/locator** (`p2p/client.go`). Cause: headers were
   never stored, so the locator stayed genesis and heights were mis-assigned
   after the first packet. Fix: proper `hash->header/height/work` + `height->hash`
   caches, Bitcoin **block locator with exponential gaps + genesis**, connectivity
   validation (`header[i].Prev == header[i-1].Hash`), per-call `max` cap, and
   rollback of cached headers on block-fetch failure. Tests:
   `TestSourceMultiPacketContinuation`, `TestSourceSecondRequestUsesLocalTipLocator`,
   `TestSourceRejectsBrokenHeaderChain`.

3. **P2P GetBlocks ordering/dedup** (`p2p/client.go`). Cause: blocks appended in
   TCP arrival order; `want` map never cleared so duplicates/missing were
   mishandled. Fix: store blocks by hash in a map, ignore duplicates, error on
   unknown/unrequested hash and on `notfound`, then return **in the requested
   order**; `readMessageCtx` interrupts blocking reads on ctx cancel. Tests:
   `TestGetBlocksReordersReverseDelivery`, `TestGetBlocksDuplicateAndMissing`,
   `TestGetBlocksContextCancel`.

4. **Reorg for P2P/RPC** (`sync.go`, `p2p/client.go`, `rpc/rpc.go`,
   `indexer/reorg.go`). Cause: `CommonAncestor` was not implemented, so any
   disconnect stopped sync. Fix: `CommonAncestor(ctx, localTip, localHashAt)` for
   both sources (RPC compares `getblockhash(h)` to local; P2P compares the peer's
   parent hash to local headers), and `ReorgTo` now also enforces the **undo
   window** (not just `ReorgDepthGuard`), verifies undo presence per height, and
   returns `ErrReorgTooDeep` (fatal, no partial rollback). Transient source
   errors back off and retry instead of exiting. Test: `TestSourceCommonAncestor`,
   `TestPruneUndoBounded` (window boundary); reorg correctness covered by undo
   tests.

5. **PoW/difficulty safety** (`consensus/consensus.go`, `config/config.go`,
   `p2p/client.go`). Added `NextWorkRequired` (faithful DarkGravityWaveYTN port).
   P2P Source validates PoW + expected `nBits` per height (≥13 headers) and selects
   the tip by **cumulative chainwork**, never by advertised `startHeight`.
   Config now **refuses `source_mode=p2p` with `verify_pow=false`** and requires
   `undo_window >= reorg_depth_guard`. Tests: `TestNextWorkRequired*`,
   `TestSourceRejectsBadPoW`.

### P1 data/queries/performance

6. **revertChainStats** now subtracts `BlockFees`, and sets `best_height`/
   `best_time` from the new tip; removed the unused `height` stat; guards
   underflow. (Undo carries `BlockFees`.)
7. **Address history pagination** is strictly exclusive: `SeekGE(cursor)` skips
   the exact cursor key so page boundaries never duplicate; `parseCursor`
   validates format/range.
8. **GetTxInclusion** scans all `C:` occurrences and returns the **lowest height**
   (tie: lowest txpos), honoring the documented rule instead of arbitrary
   block-hash order.
9. **UTXO count + address UTXO index**: maintain `S:utxo_count` (apply/reorg)
   and a new `W:address_id|txid|vout` secondary index; `UTXOsForAddress` uses it
   (O(address UTXOs)), `AddressDetail.UTXOCount` populated. Tests:
   `TestUTXOSecondaryIndexAndCount`.
10. **Rich list** uses a real `container/heap` min-heap (O(log K)); benchmark
    `BenchmarkInsertTopMillions` (~13.5 ns/op); `TestInsertTopMatchesFullSort`.
11. **HTTP limits wired**: `MaxConns` enforced at the listener (`WrapListener`);
    `MaxBodyBytes` via `http.MaxBytesReader` (413); `expensive` semaphore on
    richlist/address/search handlers (503 + Retry-After); byte-bounded response
    cache with per-entry cap, TTL, and invalidation on new block/reorg
    (`InvalidateCache`), gate runs before cache so limits are never bypassed;
    nil-metrics safe. Tests: `TestMaxBodyBytes`, `TestResponseCacheHit`,
    `TestNilMetricsSafe`.
12. **SEO bot verification** bounded: semaphore (4), per-lookup timeout (2s),
    concurrent dedup per IP, negative cache (2m). Tests: `TestBotVerifier*`.
13. **Go version** reconciled: `go.mod` = `go 1.26.0` (floor set by
    `golang.org/x/*`); all docs say Go 1.26+; `scripts/common.sh check_go`
    enforces >= 1.26.

### P2 operations

14. **prune-undo** deletes in bounded batches (no `[][]byte` of all keys),
    supports `-dry-run`, never auto-compacts (documents that space is reclaimed
    by Pebble compaction over time). Config validates `undo_window >=
    reorg_depth_guard`. Test: `TestPruneUndoBounded`.
15. **BlockDetail.ValueOut** now the real sum of outputs; **TxByID** input views
    carry `value_known` and report unknown explicitly (no misleading 0/-1 sum);
    all Pebble scans are prefix/range-bounded and close iterators.
16. Docs updated: `docs/SCHEMA.md` (v3), `README.md`, `INSTALL.md`,
    `PROJECT_STATUS.md`, `IMPROVEMENTS.md`, this log.

Schema note: v3 adds `W:`, aggregated undo, `utxo_count`. The user's existing v2
database is **not modified** by this work (inspected read-only; schema version
still 2, tip 2,332,483). To use the fixed build the index must be rebuilt:
`yenten-explorer -reset-index -config config.json` then start.

## 2026-11-29 — P2P live-sync fixes (found in production run)

User ran `./scripts/run.sh` in `source_mode=p2p` and saw repeated
`p2p: peer misbehaving: missing parent header for difficulty check at 13`.
Three real bugs in the P2P path, fixed:

1. **Difficulty check couldn't see ancestors** (`p2p/client.go`). Headers were
   only added to the cache *after* the validation loop, so `checkNBits` failed on
   the first block whose parent wasn't yet cached (height 13 when starting from
   genesis). Fix: tentatively cache each header **before** its difficulty check
   and roll back on failure (`rollbackCache`).

2. **Source ignored the local tip** (`p2p/client.go`, `indexer/sync.go`,
   `cmd/explorer/main.go`). The Source had no access to the already-indexed
   chain, so `buildLocator()` returned genesis and a synced node re-requested the
   whole chain. Added a `LocalChain` interface; `*Indexer` implements
   `LocalHeaderAt`/`LocalTip` (backed by `B:`/`H:`). `NewSource(client, local,
   logger)`. The locator and difficulty walk now span the peer cache **and** the
   indexed chain, so sync resumes from the real tip. Regression test:
   `TestSourceStartsFromLocalTipNotGenesis`.

3. **PoW validated against the wrong hash** (`p2p/client.go`). PoW was checked
   against the block *identity* hash, which is SHA256d for post-2023 blocks;
   PoW must use the **Yespower** hash. Fix: `chain.PoWHash(raw)` for
   `CheckProofOfWork`; identity/prev still use `chain.BlockHash`.

4. **Difficulty off-by-one** (`p2p/client.go` `checkNBits`). Yenten calls
   `GetNextWorkRequired(pindexLast)` with pindexLast = the **parent** (H-1);
   the previous code used the block being validated (H). Fixed to build
   `past = [H-1, H-2, ..., H-13]` and to treat the legacy rule as height-1<=12.
   Verified against the real chain: `NextWorkRequired(past[0]=2332483)` =
   `1d729731`, exactly the peer's block 2332484; and for 2332483 = `1e008869`
   matching the local record.

**Live verification** against peer `51.81.87.15:9981` with the user's real synced
DB (schema v3, tip 2,332,483): after the fixes the node connected, validated
PoW + difficulty, resumed from the local tip and reached `phase=live`, advancing
the tip from 2,332,483 to **2,333,391** (+908 blocks, caught up to the network),
background aggregates grew (2,601,553 → 2,601,681 addresses). Graceful SIGTERM
shutdown clean. The user's Pebble DB was advanced by this legitimate live sync.

`go test ./...` → 14 packages ok. `gofmt` clean.

## 2026-11-29 — v1.1.0: multi-peer P2P, header-level fork/Reorg, early nBits

Implemented the P0/P1 review. Version bumped 1.0.1 → 1.1.0 (minor: new
capabilities + behaviour changes). Schema unchanged (v3); the existing Pebble DB
opens without migration/reindex.

### P0#1 — header-level fork/Reorg (`internal/p2p/source.go`, `internal/indexer/sync.go`)
- `NextBlocks` no longer rejects a first header that does not extend the local
  tip. It locates the common ancestor via `prev_hash` (skipping leading headers
  already in the local chain, because a block locator is sparse), validates the
  whole alternative branch (format, connectivity, identity hash, Yespower PoW,
  nBits schedule, median-time-past), computes cumulative work over the divergence,
  and only if the peer branch is strictly heavier returns a `*ForkError` carrying
  the ancestor. No index/UTXO/stat/undo state is touched before the indexer
  reorgs. Shorter/lighter branches are ignored (no ban). Deeper-than-guard forks
  are ignored.
- `indexer.Sync` handles `ForkSignal` (interface, avoids import cycle): rolls back
  to the ancestor via `ReorgTo` (which enforces `reorg_depth_guard` and the undo
  window), then continues on the new branch. A too-deep reorg returns
  `ErrReorgTooDeep` and stops live sync with a clear diagnostic (no partial
  rollback). Transient source errors back off.

### P0#2 — transactional header cache (`internal/p2p/source.go`)
- Headers are validated into a local `pending` batch and only committed to the
  `Source.headers` cache after the whole batch passes AND the blocks are fetched.
  Any failure discards the pending batch, so `headers`/anchor/tip are never left
  pointing at an unconfirmed or deleted header. Removed the old
  `byHash/byHeight/tip/genesis` mutable cache and `rollbackCache`.

### P0#3 — early nBits (`internal/consensus/consensus.go`, `internal/p2p/source.go`)
- **Critical consensus bug fixed:** `PowLimit` was transcribed with 64 hex digits
  (2^254) instead of the Yenten value with 60 hex digits (2^238, compact
  `0x1e3fffff`). This made `CheckProofOfWork` accept targets up to 2^254 (too
  easy) and broke the early difficulty rule. Corrected.
- `checkNBits` now compares early heights (≤13) against `PowLimitCompact()`
  (0x1e3fffff) instead of silently passing, and DGW heights against
  `NextWorkRequired`. Added `ValidateCompactTarget` (negative/zero/overflow/
  above-powLimit). PoW is checked on the Yespower hash, not the identity hash.
- Added real-chain test vectors: block 1 → 0x1e3fffff, block 14 (first DGW) →
  0x1e262d82, block 2332483 → 0x1e008869, all matching the live chain.

### P1#4/#5 — real multi-peer + peer management (`internal/p2p/client.go`)
- `Client` is now a `PeerManager`: up to `max_peers` simultaneous independent
  connections, each with its own state and a per-connection request mutex (one
  reader per conn; peers proceed in parallel). Parallel dialing; duplicate
  addresses removed; `max_peers` clamped to 1..64.
- Error classification: `ErrPeerMisbehaving` → disconnect + 10-minute quarantine;
  transient (dial/read/timeout/EOF) → disconnect + exponential backoff with
  jitter (no ban). Headers fail over across healthy peers; block downloads are
  distributed across healthy peers and merged strictly by the requested order.
- Diagnostics: structured logs for connecting/connected/disconnected/quarantined/
  retry/pool status/headers/fork/chainwork/reorg; `Status()` exposes pool state.
  Advertised height is treated as an untrusted hint only.

### P1#6 — dial_retries / enable_live (`internal/config`, `cmd/explorer`, `internal/indexer`)
- `dial_retries` is passed through and controls per-peer dial attempts with
  backoff before moving on (clamped 1..50; 0 → 1).
- `enable_live`: `true` keeps polling after catch-up (continuous fork/reorg
  checks); `false` performs a one-shot catch-up then stops polling (HTTP keeps
  serving the last checkpoint; next start resumes). Wired end-to-end via
  `SyncConfig.EnableLive`.
- Config: JSONC comments now supported; `deploy/config.example.json` documents
  every field with defaults. Validation: `source_mode=p2p` requires
  `verify_pow=true` and at least one peer; `undo_window >= reorg_depth_guard`.

### Tests
- p2p: continuation across packets; fork depth 1/10/100 (heavier → ForkError with
  correct ancestor, then applies after rollback); lighter fork ignored; shorter
  but heavier fork reorgs (chainwork, not height); broken header chain rejected
  and cache untouched; bad PoW rejected; DGW/early nBits unit tests; compact-target
  validation; multi-peer (max_peers=2 of 4), dead-peer failover, bad-peer
  quarantine, block distribution ordering (reverse delivery), reconnect.
- indexer: one-shot Sync stops when caught up; fork Reorg via Sync (shared prefix
  preserved, tip = fork tip); too-deep fork returns ErrReorgTooDeep and leaves the
  DB unchanged.
- config: JSONC stripping, example loads, p2p validation/clamps.
- consensus: real-block NextWorkRequired vectors.
- `go test ./...` → 15 packages ok; `go vet` clean; `go test -race` clean for
  p2p/indexer/config/consensus.

### Live verification (real network)
- v1.1.0 with the user's synced DB (schema v3, p2p, verify_pow=true,
  max_peers=4): connected **3 simultaneous peers** (9 configured), all headers
  passed PoW + nBits + MTP, tip advanced from 2,333,391 to **2,333,429**
  (caught up), `phase=live`, pool status connected=3 healthy=3 quarantined=0, no
  errors. Graceful SIGTERM closed all connections. The DB was advanced by this
  legitimate live sync.

## 2026-11-29 — v1.2.0: web UI redesign

Redesigned the whole web UI (light default + dark toggle, gold accent, English),
keeping the stack (net/http, Go templates, embedded assets) and adding **no new
database queries**.

### Design system (`web/static/style.css`)
- CSS-variable tokens, light `:root` + `[data-theme="dark"]`, gold/amber accent,
  in/out color coding, cards, tables, pills, badges, progress, sparklines, prose,
  pagination, responsive layout (mobile nav, stacked panels), a11y focus states.
- Removed the external-looking look; system font stack + monospace for hashes.

### Layout (`layout.html`)
- Sticky header: SVG coin logo, nav, search, theme toggle (persisted in
  `localStorage`, inline pre-paint script to avoid theme flash), LIVE/SNAPSHOT/
  SYNCING status pill with height, mobile menu toggle.
- Footer with tip/mode, links and API link. Favicon (`favicon.svg`).

### Pages
- **Home**: hero + 6 KPI cards (height, difficulty, hashrate, txs, addresses,
  UTXOs), Latest Blocks, and a side column with Network, Supply (mined supply +
  next halving + progress bar), and Activity sparklines (difficulty and tx/block
  over the loaded blocks).
- **Blocks/Block/Tx/Address/Rich List/Search/About/FAQ/Terms/Privacy/Challenge**
  rebuilt with cards, detail lists, badges, copy-to-clipboard, pagination, rank
  medals, and an in/out colored address history.

### Server-side helpers (`internal/httpapi/present.go`)
- `fmtInt` (thousands, any int type), `fmtYTN`, `fmtDiff`, `fmtHashrate`,
  `fmtCompact`, `fmtTime`, `truncate`, `sparklineSVG` (inline SVG, no chart lib).
- Derived, no-DB values computed from the tip height: `minedSupply`,
  `nextHalvingHeight`, `halvingPct`; status label/class from phase/mode.
- `pageData` gained: NetworkStatus/StatusClass/MinedSupply/NextHalvingHeight/
  HalvingPct/DifficultySpark/TxSpark/TxFee/TxFeeKnown/TxConfirmations.
- Tx page computes fee (sum of known input values − outputs) and confirmations.

### Static assets
- Fixed a pre-existing bug: embedded static files were served at the wrong path
  (404). Now `fs.Sub(embed, "web/static")` + `StripPrefix("/static/")` with a
  long-lived `Cache-Control: immutable` header. Added `app.js` (theme, copy,
  mobile nav) and `favicon.svg`; added a static-asset test.

### Live-phase pill
- `Indexer.SetPhase("live")` persists the live phase once caught up (and again
  after each applied block), so the header pill shows **LIVE** instead of a stale
  "SYNCING". Verified against the real network (`phase=live`, pill `LIVE`).

### Verification
- Live smoke test on the user's synced DB: `/`, `/blocks`, `/block/…`, `/tx/…`,
  `/address/…`, `/richlist`, `/about`, `/faq`, `/terms`, `/privacy`, `/challenge`,
  `/search` → 200; static CSS/JS/favicon → 200 with correct content-type and
  cache header; SEO headers unchanged (home `index,follow`, block
  `noindex,nofollow`); no template errors.
- `go test ./...` → 15 packages ok; `go vet` clean; `go test -race` clean for
  httpapi/indexer/p2p.

## 2026-11-29 — v1.2.1: hashrate formula + address number formatting

Two display bugs reported from a live instance.

### Hashrate was wrong (GH/s instead of KH/s)
`query.GetStats` computed `hashrate = difficulty * 2^32 / 120` — the Bitcoin
formula, which assumes a 2^256-based difficulty. Yenten's `powLimit` is ~2^238,
so this was off by ~2^14 (showed ~3.95 GH/s instead of ~150-250 KH/s).
Fix: `hashrate = BlockProof(bits) / PowTargetSpacing`, where
`BlockProof = 2^256/(target+1)` is the expected work per block — consistent with
the displayed difficulty and the real network rate. Added
`TestBlockProofMatchesDifficulty` (asserts BlockProof is consistent with
difficulty and the hashrate is in the KH/s range).

### Address balances overflowed
Balance/Received/Sent were rendered with full 8-decimal precision
(e.g. `6971304.29996918`), overflowing the KPI cards. Added
`pageData.FormatYTN2` (rounds to 2 decimals with thousands separators) and used it
for the address Balance/Received/Sent cards and the rich-list balance; slightly
reduced the KPI value font and widened cards so large figures fit.

### Verification (live)
- `GET /api/v1/stats` → `hashrate: 150604` (≈150.6 KH/s), difficulty 68.94 —
  correct order of magnitude (previously GH/s).
- Address page (e.g. `YentenDWKCJPE9GVN48ecgW7j73xKN4PW7`): Balance
  `48,279.84`, Received `346,367.26`, Sent `298,087.42` — fits the cards.
- `go test ./...` → 15 packages ok; `go vet` clean.

## 2026-11-29 — v1.2.2: difficulty display matches Yenten Core

Reported: explorer showed `Difficulty 60.90` while the network (Yenten Core
`getdifficulty`) shows `0.004207763…`.

Cause: `consensus.DifficultyFromBits` computed `powLimit/target` (relative to
Yenten's ~2^238 powLimit). Yenten Core's `GetDifficulty` (RPC getdifficulty)
normalizes to the Bitcoin genesis target `0x1d00ffff` (difficulty 1), so the
values are small (~0.002–0.01) and differ by ~2^14.

Fix: reimplemented `DifficultyFromBits` exactly as Bitcoin/Yenten
`GetDifficulty`:
```
shift = (bits >> 24) & 0xff
d = 0x0000ffff / (bits & 0x00ffffff)
while shift < 29: d *= 256
while shift > 29: d /= 256
```
This makes difficulty consistent with the network and with the hashrate formula
(`hashrate = difficulty * 2^32 / 120 = BlockProof/120`, unchanged). Updated
`TestBlockProofMatchesDifficulty` to assert `BlockProof ≈ difficulty*2^32` and
`DifficultyFromBits(0x1d00ffff)==1`.

Live verification: home shows `Difficulty 0.002664`, `Hashrate 95.33 K H/s`;
block 2332483 shows `Difficulty 0.007331`; `/api/v1/stats` and `/api/v1/tip`
return the same small values. `go test ./...` → 15 packages ok; vet clean.

## 2026-11-29 — v1.2.3: startup version banner

- On startup the process now logs its version and mode, e.g.:
  `msg="yenten-explorer starting" version=1.2.3 mode=p2p data_dir=…`
  (in addition to `-version`).
- Verified the difficulty/hashrate convention matches the reference explorer:
  `hashrate = difficulty * 2^32 / 120` (≈ `BlockProof/120`). Example: difficulty
  0.0067 → ~240.6 KH/s, as reported by the other explorer; our live instance at
  difficulty 0.00266 shows ~95.3 KH/s, consistent with the same formula.
- `go test ./...` → 15 packages ok; vet clean.

## 2026-11-29 — v1.2.4: hashrate matches getnetworkhashps (120-block average)

Reported: explorer showed ~348.82 KH/s while the network shows ~243.80 KH/s.

Cause: the previous hashrate used the SPOT tip difficulty divided by the 120s
TARGET spacing (`BlockProof(tip)/120`). Yenten's real network rate (and Core's
`getnetworkhashps`, and other explorers) is computed over a WINDOW using the
ACTUAL timespan:
`hashrate = sum(work of last N blocks) / (time(last) - time(first))`.
With the spot formula and the current DGW difficulty oscillation this read ~43%
high.

Fix (`query.networkHashrate`): sum `consensus.BlockProof(bits)` over the last
`hashrateWindow = 120` blocks (Yenten Core's getnetworkhashps default) and divide
by the actual first→last timestamp span. Verified against the official explorer:

- our `/api/v1/stats` hashrate: 246587 H/s (246.59 KH/s)
- official `explorer.yentencoin.info/api/getnetworkhashps`: 247288 H/s (247.29 KH/s)
- (the user's other explorer showed 243.80 at a slightly different moment)

Also confirmed our chain is canonical: our block hashes at 2333450/2333455/2333480
match `explorer.yentencoin.info` `getblockhash`. The earlier high value was a
transient pre-reorg view; the persisted chain matches the network.

`go test ./...` → 15 packages ok; vet clean.

## 2026-11-29 — v1.2.4: repository, MIT license, GitHub Actions builds

- Published to https://github.com/yentencoin/Yenten-Explorer-Go (module path is
  now `github.com/yentencoin/Yenten-Explorer-Go`; imports updated).
- Added MIT `LICENSE`.
- Added `.github/workflows/build.yml`:
  - `test` on ubuntu-latest (`go vet`, `go test ./...`);
  - `build` inside an `ubuntu:20.04` container (glibc 2.31) → binaries run on
    Ubuntu 20.04+, for `linux/amd64` (native) and `linux/arm64`
    (`gcc-aarch64-linux-gnu` cross);
  - `release` on tags `v*` → GitHub Release with `.tar.gz` + `.sha256`.
- Tagged `v1.2.4`; the release is produced by CI (not from the local `dist/`).

### CI details (same day)

- Container jobs default to `sh` (dash), not bash: `${VAR::7}` and
  `set -o pipefail` failed with exit code 2. Fixed with
  `defaults.run.shell: bash` on the build job and a POSIX-safe version step.
- Cross-compiling cgo (yespower) with `gcc-aarch64-linux-gnu` failed; replaced
  with a native matrix: `ubuntu-latest`/amd64 + `ubuntu-24.04-arm`/arm64, both
  inside `ubuntu:20.04`.
- Tag `v1.2.4` (on the CI-fix commit) built and published the release; assets
  verified: amd64 max `GLIBC_2.14`, arm64 max `GLIBC_2.17`, amd64 runs and
  prints `yenten-explorer 1.2.4`.

## 2026-11-29 — bilingual scripts + README advantages

- `scripts/*.sh`: added an English header/usage block before the existing Russian
  one, so `-h/--help` prints English first, then Russian. Added `-h/--help` to
  `bootstrap.sh`, `fetch-bootstrap.sh`, `run.sh`, `status.sh`, `stop.sh` and
  `install-systemd.sh`; `usage()` now resolves relative paths via `ORIG_PWD`, so
  help works when launched from any directory.
- `scripts/README.md`: English documentation first, then the Russian section.
- `README.md`: added **Why Yenten Explorer** — faster than other explorers,
  lower RAM, minimal disk footprint, simple install, near-instant multithreaded
  sync by reading `blk*.dat` directly.

## 2026-11-29 — example P2P peers and RPC endpoint

- `deploy/config.example.json`: real public Yenten peers (9 seeds) instead of the
  `127.0.0.1` placeholder; RPC url defaults to `http://127.0.0.1:9982/` (user/
  password stay empty in the template — prefer `cookie_file`/env).
- `README.md`: new "Configuration example" section with the peers list and the
  RPC block (example credentials `111`/`222`, marked as placeholders).
- `INSTALL.md`: peers example in §8; RPC examples in §9 (cookie and user/password
  variants, port 9982).
- `readme_full_ru.md`: same examples in the configuration section.
- Verified `config.Load("deploy/config.example.json")`: 9 peers, rpc url parsed.

## 2026-11-29 — v1.2.5: footer GitHub link + refreshed About page

- `pageData` now carries the build version (`appver.Version`), available to every
  template via `baseData`.
- Footer: shows `Version v{{.Version}}` and adds a **GitHub** link to
  https://github.com/yentencoin/Yenten-Explorer-Go.
- About page rewritten: project name, advantages (fast, low RAM, minimal disk,
  easy install, near-instant multithreaded sync), architecture, data model, and
  Source & version links (repo, releases, README/INSTALL).
- Version bumped to **1.2.5** (user_agent, RU doc header updated).

## 2026-12-05 — v1.2.6: CAPTCHA + dark-theme fixes (ported from fix.zip)

Ported the other-LLM fixes, leaving out unrelated multi-coin changes:

- **CAPTCHA rendering**: `pageData.TargetSVG` and `challengeOption.SVG` are now
  `template.HTML`; only trusted fragments from `captcha.SVGPath` (fixed shape
  allowlist) are placed there, so the SVGs are no longer HTML-escaped.
- **CAPTCHA state**: `escEntry.pending` keeps an IP in the CAPTCHA tier after
  escalation until a challenge is solved; `gate` checks pending before the
  normal/elevated limiters; `markPending`/`clearPending` maintain it.
- **IP binding**: `captcha.Service.IssueFor`/`VerifyFor` bind a challenge to the
  client key (HTTP `clientIP`); a challenge cannot be solved from another IP.
- **Logging**: each challenge render logs `client_ip`, `path`, `status`.
- **Dark theme**: the early theme script was inline and blocked by
  `Content-Security-Policy: script-src 'self'`, so the theme reset on every
  navigation. Moved it to `/static/theme.js` (embedded, CSP-allowed).
- Added tests: `TestIssueForBinding`, `TestEscalationPending`.
- `go test ./...` → 15 packages ok; live-checked challenge SVG (raw `<svg>`),
  captcha log line, and `/static/theme.js`.
