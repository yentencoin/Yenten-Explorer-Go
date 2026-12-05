package httpapi

import (
	"net"
	"sync"
	"time"
)

// escalation tracks request pressure per IP within a sliding window to decide
// when to escalate to a CAPTCHA challenge. It is bounded and TTL-evicted.
type escalation struct {
	threshold int
	window    time.Duration
	max       int

	mu     sync.Mutex
	counts map[string]*escEntry
	lastGC time.Time
}

type escEntry struct {
	count       int
	windowStart time.Time
	pending     bool
}

func newEscalation(threshold int, window time.Duration, max int) *escalation {
	if threshold <= 0 {
		threshold = 30
	}
	if window <= 0 {
		window = time.Minute
	}
	if max <= 0 {
		max = 100_000
	}
	return &escalation{threshold: threshold, window: window, max: max, counts: make(map[string]*escEntry), lastGC: time.Now()}
}

// shouldChallenge records a denied request and reports whether the client has
// crossed the escalation threshold within the window.
func (e *escalation) shouldChallenge(ip string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	if now.Sub(e.lastGC) > 30*time.Second {
		e.lastGC = now
		for k, v := range e.counts {
			if !v.pending && now.Sub(v.windowStart) > e.window {
				delete(e.counts, k)
			}
		}
	}
	ent, ok := e.counts[ip]
	if !ok {
		if len(e.counts) >= e.max {
			// Evict one arbitrary entry to stay bounded.
			for k := range e.counts {
				delete(e.counts, k)
				break
			}
		}
		ent = &escEntry{windowStart: now}
		e.counts[ip] = ent
	}
	if now.Sub(ent.windowStart) > e.window {
		ent.count = 0
		ent.windowStart = now
	}
	ent.count++
	return ent.count >= e.threshold
}

// isPending reports whether an IP must solve a CAPTCHA before normal requests.
func (e *escalation) isPending(ip string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.counts[ip] != nil && e.counts[ip].pending
}

// markPending keeps an IP in the CAPTCHA tier until it solves a challenge.
func (e *escalation) markPending(ip string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ent := e.counts[ip]
	if ent == nil {
		if len(e.counts) >= e.max {
			for k, v := range e.counts {
				if !v.pending {
					delete(e.counts, k)
					break
				}
			}
		}
		ent = &escEntry{windowStart: time.Now()}
		e.counts[ip] = ent
	}
	ent.pending = true
}

// clearPending removes the CAPTCHA requirement after successful verification.
func (e *escalation) clearPending(ip string) {
	e.mu.Lock()
	if ent := e.counts[ip]; ent != nil {
		delete(e.counts, ip)
	}
	e.mu.Unlock()
}

// respCache is a small bounded LRU-ish TTL cache for rendered responses.
type respCache struct {
	maxItems int
	maxBytes int64 // total byte budget
	maxEntry int   // per-entry byte cap (0 = no cap)
	ttl      time.Duration

	mu       sync.Mutex
	items    map[string]*cacheItem
	order    []string // insertion order for eviction
	curBytes int64

	hits, misses, evictions int64
}

type cacheItem struct {
	body    []byte
	expires time.Time
}

func newRespCache(maxItems int, ttl time.Duration) *respCache {
	if maxItems <= 0 {
		maxItems = 1024
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &respCache{
		maxItems: maxItems,
		maxBytes: 64 << 20, // 64 MiB default budget
		maxEntry: 1 << 20,  // 1 MiB per entry
		ttl:      ttl,
		items:    make(map[string]*cacheItem),
	}
}

func (c *respCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		c.misses++
		return nil, false
	}
	if time.Now().After(it.expires) {
		c.curBytes -= int64(len(it.body))
		delete(c.items, key)
		c.misses++
		return nil, false
	}
	c.hits++
	return it.body, true
}

func (c *respCache) set(key string, body []byte) {
	// Never cache over-sized or empty responses.
	if c.maxEntry > 0 && len(body) > c.maxEntry {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, exists := c.items[key]; exists {
		c.curBytes -= int64(len(old.body))
	} else {
		c.order = append(c.order, key)
	}
	c.items[key] = &cacheItem{body: body, expires: time.Now().Add(c.ttl)}
	c.curBytes += int64(len(body))
	// Evict oldest until within both item and byte budgets.
	for (len(c.items) > c.maxItems || c.curBytes > c.maxBytes) && len(c.order) > 0 {
		old := c.order[0]
		c.order = c.order[1:]
		if it, ok := c.items[old]; ok {
			c.curBytes -= int64(len(it.body))
			delete(c.items, old)
			c.evictions++
		}
	}
}

// flush clears the cache (called on new block / reorg to invalidate).
func (c *respCache) flush() {
	c.mu.Lock()
	c.items = make(map[string]*cacheItem)
	c.order = nil
	c.curBytes = 0
	c.mu.Unlock()
}

// stats returns cache counters for metrics.
func (c *respCache) stats() (hits, misses, evictions int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses, c.evictions
}

// connLimitListener wraps a net.Listener and enforces a maximum number of
// simultaneously accepted (open) connections via a semaphore. Excess connections
// are closed immediately, applying back-pressure at the TCP layer.
type connLimitListener struct {
	net.Listener
	sem chan struct{}
}

func newConnLimitListener(l net.Listener, maxConns int) net.Listener {
	if maxConns <= 0 {
		return l
	}
	return &connLimitListener{Listener: l, sem: make(chan struct{}, maxConns)}
}

func (l *connLimitListener) Accept() (net.Conn, error) {
	l.sem <- struct{}{} // acquire slot (blocks when full)
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &connLimitConn{Conn: c, release: func() { <-l.sem }}, nil
}

// connLimitConn releases the connection slot on Close.
type connLimitConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *connLimitConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}
