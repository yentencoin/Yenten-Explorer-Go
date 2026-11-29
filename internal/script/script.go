// Package script extracts standard Yenten addresses from scriptPubKey and
// decodes/encodes base58check and bech32 addresses.
package script

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"golang.org/x/crypto/ripemd160"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// Yenten mainnet address version bytes (chainparams.cpp).
const (
	PubKeyAddrVersion = 78 // 'Y' prefixes typical P2PKH addresses (Y...)
	ScriptAddrVersion = 10 // P2SH
	Bech32HRP         = "ytn"
)

// Script type constants, used in the output index.
const (
	TypeUnknown     = "unknown"
	TypePubKey      = "pubkey"
	TypePubKeyHash  = "pubkeyhash"
	TypeScriptHash  = "scripthash"
	TypeMultisig    = "multisig"
	TypeNullData    = "nulldata"
	TypeWitnessV0   = "witness_v0_keyhash"
	TypeWitnessV0SH = "witness_v0_scripthash"
)

// ClassifiedScript is the result of classifying a scriptPubKey.
type ClassifiedScript struct {
	Type    string
	Address string   // empty when no single unambiguous address exists
	Addrs   []string // for multisig, the participating addresses
	// PubKeyHash / ScriptHash hold the raw hash for standard types (useful for
	// matching inputs).
	Hash []byte
	// Version is the address version/type byte when a single canonical address
	// exists (78 P2PKH, 10 P2SH, 0 witness-v0). It distinguishes addresses that
	// share a 20-byte HASH160 but differ in type.
	Version byte
	// Hash160 is the 20-byte address payload for standard types (nil otherwise).
	Hash160 []byte
	// HasAddr reports whether (Version, Hash160) identify a canonical address.
	HasAddr bool
}

// Hash160 returns RIPEMD160(SHA256(b)).
func Hash160(b []byte) []byte {
	s := sha256.Sum256(b)
	h := ripemd160.New()
	h.Write(s[:])
	return h.Sum(nil)
}

// Classify classifies a scriptPubKey and extracts address(es) where unambiguous.
// It never invents an address for non-standard scripts and never attributes the
// full multisig amount to each key (multisig outputs are indexed by their
// participating addresses but the amount handling is up to the caller).
func Classify(scriptPubKey []byte) ClassifiedScript {
	if len(scriptPubKey) == 0 {
		return ClassifiedScript{Type: TypeUnknown}
	}
	// P2PKH: OP_DUP OP_HASH160 <20> OP_EQUALVERIFY OP_CHECKSIG
	if len(scriptPubKey) == 25 &&
		scriptPubKey[0] == 0x76 && scriptPubKey[1] == 0xa9 && scriptPubKey[2] == 0x14 &&
		scriptPubKey[23] == 0x88 && scriptPubKey[24] == 0xac {
		h := scriptPubKey[3:23]
		return withAddr(ClassifiedScript{Type: TypePubKeyHash, Address: Base58Check(PubKeyAddrVersion, h), Hash: clone(h)}, PubKeyAddrVersion, h)
	}
	// P2SH: OP_HASH160 <20> OP_EQUAL
	if len(scriptPubKey) == 23 &&
		scriptPubKey[0] == 0xa9 && scriptPubKey[1] == 0x14 && scriptPubKey[22] == 0x87 {
		h := scriptPubKey[2:22]
		return withAddr(ClassifiedScript{Type: TypeScriptHash, Address: Base58Check(ScriptAddrVersion, h), Hash: clone(h)}, ScriptAddrVersion, h)
	}
	// P2PK: <33 or 65 byte pubkey> OP_CHECKSIG
	if len(scriptPubKey) == 35 && scriptPubKey[0] == 0x21 && scriptPubKey[34] == 0xac {
		h160 := Hash160(scriptPubKey[1:34])
		return withAddr(ClassifiedScript{Type: TypePubKey, Address: Base58Check(PubKeyAddrVersion, h160), Hash: h160}, PubKeyAddrVersion, h160)
	}
	if len(scriptPubKey) == 67 && scriptPubKey[0] == 0x41 && scriptPubKey[66] == 0xac {
		h160 := Hash160(scriptPubKey[1:66])
		return withAddr(ClassifiedScript{Type: TypePubKey, Address: Base58Check(PubKeyAddrVersion, h160), Hash: h160}, PubKeyAddrVersion, h160)
	}
	// Witness v0 keyhash: OP_0 <20>
	if len(scriptPubKey) == 22 && scriptPubKey[0] == 0x00 && scriptPubKey[1] == 0x14 {
		h := scriptPubKey[2:22]
		return withAddr(ClassifiedScript{Type: TypeWitnessV0, Address: Bech32Encode(Bech32HRP, 0, h), Hash: clone(h)}, 0, h)
	}
	// Witness v0 scripthash: OP_0 <32>. The program is 32 bytes and does not fit
	// the 20-byte HASH160 identity scheme, so it has an Address string but no
	// address-ID identity (HasAddr=false); it is still spend-tracked via UTXO.
	if len(scriptPubKey) == 34 && scriptPubKey[0] == 0x00 && scriptPubKey[1] == 0x20 {
		h := scriptPubKey[2:34]
		return ClassifiedScript{Type: TypeWitnessV0SH, Address: Bech32Encode(Bech32HRP, 0, h), Hash: clone(h)}
	}
	// Null data: OP_RETURN ...
	if scriptPubKey[0] == 0x6a {
		return ClassifiedScript{Type: TypeNullData}
	}
	// Multisig: OP_m <pubkeys...> OP_n OP_CHECKMULTISIG
	if addrs, ok := classifyMultisig(scriptPubKey); ok {
		return ClassifiedScript{Type: TypeMultisig, Addrs: addrs}
	}
	return ClassifiedScript{Type: TypeUnknown}
}

