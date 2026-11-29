package httpapi

import (
	"encoding/binary"
	"io"
	"log/slog"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

type slogLogger = slog.Logger

func newDiscard() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// syntheticGenesis builds a minimal genesis block with a coinbase paying a valid
// Yenten P2PKH script, using a post-fork timestamp so identity = SHA256d (fast).
func syntheticGenesis(t interface{ Helper() }) []byte {
	cb := buildTx(1, []testIn{{}}, nil, []testOut{{50_00000000, testP2PKH(7)}})
	var txid chain.Hash = chain.DoubleSHA256(cb)
	merkle := chain.MerkleRoot([]chain.Hash{txid})
	hdr := make([]byte, 80)
	binary.LittleEndian.PutUint32(hdr[0:], 2)
	copy(hdr[36:], merkle[:])
	binary.LittleEndian.PutUint32(hdr[68:], 1700000000)
	binary.LittleEndian.PutUint32(hdr[72:], 0x1e3fffff)
	binary.LittleEndian.PutUint32(hdr[76:], 1)
	b := append([]byte{}, hdr...)
	b = chain.PutCompactSize(b, 1)
	b = append(b, cb...)
	return b
}

type testIn struct {
	prev  chain.Hash
	index uint32
}

type testOut struct {
	value  int64
	script []byte
}

func buildTx(version int32, ins []testIn, _ interface{}, outs []testOut) []byte {
	b := make([]byte, 0, 64)
	b = binary.LittleEndian.AppendUint32(b, uint32(version))
	b = chain.PutCompactSize(b, uint64(len(ins)))
	for _, in := range ins {
		if in.index == 0 && in.prev.IsZero() {
			// coinbase
			b = append(b, make([]byte, 32)...)
			b = binary.LittleEndian.AppendUint32(b, 0xffffffff)
			b = chain.PutCompactSize(b, 2)
			b = append(b, 0x02, 0x01)
			b = binary.LittleEndian.AppendUint32(b, 0xffffffff)
			continue
		}
		b = append(b, in.prev[:]...)
		b = binary.LittleEndian.AppendUint32(b, in.index)
		b = chain.PutCompactSize(b, 0)
		b = binary.LittleEndian.AppendUint32(b, 0xffffffff)
	}
	b = chain.PutCompactSize(b, uint64(len(outs)))
	for _, o := range outs {
		b = binary.LittleEndian.AppendUint64(b, uint64(o.value))
		b = chain.PutCompactSize(b, uint64(len(o.script)))
		b = append(b, o.script...)
	}
	b = binary.LittleEndian.AppendUint32(b, 0)
	return b
}

func testP2PKH(tag byte) []byte {
	spk := []byte{0x76, 0xa9, 0x14}
	for i := 0; i < 20; i++ {
		spk = append(spk, tag)
	}
	spk = append(spk, 0x88, 0xac)
	return spk
}
