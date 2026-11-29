// Package query provides read-only, bounded queries over the indexed store for the
// web and API layers. All iteration is bounded and closes iterators.
package query

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/cockroachdb/pebble/v2"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/consensus"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/indexer"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/script"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// Service wraps a store for querying.
type Service struct {
	st      *store.Store
	ix      *indexer.Indexer
	maxPage int
}

// New creates a query Service.
func New(st *store.Store, ix *indexer.Indexer, maxPage int) *Service {
	if maxPage <= 0 {
		maxPage = 100
	}
	return &Service{st: st, ix: ix, maxPage: maxPage}
}

// TipInfo describes the current chain tip and indexer state.
type TipInfo struct {
	Height      int64   `json:"height"`
	Hash        string  `json:"hash"`
	Time        uint32  `json:"time"`
	Difficulty  float64 `json:"difficulty"`
	Phase       string  `json:"phase"`
	Mode        string  `json:"mode"`
	IndexerTip  int64   `json:"indexer_tip"`
	LastUpdated int64   `json:"last_updated_unix"`
	SourceTip   int64   `json:"source_tip_height"`
}

// Tip returns current tip info.
func (s *Service) Tip(ctx context.Context) (*TipInfo, error) {
	h, hash := s.ix.Tip()
	info := &TipInfo{Height: h, Hash: hash.String()}
	if h >= 0 {
		br, err := s.st.GetBlockByHeight(h)
		if err == nil {
			info.Time = br.Time
			info.Difficulty = consensus.DifficultyFromBits(br.Bits)
		}
	}
	st, err := s.st.GetIndexerState()
	if err == nil {
		info.Phase = st.Phase
		info.Mode = st.Mode
		info.IndexerTip = st.TipHeight
		info.LastUpdated = st.UpdatedUnix
		info.SourceTip = st.SourceTipHeight
	}
	return info, nil
}

// BlockSummary is a compact block representation for lists.
type BlockSummary struct {
	Height     int64   `json:"height"`
	Hash       string  `json:"hash"`
	Time       uint32  `json:"time"`
	TxCount    uint32  `json:"tx_count"`
	Size       uint32  `json:"size"`
	Bits       uint32  `json:"bits"`
	Difficulty float64 `json:"difficulty"`
}

// BlockDetail is a full block view.
type BlockDetail struct {
	BlockSummary
	PrevHash     string      `json:"prev_hash"`
	MerkleRoot   string      `json:"merkle_root"`
	Version      int32       `json:"version"`
	Nonce        uint32      `json:"nonce"`
	Transactions []TxSummary `json:"transactions"`
	NextHash     string      `json:"next_hash,omitempty"`
}

// TxSummary is a compact transaction representation.
type TxSummary struct {
	TxID       string `json:"txid"`
	Height     int64  `json:"height"`
	BlockHash  string `json:"block_hash,omitempty"`
	TxPos      uint32 `json:"tx_pos"`
	ValueOut   int64  `json:"value_out"`
	InCount    uint32 `json:"in_count"`
	OutCount   uint32 `json:"out_count"`
	Size       uint32 `json:"size"`
	Time       uint32 `json:"time"`
	IsCoinbase bool   `json:"is_coinbase"`
}

// TxDetail is a transaction summary plus decoded inputs/outputs.
type TxDetail struct {
	TxSummary
	Inputs  []InputView  `json:"inputs"`
	Outputs []OutputView `json:"outputs"`
}

type InputView struct {
	PrevTxID   string `json:"prev_txid"`
	PrevIndex  uint32 `json:"prev_index"`
	Value      int64  `json:"value"`
	ValueKnown bool   `json:"value_known"` // false when the previous output could not be resolved
	Address    string `json:"address,omitempty"`
	IsCoinbase bool   `json:"is_coinbase"`
}

type OutputView struct {
	Index   uint32 `json:"index"`
	Value   int64  `json:"value"`
	Address string `json:"address,omitempty"`
	Type    string `json:"type"`
	Spent   bool   `json:"spent"`
}

