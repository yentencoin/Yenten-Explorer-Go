// Package ratelimit implements bounded, per-key token-bucket rate limiting with
// TTL eviction. It never grows unbounded: the number of tracked keys is capped
// and stale buckets are evicted.
package ratelimit

import (
	"sync"
	"time"
)

// bucket is a token bucket for a single key.
type bucket struct {
	tokens   float64
	last     time.Time
	lastSeen time.Time
}

// Limiter is a bounded per-key token bucket limiter.
type Limiter struct {
	rate   float64 // tokens per second
	burst  float64 // bucket capacity
	maxKey int     // maximum tracked keys

	mu       sync.Mutex
	buckets  map[string]*bucket
	lastGC   time.Time
	gcPeriod time.Duration
}

// New creates a limiter with the given rate (tokens/sec), burst capacity and
// maximum number of tracked keys.
func New(rate, burst float64, maxKey int) *Limiter {
	if rate <= 0 {
		rate = 1
	}
	if burst <= 0 {
		burst = rate
	}
	if maxKey <= 0 {
		maxKey = 100_000
	}
	return &Limiter{
		rate:     rate,
		burst:    burst,
		maxKey:   maxKey,
		buckets:  make(map[string]*bucket),
		lastGC:   time.Now(),
		gcPeriod: 30 * time.Second,
	}
}

// Allow reports whether a request for key may proceed, consuming one token.
func (l *Limiter) Allow(key string) bool {
	return l.AllowN(key, 1)
}

// AllowN reports whether n tokens are available for key, consuming them if so.
func (l *Limiter) AllowN(key string, n float64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	l.maybeGC(now)

	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= l.maxKey {
			// Evict the single oldest bucket to bound memory.
			l.evictOldest()
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	// Refill.
	elapsed := now.Sub(b.last).Seconds()
	b.tokens += elapsed * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	b.lastSeen = now
	if b.tokens >= n {
		b.tokens -= n
		return true
	}
	return false
}

// Tokens returns the current token count for key (0 if untracked), without
// consuming. Useful for escalate decisions.
func (l *Limiter) Tokens(key string) float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		return l.burst
	}
	elapsed := time.Since(b.last).Seconds()
	t := b.tokens + elapsed*l.rate
	if t > l.burst {
		t = l.burst
	}
	return t
}

// Len returns the number of tracked keys.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

func (l *Limiter) maybeGC(now time.Time) {
	if now.Sub(l.lastGC) < l.gcPeriod {
		return
	}
	l.lastGC = now
	// Evict buckets idle longer than a few burst periods.
	idle := time.Duration(l.burst/l.rate*3)*time.Second + time.Minute
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) > idle {
			delete(l.buckets, k)
		}
	}
}

func (l *Limiter) evictOldest() {
	var oldestKey string
	var oldest time.Time
	first := true
	for k, b := range l.buckets {
		if first || b.lastSeen.Before(oldest) {
			oldestKey = k
			oldest = b.lastSeen
			first = false
		}
	}
	if !first {
		delete(l.buckets, oldestKey)
	}
}
