// Package schema defines the versioned binary key/value format used in Pebble.
//
// Key layout (all multi-byte integers are big-endian so that lexicographic
// ordering matches numeric ordering):
//
//	Prefix 1 byte.
//
//	M: meta            M | name
//	B: block           B | height(8)                                  -> BlockRecord
//	G: block-by-hash   G | blockhash(32)                             -> height(8)+file(4)+pos(8)+size(4)
//	H: height->hash    H | height(8)                                 -> hash(32)
//	T: transaction     T | txid(32)                                  -> raw serialized tx (incl. witness)
//	C: tx inclusion    C | txid(32) | blockhash(32)                  -> height(8)+txpos(4)
//	L: block tx list   L | height(8) | txpos(4)                      -> txid(32)
//	U: UTXO            U | txid(32) | index(4)                       -> value(8)+height(8)+addrID(4)+flags(1)
//	A: address -> id   A | version(1) | hash160(20)                  -> address_id(4)
//	a: id -> address   a | address_id(4)                             -> version(1)+hash160(20)
//	V: address aggregate V | address_id(4)                           -> received/sent/balance/count/first/last
//	R: address history R | address_id(4) | ~height(8) | ~txpos(4)    -> received(8)+sent(8)
//	S: stats           S | name
//	X: undo            X | height(8)                                 -> UndoRecord
//
// Notes:
//   - Transactions are stored once as raw bytes under T:. Inputs and outputs are
//     decoded from T: on demand; the I: and O: indexes are removed. This is the
//     single largest size saving besides pruneable undo.
//   - Block->tx ordering is kept in L: so a block's transactions are contiguous
//     and traversable in order.
//   - C: links a txid to the block(s) that include it. The key includes the block
//     hash so a transaction that appears in more than one block (alternative
//     branch during a reorg, or the historical BIP30 duplicate-coinbase case) can
//     have multiple occurrences without collision.
//   - Address identity is (version_byte, 20-byte-hash160), NOT just the hash: a
//     P2PKH (version 78) and a P2SH (version 10) with identical hash160 are
//     distinct addresses. Address IDs are small integers, so history keys are
//     compact and the full address string is never stored per record.
//   - R: history uses inverted height and inverted tx index so a forward
//     iterator yields newest-first entries directly (cursor pagination).
package schema

import (
	"encoding/binary"
	"fmt"
)

// SchemaVersion is the on-disk schema version. Bump on incompatible changes.
// v3 added the address-scoped UTXO secondary index (W:), the aggregated undo
// AddressDelta (one per address per block with pre-block FirstHeight/LastHeight
// and BlockFees), and global utxo_count stat. A v2 database must be reindexed
// (yenten-explorer -reset-index) — the layouts are not compatible.
const SchemaVersion uint32 = 3

// Key prefixes.
const (
	PrefixMeta        byte = 'M'
	PrefixBlock       byte = 'B'
	PrefixBlockHash   byte = 'G'
	PrefixHeight      byte = 'H'
	PrefixTx          byte = 'T'
	PrefixTxIncl      byte = 'C'
	PrefixBlockTx     byte = 'L'
	PrefixUTXO        byte = 'U'
	PrefixAddrReg     byte = 'A'
	PrefixAddrRev     byte = 'a'
	PrefixAddrAgg     byte = 'V'
	PrefixAddrHistory byte = 'R'
	PrefixAddrUTXO    byte = 'W'
	PrefixStats       byte = 'S'
	PrefixUndo        byte = 'X'
)

// Meta keys (suffix after PrefixMeta).
var (
	MetaSchemaVersion = metaKey("version")
	MetaChainTip      = metaKey("chaintip")      // height(8)+hash(32)
	MetaIndexerState  = metaKey("indexer_state") // JSON IndexerState
	MetaSourceMode    = metaKey("source_mode")   // "archive"|"p2p"|"rpc"
	MetaAddrCounter   = metaKey("addr_counter")  // uint32 next address id
)

func metaKey(name string) []byte {
	return append([]byte{PrefixMeta}, name...)
}

// ---- blocks ----

// BlockKey returns B|height.
func BlockKey(height int64) []byte {
	return beKey(PrefixBlock, uint64(height))
}

