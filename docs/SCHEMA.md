# Pebble schema (v3)

The explorer stores everything in one Pebble directory. The key/value format is
versioned (`M:version`, currently **3**). All multi-byte integers in **keys** are
big-endian so lexicographic order matches numeric order. Amounts are `int64`
minimal units (never floats). Hashes are stored in **internal byte order**; the
display form is the reversed hex (`chain.Hash.String()`).

> **v3 changes** (vs v2): added the address-scoped UTXO secondary index
> `W:address_id|txid|vout` (so listing an address's UTXOs is O(its UTXOs), not
> O(global set)); undo `AddressDelta` is now **aggregated to one entry per address
> per block** and stores the pre-block `FirstHeight`/`LastHeight` plus `BlockFees`
> (correct rollback of balances and stats); added the global `S:utxo_count` stat.
>
> **v2** (vs v1): transactions are stored once as raw bytes under `T:` (the
> `I:`/`O:` per-input/per-output keys are gone, decoded from `T:` on demand);
> address history uses a compact **address ID** with inverted height/index; undo
> is pruned to a rolling window; Zstd compression is enabled on every LSM level.
>
> A v2 database cannot be opened by the v3 binary — run
> `yenten-explorer -reset-index` to re-index.

| Prefix | Namespace | Key layout | Value |
|--------|-----------|------------|-------|
| `M` | meta | `M` + name | version, tip, indexer state, address counter |
| `B` | block | `B` + height(8) | `BlockRecord` |
| `G` | block-by-hash | `G` + blockhash(32) | `BlockLocator` (height+file+pos+size) |
| `H` | height→hash | `H` + height(8) | hash(32) |
| `T` | transaction | `T` + txid(32) | **raw serialized transaction** (incl. witness) |
| `C` | tx inclusion | `C` + txid(32) + blockhash(32) | height(8)+txpos(4) |
| `L` | block tx list | `L` + height(8) + txpos(4) | txid(32) |
| `U` | UTXO | `U` + txid(32) + index(4) | value(8)+height(8)+addrID(4)+flags(1)+type |
| `A` | addr→id | `A` + version(1) + hash160(20) | address_id(4) |
| `a` | id→addr | `a` + address_id(4) | version(1) + hash160(20) |
| `V` | addr aggregate | `V` + address_id(4) | received/sent/balance/count/first/last |
| `W` | addr UTXO idx | `W` + address_id(4) + txid(32) + vout(4) | (empty) |
| `R` | addr history | `R` + address_id(4) + ~height(8) + ~txpos(4) | received(8)+sent(8) |
| `S` | stats | `S` + name | int64 / richlist blob |
| `X` | undo | `X` + height(8) | `UndoRecord` (JSON), pruned to window |

## Why these choices

- **`T:` stores the raw transaction once.** Previously every input and output was
  a separate `I:`/`O:` key (~11M keys at 130k blocks). Now inputs/outputs are
  decoded from the stored bytes on demand, eliminating the two largest key
  families. This is the main structural saving besides undo.
- **`C:` links txid↔block with the block hash in the key.** A transaction can
  appear in more than one block (alternative branches during a reorg, or the
  historical BIP30 duplicate-coinbase case); including the block hash keeps those
  occurrences distinct instead of colliding.
- **`L:` keeps the block's transaction order.** A block's transactions are
  contiguous and traversable in order; the tx page decodes each from `T:`.
- **Address identity = (version byte, 20-byte HASH160).** P2PKH (version 78),
  P2SH (version 10) and witness-v0 (version 0) with the same HASH160 are
  **distinct** addresses. Storing only the hash would merge them incorrectly.
  Address IDs are small integers, so `R:`/`V:` keys are compact and never repeat
  the address string.
- **`R:` history: one entry per (address, transaction), newest first.** Height and
  txpos are stored inverted (~), so a forward iterator yields newest-first
  directly. Multiple inputs/outputs of the same address in one transaction are
  **aggregated** into the single entry's `received`/`sent`. The txid is resolved
  from `L:` at `(height, txpos)`; amounts are recomputed from `T:` when needed.
  A compact `received(8)+sent(8)` value is stored (vs. an empty value) because it
  makes the address history page a single read per row instead of decoding the
  full transaction — measured faster with negligible size cost.
- **Undo is pruned to a rolling window** (`indexer.undo_window`, default 5000).
  Undo is only needed to revert recent blocks; keeping it for the whole chain was
  56% of database size.

## Value encodings

All defined in `internal/schema/values.go`. Addresses are referenced by ID in hot
records (UTXO, history, aggregate); the full identity is stored once in `A:`/`a:`.

## Atomicity and crash safety

Each block is applied in a single Pebble batch that includes block data, all
index entries, undo data, **and** the new `chaintip` and address-id counter. On
restart the tip and data are always consistent: either a block is fully present
or absent. Bulk import uses `NoSync` commits for throughput, then a final
`Flush()` before live mode; the live tail uses `Sync`.

## Undo / reorg

Rollback (`internal/indexer/reorg.go`) reverts the tip block using its `X` record:
deletes created UTXOs, recreates spent ones, subtracts address aggregates and
removes `R` history entries, deletes `T`/`C`/`L`/`B`/`G`/`H` records, and
rewrites `chaintip` — all in one batch. Reorgs deeper than the undo window cannot
be reverted (the guard prevents this by default).

## Compression

`store.Open` calls `pebble.Options.ApplyCompressionSettings(UniformDBCompressionSettings(sstable.ZstdCompression))`,
enabling **Zstd (level 3) on all LSM levels**. This is verified in the persisted
`OPTIONS-*` file (`compression=ZSTD` per level).
