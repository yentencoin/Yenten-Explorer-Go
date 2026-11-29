package main

import (
	"fmt"
	"log/slog"

	"github.com/cockroachdb/pebble/v2"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// pruneUndo deletes undo records older than the window, keeping the most recent
// undoWindow blocks. It runs on an existing v2 database (e.g. after reducing the
// window) and reports how many records were removed. The DB must not be open by
// another process.
func pruneUndo(st *store.Store, window int, dryRun bool, logger *slog.Logger) error {
	if window <= 0 {
		window = 5000
	}
	tip, _, err := st.Tip()
	if err != nil {
		return err
	}
	if tip < 0 {
		logger.Info("prune-undo: empty index; nothing to do")
		return nil
	}
	oldestKeep := tip - int64(window) + 1
	if oldestKeep <= 0 {
		logger.Info("prune-undo: chain shorter than window; nothing to prune", "tip", tip, "window", window)
		return nil
	}

	// Iterate the undo keyspace and delete stale keys in bounded batches WITHOUT
	// accumulating all keys in RAM. We collect at most batchSize keys, commit,
	// then SeekGE past the last processed key. All stale keys are contiguous
	// (height < oldestKeep sorts first), so this terminates after one pass.
	prefix := []byte{schema.PrefixUndo}
	end := schema.PrefixEnd(prefix)
	const batchSize = 5000
	var total int64
	seek := prefix
	for {
		iter, ierr := st.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: end})
		if ierr != nil {
			return ierr
		}
		var batchKeys [][]byte
		var lastKey []byte
		ok := iter.SeekGE(seek)
		for ; ok && len(batchKeys) < batchSize; ok = iter.Next() {
			k := iter.Key()
			if len(k) != 9 {
				continue
			}
			h := int64(uint64(k[1])<<56 | uint64(k[2])<<48 | uint64(k[3])<<40 | uint64(k[4])<<32 |
				uint64(k[5])<<24 | uint64(k[6])<<16 | uint64(k[7])<<8 | uint64(k[8]))
			if h >= oldestKeep {
				// Reached the retained window; stop entirely.
				ok = false
				break
			}
			kk := make([]byte, len(k))
			copy(kk, k)
			batchKeys = append(batchKeys, kk)
			lastKey = kk
		}
		iter.Close()
		if len(batchKeys) == 0 {
			break
		}
		if !dryRun {
			b := st.NewBatch()
			for _, k := range batchKeys {
				if derr := b.Delete(k, nil); derr != nil {
					b.Close()
					return derr
				}
			}
			if cerr := b.Commit(pebble.NoSync); cerr != nil {
				b.Close()
				return cerr
			}
			b.Close()
		}
		total += int64(len(batchKeys))
		// Advance past the last key (exclusive) for the next batch.
		seek = append([]byte(nil), lastKey...)
		seek = append(seek, 0x00)
		if dryRun {
			// In dry-run we must advance differently (no deletes), by seeking to
			// lastKey's successor using the same exclusive rule.
			seek = append([]byte(nil), lastKey...)
			seek = append(seek, 0x00)
		}
	}

	if !dryRun {
		if err := st.Flush(); err != nil {
			return err
		}
	}
	mode := "pruned"
	if dryRun {
		mode = "would prune (dry-run)"
	}
	logger.Info("prune-undo: done", "count", total, "kept_from", oldestKeep, "tip", tip, "dry_run", dryRun)
	fmt.Printf("%s %d undo records (kept heights >= %d)\n", mode, total, oldestKeep)
	if !dryRun {
		fmt.Println("NOTE: deleting keys does not immediately shrink SST files; the space is reclaimed by Pebble compaction over time. Physical compaction is NOT triggered automatically to avoid a large temporary disk spike.")
	}
	return nil
}
