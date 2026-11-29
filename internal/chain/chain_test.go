package chain

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func putU32(b []byte, v uint32) { binary.LittleEndian.PutUint32(b, v) }

// genesisBlock constructs the Yenten mainnet genesis block from the exact
// parameters in chainparams.cpp and returns its serialized bytes.
func genesisBlock() []byte {
	// Coinbase scriptSig: CScript() << 486604799 << CScriptNum(4) << timestamp
	timestamp := []byte("Tondemonee Atasya Kamisama Dayo...2017.10.03")
	var scriptSig []byte
	// push 486604799 (CScriptNum little-endian, 4 bytes: ff ff 00 1d)
	scriptSig = append(scriptSig, 0x04, 0xff, 0xff, 0x00, 0x1d)
	// push CScriptNum(4) -> 0x04 (1 byte)
	scriptSig = append(scriptSig, 0x01, 0x04)
	// push timestamp
	scriptSig = append(scriptSig, byte(len(timestamp)))
	scriptSig = append(scriptSig, timestamp...)

	// genesis output script: <pubkey> OP_CHECKSIG
	pub, _ := hexDecode("04678afdb0fe5548271967f1a67130b7105cd6a828e03909a67962e0ea1f61deb649f6bc3f4cef38c4f35504e51ec112de5c384df7ba0b8d578a4c702b6bf11d5f")
	var spk []byte
	spk = append(spk, byte(len(pub)))
	spk = append(spk, pub...)
	spk = append(spk, 0xac)

	// Build coinbase tx non-witness serialization.
	var tx []byte
	tx = appendU32LE(tx, 1)                         // version
	tx = append(tx, 0x01)                           // 1 input
	tx = append(tx, make([]byte, 32)...)            // prev txid = 0
	tx = appendU32LE(tx, 0xffffffff)                // prev index
	tx = PutCompactSize(tx, uint64(len(scriptSig))) // scriptSig len
	tx = append(tx, scriptSig...)                   // scriptSig
	tx = appendU32LE(tx, 0xffffffff)                // sequence
	tx = append(tx, 0x01)                           // 1 output
	tx = appendU64LE(tx, 50*100000000)              // value
	tx = PutCompactSize(tx, uint64(len(spk)))       // spk len
	tx = append(tx, spk...)                         // spk
	tx = appendU32LE(tx, 0)                         // locktime

	txid := DoubleSHA256(tx)
	merkle := MerkleRoot([]Hash{txid})

	var blk []byte
	blk = appendU32LE(blk, 1)              // version
	blk = append(blk, make([]byte, 32)...) // prev
	blk = append(blk, merkle[:]...)        // merkle
	blk = appendU32LE(blk, 1507032424)     // time
	blk = appendU32LE(blk, 0x1e3fffff)     // bits
	blk = appendU32LE(blk, 168808)         // nonce
	blk = append(blk, 0x01)                // tx count
	blk = append(blk, tx...)
	return blk
}

func hexDecode(s string) ([]byte, error) {
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		var hi, lo byte
		hi = unhex(s[2*i])
		lo = unhex(s[2*i+1])
		out[i] = hi<<4 | lo
	}
	return out, nil
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10
	}
	return 0
}

func TestGenesisBlock(t *testing.T) {
	raw := genesisBlock()
	blk, n, err := ParseBlock(raw)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(raw) {
		t.Fatalf("consumed %d of %d bytes", n, len(raw))
	}
	wantHash := "00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab"
	if blk.Header.Hash.String() != wantHash {
		t.Fatalf("block hash = %s, want %s", blk.Header.Hash.String(), wantHash)
	}
	wantMerkle := "92874e7221a12cedde2a7335f733ee03f79694355cda3e383d3f531e3cf9672a"
	if blk.Header.MerkleRoot.String() != wantMerkle {
		t.Fatalf("merkle = %s, want %s", blk.Header.MerkleRoot.String(), wantMerkle)
	}
	if len(blk.Transactions) != 1 {
		t.Fatalf("tx count = %d", len(blk.Transactions))
	}
	tx := blk.Transactions[0]
	if !tx.Inputs[0].Coinbase {
		t.Fatal("expected coinbase input")
	}
	if tx.Outputs[0].Value != 50*100000000 {
		t.Fatalf("genesis reward = %d", tx.Outputs[0].Value)
	}
	// Merkle root recomputed from parsed tx must match header.
	recomputed := MerkleRoot([]Hash{tx.TxID})
	if recomputed != blk.Header.MerkleRoot {
		t.Fatalf("recomputed merkle %s != header %s", recomputed.String(), blk.Header.MerkleRoot.String())
	}
}

func TestCompactSizeRoundtrip(t *testing.T) {
	cases := []uint64{0, 1, 0xfc, 0xfd, 0xffff, 0x10000, 0xffffffff, 0x100000000}
	for _, v := range cases {
		b := PutCompactSize(nil, v)
		if len(b) != CompactSizeLen(v) {
			t.Fatalf("len mismatch for %d: got %d want %d", v, len(b), CompactSizeLen(v))
		}
		c := newCursor(b)
		got, err := c.CompactSize()
		if err != nil {
			t.Fatalf("decode %d: %v", v, err)
		}
		if got != v {
			t.Fatalf("roundtrip %d -> %d", v, got)
		}
		if !c.EOF() {
			t.Fatalf("trailing bytes for %d", v)
		}
	}
}

func TestCompactSizeNonCanonical(t *testing.T) {
	// 0xfd 0xfc 0x00 encodes 0xfc which should have been a single byte.
	b := []byte{0xfd, 0xfc, 0x00}
	c := newCursor(b)
	if _, err := c.CompactSize(); err == nil {
		t.Fatal("expected non-canonical error")
	}
}

func TestBlockHashSwitch(t *testing.T) {
	// A post-2023 header (time > 1675036800) uses SHA256d identity.
	h := make([]byte, 80)
	putU32(h[68:], 1675036801)
	got, err := BlockHash(h)
	if err != nil {
		t.Fatal(err)
	}
	want := DoubleSHA256(h)
	if got != want {
		t.Fatal("post-fork block hash should be sha256d")
	}
}

func TestReadU32Boundaries(t *testing.T) {
	if readU32LE([]byte{1, 0, 0, 0}) != 1 {
		t.Fatal("readU32LE failed")
	}
	if !bytes.Equal(PutCompactSize(nil, 0xfd), []byte{0xfd, 0xfd, 0x00}) {
		t.Fatal("compactsize 0xfd encoding")
	}
}
