package chain

import (
	"fmt"
)

// HeaderLen is the serialized length of a Yenten block header.
const HeaderLen = 80

// MaxBlockSize bounds how large a block we are willing to parse. Yenten inherits
// Bitcoin's 4MB weight limit; we allow some slack over 1MB base size.
const MaxBlockSize = 4_000_000

// MaxTxCount bounds transactions per block to avoid pathological allocations.
const MaxTxCount = 1_000_000

// BlockHeader is the parsed 80-byte Yenten block header.
type BlockHeader struct {
	Version       int32
	PrevBlock     Hash
	MerkleRoot    Hash
	Time          uint32
	Bits          uint32
	Nonce         uint32
	Hash          Hash // block identity hash (see BlockHash)
	PoWHash       Hash // proof-of-work hash (Yespower)
	SerializedLen int
}

// TxIn is a transaction input.
type TxIn struct {
	PrevTxID  Hash
	PrevIndex uint32
	ScriptSig []byte
	Sequence  uint32
	Witness   [][]byte

	// Coinbase is true when PrevTxID is null and PrevIndex == 0xffffffff.
	Coinbase bool
}

// TxOut is a transaction output.
type TxOut struct {
	Value        int64
	ScriptPubKey []byte
}

// Tx is a parsed transaction. TxID is SHA256d of the non-witness serialization.
type Tx struct {
	Version  int32
	Inputs   []TxIn
	Outputs  []TxOut
	LockTime uint32
	Witness  bool // whether the transaction carried witness data

	TxID        Hash
	WitnessHash Hash

	// Size is the full serialized size (including witness); BaseSize excludes witness.
	Size     int
	BaseSize int

	// Raw is the full serialized transaction as it appears on disk (including any
	// witness data). Storing it lets the explorer keep the tx index compact: one
	// T: value replaces per-input/per-output keys, and Inputs/Outputs are decoded
	// from Raw on demand. Raw is aliased into the source block buffer, so callers
	// that retain it past the block's lifetime must copy it.
	Raw []byte
}

// Block is a parsed block.
type Block struct {
	Header       BlockHeader
	Transactions []Tx
}

// ParseHeader parses an 80-byte block header from the start of b and computes
// both identity and PoW hashes.
func ParseHeader(b []byte) (BlockHeader, error) {
	if len(b) < HeaderLen {
		return BlockHeader{}, fmt.Errorf("chain: header truncated: have %d want %d", len(b), HeaderLen)
	}
	c := newCursor(b[:HeaderLen])
	var h BlockHeader
	if err := parseHeaderFields(c, &h); err != nil {
		return BlockHeader{}, err
	}
	bh, err := BlockHash(b[:HeaderLen])
	if err != nil {
		return BlockHeader{}, err
	}
	h.Hash = bh
	ph, err := PoWHash(b[:HeaderLen])
	if err != nil {
		return BlockHeader{}, err
	}
	h.PoWHash = ph
	return h, nil
}

// parseHeaderFields reads the 80-byte header fields (no hashing).
func parseHeaderFields(c *readCursor, h *BlockHeader) error {
	var err error
	if h.Version, err = c.I32LE(); err != nil {
		return err
	}
	prev, _ := c.Bytes(32)
	copy(h.PrevBlock[:], prev)
	merkle, _ := c.Bytes(32)
	copy(h.MerkleRoot[:], merkle)
	if h.Time, err = c.U32LE(); err != nil {
		return err
	}
	if h.Bits, err = c.U32LE(); err != nil {
		return err
	}
	if h.Nonce, err = c.U32LE(); err != nil {
		return err
	}
	h.SerializedLen = HeaderLen
	return nil
}

// ParseBlockKnownHash parses a block using a precomputed identity hash, avoiding
// recomputing the expensive Yespower block-identity hash for pre-2023 blocks.
// The PoW hash is left zero (only computed on demand for verification). The
// supplied hash is trusted (it comes from validated header recovery/cache).
func ParseBlockKnownHash(b []byte, known Hash) (*Block, int, error) {
	blk, n, err := parseBlockFields(b)
	if err != nil {
		return nil, 0, err
	}
	blk.Header.Hash = known
	return blk, n, nil
}

