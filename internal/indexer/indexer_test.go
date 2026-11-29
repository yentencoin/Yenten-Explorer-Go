package indexer

import (
	"context"
	"encoding/binary"
	"log/slog"
	"math/big"
	"os"
	"testing"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/script"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// buildHeader serializes an 80-byte header. Time is < post-fork threshold so
// block identity = yespower; to keep tests fast we set time > threshold so block
// identity = sha256d (cheap).
func buildHeader(version int32, prev chain.Hash, merkle chain.Hash, tm, bits, nonce uint32) []byte {
	b := make([]byte, 80)
	binary.LittleEndian.PutUint32(b[0:], uint32(version))
	copy(b[4:], prev[:])
	copy(b[36:], merkle[:])
	binary.LittleEndian.PutUint32(b[68:], tm)
	binary.LittleEndian.PutUint32(b[72:], bits)
	binary.LittleEndian.PutUint32(b[76:], nonce)
	return b
}

type txBuild struct {
	version int32
	inputs  []testIn
	outputs []testOut
	lock    uint32
}

type testIn struct {
	prev  chain.Hash
	index uint32
}

type testOut struct {
	value  int64
	script []byte
}

func serializeTx(tx txBuild) []byte {
	b := make([]byte, 0, 64)
	b = binary.LittleEndian.AppendUint32(b, uint32(tx.version))
	b = chain.PutCompactSize(b, uint64(len(tx.inputs)))
	for _, in := range tx.inputs {
		b = append(b, in.prev[:]...)
		b = binary.LittleEndian.AppendUint32(b, in.index)
		b = chain.PutCompactSize(b, 0) // empty scriptSig
		b = binary.LittleEndian.AppendUint32(b, 0xffffffff)
	}
	b = chain.PutCompactSize(b, uint64(len(tx.outputs)))
	for _, out := range tx.outputs {
		b = binary.LittleEndian.AppendUint64(b, uint64(out.value))
		b = chain.PutCompactSize(b, uint64(len(out.script)))
		b = append(b, out.script...)
	}
	b = binary.LittleEndian.AppendUint32(b, tx.lock)
	return b
}

func txid(tx txBuild) chain.Hash { return chain.DoubleSHA256(serializeTx(tx)) }

// buildBlock builds a full serialized block from txs, with post-fork time so the
// identity hash is SHA256d. Returns the raw block and its hash.
func buildBlock(prev chain.Hash, nonce uint32, txs ...txBuild) ([]byte, chain.Hash) {
	var serialized [][]byte
	var txids []chain.Hash
	for _, t := range txs {
		s := serializeTx(t)
		serialized = append(serialized, s)
		txids = append(txids, chain.DoubleSHA256(s))
	}
	merkle := chain.MerkleRoot(txids)
	hdr := buildHeader(2, prev, merkle, 1700000000+nonce, 0x1e3fffff, nonce)
	b := append([]byte{}, hdr...)
	b = chain.PutCompactSize(b, uint64(len(txs)))
	for _, s := range serialized {
		b = append(b, s...)
	}
	h, _ := chain.BlockHash(hdr)
	return b, h
}

func p2pkhScript(tag byte) []byte {
	// OP_DUP OP_HASH160 <20 bytes: tag repeated> OP_EQUALVERIFY OP_CHECKSIG
	spk := []byte{0x76, 0xa9, 0x14}
	h := make([]byte, 20)
	for i := range h {
		h[i] = tag
	}
	spk = append(spk, h...)
	spk = append(spk, 0x88, 0xac)
	return spk
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(store.Options{Dir: dir, CacheSize: 8 << 20, MemTableSize: 4 << 20, MaxOpenFiles: 100})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestIndexerBasicAndUTXO(t *testing.T) {
	st := newTestStore(t)
	ix, err := New(st, Config{BatchSize: 100, Mode: "archive"}, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	if err != nil {
		t.Fatal(err)
	}
	// Genesis: coinbase 50 YTN to tag 1.
	genesisCoinbase := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(1)}}}
	raw0, h0 := buildBlock(chain.Hash{}, 0, genesisCoinbase)
	if err := ix.ApplyBlock(raw0); err != nil {
		t.Fatalf("apply genesis: %v", err)
	}
	if h, hash := ix.Tip(); h != 0 || hash != h0 {
		t.Fatalf("tip = %d %s", h, hash.String())
	}

	// Block 1: spend genesis coinbase -> tag 2 (40) and tag 3 (9), fee 1.
	cb1 := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(4)}}}
	spend := txBuild{version: 1,
		inputs:  []testIn{{prev: txid(genesisCoinbase), index: 0}},
		outputs: []testOut{{value: 40 * 100000000, script: p2pkhScript(2)}, {value: 9 * 100000000, script: p2pkhScript(3)}},
	}
	raw1, _ := buildBlock(h0, 1, cb1, spend)
	if err := ix.ApplyBlock(raw1); err != nil {
		t.Fatalf("apply block1: %v", err)
	}
	if h, _ := ix.Tip(); h != 1 {
		t.Fatalf("tip height = %d", h)
	}

	// Genesis coinbase UTXO must be spent (gone).
	if _, err := st.GetUTXO(txid(genesisCoinbase), 0); err == nil {
		t.Fatal("genesis coinbase should be spent")
	}
	// New UTXOs present.
	u2, err := st.GetUTXO(txid(spend), 0)
	if err != nil {
		t.Fatalf("utxo spend:0 missing: %v", err)
	}
	if u2.Value != 40*100000000 {
		t.Fatalf("utxo value %d", u2.Value)
	}
	if _, err := st.GetUTXO(txid(spend), 1); err != nil {
		t.Fatal("utxo spend:1 missing")
	}
	// Address aggregate for the tag2 output (resolve identity via UTXO).
	id2, err := st.GetAddrIdentity(u2.AddrID)
	if err != nil {
		t.Fatalf("addr identity: %v", err)
	}
	h2 := id2.Hash160()
	addr2 := script.AddressFromIdentity(id2.Version(), h2[:])
	m, err := addrAggByString(st, addr2)
	if err != nil {
		t.Fatalf("addr agg: %v", err)
	}
	if m.Balance != 40*100000000 {
		t.Fatalf("addr balance %d want %d", m.Balance, int64(40*100000000))
	}
	// Total money conserved: genesis 50, block1 coinbase 50 => 100 YTN minted;
	// spend moved 49 with 1 fee. Sum of UTXOs = cb1(50) + 40 + 9 = 99, plus fee 1 burned to miner (not modeled as UTXO) = fine.
	var total int64
	total += u2.Value
	u3, _ := st.GetUTXO(txid(spend), 1)
	total += u3.Value
	ucb, _ := st.GetUTXO(txid(cb1), 0)
	total += ucb.Value
	if total != 99*100000000 {
		t.Fatalf("total utxo %d want %d", total, int64(99*100000000))
	}

	// Now reorg: rollback block 1, apply a competing block 1' that spends genesis
	// to tag 5 only.
	if err := ix.ReorgTo(context.Background(), 0); err != nil {
		t.Fatalf("reorg: %v", err)
	}
	if h, hash := ix.Tip(); h != 0 || hash != h0 {
		t.Fatalf("after reorg tip = %d %s want 0 %s", h, hash.String(), h0.String())
	}
	// Genesis UTXO must be restored.
	if _, err := st.GetUTXO(txid(genesisCoinbase), 0); err != nil {
		t.Fatalf("genesis utxo should be restored: %v", err)
	}
	// Block1 spend UTXO must be gone.
	if _, err := st.GetUTXO(txid(spend), 0); err == nil {
		t.Fatal("spend utxo should be gone after reorg")
	}
	// Address tag2 aggregate should be removed (balance zero).
	if _, err := addrAggByString(st, addr2); err == nil {
		t.Fatal("addr2 agg should be removed after reorg")
	}

	// Apply competing block 1'.
	spend2 := txBuild{version: 1, inputs: []testIn{{prev: txid(genesisCoinbase), index: 0}}, outputs: []testOut{{value: 49 * 100000000, script: p2pkhScript(5)}}}
	raw1b, h1b := buildBlock(h0, 99, cb1, spend2)
	if err := ix.ApplyBlock(raw1b); err != nil {
		t.Fatalf("apply block1': %v", err)
	}
	if h, hash := ix.Tip(); h != 1 || hash != h1b {
		t.Fatalf("tip after 1' = %d %s", h, hash.String())
	}
	u5, err := st.GetUTXO(txid(spend2), 0)
	if err != nil {
		t.Fatalf("utxo spend2 missing: %v", err)
	}
	if u5.Value != 49*100000000 {
		t.Fatalf("utxo spend2 value %d", u5.Value)
	}
}