// BlockHashKey returns G|blockhash.
func BlockHashKey(hash [32]byte) []byte {
	k := make([]byte, 0, 33)
	k = append(k, PrefixBlockHash)
	k = append(k, hash[:]...)
	return k
}

// HeightKey returns H|height.
func HeightKey(height int64) []byte {
	return beKey(PrefixHeight, uint64(height))
}

// BlockTxKey returns L|height|txpos.
func BlockTxKey(height int64, txPos uint32) []byte {
	k := make([]byte, 0, 13)
	k = append(k, PrefixBlockTx)
	k = binary.BigEndian.AppendUint64(k, uint64(height))
	k = binary.BigEndian.AppendUint32(k, txPos)
	return k
}

// BlockTxPrefix returns L|height for prefix scans.
func BlockTxPrefix(height int64) []byte {
	k := make([]byte, 0, 9)
	k = append(k, PrefixBlockTx)
	k = binary.BigEndian.AppendUint64(k, uint64(height))
	return k
}

// ---- transactions ----

// TxKey returns T|txid.
func TxKey(txid [32]byte) []byte {
	k := make([]byte, 0, 33)
	k = append(k, PrefixTx)
	k = append(k, txid[:]...)
	return k
}

// TxInclKey returns C|txid|blockhash.
func TxInclKey(txid, blockHash [32]byte) []byte {
	k := make([]byte, 0, 65)
	k = append(k, PrefixTxIncl)
	k = append(k, txid[:]...)
	k = append(k, blockHash[:]...)
	return k
}

// TxInclPrefix returns C|txid for prefix scans over a tx's occurrences.
func TxInclPrefix(txid [32]byte) []byte {
	k := make([]byte, 0, 33)
	k = append(k, PrefixTxIncl)
	k = append(k, txid[:]...)
	return k
}

// ---- UTXO ----

// UTXOKey returns U|txid|index.
func UTXOKey(txid [32]byte, index uint32) []byte {
	k := make([]byte, 0, 37)
	k = append(k, PrefixUTXO)
	k = append(k, txid[:]...)
	k = binary.BigEndian.AppendUint32(k, index)
	return k
}

// ---- addresses ----

// AddrIdentity is the 21-byte address identity: version byte + HASH160.
// P2PKH uses version 78, P2SH version 10, witness-v0 program version 0.
type AddrIdentity [21]byte

// MakeAddrIdentity builds an identity from a version byte and 20-byte hash.
func MakeAddrIdentity(version byte, h160 [20]byte) AddrIdentity {
	var a AddrIdentity
	a[0] = version
	copy(a[1:], h160[:])
	return a
}

// Version returns the version byte.
func (a AddrIdentity) Version() byte { return a[0] }

// Hash160 returns the 20-byte hash.
func (a AddrIdentity) Hash160() [20]byte {
	var h [20]byte
	copy(h[:], a[1:])
	return h
}

// AddrID is a compact address identifier assigned by the indexer.
type AddrID uint32

// AddrRegKey returns A|version|hash160.
func AddrRegKey(id AddrIdentity) []byte {
	k := make([]byte, 0, 22)
	k = append(k, PrefixAddrReg)
	k = append(k, id[:]...)
	return k
}

// AddrRevKey returns a|address_id.
func AddrRevKey(aid AddrID) []byte {
	k := make([]byte, 0, 5)
	k = append(k, PrefixAddrRev)
	k = binary.BigEndian.AppendUint32(k, uint32(aid))
	return k
}

// AddrAggKey returns V|address_id.
func AddrAggKey(aid AddrID) []byte {
	k := make([]byte, 0, 5)
	k = append(k, PrefixAddrAgg)
	k = binary.BigEndian.AppendUint32(k, uint32(aid))
	return k
}

// AddrAggPrefix / AddrRevPrefix return the full namespace prefixes for scans.
func AddrAggPrefix() []byte { return []byte{PrefixAddrAgg} }
func AddrRevPrefix() []byte { return []byte{PrefixAddrRev} }

// EncodeAddrID / DecodeAddrID for the A: value.
func EncodeAddrID(aid AddrID) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(aid))
	return b
}