// SerializeHeader returns the canonical 80-byte serialization of the header
// (hashes are emitted in internal byte order).
func (h *BlockHeader) SerializeHeader() []byte {
	b := make([]byte, 0, HeaderLen)
	b = appendU32LE(b, uint32(h.Version))
	b = append(b, h.PrevBlock[:]...)
	b = append(b, h.MerkleRoot[:]...)
	b = appendU32LE(b, h.Time)
	b = appendU32LE(b, h.Bits)
	b = appendU32LE(b, h.Nonce)
	return b
}

// ParseBlock parses a full block (header + transactions) from b. It returns the
// block and the number of bytes consumed, which may be less than len(b) if b
// contains trailing bytes.
func ParseBlock(b []byte) (*Block, int, error) {
	hdr, err := ParseHeader(b)
	if err != nil {
		return nil, 0, err
	}
	blk, n, err := parseBlockFields(b)
	if err != nil {
		return nil, 0, err
	}
	blk.Header = hdr
	return blk, n, nil
}

// parseBlockFields parses the header fields (without hashing) and transactions.
func parseBlockFields(b []byte) (*Block, int, error) {
	if len(b) < HeaderLen {
		return nil, 0, fmt.Errorf("chain: block truncated header")
	}
	c := newCursor(b)
	c.pos = HeaderLen
	var hdr BlockHeader
	hc := newCursor(b[:HeaderLen])
	if err := parseHeaderFields(hc, &hdr); err != nil {
		return nil, 0, err
	}
	nTx, err := c.CompactSize()
	if err != nil {
		return nil, 0, fmt.Errorf("chain: block tx count: %w", err)
	}
	if nTx > MaxTxCount {
		return nil, 0, fmt.Errorf("chain: block has too many txs: %d", nTx)
	}
	blk := &Block{Header: hdr}
	blk.Transactions = make([]Tx, 0, nTx)
	for i := uint64(0); i < nTx; i++ {
		tx, err := parseTx(c)
		if err != nil {
			return nil, 0, fmt.Errorf("chain: tx %d: %w", i, err)
		}
		blk.Transactions = append(blk.Transactions, tx)
	}
	return blk, c.pos, nil
}

// parseTx parses a transaction at the cursor, advancing it. It replicates the
// exact byte consumption of Yenten's UnserializeTransaction (primitives/
// transaction.h) so that subsequent transactions in a block are located
// correctly, and computes TxID (non-witness) and WitnessHash (full).
func parseTx(c *readCursor) (Tx, error) {
	start := c.pos
	var tx Tx
	ver, err := c.I32LE()
	if err != nil {
		return tx, err
	}
	tx.Version = ver

	nIn, err := c.CompactSize()
	if err != nil {
		return tx, err
	}

	var flags byte
	if nIn == 0 {
		// Witness-marker path. The next byte is the flags byte. If it is zero
		// the transaction has no inputs and no outputs (invalid on chain, but we
		// must consume bytes exactly as Core does to keep offsets correct).
		fb, err := c.U8()
		if err != nil {
			return tx, err
		}
		flags = fb
		if flags != 0 {
			tx.Witness = true
			nIn, err = c.CompactSize()
			if err != nil {
				return tx, err
			}
			tx.Inputs, err = parseInputs(c, nIn)
			if err != nil {
				return tx, err
			}
			nOut, err := c.CompactSize()
			if err != nil {
				return tx, err
			}
			tx.Outputs, err = parseOutputs(c, nOut)
			if err != nil {
				return tx, err
			}
		}
		// flags == 0: no inputs/outputs read here.
	} else {
		tx.Inputs, err = parseInputs(c, nIn)
		if err != nil {
			return tx, err
		}
		nOut, err := c.CompactSize()
		if err != nil {
			return tx, err
		}
		tx.Outputs, err = parseOutputs(c, nOut)
		if err != nil {
			return tx, err
		}
	}

	if flags&1 != 0 {
		if err := parseWitness(c, tx.Inputs); err != nil {
			return tx, err
		}
		flags ^= 1
	}
	if flags != 0 {
		return tx, fmt.Errorf("chain: unknown transaction optional data flags 0x%x", flags)
	}

	lt, err := c.U32LE()
	if err != nil {
		return tx, err
	}
	tx.LockTime = lt

	full := c.b[start:c.pos]
	tx.Size = len(full)
	tx.WitnessHash = DoubleSHA256(full)
	// Copy the raw bytes so Tx owns its serialization independently of the
	// block buffer (the indexer stores Raw directly).
	tx.Raw = make([]byte, len(full))
	copy(tx.Raw, full)

	base := serializeNoWitness(&tx)
	tx.BaseSize = len(base)
	tx.TxID = DoubleSHA256(base)
	return tx, nil
}

