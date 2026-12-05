package httpapi

import (
	"testing"
	"time"
)

func TestEscalationPending(t *testing.T) {
	e := newEscalation(2, time.Minute, 10)
	const ip = "203.0.113.5"
	if e.isPending(ip) {
		t.Fatal("new IP must not be pending")
	}
	if e.shouldChallenge(ip) {
		t.Fatal("first denial should not cross the threshold")
	}
	if !e.shouldChallenge(ip) {
		t.Fatal("second denial should cross the threshold")
	}
	e.markPending(ip)
	if !e.isPending(ip) {
		t.Fatal("IP should be pending after markPending")
	}

	// Pending entries must survive garbage collection of expired windows.
	e.mu.Lock()
	e.counts[ip].windowStart = time.Now().Add(-2 * time.Minute)
	e.lastGC = time.Now().Add(-time.Minute)
	e.mu.Unlock()
	e.shouldChallenge("198.51.100.7") // triggers gcLocked
	if !e.isPending(ip) {
		t.Fatal("pending entry was evicted by GC")
	}

	e.clearPending(ip)
	if e.isPending(ip) {
		t.Fatal("IP should not be pending after clearPending")
	}
}
