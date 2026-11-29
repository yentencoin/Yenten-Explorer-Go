package main

import (
	"log/slog"
	"os"
	"testing"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

func TestPruneUndoBounded(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(store.Options{Dir: dir, CacheSize: 4 << 20, MemTableSize: 4 << 20, MaxOpenFiles: 50})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	// Write undo records for heights 0..99 and set tip=99.
	b := st.NewBatch()
	for h := int64(0); h < 100; h++ {
		if err := b.Set(schema.UndoKey(h), []byte(`{"Height":`+itoa(h)+`}`), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Set(schema.MetaChainTip, store.EncodeTip(99, [32]byte{}), nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Commit(nil); err != nil {
		t.Fatal(err)
	}

	// Dry-run with window 10: should delete 90 (0..89), keep 90..99.
	if err := pruneUndo(st, 10, true, logger); err != nil {
		t.Fatal(err)
	}
	if n := countUndo(t, st); n != 100 {
		t.Fatalf("dry-run must not delete; have %d", n)
	}
	// Real prune.
	if err := pruneUndo(st, 10, false, logger); err != nil {
		t.Fatal(err)
	}
	if n := countUndo(t, st); n != 10 {
		t.Fatalf("after prune want 10 undo records, have %d", n)
	}
	// Lowest remaining must be 90.
	for h := int64(0); h < 90; h++ {
		if _, err := st.Get(schema.UndoKey(h)); err == nil {
			t.Fatalf("undo %d should be pruned", h)
		}
	}
	for h := int64(90); h < 100; h++ {
		if _, err := st.Get(schema.UndoKey(h)); err != nil {
			t.Fatalf("undo %d should be kept: %v", h, err)
		}
	}
}

func countUndo(t *testing.T, st *store.Store) int {
	t.Helper()
	prefix := []byte{schema.PrefixUndo}
	iter, err := st.NewIter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer iter.Close()
	n := 0
	for ok := iter.SeekGE(prefix); ok && len(iter.Key()) == 9 && iter.Key()[0] == schema.PrefixUndo; ok = iter.Next() {
		n++
	}
	return n
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
