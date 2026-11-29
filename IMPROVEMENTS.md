# Improvements and deferred work

Grouped by priority. Only **ideas and deferred/partial features** live here; things
that are complete are described in `PROJECT_STATUS.md`, not here.

Priority: **P0** critical/next · **P1** high · **P2** medium · **P3** nice-to-have.

> **Recently completed (review 2026-11-28, now in PROJECT_STATUS / DEVELOPMENT_LOG):**
> undo per-address aggregation + exact FirstHeight/LastHeight restore; P2P header
> cache/locator/chainwork + PoW/nBits validation + CommonAncestor; GetBlocks
> order/dedup; revertChainStats fees/best_*; exclusive history pagination;
> deterministic GetTxInclusion; global utxo_count + `W:` address UTXO index;
> min-heap rich list; HTTP MaxConns/MaxBodyBytes/expensive semaphore/byte-bounded
> cache; bounded SEO bot verification; bounded+`-dry-run` prune-undo; Go 1.26
> reconciliation. Schema bumped to v3.

---

## P1 — High value

### Multi-peer header voting (heaviest across peers)
- Benefit: robustness against a single lying/stale peer for *header* selection.
- Status: v1.1.0 already implements a real multi-peer pool (concurrent
  connections, quarantine/backoff, block distribution) and validates/compares a
  peer's branch by cumulative chainwork. Remaining work: consult several peers'
  `getheaders` and adopt the heaviest header chain across peers in one decision.
- Difficulty: medium. Depends on: current PeerManager + Source.

### Automated load/soak test harness
- Benefit: produce measurable numbers (RAM, goroutines, cache size, p95 latency)
  under sustained concurrent block/tx/address reads during ongoing indexing, as
  required by the spec's load-test criterion.
- Difficulty: medium. Drive the HTTP server with many virtual clients while the
  archive indexer runs; collect Prometheus-format metrics and Go runtime stats.
- Depends on: metrics endpoint, full index on adequate hardware.

### CI release builds (amd64 + arm64) with checksums
- Benefit: reproducible binary builds and the arm64 deliverable that this
  environment could not produce (no aarch64 C toolchain here).
- Difficulty: low–medium. GitHub Actions matrix with `gcc-aarch64-linux-gnu`, run
  `go test ./...`, attach signed artifacts + SHA-256.
- Depends on: repository CI.

## P2 — Medium

### Compact Block (BIP152) download
- Benefit: lower P2P bandwidth/latency for live blocks.
- Difficulty: medium. Implement `sendcmpct`/`cmpctblock`/`blocktxn` with fallback
  to `getdata`.
- Depends on: P2P client.

### Prometheus exporter parity + Grafana dashboard
- Benefit: richer operational visibility (per-route latency, cache hit rate,
  reorg counters, peer health).
- Difficulty: low. Extend `internal/metrics` with histograms and add a dashboard.

### Persistent address→UTXO secondary index
- Benefit: O(1) address UTXO listing instead of scanning the UTXO namespace.
- Difficulty: medium (another key space + maintenance in apply/undo). Reduces the
  cost of the `UTXOsForAddress` path and the background rich-list scan.

### Configurable response-cache invalidation on new block
- Benefit: correctness/latency balance. Currently a bounded TTL cache exists;
  wire explicit flush on tip change/reorg for immediate freshness on dynamic
  pages.
- Difficulty: low. Hook indexer tip-change callback to `respCache.flush()`.

## P3 — Nice to have

### Mempool view
- Benefit: show unconfirmed transactions. Requires subscribing to P2P `inv`/`tx`
  and maintaining a bounded mempool; the spec marks `/mempool` as non-indexable.
- Difficulty: high.

### Charts (difficulty, hashrate, tx rate over time)
- Benefit: richer home page. Aggregate daily stats in the background job and
  render lightweight SVG.
- Difficulty: medium.

### Multi-language UI
- Benefit: accessibility. Template i18n with embedded message catalogs.
- Difficulty: low–medium.

### Historical fiat price display
- Benefit: convenience. Optional, external price feed; must never affect money
  math (display only).
- Difficulty: low, but introduces an external dependency; keep optional.

### Pebble checkpoint-based hot backups
- Benefit: online consistent backups. Expose an admin-only command using
  `store.Checkpoint` while serving.
- Difficulty: low (API already has `Checkpoint`), needs an admin interface.

## Technical debt

- The archive `blocks/index` reader assumes no obfuscation or a present
  `\0obfuscate_key`; it does not parse `txindex`-variant DBs (unsupported by
  design — standard archive is used). Documented in `docs/CHAIN_FORMAT.md`.
- `UndoRecord` is JSON-encoded for simplicity; fine for cold reorg data, could be
  a compact binary encoding later.
- Some helper functions (`WithTimeout`, `chainworkSum`, `sortHashes`) exist for
  tests/symmetry and are not on hot paths; could be removed if unused.
