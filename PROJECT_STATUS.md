# Project status

Updated: 2026-12-05 (v1.2.6). See `DEVELOPMENT_LOG.md` for the dated record and
`DEVELOPMENT_STAGES.md` for per-stage acceptance criteria.

## Current version

**1.2.6** — CAPTCHA fixes: SVG shapes render again (`template.HTML` for trusted
`captcha.SVGPath` fragments), challenges are bound to the client IP
(`IssueFor`/`VerifyFor`), an IP stays in the CAPTCHA tier (`pending`) until it
solves the challenge, and every challenge render is logged (`client_ip`, `path`,
`status`). Dark theme no longer resets on navigation: the early theme script is
now an external `/static/theme.js` (the inline script was blocked by the
`script-src 'self'` CSP). On top of 1.2.5's footer/About and 1.2.4's
network-accurate hashrate (120-block `getnetworkhashps`-style average). Schema
**v3** (unchanged; existing DB opens without migration/reindex).

## Verified (this environment)

- **Build/tests**: `go build ./...`; `go test ./...` → **15 packages ok**;
  `go vet ./...` clean; `go test -race` clean for p2p/indexer/config/consensus;
  `gofmt` clean.
- **Go**: 1.26 (floor from `golang.org/x/*`).
- **Live P2P** against the real Yenten network with the user's synced DB:
  3 simultaneous peers, PoW+nBits+MTP validated, tip advanced and caught up,
  `phase=live`, graceful shutdown closed all connections.
- **Canonical chain**: block hashes at 2333450/2333455/2333480 match
  `explorer.yentencoin.info` `getblockhash`.
- **CI**: `.github/workflows/build.yml` — vet+test on ubuntu-latest; binaries
  built natively per arch inside an `ubuntu:20.04` container (glibc 2.31, so they
  run on 20.04+): `ubuntu-latest`/amd64 and `ubuntu-24.04-arm`/arm64. Tag `v*`
  publishes a GitHub Release with the archives and sha256 sums.
- **Release v1.2.4**: <https://github.com/yentencoin/Yenten-Explorer-Go/releases/tag/v1.2.4>
  — verified `linux/amd64` (max GLIBC_2.14) and `linux/arm64` (max GLIBC_2.17);
  the amd64 binary runs and reports `yenten-explorer 1.2.4`.

## Done

### Web UI (v1.2.0)
- Design system with light/dark themes and a gold accent; responsive layout,
  sticky header, mobile nav, SVG logo/favicon.
- Home: KPI cards, Latest Blocks, Network/Supply panels (mined supply, next
  halving, progress), inline-SVG activity sparklines computed from already-loaded
  data (no new DB queries).
- Styled blocks/block/tx/address/richlist/search/info/challenge pages; fee and
  confirmations on tx; copy-to-clipboard; rank medals; in/out address history.
- LIVE/SNAPSHOT/SYNCING status pill backed by a persisted indexer phase.
- Static assets served correctly (fs.Sub + StripPrefix) with immutable caching.

### Correctness
- **Header-level fork/Reorg**: alternative branches anchored at the common
  ancestor are fully validated (connectivity, identity hash, Yespower PoW, nBits,
  MTP) and compared by **cumulative chainwork** (not height or peer count). Only a
  strictly heavier branch triggers a `ForkError`; the indexer rolls back to the
  ancestor (bounded by `reorg_depth_guard` and the undo window) and applies the new
  branch. No index/UTXO/stat/undo change happens before the reorg. Too-deep forks
  are refused with `ErrReorgTooDeep` and leave the DB untouched.
- **Transactional header cache**: validated batches are committed only after the
  whole batch passes; failures leave the cache unchanged.
- **Early nBits**: fixed a critical `PowLimit` transcription bug (was 2^254, now
  the correct 2^238 / compact `0x1e3fffff`); early blocks are now actually checked
  against `PowLimitCompact`, later blocks against DGW. Real-block vectors pinned.
- **Undo**: aggregated per-address-per-block deltas with exact FirstHeight/
  LastHeight restore (from v1.0.x review, retained).

### P2P
- Real **multi-peer** pool (`max_peers` concurrent connections), per-connection
  request serialization, parallel dialing, duplicate-address removal.
- Misbehavior → disconnect + quarantine; transient → backoff + failover; block
  downloads distributed across peers and merged by requested order.
- `dial_retries` and `enable_live` wired and effective.
- Structured diagnostics and `Status()` pool snapshot.

### Data/queries/performance/HTTP (from v1.0.x review, retained)
- `revertChainStats` (fees, best_height/time); exclusive history pagination;
  deterministic `GetTxInclusion`; global `utxo_count` + `W:` address UTXO index;
  min-heap rich list; HTTP `MaxConns`/`MaxBodyBytes`/expensive semaphore/byte-bounded
  cache with invalidation; bounded SEO bot verification; safe `prune-undo`.

## Known limitations

- **P2P is not a full consensus validator**: it validates PoW, the difficulty
  schedule, header connectivity, timestamps and merkle (indexer), and selects by
  chainwork, but does not reimplement script/signature/BIP validation. Treat it as
  a data source, not a trustless node. P2P requires `verify_pow=true`.
- **Single header chain per poll**: a peer that cannot anchor to the local chain
  is ignored (not banned). Full multi-peer header voting (adopting the heaviest
  across peers) is future work; blocks are already fetched from multiple peers.
- **arm64**: built in CI via `gcc-aarch64-linux-gnu`; the local dev env has no
  aarch64 cross-toolchain, so local builds are amd64-only.
- **Full 2.3M-block reindex** not re-run here (disk); validated by unit/race tests
  and live sync.

## Next tasks

1. Multi-peer header voting (compare chains from several peers before selecting).
2. Compact Block (BIP152) relay.
3. CI release binaries (amd64/arm64) + checksums.
4. Optional Prometheus metrics for peer pool/quarantine.
