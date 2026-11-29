package schema

import (
	"encoding/binary"
	"encoding/json"
	"fmt"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// BlockRecord is stored under B|height.
type BlockRecord struct {
	Hash       chain.Hash
	PrevHash   chain.Hash
	MerkleRoot chain.Hash
	Height     int64
	Version    int32
	Time       uint32
	Bits       uint32
	Nonce      uint32
	TxCount    uint32
	Size       uint32
	File       uint32 // blk file number (source location, informational)
	FileOffset uint64 // offset of the block data within the file
}

// EncodeBlockRecord encodes a BlockRecord.
func EncodeBlockRecord(r *BlockRecord) []byte {
	b := make([]byte, 0, 140)
	b = append(b, r.Hash[:]...)
	b = append(b, r.PrevHash[:]...)
	b = append(b, r.MerkleRoot[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(r.Height))
	b = binary.BigEndian.AppendUint32(b, uint32(r.Version))
	b = binary.BigEndian.AppendUint32(b, r.Time)
	b = binary.BigEndian.AppendUint32(b, r.Bits)
	b = binary.BigEndian.AppendUint32(b, r.Nonce)
	b = binary.BigEndian.AppendUint32(b, r.TxCount)
	b = binary.BigEndian.AppendUint32(b, r.Size)
	b = binary.BigEndian.AppendUint32(b, r.File)
	b = binary.BigEndian.AppendUint64(b, r.FileOffset)
	return b
}

// DecodeBlockRecord decodes a BlockRecord.
func DecodeBlockRecord(b []byte) (*BlockRecord, error) {
	if len(b) < 140 {
		return nil, fmt.Errorf("schema: block record too short: %d", len(b))
	}
	r := &BlockRecord{}
	copy(r.Hash[:], b[0:32])
	copy(r.PrevHash[:], b[32:64])
	copy(r.MerkleRoot[:], b[64:96])
	r.Height = int64(binary.BigEndian.Uint64(b[96:104]))
	r.Version = int32(binary.BigEndian.Uint32(b[104:108]))
	r.Time = binary.BigEndian.Uint32(b[108:112])
	r.Bits = binary.BigEndian.Uint32(b[112:116])
	r.Nonce = binary.BigEndian.Uint32(b[116:120])
	r.TxCount = binary.BigEndian.Uint32(b[120:124])
	r.Size = binary.BigEndian.Uint32(b[124:128])
	r.File = binary.BigEndian.Uint32(b[128:132])
	r.FileOffset = binary.BigEndian.Uint64(b[132:140])
	return r, nil
}

// BlockLocator is stored under G|hash and points at the block's height + data
// location.
type BlockLocator struct {
	Height int64
	File   uint32
	Offset uint64
	Size   uint32
}

// EncodeBlockLocator encodes a BlockLocator.
func EncodeBlockLocator(l *BlockLocator) []byte {
	b := make([]byte, 0, 24)
	b = binary.BigEndian.AppendUint64(b, uint64(l.Height))
	b = binary.BigEndian.AppendUint32(b, l.File)
	b = binary.BigEndian.AppendUint64(b, l.Offset)
	b = binary.BigEndian.AppendUint32(b, l.Size)
	return b
}

// DecodeBlockLocator decodes a BlockLocator.
func DecodeBlockLocator(b []byte) (*BlockLocator, error) {
	if len(b) < 24 {
		return nil, fmt.Errorf("schema: block locator too short")
	}
	return &BlockLocator{
		Height: int64(binary.BigEndian.Uint64(b[0:8])),
		File:   binary.BigEndian.Uint32(b[8:12]),
		Offset: binary.BigEndian.Uint64(b[12:20]),
		Size:   binary.BigEndian.Uint32(b[20:24]),
	}, nil
}

// TxInclusion is stored under C|txid|blockhash. It records where a transaction
// is included so the block/tx cross-links resolve without scanning.
type TxInclusion struct {
	Height int64
	TxPos  uint32
}

// EncodeTxInclusion encodes a TxInclusion.
func EncodeTxInclusion(t *TxInclusion) []byte {
	b := make([]byte, 0, 12)
	b = binary.BigEndian.AppendUint64(b, uint64(t.Height))
	b = binary.BigEndian.AppendUint32(b, t.TxPos)
	return b
}

// DecodeTxInclusion decodes a TxInclusion.
func DecodeTxInclusion(b []byte) (*TxInclusion, error) {
	if len(b) < 12 {
		return nil, fmt.Errorf("schema: tx inclusion too short")
	}
	return &TxInclusion{
		Height: int64(binary.BigEndian.Uint64(b[0:8])),
		TxPos:  binary.BigEndian.Uint32(b[8:12]),
	}, nil
}

// ---- UTXO ----

// UTXOValue is stored under U|txid|index. The address is referenced by ID (not
// the full string) to keep the hot UTXO set compact.
type UTXOValue struct {
	Value      int64
	Height     int64
	AddrID     AddrID
	ScriptType string
	IsCoinbase bool
	// HasAddr reports whether AddrID is meaningful (false for non-standard
	// scripts that have no canonical address).
	HasAddr bool
}

// EncodeUTXOValue encodes a UTXOValue.
func EncodeUTXOValue(r *UTXOValue) []byte {
	b := make([]byte, 0, 8+8+4+1+1+2+len(r.ScriptType))
	b = binary.BigEndian.AppendUint64(b, uint64(r.Value))
	b = binary.BigEndian.AppendUint64(b, uint64(r.Height))
	b = binary.BigEndian.AppendUint32(b, uint32(r.AddrID))
	var flags byte
	if r.IsCoinbase {
		flags |= 1
	}
	if r.HasAddr {
		flags |= 2
	}
	b = append(b, flags)
	b = appendString(b, r.ScriptType)
	return b
}

// DecodeUTXOValue decodes a UTXOValue.
func DecodeUTXOValue(b []byte) (*UTXOValue, error) {
	if len(b) < 22 {
		return nil, fmt.Errorf("schema: utxo too short: %d", len(b))
	}
	r := &UTXOValue{}
	r.Value = int64(binary.BigEndian.Uint64(b[0:8]))
	r.Height = int64(binary.BigEndian.Uint64(b[8:16]))
	r.AddrID = AddrID(binary.BigEndian.Uint32(b[16:20]))
	r.IsCoinbase = b[20]&1 == 1
	r.HasAddr = b[20]&2 == 2
	typ, _, err := readString(b, 21)
	if err != nil {
		return nil, err
	}
	r.ScriptType = typ
	return r, nil
}

// ---- address aggregate ----

// AddressAgg is stored under V|address_id: the running aggregated balance and
// counter history for an address. Amounts are int64 minimal units.
type AddressAgg struct {
	Received    int64
	Sent        int64
	Balance     int64
	TxCount     uint64
	FirstHeight int64
	LastHeight  int64
}

// EncodeAddressAgg encodes an AddressAgg.
func EncodeAddressAgg(a *AddressAgg) []byte {
	b := make([]byte, 0, 56)
	b = binary.BigEndian.AppendUint64(b, uint64(a.Received))
	b = binary.BigEndian.AppendUint64(b, uint64(a.Sent))
	b = binary.BigEndian.AppendUint64(b, uint64(a.Balance))
	b = binary.BigEndian.AppendUint64(b, a.TxCount)
	b = binary.BigEndian.AppendUint64(b, uint64(a.FirstHeight))
	b = binary.BigEndian.AppendUint64(b, uint64(a.LastHeight))
	return b
}

// DecodeAddressAgg decodes an AddressAgg.
func DecodeAddressAgg(b []byte) (*AddressAgg, error) {
	if len(b) < 48 {
		return nil, fmt.Errorf("schema: address agg too short")
	}
	return &AddressAgg{
		Received:    int64(binary.BigEndian.Uint64(b[0:8])),
		Sent:        int64(binary.BigEndian.Uint64(b[8:16])),
		Balance:     int64(binary.BigEndian.Uint64(b[16:24])),
		TxCount:     binary.BigEndian.Uint64(b[24:32]),
		FirstHeight: int64(binary.BigEndian.Uint64(b[32:40])),
		LastHeight:  int64(binary.BigEndian.Uint64(b[40:48])),
	}, nil
}

// ---- address history ----

// HistoryEntry is stored under R|address_id|~height|~txpos. It holds the net
// per-transaction received/sent for the address (aggregated across multiple
// inputs/outputs of the same tx). Zero-value (nil) history is also supported by
// callers that can re-derive amounts from T: + L:; this struct is used when the
// compact value is written.
type HistoryEntry struct {
	Received int64
	Sent     int64
}

// EncodeHistoryEntry encodes a HistoryEntry.
func EncodeHistoryEntry(h *HistoryEntry) []byte {
	b := make([]byte, 0, 16)
	b = binary.BigEndian.AppendUint64(b, uint64(h.Received))
	b = binary.BigEndian.AppendUint64(b, uint64(h.Sent))
	return b
}

// DecodeHistoryEntry decodes a HistoryEntry. An empty value decodes to zeroes.
func DecodeHistoryEntry(b []byte) (*HistoryEntry, error) {
	h := &HistoryEntry{}
	if len(b) == 0 {
		return h, nil
	}
	if len(b) < 16 {
		return nil, fmt.Errorf("schema: history entry too short")
	}
	h.Received = int64(binary.BigEndian.Uint64(b[0:8]))
	h.Sent = int64(binary.BigEndian.Uint64(b[8:16]))
	return h, nil
}

// ---- undo ----

// UndoRecord stored under X|height; captures everything needed to revert a block.
type UndoRecord struct {
	Height int64
	// BlockFees is the total fees paid in this block (sum of non-coinbase
	// input-value minus output-value), used to reverse total_fees on rollback.
	BlockFees int64
	// SpentUTXOs are the outputs consumed by block transactions, with enough
	// data to recreate them on rollback.
	SpentUTXOs []UndoUTXO
	// CreatedOutpoints are the outputs created by the block (to delete on rollback).
	CreatedOutpoints [][36]byte // txid(32)+index(4)
	// AddressDeltas captures per-address aggregates to reverse (one per addrID).
	AddressDeltas []AddressDelta
	TxIDs         []chain.Hash
}

type UndoUTXO struct {
	TxID       chain.Hash
	Index      uint32
	Value      int64
	Height     int64
	AddrID     AddrID
	HasAddr    bool
	ScriptType string
	IsCoinbase bool
}

// AddressDelta captures the *aggregated* per-address change for one block (one
// entry per AddrID, regardless of how many transactions touched it), plus the
// pre-block aggregate metadata so rollback restores FirstHeight/LastHeight exactly
// without scanning. HistoryHeights/HistoryPos list every (height, txpos) history
// key created for this address in the block so rollback deletes them all.
type AddressDelta struct {
	AddrID   AddrID
	TxCount  int64 // number of history entries (one per transaction) added
	Received int64
	Sent     int64
	Balance  int64
	// PrevFirstHeight / PrevLastHeight are the aggregate's FirstHeight/LastHeight
	// *before* this block was applied (-1 / 0 sentinel when the address was new).
	PrevFirstHeight int64
	PrevLastHeight  int64
	// IsNew is true when the address had no aggregate before this block (so a
	// rollback deletes the aggregate entirely).
	IsNew bool
	// HistoryHeights/HistoryPos list (height, txpos) history keys created.
	HistoryHeights []int64
	HistoryPos     []uint32
}

// EncodeUndo encodes an UndoRecord using JSON (cold data; only read during a
// reorg within the undo window). Address IDs are small, keeping this compact.
func EncodeUndo(u *UndoRecord) ([]byte, error) {
	return json.Marshal(u)
}

// DecodeUndo decodes an UndoRecord.
func DecodeUndo(b []byte) (*UndoRecord, error) {
	var u UndoRecord
	if err := json.Unmarshal(b, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// IndexerState is the persisted indexer progress under M|indexer_state.
type IndexerState struct {
	Mode             string `json:"mode"`  // archive|p2p|rpc
	Phase            string `json:"phase"` // syncing|live|snapshot
	TipHeight        int64  `json:"tip_height"`
	TipHash          string `json:"tip_hash"`
	SourceTipHeight  int64  `json:"source_tip_height"`
	BootstrapFound   int64  `json:"bootstrap_found"` // records scanned during archive index
	LastBlockTime    uint32 `json:"last_block_time"`
	UpdatedUnix      int64  `json:"updated_unix"`
	ArchiveMinHeight int64  `json:"archive_min_height"`
	ArchiveMaxHeight int64  `json:"archive_max_height"`
}

// EncodeIndexerState encodes an IndexerState as JSON.
func EncodeIndexerState(s *IndexerState) ([]byte, error) {
	return json.Marshal(s)
}

// DecodeIndexerState decodes an IndexerState.
func DecodeIndexerState(b []byte) (*IndexerState, error) {
	var s IndexerState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// ---- small helpers ----

func appendString(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

func readString(b []byte, off int) (string, int, error) {
	n, m := binary.Uvarint(b[off:])
	if m <= 0 {
		return "", 0, fmt.Errorf("schema: bad string length")
	}
	off += m
	if off+int(n) > len(b) {
		return "", 0, fmt.Errorf("schema: string overruns buffer")
	}
	return string(b[off : off+int(n)]), off + int(n), nil
}