// parseCursor parses a "height:txpos" history cursor.
// parseCursor parses an opaque "height:txpos" history cursor. Invalid or
// out-of-range values are treated as "no cursor" (start from newest), which is
// safe because it only ever restarts pagination from the beginning.
func parseCursor(c string) (int64, uint32, bool) {
	if c == "" {
		return 0, 0, false
	}
	parts := strings.SplitN(c, ":", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || h < 0 {
		return 0, 0, false
	}
	p64, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return 0, 0, false
	}
	return h, uint32(p64), true
}

// ListBlocks returns blocks with height < before (or from tip if before<0), up to
// limit, newest first.
func (s *Service) ListBlocks(ctx context.Context, before int64, limit int) ([]BlockSummary, error) {
	if limit <= 0 || limit > s.maxPage {
		limit = s.maxPage
	}
	tip, _ := s.ix.Tip()
	if before < 0 || before > tip {
		before = tip
	}
	if before < 0 {
		return nil, nil
	}
	out := make([]BlockSummary, 0, limit)
	for h := before; h >= 0 && len(out) < limit; h-- {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		br, err := s.st.GetBlockByHeight(h)
		if err != nil {
			break
		}
		out = append(out, blockSummary(br))
	}
	return out, nil
}

func blockSummary(br *schema.BlockRecord) BlockSummary {
	return BlockSummary{
		Height:     br.Height,
		Hash:       br.Hash.String(),
		Time:       br.Time,
		TxCount:    br.TxCount,
		Size:       br.Size,
		Bits:       br.Bits,
		Difficulty: consensus.DifficultyFromBits(br.Bits),
	}
}

// BlockByHeight returns a detailed block.
func (s *Service) BlockByHeight(ctx context.Context, height int64) (*BlockDetail, error) {
	br, err := s.st.GetBlockByHeight(height)
	if err != nil {
		return nil, err
	}
	return s.blockDetail(ctx, br)
}

// BlockByHash returns a detailed block by hash.
func (s *Service) BlockByHash(ctx context.Context, hash chain.Hash) (*BlockDetail, error) {
	br, err := s.st.GetBlockByHash(hash)
	if err != nil {
		return nil, err
	}
	return s.blockDetail(ctx, br)
}

func (s *Service) blockDetail(ctx context.Context, br *schema.BlockRecord) (*BlockDetail, error) {
	d := &BlockDetail{
		BlockSummary: blockSummary(br),
		PrevHash:     br.PrevHash.String(),
		MerkleRoot:   br.MerkleRoot.String(),
		Version:      br.Version,
		Nonce:        br.Nonce,
	}
	if nb, err := s.st.GetBlockByHeight(br.Height + 1); err == nil {
		d.NextHash = nb.Hash.String()
	}
	prefix := schema.BlockTxPrefix(br.Height)
	iter, err := s.st.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: schema.PrefixEnd(prefix)})
	if err == nil {
		defer iter.Close()
		var pos uint32
		for iter.First(); iter.Valid(); iter.Next() {
			if err := ctx.Err(); err != nil {
				break
			}
			var txid chain.Hash
			copy(txid[:], iter.Value())
			raw, rerr := s.st.GetRawTx(txid)
			if rerr != nil {
				continue
			}
			tx, _, perr := chain.ParseTx(raw)
			if perr != nil {
				continue
			}
			var valueOut int64
			for j := range tx.Outputs {
				valueOut += tx.Outputs[j].Value
			}
			d.Transactions = append(d.Transactions, TxSummary{
				TxID: tx.TxID.String(), Height: br.Height, BlockHash: br.Hash.String(),
				TxPos: pos, ValueOut: valueOut, InCount: uint32(len(tx.Inputs)), OutCount: uint32(len(tx.Outputs)),
				Size: uint32(tx.Size), Time: br.Time, IsCoinbase: len(tx.Inputs) == 1 && tx.Inputs[0].Coinbase,
			})
			pos++
		}
	}
	return d, nil
}

