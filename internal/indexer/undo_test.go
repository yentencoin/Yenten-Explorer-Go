package indexer

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/script"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

func lookupAid(t *testing.T, st *store.Store, ver byte, h160 [20]byte) schema.AddrID {
	t.Helper()
	aid, err := st.LookupAddrID(schema.MakeAddrIdentity(ver, h160))
	if err != nil {
		t.Fatalf("lookup aid: %v", err)
	}
	return aid
}

func addrIdent(ver byte, h160 [20]byte) schema.AddrIdentity {
	return schema.MakeAddrIdentity(ver, h160)
}

// aggSnapshot returns the aggregate amounts for an address string (0s if absent).
func aggSnapshot(t *testing.T, ix *Indexer, addr string) (received, sent, balance int64, txcount uint64) {
	t.Helper()
	ver, h160, ok := script.DecodeAddress(addr)
	if !ok {
		t.Fatalf("bad address %q", addr)
	}
	aid, err := ix.store.LookupAddrID(schema.MakeAddrIdentity(ver, h160))
	if err != nil {
		return 0, 0, 0, 0
	}
	agg, err := ix.store.GetAddrAgg(aid)
	if err != nil {
		return 0, 0, 0, 0
	}
	return agg.Received, agg.Sent, agg.Balance, agg.TxCount
}

// TestUndoMultiTxSameAddress is P0#1 test #1: two different transactions in one
// block touch the same address; after reorg the aggregate must exactly match the
// pre-block state (not just the last delta).
func TestUndoMultiTxSameAddress(t *testing.T) {
	st := newTestStore(t)
	ix, err := New(st, Config{BatchSize: 100, Mode: "archive"}, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if err != nil {
		t.Fatal(err)
	}
	addrA := script.Classify(p2pkhScript(0xAA)).Address

	// Block 0: coinbase pays addrB 100.
	cb0 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 100 * 100000000, script: p2pkhScript(0xBB)}}}
	raw0, h0 := buildBlock(chain.Hash{}, 0, cb0)
	if err := ix.ApplyBlock(raw0); err != nil {
		t.Fatal(err)
	}

	// Block 1: TWO transactions both paying addrA, plus one paying addrC.
	// (coinbase + tx1 + tx2). Both tx1 and tx2 credit addrA -> two AddressDeltas
	// for the same AddrID in the old code (the bug).
	cb1 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(0xDD)}}}
	tx1 := txBuild{version: 1, inputs: []testIn{{prev: txid(cb0), index: 0}}, outputs: []testOut{
		{value: 30 * 100000000, script: p2pkhScript(0xAA)},
		{value: 69 * 100000000, script: p2pkhScript(0xCC)},
	}}
	tx2 := txBuild{version: 1, inputs: []testIn{{prev: txid(tx1), index: 1}}, outputs: []testOut{
		{value: 60 * 100000000, script: p2pkhScript(0xAA)},
		{value: 8 * 100000000, script: p2pkhScript(0xCC)},
	}}
	raw1, h1 := buildBlock(h0, 1, cb1, tx1, tx2)
	if err := ix.ApplyBlock(raw1); err != nil {
		t.Fatal(err)
	}
	recv1, sent1, bal1, cnt1 := aggSnapshot(t, ix, addrA)
	if recv1 != 90*100000000 || sent1 != 0 || bal1 != 90*100000000 || cnt1 != 2 {
		t.Fatalf("after block1 addrA: recv=%d sent=%d bal=%d cnt=%d", recv1, sent1, bal1, cnt1)
	}

	// Reorg away block 1.
	if err := ix.ReorgTo(context.Background(), 0); err != nil {
		t.Fatalf("reorg: %v", err)
	}
	recv, sent, bal, cnt := aggSnapshot(t, ix, addrA)
	if recv != 0 || sent != 0 || bal != 0 || cnt != 0 {
		t.Fatalf("after reorg addrA should be gone: recv=%d sent=%d bal=%d cnt=%d", recv, sent, bal, cnt)
	}
	// Reapply original block 1 -> must match block1 state again.
	if err := ix.ApplyBlock(raw1); err != nil {
		t.Fatalf("reapply: %v", err)
	}
	recv2, sent2, bal2, cnt2 := aggSnapshot(t, ix, addrA)
	if recv2 != 90*100000000 || sent2 != sent1 || bal2 != bal1 || cnt2 != cnt1 {
		t.Fatalf("reapply mismatch: recv=%d sent=%d bal=%d cnt=%d (want %d,%d,%d,%d)", recv2, sent2, bal2, cnt2, recv1, sent1, bal1, cnt1)
	}
	_ = h1
}

