// Package captcha implements a lightweight, self-contained visual challenge used
// for the second access tier after escalation. It requires no third-party service
// or heavy external libraries.
//
// Design:
//   - The server issues a challenge: a short visual geometric matching task
//     rendered as an inline SVG plus a set of lettered answer options (keyboard
//     friendly). The correct answer is never sent to the client; it is bound to a
//     random challenge ID held in a bounded in-memory store with TTL and a max
//     attempt counter.
//   - On a correct answer the server returns an HMAC-signed, expiring token
//     (cookie value) that elevates the client's quota. Tokens are stateless and
//     verified by HMAC; no server-side session is required after solving.
//   - Challenge IDs are single-use (deleted on first successful verification) to
//     prevent replay. Attempts are bounded per challenge.
package captcha

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Challenge is the server-side state for an issued challenge.
type Challenge struct {
	ID        string
	Answer    int    // index of correct option
	N         int    // number of options
	ClientKey string // optional caller binding (HTTP client IP)
	Created   time.Time
	Tries     int
	MaxTries  int
	// prompt fields for rendering
	Shape  Shape
	Target Shape
	Prompt string
}

// Shape describes a simple geometric figure for rendering.
type Shape struct {
	Kind     string // "triangle","square","circle","pentagon","hexagon"
	Rotation int    // degrees: 0,90,180,270
	Count    int    // number of copies
	Color    string
}

// Option is a presented answer choice.
type Option struct {
	Label string
	Shape Shape
}

// Issue is a challenge plus its rendered options for the client.
type Issue struct {
	ID         string
	Prompt     string
	TargetKind string
	Options    []Option
}

// Service manages challenges and signed tokens.
type Service struct {
	secret    []byte
	ttl       time.Duration
	maxTries  int
	cookieTTL time.Duration
	maxState  int

	mu     sync.Mutex
	store  map[string]*Challenge
	lastGC time.Time
}

// Config configures the CAPTCHA service.
type Config struct {
	Secret    string
	TTL       time.Duration
	MaxTries  int
	CookieTTL time.Duration
	MaxState  int
}

// New creates a CAPTCHA service.
func New(cfg Config) *Service {
	if cfg.TTL <= 0 {
		cfg.TTL = 2 * time.Minute
	}
	if cfg.MaxTries <= 0 {
		cfg.MaxTries = 3
	}
	if cfg.CookieTTL <= 0 {
		cfg.CookieTTL = 30 * time.Minute
	}
	if cfg.MaxState <= 0 {
		cfg.MaxState = 50_000
	}
	secret := []byte(cfg.Secret)
	if len(secret) == 0 {
		secret = make([]byte, 32)
		rand.Read(secret)
	}
	return &Service{
		secret:    secret,
		ttl:       cfg.TTL,
		maxTries:  cfg.MaxTries,
		cookieTTL: cfg.CookieTTL,
		maxState:  cfg.MaxState,
		store:     make(map[string]*Challenge),
		lastGC:    time.Now(),
	}
}

var shapeKinds = []string{"triangle", "square", "circle", "pentagon", "hexagon"}
var colors = []string{"#2b6cb0", "#2f855a", "#b7791f", "#c53030", "#6b46c1"}

// Issue creates a new challenge. The visual task: "select the shape that matches
// the target", where the target is one shape; options are distinct shapes so the
// answer is unambiguous. Each challenge randomizes shapes/colors/ordering.
func (s *Service) Issue() (*Issue, error) {
	return s.IssueFor("")
}

// IssueFor creates a challenge optionally bound to a client key. A bound
// challenge can only be verified by the same client key.
func (s *Service) IssueFor(clientKey string) (*Issue, error) {
	var rb [16]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(rb[:])

	// Pick the target kind and build a shuffled distinct option set.
	perm := randPerm(len(shapeKinds))
	n := 4
	if len(shapeKinds) < n {
		n = len(shapeKinds)
	}
	opts := make([]Option, n)
	targetIdx := 0
	for i := 0; i < n; i++ {
		kind := shapeKinds[perm[i]]
		opts[i] = Option{
			Label: string(rune('A' + i)),
			Shape: Shape{Kind: kind, Color: colors[i%len(colors)]},
		}
	}
	// Rotate option order so the answer position varies but track target.
	targetKind := shapeKinds[perm[0]]
	target := Shape{Kind: targetKind, Color: "#1a202c"}
	shuffleOptions(opts)
	for i := range opts {
		if opts[i].Shape.Kind == targetKind {
			targetIdx = i
			break
		}
	}

	c := &Challenge{
		ID:        id,
		Answer:    targetIdx,
		N:         n,
		ClientKey: clientKey,
		Created:   time.Now(),
		MaxTries:  s.maxTries,
		Shape:     opts[targetIdx].Shape,
		Target:    target,
	}
	s.mu.Lock()
	s.gcLocked(time.Now())
	if len(s.store) >= s.maxState {
		s.evictOldestLocked()
	}
	s.store[id] = c
	s.mu.Unlock()

	return &Issue{
		ID:         id,
		Prompt:     "Select the figure that matches the highlighted target shape.",
		TargetKind: targetKind,
		Options:    opts,
	}, nil
}