// TxByID returns a transaction detail, decoding Inputs/Outputs from T:.
func (s *Service) TxByID(ctx context.Context, txid chain.Hash) (*TxDetail, error) {
	raw, err := s.st.GetRawTx(txid)
	if err != nil {
		return nil, err
	}
	tx, _, err := chain.ParseTx(raw)
	if err != nil {
		return nil, err
	}
	inc, _ := s.st.GetTxInclusion(txid)
	d := &TxDetail{}
	d.TxID = tx.TxID.String()
	d.Size = uint32(tx.Size)
	d.InCount = uint32(len(tx.Inputs))
	d.OutCount = uint32(len(tx.Outputs))
	d.IsCoinbase = len(tx.Inputs) == 1 && tx.Inputs[0].Coinbase
	if inc != nil {
		d.Height = inc.Height
		d.TxPos = inc.TxPos
		if br, e := s.st.GetBlockByHeight(inc.Height); e == nil {
			d.BlockHash = br.Hash.String()
			d.Time = br.Time
		}
	}
	for i := range tx.Inputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		in := &tx.Inputs[i]
		iv := InputView{PrevTxID: in.PrevTxID.String(), PrevIndex: in.PrevIndex, IsCoinbase: in.Coinbase}
		if in.Coinbase {
			iv.ValueKnown = true // coinbase has no previous value (0)
		} else if ptxRaw, e := s.st.GetRawTx(in.PrevTxID); e == nil {
			if ptx, _, pe := chain.ParseTx(ptxRaw); pe == nil && int(in.PrevIndex) < len(ptx.Outputs) {
				out := ptx.Outputs[in.PrevIndex]
				iv.Value = out.Value
				iv.ValueKnown = true
				cls := script.Classify(out.ScriptPubKey)
				if cls.Address != "" {
					iv.Address = cls.Address
				}
			}
		} else {
			// Previous transaction not available (pruned/out of window): report an
			// explicit unknown value rather than a misleading zero.
			iv.Value = 0
			iv.ValueKnown = false
		}
		d.Inputs = append(d.Inputs, iv)
	}
	var outTotal int64
	for i := range tx.Outputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out := &tx.Outputs[i]
		outTotal += out.Value
		cls := script.Classify(out.ScriptPubKey)
		_, uerr := s.st.GetUTXO(txid, uint32(i))
		spent := uerr != nil && out.Value > 0 && cls.Type != script.TypeNullData
		d.Outputs = append(d.Outputs, OutputView{
			Index: uint32(i), Value: out.Value, Address: cls.Address, Type: cls.Type, Spent: spent,
		})
	}
	d.ValueOut = outTotal
	return d, nil
}

// AddressDetail is the address page model.
type AddressDetail struct {
	Address     string        `json:"address"`
	Balance     int64         `json:"balance"`
	Received    int64         `json:"received"`
	Sent        int64         `json:"sent"`
	TxCount     uint64        `json:"tx_count"`
	FirstHeight int64         `json:"first_height"`
	LastHeight  int64         `json:"last_height"`
	History     []HistoryView `json:"history"`
	NextCursor  string        `json:"next_cursor,omitempty"`
	UTXOCount   int           `json:"utxo_count"`
}

type HistoryView struct {
	TxID   string `json:"txid"`
	Height int64  `json:"height"`
	Delta  int64  `json:"delta"`
	TxPos  uint32 `json:"tx_pos"`
}

