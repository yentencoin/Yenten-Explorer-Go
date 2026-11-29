package indexer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/consensus"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/script"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// Source abstracts where new blocks come from (archive replay, P2P or RPC).
type Source interface {
	// NextBlocks returns blocks with height > from, in order, up to max blocks.
	// An empty slice means "no new blocks yet".
	NextBlocks(ctx context.Context, from int64, max int) ([]BlockData, error)
	// TipHeight reports the source's best known height (for progress display).
	TipHeight(ctx context.Context) (int64, error)
	// Close releases resources.
	Close() error
}

// BlockData carries a fully serialized block plus its disk locator if known.
type BlockData struct {
	Height int64
	Raw    []byte
	Hash   chain.Hash
}

// Config configures the Indexer.
type Config struct {
	BatchSize       int
	Workers         int
	ReorgDepthGuard int
	VerifyPoW       bool
	Mode            string // archive|p2p|rpc
	// UndoWindow is how many recent blocks keep undo data. Older undo is pruned
	// to bound database size. Must be >= ReorgDepthGuard. 0 uses a safe default.
	UndoWindow int
}

// undoWindow returns the effective undo retention window.
func (ix *Indexer) undoWindow() int {
	w := ix.cfg.UndoWindow
	if w <= 0 {
		w = 5000
	}
	if guard := ix.cfg.ReorgDepthGuard; guard > 0 && w < guard {
		w = guard
	}
	return w
}

// Indexer applies blocks atomically to the store and maintains tip, UTXO,
// address history and undo data.
type Indexer struct {
	store  *store.Store
	cfg    Config
	logger *slog.Logger

	mu        sync.Mutex // serialises ApplyBlock / Reorg
	tipHeight int64
	tipHash   chain.Hash

	// stats (atomic for lock-free reads)
	blocksIndexed atomic.Int64
	txsIndexed    atomic.Int64
	lastBlockTime atomic.Int64 // unix
	running       atomic.Bool

	// bulkMode skips fsync on commit (see applyBlockLocked). Guarded by mu.
	bulkMode bool
}

// New creates an Indexer, loading the persisted tip.
func New(st *store.Store, cfg Config, logger *slog.Logger) (*Indexer, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 1000
	}
	ix := &Indexer{store: st, cfg: cfg, logger: logger}
	h, hash, err := st.Tip()
	if err != nil {
		return nil, err
	}
	ix.tipHeight = h
	ix.tipHash = hash
	return ix, nil
}

// Tip returns the current indexed tip.
func (ix *Indexer) Tip() (int64, chain.Hash) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.tipHeight, ix.tipHash
}

// Stats returns indexer statistics.
type Stats struct {
	TipHeight     int64
	TipHash       string
	BlocksIndexed int64
	TxsIndexed    int64
	LastBlockTime int64
	Running       bool
}

// Stats returns a snapshot of statistics.
func (ix *Indexer) Stats() Stats {
	h, hash := ix.Tip()
	return Stats{
		TipHeight:     h,
		TipHash:       hash.String(),
		BlocksIndexed: ix.blocksIndexed.Load(),
		TxsIndexed:    ix.txsIndexed.Load(),
		LastBlockTime: ix.lastBlockTime.Load(),
		Running:       ix.running.Load(),
	}
}

// BlockState captures the per-address mutations and UTXO set changes for a block
// so they can be committed in a single atomic batch and later undone.
type blockApply struct {
	batch     *pebble.Batch
	height    int64
	hash      chain.Hash
	undo      schema.UndoRecord
	addrDelta map[[20]byte]*schema.AddressDelta
	undoUTXOs []schema.UndoUTXO
	created   [][36]byte
	txIDs     []chain.Hash
}

// ApplyBlock parses and atomically applies a raw block. It is idempotent for the
// current tip (re-applying the same tip block is a no-op) and returns an error if
// the block does not connect to the current tip (caller must reorg first).
func (ix *Indexer) ApplyBlock(raw []byte) error {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.applyBlockLocked(raw, nil)
}

// ApplyBlockExpect is like ApplyBlock but validates the expected height/hash.
func (ix *Indexer) ApplyBlockExpect(raw []byte, height int64, hash chain.Hash) error {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.applyBlockLocked(raw, &expected{height: height, hash: hash})
}

type expected struct {
	height int64
	hash   chain.Hash
}

