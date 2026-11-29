package indexer

import (
	"context"
	"errors"
	"fmt"

	"github.com/cockroachdb/pebble/v2"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// RollbackError indicates a rollback could not be performed.
type RollbackError struct {
	Reason string
}

func (e *RollbackError) Error() string { return "indexer: rollback: " + e.Reason }

// ReorgTo rolls the index back to targetHeight (inclusive) using undo data, then
// the caller should apply the competing branch blocks with ApplyBlock. Blocks are
// rolled back one at a time, highest first, each in its own atomic batch.
// ErrReorgTooDeep indicates a reorg exceeds the safe rollback depth (either the
// configured guard or the available undo window). It is a diagnostic state: the
// caller must NOT attempt a partial rollback; instead it should stop live sync
// and require a reindex/rebuild or manual intervention.
var ErrReorgTooDeep = errors.New("indexer: reorg exceeds safe rollback depth")

// ReorgTo rolls the index back to targetHeight (inclusive) using undo data, then
// the caller should apply the competing branch blocks with ApplyBlock. Blocks are
// rolled back one at a time, highest first, each in its own atomic batch.
func (ix *Indexer) ReorgTo(ctx context.Context, targetHeight int64) error {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if targetHeight >= ix.tipHeight {
		return nil
	}
	depth := ix.tipHeight - targetHeight
	// The rollback cannot go deeper than either the configured guard or the
	// available undo window; both are hard limits. Never partially roll back.
	if ix.cfg.ReorgDepthGuard > 0 && depth > int64(ix.cfg.ReorgDepthGuard) {
		return fmt.Errorf("%w: depth %d exceeds reorg_depth_guard %d", ErrReorgTooDeep, depth, ix.cfg.ReorgDepthGuard)
	}
	if w := int64(ix.undoWindow()); depth > w {
		return fmt.Errorf("%w: depth %d exceeds undo window %d", ErrReorgTooDeep, depth, w)
	}
	for ix.tipHeight > targetHeight {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Verify the undo record exists before touching anything (avoids a partial
		// rollback if the window was pruned under us).
		if _, err := ix.store.Get(schema.UndoKey(ix.tipHeight)); err != nil {
			return fmt.Errorf("%w: missing undo record at height %d", ErrReorgTooDeep, ix.tipHeight)
		}
		if err := ix.rollbackTipLocked(); err != nil {
			return err
		}
	}
	return nil
}

// rollbackTipLocked reverts the current tip block using its undo record.
func (ix *Indexer) rollbackTipLocked() error {
	height := ix.tipHeight
	if height < 0 {
		return &RollbackError{Reason: "no blocks to roll back"}
	}
	// Load the block record and undo data.
	br, err := ix.store.GetBlockByHeight(height)
	if err != nil {
		return fmt.Errorf("rollback: load block %d: %w", height, err)
	}
	undoBytes, err := ix.store.Get(schema.UndoKey(height))
	if err != nil {
		return fmt.Errorf("rollback: load undo %d: %w", height, err)
	}
	undo, err := schema.DecodeUndo(undoBytes)
	if err != nil {
		return fmt.Errorf("rollback: decode undo %d: %w", height, err)
	}

	batch := ix.store.NewBatch()
	defer batch.Close()

	// Delete created UTXOs; recreate spent UTXOs.
	txSet := make(map[chain.Hash]bool, len(undo.TxIDs))
	for _, txid := range undo.TxIDs {
		txSet[txid] = true
	}
	for _, op := range undo.CreatedOutpoints {
		var txid chain.Hash
		copy(txid[:], op[:32])
		idx := uint32(op[32])<<24 | uint32(op[33])<<16 | uint32(op[34])<<8 | uint32(op[35])
		// Read the UTXO to remove its W: index entry before deleting it.
		if uv, gerr := ix.store.GetUTXO(txid, idx); gerr == nil && uv.HasAddr {
			if err := batch.Delete(schema.AddrUTXOKey(uv.AddrID, txid, idx), nil); err != nil {
				return err
			}
		}
		if err := batch.Delete(schema.UTXOKey(txid, idx), nil); err != nil {
			return err
		}
	}
	for _, u := range undo.SpentUTXOs {
		uv := &schema.UTXOValue{
			Value:      u.Value,
			Height:     u.Height,
			AddrID:     u.AddrID,
			HasAddr:    u.HasAddr,
			ScriptType: u.ScriptType,
			IsCoinbase: u.IsCoinbase,
		}
		if err := batch.Set(schema.UTXOKey(u.TxID, u.Index), schema.EncodeUTXOValue(uv), nil); err != nil {
			return err
		}
		if u.HasAddr {
			if err := batch.Set(schema.AddrUTXOKey(u.AddrID, u.TxID, u.Index), nil, nil); err != nil {
				return err
			}
		}
	}

	// Revert address aggregates and remove history entries for this block.
	// There is exactly one AddressDelta per addressID per block (aggregated at
	// apply time), so each V: key is read and written once. FirstHeight and
	// LastHeight are restored from the pre-block snapshot, never guessed as
	// height-1 (activity may be far earlier, or the address may be brand new).
	for _, ad := range undo.AddressDeltas {
		for i := range ad.HistoryHeights {
			if err := batch.Delete(schema.AddrHistoryKey(ad.AddrID, ad.HistoryHeights[i], ad.HistoryPos[i]), nil); err != nil {
				return err
			}
		}
		if ad.IsNew {
			// Address first appeared in this block: remove its aggregate entirely.
			if err := batch.Delete(schema.AddrAggKey(ad.AddrID), nil); err != nil {
				return err
			}
			continue
		}
		existing, err := ix.store.GetAddrAgg(ad.AddrID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				// Should not happen for a non-new address; skip defensively.
				continue
			}
			return err
		}
		agg := &schema.AddressAgg{
			Received:    existing.Received - ad.Received,
			Sent:        existing.Sent - ad.Sent,
			Balance:     existing.Balance - ad.Balance,
			TxCount:     existing.TxCount - uint64(ad.TxCount),
			FirstHeight: ad.PrevFirstHeight,
			LastHeight:  ad.PrevLastHeight,
		}
		if err := batch.Set(schema.AddrAggKey(ad.AddrID), schema.EncodeAddressAgg(agg), nil); err != nil {
			return err
		}
	}

	// Delete tx records, inclusion links and block tx list; and height/hash indexes.
	for txid := range txSet {
		if err := batch.Delete(schema.TxKey(txid), nil); err != nil {
			return err
		}
		if err := batch.Delete(schema.TxInclKey(txid, br.Hash), nil); err != nil {
			return err
		}
	}
	if err := batch.Delete(schema.BlockHashKey(br.Hash), nil); err != nil {
		return err
	}
	if err := batch.Delete(schema.BlockKey(height), nil); err != nil {
		return err
	}
	if err := batch.Delete(schema.HeightKey(height), nil); err != nil {
		return err
	}
	if err := batch.Delete(schema.UndoKey(height), nil); err != nil {
		return err
	}
	for i := uint32(0); i < br.TxCount; i++ {
		if err := batch.Delete(schema.BlockTxKey(height, i), nil); err != nil {
			return err
		}
	}

	// New tip (computed before stats so best_height/best_time can be set).
	newHeight := height - 1
	var newHash chain.Hash
	var newTime uint32
	if newHeight >= 0 {
		h, err := ix.store.Get(schema.HeightKey(newHeight))
		if err != nil {
			return err
		}
		copy(newHash[:], h)
		if nb, nerr := ix.store.GetBlockByHeight(newHeight); nerr == nil {
			newTime = nb.Time
		}
	}

	// Revert chain stats.
	if err := revertChainStats(ix.store, batch, br, undo, newHeight, newTime); err != nil {
		return err
	}

	if err := batch.Set(schema.MetaChainTip, store.EncodeTip(newHeight, newHash), nil); err != nil {
		return err
	}
	st := &schema.IndexerState{
		TipHeight: newHeight,
		TipHash:   newHash.String(),
		Phase:     "syncing",
		Mode:      ix.cfg.Mode,
	}
	stBytes, _ := schema.EncodeIndexerState(st)
	if err := batch.Set(schema.MetaIndexerState, stBytes, nil); err != nil {
		return err
	}

	if err := batch.Commit(pebble.Sync); err != nil {
		return fmt.Errorf("rollback: commit: %w", err)
	}
	ix.tipHeight = newHeight
	ix.tipHash = newHash
	return nil
}

func revertChainStats(st *store.Store, batch *pebble.Batch, br *schema.BlockRecord, undo *schema.UndoRecord, newHeight int64, newTime uint32) error {
	get := func(name string) int64 {
		b, err := st.Get(schema.StatsKey(name))
		if err != nil || len(b) < 8 {
			return 0
		}
		return int64(beU64(b))
	}
	set := func(name string, v int64) error {
		if v < 0 {
			v = 0 // guard against underflow from inconsistent state
		}
		b := make([]byte, 8)
		bePut(b, uint64(v))
		return batch.Set(schema.StatsKey(name), b, nil)
	}
	if err := set("block_count", get("block_count")-1); err != nil {
		return err
	}
	if err := set("tx_count", get("tx_count")-int64(br.TxCount)); err != nil {
		return err
	}
	// Reverse the UTXO count change: apply added (persistedCreated - spent);
	// rollback removes persistedCreated and re-adds spent.
	utxoDelta := int64(len(undo.SpentUTXOs)) - int64(len(undo.CreatedOutpoints))
	if err := set("utxo_count", get("utxo_count")+utxoDelta); err != nil {
		return err
	}
	// Subtract this block's fees (previously only block_count/tx_count were
	// reverted; total_fees and best_* were left stale on the removed branch).
	if err := set("total_fees", get("total_fees")-undo.BlockFees); err != nil {
		return err
	}
	// best_height / best_time reflect the new active tip.
	if err := set("best_height", newHeight); err != nil {
		return err
	}
	if err := set("best_time", int64(newTime)); err != nil {
		return err
	}
	return nil
}
