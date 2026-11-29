package indexer

import (
	"errors"

	"github.com/cockroachdb/pebble/v2"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// addrIDCache resolves (version,hash160) identities to compact address IDs within
// a single block batch, avoiding repeated store reads. It also tracks newly
// assigned IDs so the counter is bumped once per new address.
type addrIDCache struct {
	ix    *Indexer
	batch *pebble.Batch
	// pending maps identity -> id for addresses assigned earlier in this batch.
	pending map[schema.AddrIdentity]schema.AddrID
	// next is the next address id to assign (loaded lazily from meta).
	next   schema.AddrID
	loaded bool
	newly  []schema.AddrIdentity // identities assigned in this block (for undo)
}

func newAddrIDCache(ix *Indexer, batch *pebble.Batch) *addrIDCache {
	return &addrIDCache{ix: ix, batch: batch, pending: make(map[schema.AddrIdentity]schema.AddrID)}
}

// load reads the current address-id counter from meta.
func (c *addrIDCache) load() error {
	if c.loaded {
		return nil
	}
	b, err := c.ix.store.Get(schema.MetaAddrCounter)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if len(b) >= 8 {
		c.next = schema.AddrID(beU64(b))
	} else {
		c.next = 0
	}
	c.loaded = true
	return nil
}

// get returns the address ID for id, assigning a new one if unseen. It writes the
// A: (identity->id) and a: (id->identity) records for new addresses. The meta
// counter is written once per block by flush().
func (c *addrIDCache) get(id schema.AddrIdentity) (schema.AddrID, error) {
	if aid, ok := c.pending[id]; ok {
		return aid, nil
	}
	// Existing?
	if b, err := c.ix.store.Get(schema.AddrRegKey(id)); err == nil {
		aid, derr := schema.DecodeAddrID(b)
		if derr != nil {
			return 0, derr
		}
		c.pending[id] = aid
		return aid, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return 0, err
	}
	// Assign new.
	if err := c.load(); err != nil {
		return 0, err
	}
	aid := c.next
	c.next++
	c.pending[id] = aid
	c.newly = append(c.newly, id)
	if err := c.batch.Set(schema.AddrRegKey(id), schema.EncodeAddrID(aid), nil); err != nil {
		return 0, err
	}
	if err := c.batch.Set(schema.AddrRevKey(aid), schema.EncodeAddrRev(id), nil); err != nil {
		return 0, err
	}
	return aid, nil
}

// flush persists the bumped counter if any new addresses were assigned.
func (c *addrIDCache) flush() error {
	if len(c.newly) == 0 {
		return nil
	}
	b := make([]byte, 8)
	bePut(b, uint64(c.next))
	return c.batch.Set(schema.MetaAddrCounter, b, nil)
}
