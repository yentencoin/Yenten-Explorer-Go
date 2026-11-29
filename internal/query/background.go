package query

import (
	"container/heap"
	"context"
	"log/slog"
	"time"

	"github.com/cockroachdb/pebble/v2"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/script"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// Background computes expensive aggregates (rich list, address/UTXO counts) off
// the hot HTTP path and stores them for O(1) reads. It runs periodically and on
// demand after new blocks.
type Background struct {
	st     *store.Store
	logger *slog.Logger
	topN   int
}

// NewBackground creates a background aggregator.
func NewBackground(st *store.Store, topN int, logger *slog.Logger) *Background {
	if topN <= 0 {
		topN = 1000
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Background{st: st, logger: logger, topN: topN}
}

// Run recomputes aggregates on an interval until ctx is cancelled. minInterval
// prevents thrashing; recompute is cheap enough at low block rates but the rich
// list scan is O(addresses).
func (b *Background) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	// Initial computation shortly after start.
	select {
	case <-ctx.Done():
		return
	case <-time.After(10 * time.Second):
	}
	if err := b.Recompute(ctx); err != nil {
		b.logger.Warn("background: recompute", "err", err)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := b.Recompute(ctx); err != nil {
				b.logger.Warn("background: recompute", "err", err)
			}
		}
	}
}

// Recompute scans the address space once, building the top-N rich list and
// counting addresses and UTXOs. It is bounded by available memory (top-N heap)
// rather than holding all addresses.
func (b *Background) Recompute(ctx context.Context) error {
	entries, addrs, err := b.scanAddresses(ctx)
	if err != nil {
		return err
	}
	SortRichEntries(entries)
	if len(entries) > b.topN {
		entries = entries[:b.topN]
	}
	batch := b.st.NewBatch()
	defer batch.Close()
	if err := batch.Set(schema.StatsKey("richlist"), EncodeRichList(entries), nil); err != nil {
		return err
	}
	cnt := make([]byte, 8)
	bePut(cnt, uint64(addrs))
	if err := batch.Set(schema.StatsKey("address_count"), cnt, nil); err != nil {
		return err
	}
	if err := batch.Commit(pebble.NoSync); err != nil {
		return err
	}
	b.logger.Info("background: aggregates updated", "addresses", addrs, "richlist", len(entries))
	return nil
}

// maxRichCandidate caps memory: we track the largest balances seen using a simple
// approach — collect all then partial-sort is too heavy, so we use a bounded
// min-heap of size topN*4 during scan.
type balanceEntry struct {
	aid     schema.AddrID
	balance int64
}

func (b *Background) scanAddresses(ctx context.Context) ([]RichEntry, int64, error) {
	// Scan address aggregates (V:|address_id). Resolve the address string from
	// the reverse registry (a:|address_id) only for addresses with positive
	// balance that make it into the candidate set, minimizing lookups.
	prefix := schema.AddrAggPrefix()
	iter, err := b.st.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: schema.PrefixEnd(prefix)})
	if err != nil {
		return nil, 0, err
	}
	defer iter.Close()

	limit := b.topN * 4
	h := make(balanceHeap, 0, limit)
	var count int64
	for iter.First(); iter.Valid(); iter.Next() {
		if err := ctx.Err(); err != nil {
			return nil, count, err
		}
		agg, derr := schema.DecodeAddressAgg(iter.Value())
		if derr != nil {
			continue
		}
		count++
		if agg.Balance <= 0 {
			continue
		}
		k := iter.Key()
		if len(k) < 5 {
			continue
		}
		aid := schema.AddrID(uint32(k[1])<<24 | uint32(k[2])<<16 | uint32(k[3])<<8 | uint32(k[4]))
		insertTop(&h, balanceEntry{aid: aid, balance: agg.Balance}, limit)
	}
	// Copy heap entries out (order will be sorted by the caller via SortRichEntries).
	top := make([]balanceEntry, len(h))
	copy(top, h)
	out := make([]RichEntry, 0, len(top))
	for _, e := range top {
		id, err := b.st.GetAddrIdentity(e.aid)
		if err != nil {
			continue
		}
		h160 := id.Hash160()
		addr := script.AddressFromIdentity(id.Version(), h160[:])
		if addr == "" {
			continue
		}
		out = append(out, RichEntry{Address: addr, Balance: e.balance})
	}
	return out, count, nil
}

// insertTop inserts e into a capped slice keeping the largest balances.
// balanceHeap is a min-heap of balanceEntry by balance (ties broken by aid) so
// the smallest candidate is at the root and can be evicted in O(log K).
type balanceHeap []balanceEntry

func (h balanceHeap) Len() int { return len(h) }
func (h balanceHeap) Less(i, j int) bool {
	if h[i].balance != h[j].balance {
		return h[i].balance < h[j].balance
	}
	return h[i].aid < h[j].aid
}
func (h balanceHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *balanceHeap) Push(x interface{}) { *h = append(*h, x.(balanceEntry)) }
func (h *balanceHeap) Pop() interface{} {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

// insertTop inserts e into a bounded min-heap keeping at most `limit` entries
// with the largest balances. O(log K) per insertion. Returns the heap.
func insertTop(h *balanceHeap, e balanceEntry, limit int) {
	if h.Len() < limit {
		heap.Push(h, e)
		return
	}
	// Replace the smallest only if e is larger.
	if e.balance > (*h)[0].balance || (e.balance == (*h)[0].balance && e.aid > (*h)[0].aid) {
		(*h)[0] = e
		heap.Fix(h, 0)
	}
}

func bePut(b []byte, v uint64) {
	b[0] = byte(v >> 56)
	b[1] = byte(v >> 48)
	b[2] = byte(v >> 40)
	b[3] = byte(v >> 32)
	b[4] = byte(v >> 24)
	b[5] = byte(v >> 16)
	b[6] = byte(v >> 8)
	b[7] = byte(v)
}
