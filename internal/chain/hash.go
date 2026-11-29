// Package chain implements the Yenten wire/disk serialization formats and the
// hash functions used to identify blocks and transactions.
//
// All consensus rules here are derived from Yenten Core 6.0.4
// (src/primitives/block.cpp, src/primitives/transaction.h, src/consensus/merkle.cpp,
// src/crypto/yespower/*). See docs/CHAIN_FORMAT.md for the documented format and
// the test vectors that pin the implementation.
package chain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/yespower"
)

// Hash is a 32-byte hash in internal byte order (the order hashes are computed
// and concatenated in). Display order is the reverse; use String()/Hex() for the
// human-readable form and FromDisplayHex for parsing.
type Hash [32]byte

// String returns the conventional (reversed) little-endian hex representation
// used by block explorers and RPC, matching uint256::GetHex().
func (h Hash) String() string {
	var r [32]byte
	for i := 0; i < 32; i++ {
		r[i] = h[31-i]
	}
	return hex.EncodeToString(r[:])
}

// Hex is an alias for String.
func (h Hash) Hex() string { return h.String() }

// IsZero reports whether the hash is all zeroes.
func (h Hash) IsZero() bool {
	for _, b := range h {
		if b != 0 {
			return false
		}
	}
	return true
}

// FromDisplayHex parses a reversed (display order) hex hash string.
func FromDisplayHex(s string) (Hash, error) {
	var h Hash
	b, err := hex.DecodeString(s)
	if err != nil {
		return h, err
	}
	if len(b) != 32 {
		return h, fmt.Errorf("chain: hash must be 32 bytes, got %d", len(b))
	}
	for i := 0; i < 32; i++ {
		h[i] = b[31-i]
	}
	return h, nil
}

// MustHash parses a display-order hex hash, panicking on error. For tests and
// constants only.
func MustHash(s string) Hash {
	h, err := FromDisplayHex(s)
	if err != nil {
		panic(err)
	}
	return h
}

// DoubleSHA256 returns SHA256(SHA256(b)).
func DoubleSHA256(b []byte) Hash {
	first := sha256.Sum256(b)
	return Hash(sha256.Sum256(first[:]))
}

// BlockHashTimeThreshold is the header timestamp (inclusive split) above which
// Yenten uses the SHA256d block identity hash instead of Yespower.
// CBlockHeader::GetHash(): if time > 1675036800 (2023-01-30 00:00:00 UTC) use
// SerializeHash (SHA256d), else SerializeHashYespower.
const BlockHashTimeThreshold uint32 = 1675036800

// BlockHash computes the block identity hash from an 80-byte serialized header.
// This is the hash used as mapBlockIndex key and RPC block hash after the
// 2023-01-30 hard fork; before that it equals the Yespower PoW hash.
func BlockHash(header80 []byte) (Hash, error) {
	if len(header80) < 80 {
		return Hash{}, fmt.Errorf("chain: header must be 80 bytes, got %d", len(header80))
	}
	var h Hash
	t := readU32LE(header80[68:])
	if t > BlockHashTimeThreshold {
		h = DoubleSHA256(header80[:80])
		return h, nil
	}
	pow, err := yespower.YentenYespowerHash(header80[:80])
	if err != nil {
		return Hash{}, err
	}
	copy(h[:], pow)
	return h, nil
}

// PoWHash computes the proof-of-work hash (always Yespower) of an 80-byte
// serialized header, matching CBlockHeader::GetPoWHash / CheckProofOfWork.
func PoWHash(header80 []byte) (Hash, error) {
	pow, err := yespower.YentenYespowerHash(header80)
	if err != nil {
		return Hash{}, err
	}
	var h Hash
	copy(h[:], pow)
	return h, nil
}

// MerkleRoot computes the Bitcoin-style merkle root of the given txids.
// Duplicate-hash mutations are not rejected here; block validation does that
// separately if required. Returns the zero hash for an empty slice.
func MerkleRoot(hashes []Hash) Hash {
	if len(hashes) == 0 {
		return Hash{}
	}
	level := make([]Hash, len(hashes))
	copy(level, hashes)
	for len(level) > 1 {
		if len(level)&1 == 1 {
			level = append(level, level[len(level)-1])
		}
		next := make([]Hash, len(level)/2)
		buf := make([]byte, 64)
		for i := 0; i < len(level); i += 2 {
			copy(buf[:32], level[i][:])
			copy(buf[32:], level[i+1][:])
			next[i/2] = DoubleSHA256(buf)
		}
		level = next
	}
	return level[0]
}

func readU32LE(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}