func TestReorgUndoBalance(t *testing.T) {
	st := newTestStore(t)
	ix, _ := New(st, Config{BatchSize: 100, Mode: "archive"}, slog.Default())
	cb := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(1)}}}
	raw0, h0 := buildBlock(chain.Hash{}, 0, cb)
	if err := ix.ApplyBlock(raw0); err != nil {
		t.Fatal(err)
	}
	// Capture balance at tip 0.
	m0, _ := addrAggByString(st, mustAddrFromScript(t, p2pkhScript(1)))
	raw1, _ := buildBlock(h0, 1, txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(2)}}})
	if err := ix.ApplyBlock(raw1); err != nil {
		t.Fatal(err)
	}
	if err := ix.ReorgTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	m1, err := addrAggByString(st, mustAddrFromScript(t, p2pkhScript(1)))
	if err != nil {
		t.Fatalf("addr1 meta after reorg: %v", err)
	}
	if m1.Balance != m0.Balance || m1.TxCount != m0.TxCount {
		t.Fatalf("balance not restored: %d vs %d (tx %d vs %d)", m1.Balance, m0.Balance, m1.TxCount, m0.TxCount)
	}
}

func mustAddrFromScript(t *testing.T, spk []byte) string {
	t.Helper()
	cls := script.Classify(spk)
	if cls.Address == "" {
		t.Fatal("no address")
	}
	return cls.Address
}