// Verify checks an answer for a challenge. On success it deletes the challenge
// (single-use) and returns a signed token valid for cookieTTL. On failure it
// increments the attempt count and, if exhausted, deletes the challenge.
func (s *Service) Verify(id string, answer int) (token string, ok bool, remaining int) {
	return s.VerifyFor(id, answer, "")
}

// VerifyFor checks an answer and its optional client binding.
func (s *Service) VerifyFor(id string, answer int, clientKey string) (token string, ok bool, remaining int) {
	s.mu.Lock()
	c, exists := s.store[id]
	if !exists {
		s.mu.Unlock()
		return "", false, 0
	}
	if time.Since(c.Created) > s.ttl {
		delete(s.store, id)
		s.mu.Unlock()
		return "", false, 0
	}
	if c.ClientKey != clientKey {
		s.mu.Unlock()
		return "", false, 0
	}
	if answer != c.Answer {
		c.Tries++
		remaining = c.MaxTries - c.Tries
		if c.Tries >= c.MaxTries {
			delete(s.store, id)
			remaining = 0
		}
		s.mu.Unlock()
		return "", false, remaining
	}
	// Success: single-use.
	delete(s.store, id)
	s.mu.Unlock()
	return s.signToken(), true, 0
}

// VerifyToken checks a signed elevation token.
func (s *Service) VerifyToken(token string) bool {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return false
	}
	expStr, sig := parts[0], parts[1]
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return false
	}
	if time.Now().UnixMilli() > exp {
		return false
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("elev:" + expStr))
	want := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	return hmac.Equal(want, got)
}

func (s *Service) signToken() string {
	exp := time.Now().Add(s.cookieTTL).UnixMilli()
	expStr := strconv.FormatInt(exp, 10)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("elev:" + expStr))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return expStr + "." + sig
}

// CookieValue returns a token for embedding directly (for tests).
func (s *Service) CookieValue() string { return s.signToken() }

// TTL returns the challenge lifetime.
func (s *Service) TTL() time.Duration { return s.ttl }

// CookieTTL returns the elevation token lifetime.
func (s *Service) CookieTTL() time.Duration { return s.cookieTTL }

func (s *Service) gcLocked(now time.Time) {
	if now.Sub(s.lastGC) < 30*time.Second {
		return
	}
	s.lastGC = now
	for id, c := range s.store {
		if now.Sub(c.Created) > s.ttl {
			delete(s.store, id)
		}
	}
}

func (s *Service) evictOldestLocked() {
	var oldestID string
	var oldest time.Time
	first := true
	for id, c := range s.store {
		if first || c.Created.Before(oldest) {
			oldestID = id
			oldest = c.Created
			first = false
		}
	}
	if !first {
		delete(s.store, oldestID)
	}
}

func randPerm(n int) []int {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	for i := n - 1; i > 0; i-- {
		var b [8]byte
		rand.Read(b[:])
		j := int(binary.LittleEndian.Uint64(b[:]) % uint64(i+1))
		p[i], p[j] = p[j], p[i]
	}
	return p
}

func shuffleOptions(opts []Option) {
	for i := len(opts) - 1; i > 0; i-- {
		var b [8]byte
		rand.Read(b[:])
		j := int(binary.LittleEndian.Uint64(b[:]) % uint64(i+1))
		opts[i], opts[j] = opts[j], opts[i]
		opts[i].Label = string(rune('A' + i))
		opts[j].Label = string(rune('A' + j))
	}
}

// Label for an option by index.
func Label(i int) string { return string(rune('A' + i)) }

// SVGPath returns the SVG polygon/path for a shape (used by templates).
func SVGPath(kind string) string {
	switch kind {
	case "triangle":
		return "<polygon points='50,10 90,85 10,85'/>"
	case "square":
		return "<rect x='20' y='20' width='60' height='60'/>"
	case "circle":
		return "<circle cx='50' cy='50' r='38'/>"
	case "pentagon":
		return "<polygon points='50,8 92,38 76,88 24,88 8,38'/>"
	case "hexagon":
		return "<polygon points='25,15 75,15 95,50 75,85 25,85 5,50'/>"
	}
	return "<rect x='20' y='20' width='60' height='60'/>"
}
