package captcha

import (
	"testing"
	"time"
)

func TestChallengeSuccessAndReplay(t *testing.T) {
	s := New(Config{Secret: "test", TTL: time.Minute, MaxTries: 3, CookieTTL: time.Minute})
	iss, err := s.Issue()
	if err != nil {
		t.Fatal(err)
	}
	// We need the correct answer; derive by inspecting internal store (test-only).
	s.mu.Lock()
	correct := s.store[iss.ID].Answer
	s.mu.Unlock()

	token, ok, _ := s.Verify(iss.ID, correct)
	if !ok || token == "" {
		t.Fatal("expected success and token")
	}
	if !s.VerifyToken(token) {
		t.Fatal("token should verify")
	}
	// Replay of the same challenge must fail (single-use).
	_, ok2, _ := s.Verify(iss.ID, correct)
	if ok2 {
		t.Fatal("replay should fail")
	}
}

func TestChallengeWrongAndExhaust(t *testing.T) {
	s := New(Config{Secret: "test", TTL: time.Minute, MaxTries: 2})
	iss, _ := s.Issue()
	s.mu.Lock()
	correct := s.store[iss.ID].Answer
	s.mu.Unlock()
	wrong := (correct + 1) % s.store[iss.ID].N
	// First wrong.
	_, ok, remaining := s.Verify(iss.ID, wrong)
	if ok || remaining != 1 {
		t.Fatalf("expected fail remaining 1, got ok=%v rem=%d", ok, remaining)
	}
	// Second wrong exhausts.
	_, ok, remaining = s.Verify(iss.ID, wrong)
	if ok || remaining != 0 {
		t.Fatalf("expected exhaust, got ok=%v rem=%d", ok, remaining)
	}
	// Correct answer no longer works.
	_, ok, _ = s.Verify(iss.ID, correct)
	if ok {
		t.Fatal("exhausted challenge should not succeed")
	}
}

func TestChallengeExpiry(t *testing.T) {
	s := New(Config{Secret: "test", TTL: 10 * time.Millisecond, MaxTries: 3})
	iss, _ := s.Issue()
	s.mu.Lock()
	correct := s.store[iss.ID].Answer
	s.mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	_, ok, _ := s.Verify(iss.ID, correct)
	if ok {
		t.Fatal("expired challenge should fail")
	}
}

func TestTokenTampering(t *testing.T) {
	s := New(Config{Secret: "test", CookieTTL: time.Minute})
	tok := s.CookieValue()
	if !s.VerifyToken(tok) {
		t.Fatal("valid token rejected")
	}
	// Tamper with signature.
	if s.VerifyToken(tok + "x") {
		t.Fatal("tampered token accepted")
	}
	// Tamper with expiry.
	if s.VerifyToken("9999999999." + tok[len(tok)-10:]) {
		t.Fatal("tampered expiry accepted")
	}
	// Different secret must reject.
	s2 := New(Config{Secret: "other", CookieTTL: time.Minute})
	if s2.VerifyToken(tok) {
		t.Fatal("token from different secret accepted")
	}
}

func TestTokenExpiry(t *testing.T) {
	s := New(Config{Secret: "test", CookieTTL: 10 * time.Millisecond})
	tok := s.CookieValue()
	if !s.VerifyToken(tok) {
		t.Fatal("fresh token rejected")
	}
	time.Sleep(30 * time.Millisecond)
	if s.VerifyToken(tok) {
		t.Fatal("expired token accepted")
	}
}

func TestBoundedState(t *testing.T) {
	s := New(Config{Secret: "test", MaxState: 5})
	for i := 0; i < 20; i++ {
		s.Issue()
	}
	s.mu.Lock()
	n := len(s.store)
	s.mu.Unlock()
	if n > 5 {
		t.Fatalf("state exceeded bound: %d", n)
	}
}

func TestIssueForBinding(t *testing.T) {
	s := New(Config{Secret: "test", TTL: time.Minute, MaxTries: 3, CookieTTL: time.Minute})
	iss, err := s.IssueFor("1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	correct := s.store[iss.ID].Answer
	s.mu.Unlock()

	// A challenge bound to one client key must not verify from another.
	if _, ok, _ := s.VerifyFor(iss.ID, correct, "5.6.7.8"); ok {
		t.Fatal("challenge verified from a different client key")
	}
	// The issuing client can still solve it.
	tok, ok, _ := s.VerifyFor(iss.ID, correct, "1.2.3.4")
	if !ok || tok == "" {
		t.Fatal("challenge should verify from the issuing client key")
	}
	if !s.VerifyToken(tok) {
		t.Fatal("token should verify")
	}
}