// Address returns address metadata and a page of history. cursor is an opaque
// "height:txpos" string; empty means from the newest entries. History is scanned
// via reverse iteration with a bounded page (never loads full history into RAM).
func (s *Service) Address(ctx context.Context, addr string, cursor string, limit int) (*AddressDetail, bool, error) {
	if limit <= 0 || limit > s.maxPage {
		limit = s.maxPage
	}
	// Resolve address string -> identity -> id.
	version, h160, ok := script.DecodeAddress(addr)
	if !ok {
		return nil, false, store.ErrNotFound
	}
	aid, err := s.st.LookupAddrID(schema.MakeAddrIdentity(version, h160))
	if err != nil {
		return nil, false, err
	}
	agg, err := s.st.GetAddrAgg(aid)
	if err != nil {
		return nil, false, err
	}
	d := &AddressDetail{
		Address:     addr,
		Balance:     agg.Balance,
		Received:    agg.Received,
		Sent:        agg.Sent,
		TxCount:     agg.TxCount,
		FirstHeight: agg.FirstHeight,
		LastHeight:  agg.LastHeight,
		UTXOCount:   s.CountUTXOsForAddress(ctx, addr),
	}
	// History: keys are R|aid|~height|~txpos, so a forward iterator yields
	// newest-first. Each entry stores aggregated received/sent for the address in
	// that transaction; the txid is resolved from the block tx list (L:) at
	// (height, txpos).
	prefix := schema.AddrHistoryPrefix(aid)
	iter, err := s.st.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: schema.PrefixEnd(prefix)})
	if err != nil {
		return nil, false, err
	}
	defer iter.Close()

	var seek []byte
	startHeight, startPos, hasCursor := parseCursor(cursor)
	if hasCursor {
		seek = schema.AddrHistoryKey(aid, startHeight, startPos)
	}
	// Position: for a cursor, seek to the cursor key and skip it if present so the
	// next page is strictly exclusive (no duplicate on the page boundary). Keys
	// are R|aid|~height|~txpos so a forward iterator yields newest-first, and
	// distinct (height, txpos) never collapse.
	var ok2 bool
	if hasCursor {
		ok2 = iter.SeekGE(seek)
		if ok2 && bytes.Equal(iter.Key(), seek) {
			ok2 = iter.Next()
		}
	} else {
		ok2 = iter.First()
	}
	for ok2 && len(d.History) < limit {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		_, h, pos, partsOK := schema.AddrHistoryKeyParts(iter.Key())
		if partsOK {
			he, de := schema.DecodeHistoryEntry(iter.Value())
			var delta int64
			if de == nil {
				delta = he.Received - he.Sent
			}
			txid := s.txidAt(h, pos)
			d.History = append(d.History, HistoryView{TxID: txid, Height: h, Delta: delta, TxPos: pos})
		}
		ok2 = iter.Next()
	}
	more := ok2
	if more && len(d.History) > 0 {
		last := d.History[len(d.History)-1]
		d.NextCursor = fmt.Sprintf("%d:%d", last.Height, last.TxPos)
	}
	return d, more, nil
}

// txidAt returns the txid string at (height, txpos) from the block tx list L:.
func (s *Service) txidAt(height int64, txPos uint32) string {
	b, err := s.st.Get(schema.BlockTxKey(height, txPos))
	if err != nil || len(b) != 32 {
		return ""
	}
	var h chain.Hash
	copy(h[:], b)
	return h.String()
}

// UTXOsForAddress returns up to limit UTXOs for an address by scanning the UTXO
// space. This is O(set) so it is rate-limited by the API layer.
func (s *Service) UTXOsForAddress(ctx context.Context, addr string, limit int) ([]OutputView, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	version, h160, ok := script.DecodeAddress(addr)
	if !ok {
		return nil, store.ErrNotFound
	}
	aid, err := s.st.LookupAddrID(schema.MakeAddrIdentity(version, h160))
	if err != nil {
		return nil, err
	}
	// Use the address-scoped UTXO secondary index (W:aid|txid|vout) so cost is
	// proportional to the address's own UTXO count, not the global set.
	prefix := schema.AddrUTXOPrefix(aid)
	iter, err := s.st.NewIter(&pebble.IterOptions{
		LowerBound: prefix,
		UpperBound: schema.PrefixEnd(prefix),
	})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	var out []OutputView
	for iter.First(); iter.Valid() && len(out) < limit; iter.Next() {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		k := iter.Key()
		if len(k) != 41 {
			continue
		}
		var txid chain.Hash
		copy(txid[:], k[5:37])
		idx := uint32(k[37])<<24 | uint32(k[38])<<16 | uint32(k[39])<<8 | uint32(k[40])
		uv, uerr := s.st.GetUTXO(txid, idx)
		if uerr != nil {
			continue // stale index entry; skip
		}
		out = append(out, OutputView{Index: idx, Value: uv.Value, Address: addr, Type: uv.ScriptType})
	}
	return out, nil
}