func parseWitness(c *readCursor, inputs []TxIn) error {
	for i := range inputs {
		nItems, err := c.CompactSize()
		if err != nil {
			return err
		}
		if nItems > 1_000_000 {
			return fmt.Errorf("chain: witness stack too large: %d", nItems)
		}
		if nItems == 0 {
			continue
		}
		stack := make([][]byte, nItems)
		for j := range stack {
			n, err := c.CompactSize()
			if err != nil {
				return err
			}
			item, err := c.Bytes(int(n))
			if err != nil {
				return err
			}
			cp := make([]byte, len(item))
			copy(cp, item)
			stack[j] = cp
		}
		inputs[i].Witness = stack
	}
	return nil
}

// SerializedSize returns the size in bytes of the block as serialized on disk:
// 80-byte header + CompactSize(txcount) + sum of tx sizes.
func (b *Block) SerializedSize() int {
	n := HeaderLen + CompactSizeLen(uint64(len(b.Transactions)))
	for i := range b.Transactions {
		n += b.Transactions[i].Size
	}
	return n
}

func parseInputs(c *readCursor, n uint64) ([]TxIn, error) {
	if n > MaxTxCount {
		return nil, fmt.Errorf("chain: too many inputs: %d", n)
	}
	ins := make([]TxIn, n)
	for i := range ins {
		var in TxIn
		h, err := c.Bytes(32)
		if err != nil {
			return nil, err
		}
		copy(in.PrevTxID[:], h)
		in.PrevIndex, err = c.U32LE()
		if err != nil {
			return nil, err
		}
		slen, err := c.CompactSize()
		if err != nil {
			return nil, err
		}
		script, err := c.Bytes(int(slen))
		if err != nil {
			return nil, err
		}
		in.ScriptSig = make([]byte, len(script))
		copy(in.ScriptSig, script)
		in.Sequence, err = c.U32LE()
		if err != nil {
			return nil, err
		}
		in.Coinbase = in.PrevTxID.IsZero() && in.PrevIndex == 0xffffffff
		ins[i] = in
	}
	return ins, nil
}

func parseOutputs(c *readCursor, n uint64) ([]TxOut, error) {
	if n > MaxTxCount {
		return nil, fmt.Errorf("chain: too many outputs: %d", n)
	}
	outs := make([]TxOut, n)
	for i := range outs {
		var out TxOut
		v, err := c.I64LE()
		if err != nil {
			return nil, err
		}
		out.Value = v
		slen, err := c.CompactSize()
		if err != nil {
			return nil, err
		}
		script, err := c.Bytes(int(slen))
		if err != nil {
			return nil, err
		}
		out.ScriptPubKey = make([]byte, len(script))
		copy(out.ScriptPubKey, script)
		outs[i] = out
	}
	return outs, nil
}

func serializeNoWitness(tx *Tx) []byte {
	b := make([]byte, 0, 64)
	b = appendU32LE(b, uint32(tx.Version))
	b = PutCompactSize(b, uint64(len(tx.Inputs)))
	for i := range tx.Inputs {
		in := &tx.Inputs[i]
		b = append(b, in.PrevTxID[:]...)
		b = appendU32LE(b, in.PrevIndex)
		b = PutCompactSize(b, uint64(len(in.ScriptSig)))
		b = append(b, in.ScriptSig...)
		b = appendU32LE(b, in.Sequence)
	}
	b = PutCompactSize(b, uint64(len(tx.Outputs)))
	for i := range tx.Outputs {
		out := &tx.Outputs[i]
		b = appendU64LE(b, uint64(out.Value))
		b = PutCompactSize(b, uint64(len(out.ScriptPubKey)))
		b = append(b, out.ScriptPubKey...)
	}
	b = appendU32LE(b, tx.LockTime)
	return b
}

func appendU32LE(b []byte, v uint32) []byte {
	return append(b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

func appendU64LE(b []byte, v uint64) []byte {
	return append(b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24),
		byte(v>>32), byte(v>>40), byte(v>>48), byte(v>>56))
}

// ParseTx decodes a single serialized transaction (as stored under T:) and
// returns it plus the number of bytes consumed.
func ParseTx(b []byte) (*Tx, int, error) {
	c := newCursor(b)
	tx, err := parseTx(c)
	if err != nil {
		return nil, 0, err
	}
	return &tx, c.pos, nil
}
