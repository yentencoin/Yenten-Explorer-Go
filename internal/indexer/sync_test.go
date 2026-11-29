package indexer

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// chainGen builds a linear synthetic chain of blocks with a coinbase each.
type chainGen struct {
	raws   [][]byte
	hashes []chain.Hash
}

func newChainGen(n int) *chainGen {
	g := &chainGen{}
	prev := chain.Hash{}
	for i := 0; i < n; i++ {
		cb := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(byte(i))}}}
		raw, h := buildBlock(prev, uint32(i), cb)
		g.raws = append(g.raws, raw)
		g.hashes = append(g.hashes, h)
		prev = h
	}
	return g
}

// scriptSource returns scripted responses per NextBlocks call.
type scriptSource struct {
	mu   sync.Mutex
	step int
	fn   func(step int, from int64) ([]BlockData, error)
}

func (s *scriptSource) NextBlocks(ctx context.Context, from int64, max int) ([]BlockData, error) {
	s.mu.Lock()
	step := s.step
	s.step++
	s.mu.Unlock()
	return s.fn(step, from)
}
func (s *scriptSource) TipHeight(ctx context.Context) (int64, error) { return -1, nil }
func (s *scriptSource) Close() error                                 { return nil }

// forkSignal is a test implementation of the ForkSignal interface.
type forkSignal struct{ ancestor int64 }

func (f *forkSignal) Error() string       { return "test fork" }
func (f *forkSignal) ForkAncestor() int64 { return f.ancestor }

func blocksOf(g *chainGen, from, to int64) []BlockData {
	var out []BlockData
	for h := from; h <= to; h++ {
		out = append(out, BlockData{Height: h, Raw: g.raws[h], Hash: g.hashes[h]})
	}
	return out
}

func TestSyncOneShotStopsWhenCaughtUp(t *testing.T) {
	st := newTestStore(t)
	ix, _ := New(st, Config{BatchSize: 100, Mode: "p2p", ReorgDepthGuard: 100}, slog.Default())
	g := newChainGen(5)
	src := &scriptSource{fn: func(step int, from int64) ([]BlockData, error) {
		if from < 0 {
			return blocksOf(g, 0, 4), nil
		}
		return nil, nil // caught up
	}}
	done := make(chan error, 1)
	go func() {
		done <- ix.Sync(context.Background(), src, SyncConfig{EnableLive: false, PollInterval: 1})
	}()
	err := <-done // must return (not poll forever)
	if err != nil {
		t.Fatal(err)
	}
	if h, hash := ix.Tip(); h != 4 || hash != g.hashes[4] {
		t.Fatalf("tip=%d %s want 4", h, hash.String())
	}
}

func TestSyncForkReorg(t *testing.T) {
	st := newTestStore(t)
	ix, _ := New(st, Config{BatchSize: 100, Mode: "p2p", ReorgDepthGuard: 100, UndoWindow: 5000}, slog.Default())
	base := newChainGen(10) // heights 0..9
	// Make fork share base heights 0..5, then diverge 6..12.
	forkRaw := make([][]byte, 13)
	forkHash := make([]chain.Hash, 13)
	copy(forkRaw, base.raws[:6])
	copy(forkHash, base.hashes[:6])
	prev := base.hashes[5]
	for h := 6; h < 13; h++ {
		cb := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(byte(0x80 + h))}}}
		raw, hh := buildBlock(prev, uint32(100+h), cb)
		forkRaw[h] = raw
		forkHash[h] = hh
		prev = hh
	}

	src := &scriptSource{fn: func(step int, from int64) ([]BlockData, error) {
		switch {
		case step == 0: // initial import 0..9
			return blocksOf(base, 0, 9), nil
		case step == 1: // peer announces heavier fork at ancestor 5
			return nil, &forkSignal{ancestor: 5}
		case step == 2: // after reorg, from=5: apply fork 6..12
			var out []BlockData
			for h := int64(6); h <= 12; h++ {
				out = append(out, BlockData{Height: h, Raw: forkRaw[h], Hash: forkHash[h]})
			}
			return out, nil
		default:
			return nil, nil
		}
	}}
	done := make(chan error, 1)
	go func() {
		done <- ix.Sync(context.Background(), src, SyncConfig{EnableLive: false, PollInterval: 1})
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if h, hash := ix.Tip(); h != 12 || hash != forkHash[12] {
		t.Fatalf("after reorg tip=%d %s want 12 %s", h, hash.String(), forkHash[12].String())
	}
	// The shared prefix block 5 must still be present.
	if _, err := st.GetBlockByHeight(5); err != nil {
		t.Fatalf("shared block 5 missing: %v", err)
	}
}

func TestSyncForkTooDeepStops(t *testing.T) {
	st := newTestStore(t)
	// undo window 5, guard 5: a fork at ancestor 0 from tip 9 is depth 9 > 5.
	ix, _ := New(st, Config{BatchSize: 100, Mode: "p2p", ReorgDepthGuard: 5, UndoWindow: 5}, slog.Default())
	base := newChainGen(10)
	src := &scriptSource{fn: func(step int, from int64) ([]BlockData, error) {
		if step == 0 {
			return blocksOf(base, 0, 9), nil
		}
		if step == 1 {
			return nil, &forkSignal{ancestor: 0}
		}
		return nil, nil
	}}
	done := make(chan error, 1)
	go func() {
		done <- ix.Sync(context.Background(), src, SyncConfig{EnableLive: false, PollInterval: 1})
	}()
	err := <-done
	if !errors.Is(err, ErrReorgTooDeep) {
		t.Fatalf("expected ErrReorgTooDeep, got %v", err)
	}
	// DB must be unchanged at the original tip.
	if h, _ := ix.Tip(); h != 9 {
		t.Fatalf("tip changed after refused reorg: %d", h)
	}
}
