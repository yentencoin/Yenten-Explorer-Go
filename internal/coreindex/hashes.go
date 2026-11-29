package coreindex

import (
	"errors"
	"fmt"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// HashDB provides read-only access to Yenten Core's `hashes/` LevelDB, which
// caches block-header -> block-identity-hash. This lets offline bootstrap avoid
// recomputing the expensive Yespower hash for pre-2023 blocks during header
// scanning. It is read-only and must not be opened while yentend is running.
type HashDB struct {
	db *leveldb.DB
}

// OpenHashDB opens the hashes/ LevelDB read-only.
func OpenHashDB(dir string) (*HashDB, error) {
	db, err := leveldb.OpenFile(dir, &opt.Options{ReadOnly: true, ErrorIfMissing: true})
	if err != nil {
		return nil, fmt.Errorf("coreindex: open hashes db %s: %w", dir, err)
	}
	return &HashDB{db: db}, nil
}

// Close closes the database.
func (h *HashDB) Close() error { return h.db.Close() }

// Lookup returns the cached block hash for an 80-byte header, if present.
func (h *HashDB) Lookup(header80 []byte) (chain.Hash, bool, error) {
	var out chain.Hash
	if len(header80) != 80 {
		return out, false, errors.New("coreindex: header must be 80 bytes")
	}
	v, err := h.db.Get(header80, nil)
	if err != nil {
		if errors.Is(err, leveldb.ErrNotFound) {
			return out, false, nil
		}
		return out, false, err
	}
	if len(v) != 32 {
		return out, false, fmt.Errorf("coreindex: hashes value has %d bytes", len(v))
	}
	copy(out[:], v)
	return out, true, nil
}

// Count returns the number of cached header hashes (approximate via iteration).
func (h *HashDB) Count() (int, error) {
	it := h.db.NewIterator(nil, &opt.ReadOptions{})
	defer it.Release()
	n := 0
	for it.Next() {
		n++
	}
	return n, it.Error()
}