// withAddr sets the version/hash160 identity for a classifiable single address.
func withAddr(cs ClassifiedScript, version byte, h160 []byte) ClassifiedScript {
	if len(h160) == 20 {
		cs.Version = version
		cs.Hash160 = clone(h160)
		cs.HasAddr = true
	}
	return cs
}

func classifyMultisig(s []byte) ([]string, bool) {
	if len(s) < 3 {
		return nil, false
	}
	if s[0] < 0x51 || s[0] > 0x60 { // OP_1..OP_16
		return nil, false
	}
	if s[len(s)-1] != 0xae { // OP_CHECKMULTISIG
		return nil, false
	}
	pos := 1
	var addrs []string
	for pos < len(s)-2 {
		var pkLen int
		switch s[pos] {
		case 0x21:
			pkLen = 33
		case 0x41:
			pkLen = 65
		default:
			return nil, false
		}
		if pos+1+pkLen > len(s)-2 {
			return nil, false
		}
		pub := s[pos+1 : pos+1+pkLen]
		addrs = append(addrs, Base58Check(PubKeyAddrVersion, Hash160(pub)))
		pos += 1 + pkLen
	}
	if pos != len(s)-2 {
		return nil, false
	}
	if s[pos] < 0x51 || s[pos] > 0x60 {
		return nil, false
	}
	return addrs, true
}

func clone(b []byte) []byte {
	c := make([]byte, len(b))
	copy(c, b)
	return c
}

// Base58Check encodes a version byte + payload with a double-SHA256 checksum.
func Base58Check(version byte, payload []byte) string {
	data := make([]byte, 0, 1+len(payload)+4)
	data = append(data, version)
	data = append(data, payload...)
	sum := chain.DoubleSHA256(data)
	data = append(data, sum[0], sum[1], sum[2], sum[3])
	return base58Encode(data)
}