func DecodeAddrID(b []byte) (AddrID, error) {
	if len(b) < 4 {
		return 0, fmt.Errorf("schema: address id too short")
	}
	return AddrID(binary.BigEndian.Uint32(b)), nil
}

// AddrRevValue is the a: value (the identity).
func EncodeAddrRev(id AddrIdentity) []byte {
	return id[:]
}

func DecodeAddrRev(b []byte) (AddrIdentity, error) {
	var id AddrIdentity
	if len(b) < 21 {
		return id, fmt.Errorf("schema: address identity too short")
	}
	copy(id[:], b[:21])
	return id, nil
}

// AddrHistoryKey returns R|address_id|~height|~txpos. Inverting height and txpos
// (bitwise NOT) makes a forward iterator return newest-first.
func AddrHistoryKey(aid AddrID, height int64, txPos uint32) []byte {
	k := make([]byte, 0, 17)
	k = append(k, PrefixAddrHistory)
	k = binary.BigEndian.AppendUint32(k, uint32(aid))
	k = binary.BigEndian.AppendUint64(k, ^uint64(height))
	k = binary.BigEndian.AppendUint32(k, ^txPos)
	return k
}

// AddrHistoryPrefix returns R|address_id for prefix scans.
func AddrHistoryPrefix(aid AddrID) []byte {
	k := make([]byte, 0, 5)
	k = append(k, PrefixAddrHistory)
	k = binary.BigEndian.AppendUint32(k, uint32(aid))
	return k
}

// AddrHistoryKeyParts extracts (address_id, height, txpos) from an R key.
func AddrHistoryKeyParts(k []byte) (aid AddrID, height int64, txPos uint32, ok bool) {
	if len(k) != 17 || k[0] != PrefixAddrHistory {
		return 0, 0, 0, false
	}
	aid = AddrID(binary.BigEndian.Uint32(k[1:5]))
	height = int64(^binary.BigEndian.Uint64(k[5:13]))
	txPos = ^binary.BigEndian.Uint32(k[13:17])
	return aid, height, txPos, true
}

// ---- stats / meta / undo ----

// StatsKey returns S|name.
func StatsKey(name string) []byte {
	return append([]byte{PrefixStats}, name...)
}

// UndoKey returns X|height.
func UndoKey(height int64) []byte {
	return beKey(PrefixUndo, uint64(height))
}

func beKey(prefix byte, v uint64) []byte {
	k := make([]byte, 9)
	k[0] = prefix
	binary.BigEndian.PutUint64(k[1:], v)
	return k
}

// PrefixEnd returns the smallest key greater than every key with the given
// prefix, suitable for use as an exclusive range end.
func PrefixEnd(prefix []byte) []byte {
	end := make([]byte, len(prefix))
	copy(end, prefix)
	for i := len(end) - 1; i >= 0; i-- {
		if end[i] < 0xff {
			end[i]++
			return end[:i+1]
		}
	}
	return nil // all 0xff: no upper bound
}

// ---- small helpers ----

// EncodeU64 / DecodeU64 big-endian helpers.
func EncodeU64(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

func DecodeU64(b []byte) (uint64, error) {
	if len(b) < 8 {
		return 0, fmt.Errorf("schema: short u64")
	}
	return binary.BigEndian.Uint64(b), nil
}

// AddrUTXOKey returns W|address_id|txid(32)|vout(4): the address-scoped UTXO
// secondary index so listing an address's UTXOs does not scan the whole U: set.
func AddrUTXOKey(aid AddrID, txid [32]byte, vout uint32) []byte {
	k := make([]byte, 0, 41)
	k = append(k, PrefixAddrUTXO)
	k = binary.BigEndian.AppendUint32(k, uint32(aid))
	k = append(k, txid[:]...)
	k = binary.BigEndian.AppendUint32(k, vout)
	return k
}

// AddrUTXOPrefix returns W|address_id for prefix scans.
func AddrUTXOPrefix(aid AddrID) []byte {
	k := make([]byte, 0, 5)
	k = append(k, PrefixAddrUTXO)
	k = binary.BigEndian.AppendUint32(k, uint32(aid))
	return k
}

// AddrUTXOPrefixAll returns the whole W: namespace for global scans.
func AddrUTXOPrefixAll() []byte { return []byte{PrefixAddrUTXO} }
