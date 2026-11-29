package indexer

import (
	"context"
	"log/slog"
	"testing"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/script"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// TestUTXOSecondaryIndexAndCount verifies W: index + global utxo_count after
// create, spend, intra-block spend, and reorg.
func TestUTXOSecondaryIndexAndCount(t *testing.T) {
	st := newTestStore(t)
	ix, _ := New(st, Config{BatchSize: 100, Mode: "archive"}, slog.Default())
	addrA := script.Classify(p2pkhScript(0xAA)).Address
	addrB := script.Classify(p2pkhScript(0xBB)).Address

	// Block 0: coinbase pays addrA 50.
	cb0 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(0xAA)}}}
	raw0, h0 := buildBlock(chain.Hash{}, 0, cb0)
	if err := ix.ApplyBlock(raw0); err != nil {
		t.Fatal(err)
	}
	if got := utxoCount(t, st); got != 1 {
		t.Fatalf("utxo_count after block0 = %d want 1", got)
	}
	if n := addrUTXOCount(t, st, addrA); n != 1 {
		t.Fatalf("addrA W: count = %d want 1", n)
	}

	// Block 1: spend addrA -> 2 outputs (addrA 20, addrB 29), fee 1.
	cb1 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(0xDD)}}}
	spend := txBuild{version: 1, inputs: []testIn{{prev: txid(cb0), index: 0}}, outputs: []testOut{
		{value: 20 * 100000000, script: p2pkhScript(0xAA)},
		{value: 29 * 100000000, script: p2pkhScript(0xBB)},
	}}
	raw1, _ := buildBlock(h0, 1, cb1, spend)
	if err := ix.ApplyBlock(raw1); err != nil {
		t.Fatal(err)
	}
	// UTXOs: cb1 (addrD), spend:0 (addrA), spend:1 (addrB) = 3.
	if got := utxoCount(t, st); got != 3 {
		t.Fatalf("utxo_count after block1 = %d want 3", got)
	}
	if n := addrUTXOCount(t, st, addrA); n != 1 {
		t.Fatalf("addrA W: count after spend = %d want 1", n)
	}

	// Reorg block 1 -> back to 1 UTXO (genesis coinbase), addrA 1, addrB 0.
	if err := ix.ReorgTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if got := utxoCount(t, st); got != 1 {
		t.Fatalf("utxo_count after reorg = %d want 1", got)
	}
	if n := addrUTXOCount(t, st, addrA); n != 1 {
		t.Fatalf("addrA W: count after reorg = %d want 1", n)
	}
	if n := addrUTXOCount(t, st, addrB); n != 0 {
		t.Fatalf("addrB W: count after reorg = %d want 0", n)
	}
}

func utxoCount(t *testing.T, st interface{ Get([]byte) ([]byte, error) }) int64 {
	t.Helper()
	b, err := st.Get(schema.StatsKey("utxo_count"))
	if err != nil || len(b) < 8 {
		return 0
	}
	return int64(beU64(b))
}

func addrUTXOCount(t *testing.T, st *store.Store, addr string) int {
	t.Helper()
	ver, h160, _ := script.DecodeAddress(addr)
	aid, err := st.LookupAddrID(schema.MakeAddrIdentity(ver, h160))
	if err != nil {
		return 0
	}
	prefix := schema.AddrUTXOPrefix(aid)
	iter, err := st.NewIter(nil)
	if err != nil {
		return 0
	}
	defer iter.Close()
	n := 0
	for iter.SeekGE(prefix); iter.Valid(); iter.Next() {
		k := iter.Key()
		if len(k) < 5 || k[0] != schema.PrefixAddrUTXO || string(k[:5]) != string(prefix) {
			break
		}
		n++
	}
	return n
}
