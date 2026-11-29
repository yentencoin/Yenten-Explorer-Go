package yespower

import (
	"encoding/hex"
	"testing"
)

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// Genesis block header (mainnet) serialized, 80 bytes.
// version=1, prev=00.., merkle=92874e..672a (internal LE), time=1507032424,
// bits=0x1e3fffff, nonce=168808.
func genesisHeader() []byte {
	h := make([]byte, 80)
	// version 1 little-endian
	h[0] = 1
	// merkle root 92874e7221a12cedde2a7335f733ee03f79694355cda3e383d3f531e3cf9672a
	// reversed into internal byte order
	m := mustHex("92874e7221a12cedde2a7335f733ee03f79694355cda3e383d3f531e3cf9672a")
	for i := 0; i < 32; i++ {
		h[36+i] = m[31-i]
	}
	putU32LE(h[68:], 1507032424)
	putU32LE(h[72:], 0x1e3fffff)
	putU32LE(h[76:], 168808)
	return h
}

func putU32LE(b []byte, v uint32) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
	b[2] = byte(v >> 16)
	b[3] = byte(v >> 24)
}

func TestGenesisPoWHash(t *testing.T) {
	pow, err := YentenYespowerHash(genesisHeader())
	if err != nil {
		t.Fatal(err)
	}
	// display order (reversed)
	got := reverseHex(pow)
	want := "00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab"
	if got != want {
		t.Fatalf("genesis pow hash = %s, want %s", got, want)
	}
}

func reverseHex(b []byte) string {
	r := make([]byte, len(b))
	for i := range b {
		r[i] = b[len(b)-1-i]
	}
	return hex.EncodeToString(r)
}