// TestUndoMultiInOutSameTx is P0#1 test #2: one transaction has several
// inputs/outputs for the same address -> exactly one history entry with aggregated
// amounts.
func TestUndoMultiInOutSameTx(t *testing.T) {
	st := newTestStore(t)
	ix, _ := New(st, Config{BatchSize: 100, Mode: "archive"}, slog.Default())
	addrA := script.Classify(p2pkhScript(0xAA)).Address

	// Block 0: coinbase pays addrA in two outputs (40 + 60).
	cb0 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{
		{value: 40 * 100000000, script: p2pkhScript(0xAA)},
		{value: 60 * 100000000, script: p2pkhScript(0xAA)},
	}}
	raw0, h0 := buildBlock(chain.Hash{}, 0, cb0)
	if err := ix.ApplyBlock(raw0); err != nil {
		t.Fatal(err)
	}
	recv, _, _, cnt := aggSnapshot(t, ix, addrA)
	if recv != 100*100000000 || cnt != 1 {
		t.Fatalf("multi-output coinbase: recv=%d cnt=%d", recv, cnt)
	}
	// One history entry for (height 0, txpos 0).
	ver, h160, _ := script.DecodeAddress(addrA)
	_ = ver
	_ = h160
	// Spend both outputs in one tx to addrB.
	cb1 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(0xDD)}}}
	spend := txBuild{version: 1, inputs: []testIn{{prev: txid(cb0), index: 0}, {prev: txid(cb0), index: 1}}, outputs: []testOut{
		{value: 99 * 100000000, script: p2pkhScript(0xBB)},
	}}
	raw1, _ := buildBlock(h0, 1, cb1, spend)
	if err := ix.ApplyBlock(raw1); err != nil {
		t.Fatal(err)
	}
	recv2, sent2, bal2, _ := aggSnapshot(t, ix, addrA)
	if recv2 != 100*100000000 || sent2 != 100*100000000 || bal2 != 0 {
		t.Fatalf("after spend: recv=%d sent=%d bal=%d", recv2, sent2, bal2)
	}
	// Reorg block 1: addrA must return to recv=100, sent=0, bal=100.
	if err := ix.ReorgTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	recv3, sent3, bal3, _ := aggSnapshot(t, ix, addrA)
	if recv3 != 100*100000000 || sent3 != 0 || bal3 != 100*100000000 {
		t.Fatalf("reorg restore: recv=%d sent=%d bal=%d", recv3, sent3, bal3)
	}
}

// TestUndoLastHeightFarBack is P0#1 test #3: an address whose previous activity
// is far before the rolled-back block must get LastHeight pointing at the real
// previous height, not height-1.
func TestUndoLastHeightFarBack(t *testing.T) {
	st := newTestStore(t)
	ix, _ := New(st, Config{BatchSize: 100, Mode: "archive", ReorgDepthGuard: 100000}, slog.Default())
	addrA := script.Classify(p2pkhScript(0xAA)).Address

	// Block 0: coinbase pays addrA (activity at height 0).
	cb0 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 100 * 100000000, script: p2pkhScript(0xAA)}}}
	raw0, h0 := buildBlock(chain.Hash{}, 0, cb0)
	if err := ix.ApplyBlock(raw0); err != nil {
		t.Fatal(err)
	}
	cur := h0
	// Blocks 1..5: unrelated coinbases (addrD), no addrA activity.
	for i := 1; i <= 5; i++ {
		cb := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(0xDD)}}}
		raw, h := buildBlock(cur, uint32(i), cb)
		if err := ix.ApplyBlock(raw); err != nil {
			t.Fatal(err)
		}
		cur = h
	}
	// Block 6: addrA spends to addrB (activity at height 6).
	spend := txBuild{version: 1, inputs: []testIn{{prev: txid(cb0), index: 0}}, outputs: []testOut{{value: 99 * 100000000, script: p2pkhScript(0xBB)}}}
	raw6, h6 := buildBlock(cur, 6, spend)
	if err := ix.ApplyBlock(raw6); err != nil {
		t.Fatal(err)
	}
	ver, h160, _ := script.DecodeAddress(addrA)
	aid := lookupAid(t, st, ver, h160)
	agg, _ := st.GetAddrAgg(aid)
	if agg.LastHeight != 6 {
		t.Fatalf("after block6 LastHeight=%d want 6", agg.LastHeight)
	}
	// Roll back block 6 only.
	if err := ix.ReorgTo(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	agg2, _ := st.GetAddrAgg(aid)
	// Previous activity of addrA was at height 0, not height-1 == 5.
	if agg2.LastHeight != 0 {
		t.Fatalf("after rollback LastHeight=%d want 0 (real previous height)", agg2.LastHeight)
	}
	if agg2.Balance != 100*100000000 || agg2.Sent != 0 {
		t.Fatalf("after rollback balance=%d sent=%d", agg2.Balance, agg2.Sent)
	}
	_ = h6
}

// TestUndoNewAddressRemoved is P0#1 test #4: an address first seen in the
// rolled-back block is fully removed.
func TestUndoNewAddressRemoved(t *testing.T) {
	st := newTestStore(t)
	ix, _ := New(st, Config{BatchSize: 100, Mode: "archive"}, slog.Default())
	addrNew := script.Classify(p2pkhScript(0xEE)).Address

	cb0 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(0xAA)}}}
	raw0, h0 := buildBlock(chain.Hash{}, 0, cb0)
	if err := ix.ApplyBlock(raw0); err != nil {
		t.Fatal(err)
	}
	ver, h160, _ := script.DecodeAddress(addrNew)
	// Before block1, addrNew must not exist.
	if _, e := st.LookupAddrID(addrIdent(ver, h160)); e == nil {
		t.Fatal("addrNew should not exist yet")
	}
	cb1 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 25 * 100000000, script: p2pkhScript(0xEE)}}}
	raw1, _ := buildBlock(h0, 1, cb1)
	if err := ix.ApplyBlock(raw1); err != nil {
		t.Fatal(err)
	}
	aid, e := st.LookupAddrID(addrIdent(ver, h160))
	if e != nil {
		t.Fatal("addrNew should exist after block1")
	}
	if err := ix.ReorgTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if _, e := st.GetAddrAgg(aid); e == nil {
		t.Fatal("addrNew aggregate should be removed after reorg")
	}
}