func (ix *Indexer) applyBlockLocked(raw []byte, exp *expected) error {
	var blk *chain.Block
	var err error
	if exp != nil {
		// Use the caller-provided (validated) hash to skip expensive Yespower
		// block-identity computation for pre-2023 blocks.
		blk, _, err = chain.ParseBlockKnownHash(raw, exp.hash)
	} else {
		blk, _, err = chain.ParseBlock(raw)
	}
	if err != nil {
		return fmt.Errorf("indexer: parse block: %w", err)
	}
	h := blk.Header.Hash
	if exp != nil && exp.hash != h {
		return fmt.Errorf("indexer: block hash mismatch: got %s want %s", h.String(), exp.hash.String())
	}
	// Idempotency: if this block is already the tip, nothing to do.
	if ix.tipHash == h && ix.tipHeight >= 0 {
		return nil
	}
	// Must connect to current tip (or be genesis on an empty index).
	if ix.tipHeight >= 0 {
		if blk.Header.PrevBlock != ix.tipHash {
			return &DisconnectError{BlockHeight: ix.tipHeight + 1, BlockHash: h, WantPrev: ix.tipHash, GotPrev: blk.Header.PrevBlock}
		}
	} else if !blk.Header.PrevBlock.IsZero() {
		return fmt.Errorf("indexer: genesis expected on empty index, got prev=%s", blk.Header.PrevBlock.String())
	}

	// Verify merkle root matches transactions.
	var txids []chain.Hash
	for i := range blk.Transactions {
		txids = append(txids, blk.Transactions[i].TxID)
	}
	if chain.MerkleRoot(txids) != blk.Header.MerkleRoot {
		return fmt.Errorf("indexer: merkle root mismatch at %s", h.String())
	}
	if ix.cfg.VerifyPoW {
		ok, err := consensus.CheckProofOfWork(blk.Header.PoWHash, blk.Header.Bits)
		if err != nil {
			return fmt.Errorf("indexer: pow check: %w", err)
		}
		if !ok {
			return fmt.Errorf("indexer: invalid proof of work at height %d", ix.tipHeight+1)
		}
	}

	newHeight := ix.tipHeight + 1
	if exp != nil && exp.height != newHeight {
		return fmt.Errorf("indexer: height mismatch: got %d want %d", newHeight, exp.height)
	}

	batch := ix.store.NewBatch()
	defer batch.Close()

	undo := schema.UndoRecord{Height: newHeight}
	var undoUTXOs []schema.UndoUTXO
	var created [][36]byte

	// Address aggregation state for this block: per-address net received/sent
	// accumulated across all transactions (one history entry per address, not per
	// input/output), plus the pre-block aggregate metadata and the list of history
	// (height, txpos) keys created in this block for exact rollback.
	type addrAgg struct {
		received int64
		sent     int64
		count    uint64
		// pre-block aggregate snapshot (captured on first touch this block)
		prevFirst  int64
		prevLast   int64
		isNew      bool
		histHeight []int64
		histPos    []uint32
	}
	blockAddr := make(map[schema.AddrID]*addrAgg)
	addrs := newAddrIDCache(ix, batch)

	// Block record.
	br := &schema.BlockRecord{
		Hash:       h,
		PrevHash:   blk.Header.PrevBlock,
		MerkleRoot: blk.Header.MerkleRoot,
		Height:     newHeight,
		Version:    blk.Header.Version,
		Time:       blk.Header.Time,
		Bits:       blk.Header.Bits,
		Nonce:      blk.Header.Nonce,
		TxCount:    uint32(len(blk.Transactions)),
		Size:       uint32(len(raw)),
	}
	if err := batch.Set(schema.BlockKey(newHeight), schema.EncodeBlockRecord(br), nil); err != nil {
		return err
	}
	loc := &schema.BlockLocator{Height: newHeight}
	if err := batch.Set(schema.BlockHashKey(h), schema.EncodeBlockLocator(loc), nil); err != nil {
		return err
	}
	if err := batch.Set(schema.HeightKey(newHeight), h[:], nil); err != nil {
		return err
	}

	var blockFees int64
	coinbaseValue := int64(0)

	// Intra-block UTXO overlay: outputs created earlier in this block that a
	// later transaction spends.
	type overlayKey struct {
		txid  chain.Hash
		index uint32
	}
	blockUTXO := make(map[overlayKey]*schema.UTXOValue)
	blockSpent := make(map[overlayKey]bool)

	for txPos := range blk.Transactions {
		tx := &blk.Transactions[txPos]

		// Store the raw transaction (single value; inputs/outputs decoded on demand).
		if err := batch.Set(schema.TxKey(tx.TxID), tx.Raw, nil); err != nil {
			return err
		}
		// Tx inclusion (txid -> block/pos).
		if err := batch.Set(schema.TxInclKey(tx.TxID, h), schema.EncodeTxInclusion(&schema.TxInclusion{Height: newHeight, TxPos: uint32(txPos)}), nil); err != nil {
			return err
		}
		// Block tx list (height+pos -> txid).
		if err := batch.Set(schema.BlockTxKey(newHeight, uint32(txPos)), tx.TxID[:], nil); err != nil {
			return err
		}

		isCoinbase := txPos == 0 && len(tx.Inputs) == 1 && tx.Inputs[0].Coinbase

		// Per-tx aggregate per address (so multiple ins/outs of the same address
		// in one tx collapse to one history entry).
		txAddr := make(map[schema.AddrID]*addrAgg)

		// Inputs: resolve spent UTXOs.
		var inputSum int64
		for inIdx := range tx.Inputs {
			in := &tx.Inputs[inIdx]
			if in.Coinbase {
				continue
			}
			key := overlayKey{txid: in.PrevTxID, index: in.PrevIndex}
			var utxo *schema.UTXOValue
			if ov, ok := blockUTXO[key]; ok {
				utxo = ov
				blockSpent[key] = true
			} else {
				var gerr error
				utxo, gerr = ix.store.GetUTXO(in.PrevTxID, in.PrevIndex)
				if gerr != nil {
					if errors.Is(gerr, store.ErrNotFound) {
						return fmt.Errorf("indexer: block %s tx %d input %d: missing UTXO %s:%d (out-of-order or pruned source)",
							h.String(), txPos, inIdx, in.PrevTxID.String(), in.PrevIndex)
					}
					return gerr
				}
				if err := batch.Delete(schema.UTXOKey(in.PrevTxID, in.PrevIndex), nil); err != nil {
					return err
				}
				// Maintain the address-scoped UTXO secondary index (W:).
				if utxo.HasAddr {
					if err := batch.Delete(schema.AddrUTXOKey(utxo.AddrID, in.PrevTxID, in.PrevIndex), nil); err != nil {
						return err
					}
				}
				undoUTXOs = append(undoUTXOs, schema.UndoUTXO{
					TxID: in.PrevTxID, Index: in.PrevIndex, Value: utxo.Value,
					Height: utxo.Height, AddrID: utxo.AddrID, HasAddr: utxo.HasAddr,
					ScriptType: utxo.ScriptType, IsCoinbase: utxo.IsCoinbase,
				})
			}
			inputSum += utxo.Value
			if utxo.HasAddr {
				a := txAddr[utxo.AddrID]
				if a == nil {
					a = &addrAgg{}
					txAddr[utxo.AddrID] = a
				}
				a.sent += utxo.Value
			}
		}

		// Outputs: create UTXOs.
		var outputSum int64
		for outIdx := range tx.Outputs {
			out := &tx.Outputs[outIdx]
			outputSum += out.Value
			cls := script.Classify(out.ScriptPubKey)
			var aid schema.AddrID
			hasAddr := cls.HasAddr && len(cls.Hash160) == 20
			if hasAddr {
				var h160 [20]byte
				copy(h160[:], cls.Hash160)
				var aerr error
				aid, aerr = addrs.get(schema.MakeAddrIdentity(cls.Version, h160))
				if aerr != nil {
					return aerr
				}
			}
			// Create UTXO unless provably unspendable.
			if cls.Type != script.TypeNullData && out.Value > 0 {
				uv := &schema.UTXOValue{
					Value:      out.Value,
					Height:     newHeight,
					AddrID:     aid,
					HasAddr:    hasAddr,
					ScriptType: cls.Type,
					IsCoinbase: isCoinbase,
				}
				key := overlayKey{txid: tx.TxID, index: uint32(outIdx)}
				blockUTXO[key] = uv
				created = append(created, outpoint(tx.TxID, uint32(outIdx)))
			}
			if hasAddr && out.Value > 0 {
				a := txAddr[aid]
				if a == nil {
					a = &addrAgg{}
					txAddr[aid] = a
				}
				a.received += out.Value
			}
		}

		if isCoinbase {
			coinbaseValue = outputSum
		} else {
			blockFees += inputSum - outputSum
		}

		// Merge this tx's per-address amounts into the block aggregate and write
		// exactly one history entry per address per tx. On first touch of an
		// address in this block, capture its pre-block aggregate metadata so a
		// rollback can restore FirstHeight/LastHeight exactly.
		for aid, a := range txAddr {
			ba := blockAddr[aid]
			if ba == nil {
				ba = &addrAgg{}
				if prev, perr := ix.store.GetAddrAgg(aid); perr == nil {
					ba.prevFirst = prev.FirstHeight
					ba.prevLast = prev.LastHeight
					ba.isNew = false
				} else if errors.Is(perr, store.ErrNotFound) {
					ba.isNew = true
					ba.prevFirst = newHeight // will be the address's first height
					ba.prevLast = newHeight
				} else {
					return perr
				}
				blockAddr[aid] = ba
			}
			ba.received += a.received
			ba.sent += a.sent
			ba.count++
			ba.histHeight = append(ba.histHeight, newHeight)
			ba.histPos = append(ba.histPos, uint32(txPos))
			he := &schema.HistoryEntry{Received: a.received, Sent: a.sent}
			if err := batch.Set(schema.AddrHistoryKey(aid, newHeight, uint32(txPos)), schema.EncodeHistoryEntry(he), nil); err != nil {
				return err
			}
		}
		undo.TxIDs = append(undo.TxIDs, tx.TxID)
	}

	// Apply accumulated address aggregates (V:) to existing records. Exactly one
	// write per addressID per block, with one aggregated undo delta per addressID.
	for aid, ba := range blockAddr {
		agg := &schema.AddressAgg{
			Received:    ba.received,
			Sent:        ba.sent,
			Balance:     ba.received - ba.sent,
			TxCount:     ba.count,
			FirstHeight: ba.prevFirst,
			LastHeight:  newHeight,
		}
		if !ba.isNew {
			// Add to the existing aggregate.
			existing, err := ix.store.GetAddrAgg(aid)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if err == nil {
				agg.Received += existing.Received
				agg.Sent += existing.Sent
				agg.Balance += existing.Balance
				agg.TxCount += existing.TxCount
				agg.FirstHeight = existing.FirstHeight
			}
		}
		if err := batch.Set(schema.AddrAggKey(aid), schema.EncodeAddressAgg(agg), nil); err != nil {
			return err
		}
		undo.AddressDeltas = append(undo.AddressDeltas, schema.AddressDelta{
			AddrID:          aid,
			TxCount:         int64(ba.count),
			Received:        ba.received,
			Sent:            ba.sent,
			Balance:         ba.received - ba.sent,
			PrevFirstHeight: ba.prevFirst,
			PrevLastHeight:  ba.prevLast,
			IsNew:           ba.isNew,
			HistoryHeights:  ba.histHeight,
			HistoryPos:      ba.histPos,
		})
	}

	// Persist the address-id counter if new addresses were assigned.
	if err := addrs.flush(); err != nil {
		return err
	}

	// Flush UTXOs created in this block that were NOT spent within it, and
	// maintain the address-scoped UTXO secondary index (W:).
	var utxoDelta int64
	for key, uv := range blockUTXO {
		if blockSpent[key] {
			continue
		}
		if err := batch.Set(schema.UTXOKey(key.txid, key.index), schema.EncodeUTXOValue(uv), nil); err != nil {
			return err
		}
		if uv.HasAddr {
			if err := batch.Set(schema.AddrUTXOKey(uv.AddrID, key.txid, key.index), nil, nil); err != nil {
				return err
			}
		}
		utxoDelta++
	}
	// Global UTXO count: created minus spent-before-this-block.
	utxoDelta -= int64(len(undoUTXOs))
	// Undo CreatedOutpoints must only include UTXOs that actually persisted.
	persisted := created[:0]
	for _, op := range created {
		var key overlayKey
		copy(key.txid[:], op[:32])
		key.index = uint32(op[32])<<24 | uint32(op[33])<<16 | uint32(op[34])<<8 | uint32(op[35])
		if !blockSpent[key] {
			persisted = append(persisted, op)
		}
	}

	// Undo record.
	undo.SpentUTXOs = undoUTXOs
	undo.BlockFees = blockFees
	undo.CreatedOutpoints = persisted
	undoBytes, err := schema.EncodeUndo(&undo)
	if err != nil {
		return err
	}
	if err := batch.Set(schema.UndoKey(newHeight), undoBytes, nil); err != nil {
		return err
	}
	// Rolling undo window: prune undo older than the window.
	if w := ix.undoWindow(); w > 0 && newHeight-int64(w) >= 0 {
		if err := batch.Delete(schema.UndoKey(newHeight-int64(w)), nil); err != nil {
			return err
		}
	}

	// Statistics: chain totals.
	if err := ix.updateChainStats(batch, blk, newHeight, coinbaseValue, blockFees, utxoDelta); err != nil {
		return err
	}

	// Chain tip + indexer state updated in the SAME batch (atomicity).
	if err := batch.Set(schema.MetaChainTip, store.EncodeTip(newHeight, h), nil); err != nil {
		return err
	}
	st := &schema.IndexerState{
		Mode:          ix.cfg.Mode,
		Phase:         "syncing",
		TipHeight:     newHeight,
		TipHash:       h.String(),
		LastBlockTime: blk.Header.Time,
		UpdatedUnix:   time.Now().Unix(),
	}
	stBytes, _ := schema.EncodeIndexerState(st)
	if err := batch.Set(schema.MetaIndexerState, stBytes, nil); err != nil {
		return err
	}

	var syncOpt *pebble.WriteOptions
	if ix.bulkMode {
		syncOpt = pebble.NoSync
	} else {
		syncOpt = pebble.Sync
	}
	if err := batch.Commit(syncOpt); err != nil {
		return fmt.Errorf("indexer: commit block %d: %w", newHeight, err)
	}

	ix.tipHeight = newHeight
	ix.tipHash = h
	ix.blocksIndexed.Add(1)
	ix.txsIndexed.Add(int64(len(blk.Transactions)))
	ix.lastBlockTime.Store(int64(blk.Header.Time))
	return nil
}

