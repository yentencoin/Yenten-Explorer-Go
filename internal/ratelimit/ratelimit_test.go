package ratelimit

import (
	"testing"
	"time"
)

func TestAllowBurstThenDeny(t *testing.T) {
	l := New(1, 3, 100)
	// Burst of 3 allowed.
	for i := 0; i < 3; i++ {
		if !l.Allow("ip1") {
			t.Fatalf("request %d should be allowed", i)
		}
	}
	if l.Allow("ip1") {
		t.Fatal("4th request should be denied")
	}
	// Different key unaffected.
	if !l.Allow("ip2") {
		t.Fatal("other key should be allowed")
	}
}

func TestRefill(t *testing.T) {
	l := New(100, 1, 100) // 100 tokens/sec
	if !l.Allow("k") {
		t.Fatal("first allowed")
	}
	if l.Allow("k") {
		t.Fatal("second denied (empty)")
	}
	time.Sleep(25 * time.Millisecond) // refills ~2.5 tokens
	if !l.Allow("k") {
		t.Fatal("should refill")
	}
}

func TestBoundedKeys(t *testing.T) {
	l := New(1, 1, 10)
	for i := 0; i < 1000; i++ {
		l.Allow(string(rune('a'+i%26)) + string(rune(i)))
	}
	if l.Len() > 10 {
		t.Fatalf("key count %d exceeds max 10", l.Len())
	}
}

func TestAllowNEscalation(t *testing.T) {
	l := New(0.0001, 2, 100)
	// cost 3 > burst 2 -> always denied.
	if l.AllowN("x", 3) {
		t.Fatal("cost above burst should be denied")
	}
	if !l.AllowN("x", 2) {
		t.Fatal("cost within burst should be allowed")
	}
}