// CountUTXOsForAddress returns the number of (indexed) UTXOs for an address.
func (s *Service) CountUTXOsForAddress(ctx context.Context, addr string) int {
	version, h160, ok := script.DecodeAddress(addr)
	if !ok {
		return 0
	}
	aid, err := s.st.LookupAddrID(schema.MakeAddrIdentity(version, h160))
	if err != nil {
		return 0
	}
	prefix := schema.AddrUTXOPrefix(aid)
	iter, ierr := s.st.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: schema.PrefixEnd(prefix)})
	if ierr != nil {
		return 0
	}
	defer iter.Close()
	n := 0
	for iter.First(); iter.Valid(); iter.Next() {
		if err := ctx.Err(); err != nil {
			break
		}
		n++
	}
	return n
}

// RichEntry is a rich-list entry.
type RichEntry struct {
	Rank    int    `json:"rank"`
	Address string `json:"address"`
	Balance int64  `json:"balance"`
}

// RichList returns the top-N addresses by balance. It uses the background-computed
// precomputed list (S:richlist) when available, otherwise errors. This keeps the
// HTTP path O(N) bounded rather than scanning all addresses per request.
func (s *Service) RichList(ctx context.Context, limit int) ([]RichEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	b, err := s.st.Get(schema.StatsKey("richlist"))
	if err != nil {
		return nil, err
	}
	entries, err := decodeRichList(b)
	if err != nil {
		return nil, err
	}
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, nil
}

// Stats is aggregate chain statistics.
type Stats struct {
	Height       int64   `json:"height"`
	BlockCount   int64   `json:"block_count"`
	TxCount      int64   `json:"tx_count"`
	TotalFees    int64   `json:"total_fees"`
	Difficulty   float64 `json:"difficulty"`
	Hashrate     float64 `json:"hashrate"`
	AddressCount int64   `json:"address_count"`
	UTXOCount    int64   `json:"utxo_count"`
}

// GetStats returns chain statistics from maintained counters.
func (s *Service) GetStats(ctx context.Context) (*Stats, error) {
	get := func(name string) int64 {
		b, err := s.st.Get(schema.StatsKey(name))
		if err != nil || len(b) < 8 {
			return 0
		}
		return int64(decodeBE(b))
	}
	tip, _ := s.ix.Tip()
	st := &Stats{
		Height:       tip,
		BlockCount:   get("block_count"),
		TxCount:      get("tx_count"),
		TotalFees:    get("total_fees"),
		AddressCount: get("address_count"),
		UTXOCount:    get("utxo_count"),
	}
	if tip >= 0 {
		if br, err := s.st.GetBlockByHeight(tip); err == nil {
			st.Difficulty = consensus.DifficultyFromBits(br.Bits)
		}
		st.Hashrate = s.networkHashrate(ctx, tip, hashrateWindow)
	}
	return st, nil
}

// hashrateWindow is the number of blocks used for the network hashrate estimate,
// matching Yenten Core's getnetworkhashps default (120 blocks).
const hashrateWindow = 120

// networkHashrate estimates the network hashrate like Yenten Core's
// getnetworkhashps: total work over the last `window` blocks divided by the
// ACTUAL time between the first and last block. Using the actual timespan (not
// the 120s target) makes the estimate track the real network rate.
func (s *Service) networkHashrate(ctx context.Context, tip int64, window int) float64 {
	if tip < 1 || window < 2 {
		return 0
	}
	start := tip - int64(window) + 1
	if start < 0 {
		start = 0
	}
	var total big.Int
	var firstTime, lastTime uint32
	var haveFirst bool
	for h := start; h <= tip; h++ {
		if err := ctx.Err(); err != nil {
			return 0
		}
		br, err := s.st.GetBlockByHeight(h)
		if err != nil {
			continue
		}
		if !haveFirst {
			firstTime = br.Time
			haveFirst = true
		}
		lastTime = br.Time
		if h > start {
			total.Add(&total, consensus.BlockProof(br.Bits))
		}
	}
	if !haveFirst {
		return 0
	}
	span := int64(lastTime) - int64(firstTime)
	if span <= 0 {
		return 0
	}
	f, _ := new(big.Float).SetInt(&total).Float64()
	return f / float64(span)
}