func TestChainRecoverySynthetic(t *testing.T) {
	// Build a fake blocks dir with a fork and verify ActiveChain picks heaviest.
	dir := t.TempDir()
	os.MkdirAll(dir, 0o755)
	// We can't easily write blk records without magic format; reuse blkfile format.
	// genesis
	cb := txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(1)}}}
	raw0, h0 := buildBlock(chain.Hash{}, 0, cb)
	raw1a, h1a := buildBlock(h0, 1, cb)
	raw2a, _ := buildBlock(h1a, 2, cb)
	raw1b, h1b := buildBlock(h0, 50, cb)
	raw2b, h2b := buildBlock(h1b, 51, cb)
	raw3b, h3b := buildBlock(h2b, 52, cb)
	_ = h1a
	writeBlk(t, dir, 0, raw0, raw1a, raw2a, raw1b, raw2b, raw3b)

	cr := NewChainRecovery(dir, nil, slog.Default())
	if err := cr.Scan(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	ch, err := cr.ActiveChain()
	if err != nil {
		t.Fatal(err)
	}
	if len(ch) != 4 {
		t.Fatalf("active chain len = %d want 4 (genesis+1b+2b+3b)", len(ch))
	}
	if ch[len(ch)-1].Hash != h3b {
		t.Fatalf("tip = %s want %s", ch[len(ch)-1].Hash.String(), h3b.String())
	}
}

func writeBlk(t *testing.T, dir string, num int, blocks ...[]byte) {
	t.Helper()
	path := dir + "/" + blkName(num)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, raw := range blocks {
		hdr := make([]byte, 8)
		copy(hdr[:4], []byte{0xad, 0x5a, 0xeb, 0x9f})
		binary.LittleEndian.PutUint32(hdr[4:], uint32(len(raw)))
		f.Write(hdr)
		f.Write(raw)
	}
}

func blkName(num int) string {
	d := []byte{'0', '0', '0', '0', '0'}
	for i := 4; i >= 0 && num > 0; i-- {
		d[i] = byte('0' + num%10)
		num /= 10
	}
	return "blk" + string(d) + ".dat"
}

var _ = big.NewInt
var _ = schema.SchemaVersion

// TestCrashRecoveryConsistency verifies that after a simulated crash (store
// closed and reopened), the persisted tip and UTXO set are consistent: the tip
// block's UTXOs exist and no partial block is applied.
func TestCrashRecoveryConsistency(t *testing.T) {
	dir := t.TempDir()
	open := func() (*store.Store, *Indexer) {
		st, err := store.Open(store.Options{Dir: dir, CacheSize: 8 << 20, MemTableSize: 4 << 20, MaxOpenFiles: 100})
		if err != nil {
			t.Fatal(err)
		}
		ix, err := New(st, Config{BatchSize: 100, Mode: "archive"}, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		return st, ix
	}
	st, ix := open()
	cb := func(tag byte) txBuild {
		return txBuild{version: 1, inputs: []testIn{{prev: chain.Hash{}, index: 0xffffffff}}, outputs: []testOut{{value: 50 * 100000000, script: p2pkhScript(tag)}}}
	}
	raw0, h0 := buildBlock(chain.Hash{}, 0, cb(1))
	if err := ix.ApplyBlock(raw0); err != nil {
		t.Fatal(err)
	}
	raw1, h1 := buildBlock(h0, 1, cb(2))
	if err := ix.ApplyBlock(raw1); err != nil {
		t.Fatal(err)
	}
	// Simulate crash: close without graceful flush (data must still be durable
	// because each block used Sync).
	st.Close()

	// Reopen and verify.
	st2, ix2 := open()
	defer st2.Close()
	h, hash := ix2.Tip()
	if h != 1 || hash != h1 {
		t.Fatalf("after reopen tip=%d %s want 1 %s", h, hash.String(), h1.String())
	}
	// Block 1 coinbase UTXO must exist.
	cb1 := cb(2)
	if _, err := st2.GetUTXO(txid(cb1), 0); err != nil {
		t.Fatalf("tip block utxo missing after reopen: %v", err)
	}
	// Re-applying the tip block must be an idempotent no-op.
	if err := ix2.ApplyBlock(raw1); err != nil {
		t.Fatalf("re-applying tip should be no-op: %v", err)
	}
	if hh, _ := ix2.Tip(); hh != 1 {
		t.Fatalf("tip changed after idempotent reapply: %d", hh)
	}
}
