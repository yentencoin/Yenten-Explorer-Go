// Package coreindex reads Yenten Core's blocks/index LevelDB in read-only mode to
// recover the active chain (chain tip and per-block disk metadata) during offline
// bootstrap import, without a running yentend.
//
// This is the ONLY place that opens Yenten Core's LevelDB, and only when the
// daemon is guaranteed stopped. It never opens chainstate. The format is derived
// from Yenten Core 6.0.4: src/txdb.cpp (CBlockTreeDB) and src/chain.h
// (CDiskBlockIndex), with dbwrapper obfuscation from src/dbwrapper.cpp.
package coreindex

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// Block index value flags (src/chain.h BlockStatus).
const (
	blockHaveData = 8
	blockHaveUndo = 16
)

// Entry is a decoded CDiskBlockIndex record.
type Entry struct {
	Hash       chain.Hash
	PrevHash   chain.Hash
	Height     int64
	Status     uint32
	TxCount    uint32
	File       int32
	DataPos    uint64
	UndoPos    uint64
	Version    int32
	MerkleRoot chain.Hash
	Time       uint32
	Bits       uint32
	Nonce      uint32
	HasData    bool
}

// DB is a read-only handle on the block index LevelDB.
type DB struct {
	db     *leveldb.DB
	obfKey []byte
}

// Open opens the block index at dir read-only. Callers MUST ensure yentend is
// stopped; this function does not (cannot) enforce that, but it does not take a
// write lock (ReadOnly mode) so it will not corrupt the database.
func Open(dir string) (*DB, error) {
	db, err := leveldb.OpenFile(dir, &opt.Options{ReadOnly: true, ErrorIfMissing: true})
	if err != nil {
		return nil, fmt.Errorf("coreindex: open %s: %w", dir, err)
	}
	d := &DB{db: db}
	// Read the obfuscation key. If absent, values are stored un-obfuscated
	// (default contract of CDBWrapper). Yenten archives typically have none.
	var obf []byte
	val, err := db.Get(append([]byte{0}, []byte("obfuscate_key")...), nil)
	if err == nil {
		obf = append(obf, val...)
	} else if !errors.Is(err, leveldb.ErrNotFound) {
		db.Close()
		return nil, err
	}
	d.obfKey = obf
	return d, nil
}

// Close closes the underlying LevelDB.
func (d *DB) Close() error { return d.db.Close() }

// deobfuscate XORs value bytes with the repeating obfuscation key.
func (d *DB) deobfuscate(v []byte) []byte {
	if len(d.obfKey) == 0 {
		return v
	}
	out := make([]byte, len(v))
	for i := range v {
		out[i] = v[i] ^ d.obfKey[i%len(d.obfKey)]
	}
	return out
}

// LastBlockFile returns the "l" (last block file) value.
func (d *DB) LastBlockFile() (int, error) {
	v, err := d.db.Get([]byte("l"), nil)
	if err != nil {
		return -1, err
	}
	if len(v) < 4 {
		return -1, fmt.Errorf("coreindex: short last block file")
	}
	return int(binary.LittleEndian.Uint32(v[:4])), nil
}

// ReadAll decodes every block index entry. Returns a map from hash to entry.
func (d *DB) ReadAll() (map[chain.Hash]*Entry, error) {
	out := make(map[chain.Hash]*Entry)
	it := d.db.NewIterator(nil, &opt.ReadOptions{})
	defer it.Release()
	for it.Next() {
		k := it.Key()
		if len(k) != 33 || k[0] != 'b' {
			continue
		}
		var hash chain.Hash
		copy(hash[:], k[1:])
		v := d.deobfuscate(it.Value())
		e, err := decodeDiskBlockIndex(v, hash)
		if err != nil {
			return nil, fmt.Errorf("coreindex: decode %s: %w", hash.String(), err)
		}
		out[hash] = e
	}
	if err := it.Error(); err != nil {
		return nil, err
	}
	return out, nil
}

