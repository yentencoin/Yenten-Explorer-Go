# Yenten chain format and test vectors

This document records the Yenten consensus/serialization facts the explorer relies
on, all derived from **Yenten Core 6.0.4** source (`github.com/yentencoin/yenten`,
tag `6.0.4`) and verified against real blocks from the official bootstrap archive.

## Network constants (mainnet)

From `src/chainparams.cpp`:

| Item | Value |
|------|-------|
| Network magic | `ad 5a eb 9f` |
| Default P2P port | `9981` |
| Protocol version | `70016` |
| COIN | `100000000` (1 YTN = 10^8 units) |
| MaxMoney | `80,000,000 * COIN` |
| Subsidy halving interval | `800000` |
| Genesis hash | `00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab` |
| Genesis merkle | `92874e7221a12cedde2a7335f733ee03f79694355cda3e383d3f531e3cf9672a` |
| Genesis time | `1507032424` |
| Genesis bits | `0x1e3fffff` |
| Genesis nonce | `168808` |
| PoW limit | `0x3fffffffffffffffffffffffffffffffffffffffffffffffffffffffffff` |
| P2PKH version | `78` (addresses start with `Y`) |
| P2SH version | `10` |
| Bech32 HRP | `ytn` |

## Block header

80 bytes, little-endian, identical layout to Bitcoin 0.17:

```
int32   nVersion
uint256 hashPrevBlock   (32 bytes, internal order)
uint256 hashMerkleRoot  (32 bytes, internal order)
uint32  nTime
uint32  nBits
uint32  nNonce
```

### Block identity hash (`CBlockHeader::GetHash`)

`src/primitives/block.cpp`:

```
time = le32(header[68:72])
if time > 1675036800:      # 2023-01-30 00:00:00 UTC
    return SHA256d(header)         # SerializeHash
else:
    return Yespower(header)        # SerializeHashYespower
```

The block identity hash is the `mapBlockIndex` key and the RPC block hash. Before
the 2023 hard fork it equals the Yespower PoW hash.

### Proof-of-work hash (`CBlockHeader::GetPoWHash`)

Always Yespower, using params selected by timestamp (bytes 68..71):

```
if time > 1553904000:      # 2019-03-30
    Yespower v1.0, N=4096, r=16, pers=NULL
else:
    Yespower v0.5, N=4096, r=16, pers="Client Key" (len 10)
```

Yespower is computed over the full 80-byte header. The vendored C sources
(`src/crypto/yespower/*` from Yenten 6.0.4) are used unchanged via CGO; the
`yespower_hash()` wrapper in `yespower.c` performs the timestamp switch, and our
Go binding reproduces it.

## Merkle root

Bitcoin-style: leaves are non-witness TXIDs (SHA256d of the non-witness
transaction serialization); an odd level duplicates the last hash; pairs are
concatenated and double-SHA256'd. `consensus/merkle.cpp`.

## Transactions

Bitcoin 0.17 serialization (`primitives/transaction.h`), including optional
SegWit:

```
int32   nVersion
varint  vin count        # if 0, next byte is a flags byte (witness marker)
[flags if vin count == 0]
vin[]   (outpoint(32+4), CompactSize+scriptSig, uint32 sequence)
varint  vout count
vout[]  (int64 value, CompactSize+scriptPubKey)
[witness stacks if flags & 1]
uint32  nLockTime
```

- **TXID** = SHA256d of the *non-witness* serialization.
- **Witness hash** = SHA256d of the full (with-witness) serialization.
- Coinbase input: prev txid all-zero and prev index `0xffffffff`.

CompactSize and block-index VARINT are **distinct** encodings. Transactions use
CompactSize; the block index LevelDB uses Bitcoin's base-128 `VARINT`
(`serialize.h`). Both are implemented and tested.

## blk*.dat record format

Bitcoin 0.17 block files: each record is

```
[4-byte magic][4-byte LE payload size][payload: serialized block]
```

followed by pre-allocated zero regions and possibly a partially written trailing
record (both handled by the reader). `blocks/index` archaeology confirmed blocks
are stored at `nDataPos` which points at the 80-byte header (i.e. just after the
8-byte record prefix).

## blocks/index LevelDB (offline metadata)

Read-only adapter (`src/txdb.cpp`, `src/chain.h`, `src/dbwrapper.cpp`):

- Key: `'b' || blockhash` (33 bytes).
- Value: `CDiskBlockIndex`: `VARINT(version) VARINT(height) VARINT(status)
  VARINT(nTx) [VARINT(file) if HAVE_DATA|HAVE_UNDO] [VARINT(dataPos) if HAVE_DATA]
  [VARINT(undoPos) if HAVE_UNDO] int32 nVersion, hashPrev(32), hashMerkle(32),
  uint32 nTime, uint32 nBits, uint32 nNonce`.
- Values may be XOR-obfuscated with the `\0obfuscate_key` entry; default is
  all-zero (no obfuscation). Yenten DBs built with `txindex` may differ; standard
  archive has none.
- `last block file`: key `"l"` → uint32 LE.

**Observed reality of the official 6.0.4 archive:** its `blocks/index` LevelDB is
incomplete — although it decodes to 2,332,485 entries, 24 heights near the tip are
missing, so the prev-hash chain from the highest entry breaks. The explorer
therefore does **not** trust `blocks/index` alone for chain selection. Instead it
reconstructs the active chain from the `blk*.dat` header graph by cumulative work
(optionally accelerated by the `hashes/` cache), and uses `blocks/index` only as an
auxiliary cross-check. This satisfies the requirement "if archive metadata is
insufficient, do not guess the chain from record order".

## hashes/ LevelDB (block-identity cache)

Key: the 80-byte header; value: the 32-byte block-identity hash (internal order).
Used to avoid recomputing Yespower for ~2.3M pre-2023 blocks during recovery. Not
chainstate; read-only.

## Test vectors (verified against the real archive and Core sources)

| Check | Expected | Source / test |
|-------|----------|---------------|
| Genesis PoW hash | `00001828d8…cdccab` | `internal/yespower/yespower_test.go` |
| Genesis block hash (parsed) | `00001828d8…cdccab` | `internal/chain/chain_test.go` |
| Genesis merkle | `92874e72…f9672a` | `internal/chain/chain_test.go` |
| Genesis reward | `50 * COIN` | `internal/chain/chain_test.go` |
| Block 1750000 hash | `64fa4888…ce9951` | recovery vs coreindex (dev log) |
| Block 2250000 hash | `a21cdb98…02af10` | recovery vs coreindex (dev log) |
| Block 2332483 (tip) hash | `7c7f8bb3…7930e0` | recovery vs coreindex (dev log) |
| Block 465 intra-block spend | parses & applies | full-slice indexing run |
| Active chain length | 2,332,484 | full recovery run |
| CompactSize / VARINT roundtrip | canonical only | `internal/chain/chain_test.go` |
| Post-fork identity = SHA256d | matches | `TestBlockHashSwitch` |

Bech32 is validated against BIP173 test vector
`bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4` (`internal/script/script_test.go`).
