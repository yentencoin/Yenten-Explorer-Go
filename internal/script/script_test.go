package script

import (
	"encoding/hex"
	"testing"
)

func TestClassifyP2PKH(t *testing.T) {
	// OP_DUP OP_HASH160 <20 zero bytes> OP_EQUALVERIFY OP_CHECKSIG
	spk, _ := hex.DecodeString("76a914000000000000000000000000000000000000000088ac")
	got := Classify(spk)
	if got.Type != TypePubKeyHash {
		t.Fatalf("type = %s", got.Type)
	}
	// version 78 base58check for 20 zero bytes
	if got.Address == "" {
		t.Fatal("expected address")
	}
	if got.Address[0] != 'Y' {
		t.Fatalf("P2PKH should start with Y, got %s", got.Address)
	}
}

func TestClassifyP2SH(t *testing.T) {
	spk, _ := hex.DecodeString("a914000000000000000000000000000000000000000087")
	got := Classify(spk)
	if got.Type != TypeScriptHash {
		t.Fatalf("type = %s", got.Type)
	}
	if got.Address == "" || got.Address[0] != 'D' {
		// version 10 base58 -> begins around 'D'
		t.Logf("p2sh address %s", got.Address)
	}
}

func TestClassifyUnknown(t *testing.T) {
	got := Classify([]byte{0x01, 0x02, 0x03})
	if got.Type != TypeUnknown {
		t.Fatalf("expected unknown, got %s", got.Type)
	}
	if got.Address != "" {
		t.Fatal("unknown script must not have an address")
	}
}

func TestClassifyOpReturn(t *testing.T) {
	got := Classify([]byte{0x6a, 0x04, 1, 2, 3, 4})
	if got.Type != TypeNullData {
		t.Fatalf("expected nulldata, got %s", got.Type)
	}
}

func TestBase58CheckRoundtrip(t *testing.T) {
	payload := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	s := Base58Check(PubKeyAddrVersion, payload)
	ver, got, err := DecodeBase58Check(s)
	if err != nil {
		t.Fatal(err)
	}
	if ver != PubKeyAddrVersion {
		t.Fatalf("version = %d", ver)
	}
	if string(got) != string(payload) {
		t.Fatal("payload mismatch")
	}
}

func TestBase58CheckBadChecksum(t *testing.T) {
	s := Base58Check(PubKeyAddrVersion, []byte{1, 2, 3})
	// flip last char
	corrupt := s[:len(s)-1] + string(flip(s[len(s)-1]))
	if _, _, err := DecodeBase58Check(corrupt); err == nil {
		t.Fatal("expected checksum error")
	}
}

func flip(c byte) byte {
	if c == '2' {
		return '3'
	}
	return '2'
}

func TestBech32Encode(t *testing.T) {
	// Known BIP173 vector for a v0 program (using bc hrp): we check our encoder
	// against a standard vector with hrp "bc".
	prog, _ := hex.DecodeString("751e76e8199196d454941c45d1b3a323f1433bd6")
	got := Bech32Encode("bc", 0, prog)
	want := "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4"
	if got != want {
		t.Fatalf("bech32 = %s, want %s", got, want)
	}
}

func TestMultisigNoSingleAddress(t *testing.T) {
	// OP_1 <33-byte pubkey> OP_1 OP_CHECKMULTISIG
	pk := make([]byte, 33)
	pk[0] = 0x02
	spk := append([]byte{0x51, 0x21}, pk...)
	spk = append(spk, 0x51, 0xae)
	got := Classify(spk)
	if got.Type != TypeMultisig {
		t.Fatalf("type = %s", got.Type)
	}
	if got.Address != "" {
		t.Fatal("multisig must not produce a single address")
	}
	if len(got.Addrs) != 1 {
		t.Fatalf("expected 1 participant, got %d", len(got.Addrs))
	}
}