// Search resolves a free-text query to a resource type. Returns one of "block",
// "tx", "address" with a canonical value, or an error if not recognized.
func (s *Service) Search(ctx context.Context, q string) (kind, value string, err error) {
	if q == "" {
		return "", "", errors.New("empty query")
	}
	if isAllDigits(q) {
		var h int64
		fmt.Sscanf(q, "%d", &h)
		if br, e := s.st.GetBlockByHeight(h); e == nil {
			return "block", br.Hash.String(), nil
		}
	}
	if len(q) == 64 && isHex(q) {
		h, herr := chain.FromDisplayHex(q)
		if herr == nil {
			if _, e := s.st.GetBlockByHash(h); e == nil {
				return "block", q, nil
			}
			if _, e := s.st.GetRawTx(h); e == nil {
				return "tx", q, nil
			}
		}
	}
	// Address: recognize P2PKH/P2SH/bech32 and confirm presence by identity.
	if version, h160, ok := script.DecodeAddress(q); ok {
		if _, e := s.st.LookupAddrID(schema.MakeAddrIdentity(version, h160)); e == nil {
			return "address", q, nil
		}
	}
	return "", "", errors.New("not found")
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func isHex(s string) bool {
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func decodeBE(b []byte) uint64 {
	return uint64(b[0])<<56 | uint64(b[1])<<48 | uint64(b[2])<<40 | uint64(b[3])<<32 |
		uint64(b[4])<<24 | uint64(b[5])<<16 | uint64(b[6])<<8 | uint64(b[7])
}

// richlist encoding: count(u32) then repeated [len(addr)(u8) addr balance(i64)].
func decodeRichList(b []byte) ([]RichEntry, error) {
	if len(b) < 4 {
		return nil, fmt.Errorf("query: richlist too short")
	}
	n := int(uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]))
	pos := 4
	out := make([]RichEntry, 0, n)
	for i := 0; i < n && pos < len(b); i++ {
		if pos >= len(b) {
			break
		}
		alen := int(b[pos])
		pos++
		if pos+alen+8 > len(b) {
			break
		}
		addr := string(b[pos : pos+alen])
		pos += alen
		bal := int64(uint64(b[pos])<<56 | uint64(b[pos+1])<<48 | uint64(b[pos+2])<<40 | uint64(b[pos+3])<<32 |
			uint64(b[pos+4])<<24 | uint64(b[pos+5])<<16 | uint64(b[pos+6])<<8 | uint64(b[pos+7]))
		pos += 8
		out = append(out, RichEntry{Rank: i + 1, Address: addr, Balance: bal})
	}
	return out, nil
}

// EncodeRichList encodes the rich list for storage by the background job.
func EncodeRichList(entries []RichEntry) []byte {
	b := make([]byte, 4)
	n := uint32(len(entries))
	b[0] = byte(n >> 24)
	b[1] = byte(n >> 16)
	b[2] = byte(n >> 8)
	b[3] = byte(n)
	for _, e := range entries {
		if len(e.Address) > 255 {
			continue
		}
		b = append(b, byte(len(e.Address)))
		b = append(b, e.Address...)
		v := uint64(e.Balance)
		b = append(b, byte(v>>56), byte(v>>48), byte(v>>40), byte(v>>32), byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
	}
	return b
}

// SortRichEntries sorts by balance descending.
func SortRichEntries(entries []RichEntry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Balance > entries[j].Balance })
	for i := range entries {
		entries[i].Rank = i + 1
	}
}