// DisconnectError indicates a block does not extend the current tip.
type DisconnectError struct {
	BlockHeight int64
	BlockHash   chain.Hash
	WantPrev    chain.Hash
	GotPrev     chain.Hash
}

func (e *DisconnectError) Error() string {
	return fmt.Sprintf("indexer: block %s does not connect: want prev %s got %s",
		e.BlockHash.String(), e.WantPrev.String(), e.GotPrev.String())
}

func (ix *Indexer) updateChainStats(batch *pebble.Batch, blk *chain.Block, height, coinbase, fees, utxoDelta int64) error {
	// Incrementally maintained counters.
	inc := func(name string, delta int64) error {
		cur, err := ix.store.Get(schema.StatsKey(name))
		var v int64
		if err == nil && len(cur) >= 8 {
			v = int64(beU64(cur))
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		v += delta
		b := make([]byte, 8)
		bePut(b, uint64(v))
		return batch.Set(schema.StatsKey(name), b, nil)
	}
	if err := inc("block_count", 1); err != nil {
		return err
	}
	if err := inc("tx_count", int64(len(blk.Transactions))); err != nil {
		return err
	}
	if err := inc("total_fees", fees); err != nil {
		return err
	}
	if err := inc("utxo_count", utxoDelta); err != nil {
		return err
	}
	// Update tip and difficulty stats (overwrite).
	b := make([]byte, 8)
	bePut(b, uint64(height))
	if err := batch.Set(schema.StatsKey("best_height"), b, nil); err != nil {
		return err
	}
	bePut(b, uint64(blk.Header.Time))
	if err := batch.Set(schema.StatsKey("best_time"), b, nil); err != nil {
		return err
	}
	return nil
}

func outpoint(h chain.Hash, idx uint32) [36]byte {
	var o [36]byte
	copy(o[:32], h[:])
	o[32] = byte(idx >> 24)
	o[33] = byte(idx >> 16)
	o[34] = byte(idx >> 8)
	o[35] = byte(idx)
	return o
}

func beU64(b []byte) uint64 {
	return uint64(b[0])<<56 | uint64(b[1])<<48 | uint64(b[2])<<40 | uint64(b[3])<<32 |
		uint64(b[4])<<24 | uint64(b[5])<<16 | uint64(b[6])<<8 | uint64(b[7])
}

func bePut(b []byte, v uint64) {
	b[0] = byte(v >> 56)
	b[1] = byte(v >> 48)
	b[2] = byte(v >> 40)
	b[3] = byte(v >> 32)
	b[4] = byte(v >> 24)
	b[5] = byte(v >> 16)
	b[6] = byte(v >> 8)
	b[7] = byte(v)
}

// SetBulkMode toggles non-fsynced commits for bulk import. When disabling bulk
// mode, call Flush to ensure durability. Safe to call concurrently with Sync.
func (ix *Indexer) SetBulkMode(on bool) {
	ix.mu.Lock()
	ix.bulkMode = on
	ix.mu.Unlock()
}

// Flush forces a Pebble flush so recently NoSync-committed data becomes durable.
func (ix *Indexer) Flush() error { return ix.store.Flush() }
