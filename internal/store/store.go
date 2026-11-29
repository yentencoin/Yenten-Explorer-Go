// Package store wraps Pebble and provides typed accessors over the schema. It is
// the ONLY package that opens Pebble; the indexer and HTTP handlers share one
// *store.Store opened by the main process.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/sstable"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
)

// Options configures the Pebble store.
type Options struct {
	Dir          string
	CacheSize    int64 // block cache bytes
	MemTableSize uint64
	MaxOpenFiles int
	ReadOnly     bool
}

// Store is the shared Pebble-backed database.
type Store struct {
	db  *pebble.DB
	dir string
}

// ErrNotFound is returned when a key does not exist.
var ErrNotFound = errors.New("store: not found")

// Open opens (or creates) the Pebble database at opts.Dir.
func Open(opts Options) (*Store, error) {
	po := &pebble.Options{
		Cache:              pebble.NewCache(opts.CacheSize),
		MemTableSize:       opts.MemTableSize,
		MaxOpenFiles:       opts.MaxOpenFiles,
		FormatMajorVersion: pebble.FormatNewest,
	}
	// Enable Zstd compression on every LSM level. Zstd level 3 gives a large
	// size reduction on our key/value workload (raw transactions, history) at
	// modest CPU cost, which directly lowers peak disk use during initial import.
	po.ApplyCompressionSettings(func() pebble.DBCompressionSettings {
		return pebble.UniformDBCompressionSettings(sstable.ZstdCompression)
	})
	if opts.ReadOnly {
		po.ReadOnly = true
	}
	db, err := pebble.Open(opts.Dir, po)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", opts.Dir, err)
	}
	s := &Store{db: db, dir: opts.Dir}
	if !opts.ReadOnly {
		if err := s.initSchema(); err != nil {
			db.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) initSchema() error {
	b, closer, err := s.db.Get(schema.MetaSchemaVersion)
	if err == nil {
		defer closer.Close()
		if len(b) >= 4 {
			ver := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
			if ver != schema.SchemaVersion {
				return fmt.Errorf("store: schema version mismatch: disk=%d binary=%d (run `yenten-explorer -reset-index` to reindex)", ver, schema.SchemaVersion)
			}
			return nil
		}
	} else if !errors.Is(err, pebble.ErrNotFound) {
		return err
	}
	verBytes := make([]byte, 4)
	verBytes[0] = byte(schema.SchemaVersion >> 24)
	verBytes[1] = byte(schema.SchemaVersion >> 16)
	verBytes[2] = byte(schema.SchemaVersion >> 8)
	verBytes[3] = byte(schema.SchemaVersion)
	return s.db.Set(schema.MetaSchemaVersion, verBytes, pebble.Sync)
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the underlying Pebble DB for advanced operations (batch commit).
func (s *Store) DB() *pebble.DB { return s.db }

// Get returns the value for key, or ErrNotFound.
func (s *Store) Get(key []byte) ([]byte, error) {
	b, closer, err := s.db.Get(key)
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	out := make([]byte, len(b))
	copy(out, b)
	closer.Close()
	return out, nil
}

// Has reports whether key exists.
func (s *Store) Has(key []byte) (bool, error) {
	_, err := s.Get(key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// NewBatch creates a write batch.
func (s *Store) NewBatch() *pebble.Batch { return s.db.NewBatch() }

// Tip returns the current chain tip height and hash. Returns height -1 if no tip.
func (s *Store) Tip() (int64, chain.Hash, error) {
	b, err := s.Get(schema.MetaChainTip)
	if errors.Is(err, ErrNotFound) {
		return -1, chain.Hash{}, nil
	}
	if err != nil {
		return 0, chain.Hash{}, err
	}
	if len(b) < 40 {
		return 0, chain.Hash{}, fmt.Errorf("store: corrupt chain tip")
	}
	height := int64(uint64(b[0])<<56 | uint64(b[1])<<48 | uint64(b[2])<<40 | uint64(b[3])<<32 |
		uint64(b[4])<<24 | uint64(b[5])<<16 | uint64(b[6])<<8 | uint64(b[7]))
	var h chain.Hash
	copy(h[:], b[8:40])
	return height, h, nil
}

// SetTip encodes the chain tip for the metadata key (used within batches).
func EncodeTip(height int64, hash chain.Hash) []byte {
	b := make([]byte, 40)
	bePutU64(b[0:8], uint64(height))
	copy(b[8:], hash[:])
	return b
}

func bePutU64(b []byte, v uint64) {
	b[0] = byte(v >> 56)
	b[1] = byte(v >> 48)
	b[2] = byte(v >> 40)
	b[3] = byte(v >> 32)
	b[4] = byte(v >> 24)
	b[5] = byte(v >> 16)
	b[6] = byte(v >> 8)
	b[7] = byte(v)
}

// GetBlockByHeight fetches a BlockRecord.
func (s *Store) GetBlockByHeight(height int64) (*schema.BlockRecord, error) {
	b, err := s.Get(schema.BlockKey(height))
	if err != nil {
		return nil, err
	}
	return schema.DecodeBlockRecord(b)
}

// GetHeightByHash resolves a block hash to a height via the C key.
func (s *Store) GetHeightByHash(hash chain.Hash) (int64, error) {
	b, err := s.Get(schema.BlockHashKey(hash))
	if err != nil {
		return 0, err
	}
	loc, err := schema.DecodeBlockLocator(b)
	if err != nil {
		return 0, err
	}
	return loc.Height, nil
}

// GetBlockByHash fetches a BlockRecord by hash.
func (s *Store) GetBlockByHash(hash chain.Hash) (*schema.BlockRecord, error) {
	height, err := s.GetHeightByHash(hash)
	if err != nil {
		return nil, err
	}
	return s.GetBlockByHeight(height)
}

// GetRawTx fetches the raw serialized transaction bytes by txid.
func (s *Store) GetRawTx(txid chain.Hash) ([]byte, error) {
	return s.Get(schema.TxKey(txid))
}

// GetTxInclusion returns the first recorded inclusion (height, txpos) for a txid.
// If multiple occurrences exist (alternative branches), the lowest height wins for
// deterministic display.
// GetTxInclusion returns the inclusion (height, txpos) for a txid. When a
// transaction appears in more than one block (alternative branches, or a
// historical BIP30 duplicate coinbase), the inclusion with the *lowest* height is
// returned for deterministic display — the C: keys sort by block hash, not
// height, so we must scan all occurrences rather than take the first. The
// number of occurrences is normally 1; a transaction included in the active chain
// always has its active inclusion present.
func (s *Store) GetTxInclusion(txid chain.Hash) (*schema.TxInclusion, error) {
	prefix := schema.TxInclPrefix(txid)
	iter, err := s.db.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: schema.PrefixEnd(prefix)})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	var best *schema.TxInclusion
	for iter.First(); iter.Valid(); iter.Next() {
		inc, derr := schema.DecodeTxInclusion(iter.Value())
		if derr != nil {
			continue
		}
		if best == nil || inc.Height < best.Height ||
			(inc.Height == best.Height && inc.TxPos < best.TxPos) {
			best = inc
		}
	}
	if best == nil {
		return nil, ErrNotFound
	}
	return best, nil
}

// GetUTXO fetches a UTXOValue.
func (s *Store) GetUTXO(txid chain.Hash, idx uint32) (*schema.UTXOValue, error) {
	b, err := s.Get(schema.UTXOKey(txid, idx))
	if err != nil {
		return nil, err
	}
	return schema.DecodeUTXOValue(b)
}

// GetAddrAgg fetches the aggregated address record (V:) by address id.
func (s *Store) GetAddrAgg(aid schema.AddrID) (*schema.AddressAgg, error) {
	b, err := s.Get(schema.AddrAggKey(aid))
	if err != nil {
		return nil, err
	}
	return schema.DecodeAddressAgg(b)
}

// GetAddrIdentity resolves an address id back to its identity via a:.
func (s *Store) GetAddrIdentity(aid schema.AddrID) (schema.AddrIdentity, error) {
	var id schema.AddrIdentity
	b, err := s.Get(schema.AddrRevKey(aid))
	if err != nil {
		return id, err
	}
	return schema.DecodeAddrRev(b)
}

// LookupAddrID resolves a (version,hash160) identity to its id via A:.
func (s *Store) LookupAddrID(id schema.AddrIdentity) (schema.AddrID, error) {
	b, err := s.Get(schema.AddrRegKey(id))
	if err != nil {
		return 0, err
	}
	return schema.DecodeAddrID(b)
}

// GetIndexerState fetches the persisted IndexerState.
func (s *Store) GetIndexerState() (*schema.IndexerState, error) {
	b, err := s.Get(schema.MetaIndexerState)
	if errors.Is(err, ErrNotFound) {
		return &schema.IndexerState{}, nil
	}
	if err != nil {
		return nil, err
	}
	return schema.DecodeIndexerState(b)
}

// NewSnapshot returns a Pebble snapshot for consistent reads.
func (s *Store) NewSnapshot() *pebble.Snapshot { return s.db.NewSnapshot() }

// NewIter returns an iterator; caller must Close it.
func (s *Store) NewIter(o *pebble.IterOptions) (*pebble.Iterator, error) {
	return s.db.NewIter(o)
}

// CompactRange triggers compaction (used after large bulk import).
func (s *Store) CompactRange(start, end []byte) error {
	return s.db.Compact(context.Background(), start, end, true)
}

// Checkpoint creates a Pebble checkpoint at dir for consistent backups.
func (s *Store) Checkpoint(dir string) error {
	return s.db.Checkpoint(dir)
}

// Flush forces a WAL/memtable flush.
func (s *Store) Flush() error {
	return s.db.Flush()
}

// Size returns approximate on-disk size via metrics.
func (s *Store) Metrics() *pebble.Metrics { return s.db.Metrics() }

// WithTimeout runs fn while respecting a deadline via Pebble generally not
// blocking; kept for API symmetry.
func (s *Store) WithTimeout(d time.Duration, fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		return fmt.Errorf("store: operation timed out after %s", d)
	}
}