// DecodeBase58Check decodes a base58check string and returns the version byte and
// payload, verifying the checksum.
func DecodeBase58Check(s string) (version byte, payload []byte, err error) {
	data, err := base58Decode(s)
	if err != nil {
		return 0, nil, err
	}
	if len(data) < 5 {
		return 0, nil, errors.New("script: base58check too short")
	}
	body := data[:len(data)-4]
	sum := chain.DoubleSHA256(body)
	for i := 0; i < 4; i++ {
		if sum[i] != data[len(data)-4+i] {
			return 0, nil, errors.New("script: base58check checksum mismatch")
		}
	}
	return body[0], body[1:], nil
}

const b58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

var b58Index = func() [256]int {
	var idx [256]int
	for i := range idx {
		idx[i] = -1
	}
	for i := 0; i < len(b58Alphabet); i++ {
		idx[b58Alphabet[i]] = i
	}
	return idx
}()

func base58Encode(b []byte) string {
	// Count leading zero bytes; each becomes a leading '1'.
	zeros := 0
	for zeros < len(b) && b[zeros] == 0 {
		zeros++
	}
	// Base-256 -> base-58 conversion, big-endian in buf.
	size := (len(b)-zeros)*138/100 + 1
	buf := make([]byte, size)
	j := size
	for _, v := range b[zeros:] {
		carry := int(v)
		k := size - 1
		for ; k >= 0 && (carry != 0 || k >= j); k-- {
			carry += 256 * int(buf[k])
			buf[k] = byte(carry % 58)
			carry /= 58
		}
		j = k
	}
	// Skip leading zero digits.
	i := 0
	for i < size && buf[i] == 0 {
		i++
	}
	var out []byte
	for n := 0; n < zeros; n++ {
		out = append(out, '1')
	}
	for ; i < size; i++ {
		out = append(out, b58Alphabet[buf[i]])
	}
	return string(out)
}

func base58Decode(s string) ([]byte, error) {
	zeros := 0
	for zeros < len(s) && s[zeros] == '1' {
		zeros++
	}
	size := (len(s)-zeros)*733/1000 + 1
	buf := make([]byte, size)
	j := size
	for i := zeros; i < len(s); i++ {
		c := s[i]
		if int(c) >= len(b58Index) || b58Index[c] < 0 {
			return nil, fmt.Errorf("script: invalid base58 char %q", c)
		}
		carry := b58Index[c]
		k := size - 1
		for ; k >= 0 && (carry != 0 || k >= j); k-- {
			carry += 58 * int(buf[k])
			buf[k] = byte(carry & 0xff)
			carry >>= 8
		}
		j = k
	}
	i := 0
	for i < size && buf[i] == 0 {
		i++
	}
	out := make([]byte, zeros)
	out = append(out, buf[i:]...)
	return out, nil
}

// AddressFromIdentity renders the canonical address string for a version byte
// and 20-byte HASH160 payload. Version 78 -> P2PKH (Y...), 10 -> P2SH, 0 ->
// witness v0 (bech32 "ytn").
func AddressFromIdentity(version byte, h160 []byte) string {
	if len(h160) != 20 {
		return ""
	}
	switch version {
	case 0:
		return Bech32Encode(Bech32HRP, 0, h160)
	default:
		return Base58Check(version, h160)
	}
}

// DecodeAddress parses a canonical Yenten address string into its version byte
// and 20-byte HASH160 payload. Supports base58check (P2PKH/P2SH) and bech32
// ("ytn", witness v0). Returns ok=false for unrecognized input.
func DecodeAddress(addr string) (version byte, h160 [20]byte, ok bool) {
	if addr == "" {
		return 0, h160, false
	}
	// bech32: lowercase prefix "ytn1"?
	lower := addr
	if len(lower) > 4 && (lower[:4] == "ytn1" || lower[:4] == "YTN1") {
		if v, prog, err := bech32Decode(Bech32HRP, lower); err == nil && v == 0 && len(prog) == 20 {
			copy(h160[:], prog)
			return 0, h160, true
		}
	}
	if ver, payload, err := DecodeBase58Check(addr); err == nil && len(payload) == 20 {
		if ver == PubKeyAddrVersion || ver == ScriptAddrVersion {
			copy(h160[:], payload)
			return ver, h160, true
		}
	}
	return 0, h160, false
}