// ActiveChain resolves the active chain from genesis to tip by following
// prev-hash links from the entry with the greatest height that has data. It
// returns the ordered list of entries (index 0 = genesis).
func (d *DB) ActiveChain() ([]*Entry, error) {
	all, err := d.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, errors.New("coreindex: block index is empty")
	}
	var tip *Entry
	for _, e := range all {
		if !e.HasData {
			continue
		}
		if tip == nil || e.Height > tip.Height {
			tip = e
		} else if e.Height == tip.Height && e.Time > tip.Time {
			tip = e
		}
	}
	if tip == nil {
		return nil, errors.New("coreindex: no block with data found")
	}
	// Walk back to genesis.
	var rev []*Entry
	cur := tip
	seen := make(map[chain.Hash]bool)
	for cur != nil {
		if seen[cur.Hash] {
			return nil, fmt.Errorf("coreindex: cycle detected at %s", cur.Hash.String())
		}
		seen[cur.Hash] = true
		rev = append(rev, cur)
		if cur.Height == 0 {
			break
		}
		prev, ok := all[cur.PrevHash]
		if !ok {
			return nil, fmt.Errorf("coreindex: missing prev %s at height %d", cur.PrevHash.String(), cur.Height-1)
		}
		cur = prev
	}
	// Reverse to genesis..tip order.
	chainList := make([]*Entry, len(rev))
	for i := range rev {
		chainList[len(rev)-1-i] = rev[i]
	}
	// Sanity: heights must be contiguous starting at 0.
	for i, e := range chainList {
		if e.Height != int64(i) {
			return nil, fmt.Errorf("coreindex: non-contiguous height %d at index %d", e.Height, i)
		}
	}
	return chainList, nil
}

// Tip returns the active chain tip entry.
func (d *DB) Tip() (*Entry, error) {
	ch, err := d.ActiveChain()
	if err != nil {
		return nil, err
	}
	return ch[len(ch)-1], nil
}

func decodeDiskBlockIndex(v []byte, hash chain.Hash) (*Entry, error) {
	c := &varCursor{b: v}
	e := &Entry{Hash: hash}
	// nVersion (session version, VARINT NONNEGATIVE_SIGNED)
	if _, err := c.varint(); err != nil {
		return nil, fmt.Errorf("version: %w", err)
	}
	height, err := c.varint()
	if err != nil {
		return nil, fmt.Errorf("height: %w", err)
	}
	e.Height = int64(height)
	status, err := c.varint()
	if err != nil {
		return nil, fmt.Errorf("status: %w", err)
	}
	e.Status = uint32(status)
	nTx, err := c.varint()
	if err != nil {
		return nil, fmt.Errorf("ntx: %w", err)
	}
	e.TxCount = uint32(nTx)
	if e.Status&(blockHaveData|blockHaveUndo) != 0 {
		file, err := c.varint()
		if err != nil {
			return nil, fmt.Errorf("file: %w", err)
		}
		e.File = int32(file)
	}
	if e.Status&blockHaveData != 0 {
		pos, err := c.varint()
		if err != nil {
			return nil, fmt.Errorf("datapos: %w", err)
		}
		e.DataPos = pos
		e.HasData = true
	}
	if e.Status&blockHaveUndo != 0 {
		pos, err := c.varint()
		if err != nil {
			return nil, fmt.Errorf("undopos: %w", err)
		}
		e.UndoPos = pos
	}
	// block header fields (fixed little-endian)
	ver, err := c.i32()
	if err != nil {
		return nil, err
	}
	e.Version = ver
	prev, err := c.bytes(32)
	if err != nil {
		return nil, err
	}
	copy(e.PrevHash[:], prev)
	merkle, err := c.bytes(32)
	if err != nil {
		return nil, err
	}
	copy(e.MerkleRoot[:], merkle)
	if e.Time, err = c.u32(); err != nil {
		return nil, err
	}
	if e.Bits, err = c.u32(); err != nil {
		return nil, err
	}
	if e.Nonce, err = c.u32(); err != nil {
		return nil, err
	}
	return e, nil
}

// varCursor reads Bitcoin VARINT and fixed little-endian values.
type varCursor struct {
	b   []byte
	pos int
}

func (c *varCursor) bytes(n int) ([]byte, error) {
	if c.pos+n > len(c.b) {
		return nil, errors.New("read past end")
	}
	s := c.b[c.pos : c.pos+n]
	c.pos += n
	return s, nil
}

func (c *varCursor) i32() (int32, error) {
	b, err := c.bytes(4)
	if err != nil {
		return 0, err
	}
	return int32(binary.LittleEndian.Uint32(b)), nil
}

func (c *varCursor) u32() (uint32, error) {
	b, err := c.bytes(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

// varint reads Bitcoin's base-128 VARINT (serialize.h WriteVarInt/ReadVarInt),
// which is distinct from CompactSize.
func (c *varCursor) varint() (uint64, error) {
	var n uint64
	for {
		if c.pos >= len(c.b) {
			return 0, errors.New("varint: read past end")
		}
		ch := c.b[c.pos]
		c.pos++
		if n > (^uint64(0) >> 7) {
			return 0, errors.New("varint: too large")
		}
		n = (n << 7) | uint64(ch&0x7F)
		if ch&0x80 != 0 {
			if n == ^uint64(0) {
				return 0, errors.New("varint: too large")
			}
			n++
		} else {
			return n, nil
		}
	}
}
