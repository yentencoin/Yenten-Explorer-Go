package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/config"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/indexer"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/metrics"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/query"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

// testServer builds a Server over a temp store with a tiny synthetic chain.
func testServer(t *testing.T, cfg *config.HTTPConfig) (*Server, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(store.Options{Dir: dir, CacheSize: 8 << 20, MemTableSize: 4 << 20, MaxOpenFiles: 100})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ix, _ := indexer.New(st, indexer.Config{BatchSize: 100, Mode: "archive"}, nil)
	// Apply genesis.
	raw := syntheticGenesis(t)
	if err := ix.ApplyBlock(raw); err != nil {
		t.Fatal(err)
	}
	q := query.New(st, ix, cfg.MaxPageSize)
	met := metrics.New()
	srv, err := New(Options{Config: cfg, Query: q, Store: st, Metrics: met, Logger: discardLogger()})
	if err != nil {
		t.Fatal(err)
	}
	return srv, st
}

func discardLogger() *slogLogger { return newDiscard() }

func TestRateLimitHeaders(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.RatePerSecond = 2
	cfg.Burst = 2
	cfg.CaptchaEnabled = false
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()

	var denied int
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tip", nil)
		req.RemoteAddr = "9.9.9.9:1234"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code == http.StatusTooManyRequests {
			denied++
			if rr.Header().Get("Retry-After") == "" {
				t.Fatal("429 must include Retry-After")
			}
		}
	}
	if denied == 0 {
		t.Fatal("expected some requests to be rate limited")
	}
}

func TestCaptchaEscalation(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.RatePerSecond = 1
	cfg.Burst = 1
	cfg.CaptchaEnabled = true
	cfg.CaptchaSecret = "test"
	cfg.EscalateAfter = 2
	cfg.EscalateWindow = config.Duration(time.Minute)
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()

	sawChallenge := false
	for i := 0; i < 15; i++ {
		req := httptest.NewRequest(http.MethodGet, "/block/0", nil)
		req.RemoteAddr = "8.8.8.8:1"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code == http.StatusTooManyRequests && strings.Contains(rr.Body.String(), "challenge") {
			sawChallenge = true
		}
	}
	if !sawChallenge {
		t.Fatal("expected a CAPTCHA challenge after escalation")
	}
}

func TestSEOHeaders(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.RatePerSecond = 1000
	cfg.Burst = 1000
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()

	cases := map[string]string{
		"/":         "index, follow",
		"/about":    "index, follow",
		"/richlist": "index, follow",
		"/block/0":  "noindex, nofollow",
		"/blocks":   "noindex, nofollow",
	}
	for path, want := range cases {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "1.1.1.1:1"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		got := rr.Header().Get("X-Robots-Tag")
		if got != want {
			t.Fatalf("%s: X-Robots-Tag = %q, want %q", path, got, want)
		}
	}
}

func TestRobotsAndSitemap(t *testing.T) {
	cfg := config.Default().HTTP
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	req.RemoteAddr = "1.1.1.1:1"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "User-agent") {
		t.Fatalf("robots.txt bad: %d", rr.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	req.RemoteAddr = "1.1.1.1:1"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "<urlset") {
		t.Fatalf("sitemap bad: %d", rr.Code)
	}
}

func TestHealthNoSecrets(t *testing.T) {
	cfg := config.Default().HTTP
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "1.1.1.1:1"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	body := rr.Body.String()
	if strings.Contains(body, cfg.CaptchaSecret) && cfg.CaptchaSecret != "" {
		t.Fatal("health must not leak secrets")
	}
	if strings.Contains(body, "/tmp") || strings.Contains(body, "password") {
		t.Fatal("health must not leak paths/secrets")
	}
}

func TestAPINotFound(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.RatePerSecond = 1000
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tx/0000000000000000000000000000000000000000000000000000000000000000", nil)
	req.RemoteAddr = "1.1.1.1:1"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rr.Code)
	}
}

func TestChallengeFlowHTTP(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.CaptchaSecret = "test"
	cfg.CaptchaEnabled = true
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()

	// Get a challenge.
	req := httptest.NewRequest(http.MethodGet, "/challenge", nil)
	req.RemoteAddr = "2.2.2.2:1"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("challenge page: %d", rr.Code)
	}
	// Extract challenge id.
	body := rr.Body.String()
	id := extractAttr(body, "name=\"id\" value=\"")
	if id == "" {
		t.Fatal("no challenge id")
	}
	// Submit wrong answer.
	form := "id=" + id + "&answer=999"
	req = httptest.NewRequest(http.MethodPost, "/challenge/verify", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "2.2.2.2:1"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("wrong answer should be 400, got %d", rr.Code)
	}
}

func extractAttr(body, prefix string) string {
	i := strings.Index(body, prefix)
	if i < 0 {
		return ""
	}
	i += len(prefix)
	j := strings.IndexByte(body[i:], '"')
	if j < 0 {
		return ""
	}
	return body[i : i+j]
}

var _ = context.Background
var _ = fmt.Sprintf
var _ = chain.Hash{}

func TestMaxBodyBytes(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.CaptchaSecret = "test"
	cfg.CaptchaEnabled = true
	cfg.MaxBodyBytes = 64 // tiny
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()
	// Oversized body to challenge verify.
	big := strings.Repeat("A", 4096)
	req := httptest.NewRequest(http.MethodPost, "/challenge/verify", strings.NewReader("id="+big+"&answer=0"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "3.3.3.3:1"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusRequestEntityTooLarge && rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 413/400 for oversized body, got %d", rr.Code)
	}
}

func TestResponseCacheHit(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.RatePerSecond = 1000
	cfg.Burst = 1000
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()

	// First request populates cache; second should hit.
	req := httptest.NewRequest(http.MethodGet, "/block/0", nil)
	req.RemoteAddr = "4.4.4.4:1"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("first: %d", rr.Code)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/block/0", nil)
	req2.RemoteAddr = "4.4.4.4:1"
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req2)
	if rr2.Header().Get("X-Cache") != "hit" {
		t.Fatalf("expected cache hit, got X-Cache=%q", rr2.Header().Get("X-Cache"))
	}
	// Invalidate and verify miss.
	srv.InvalidateCache()
	req3 := httptest.NewRequest(http.MethodGet, "/block/0", nil)
	req3.RemoteAddr = "4.4.4.4:1"
	rr3 := httptest.NewRecorder()
	h.ServeHTTP(rr3, req3)
	if rr3.Header().Get("X-Cache") == "hit" {
		t.Fatal("cache should be empty after invalidate")
	}
}

func TestNilMetricsSafe(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.RatePerSecond = 1000
	cfg.Burst = 1000
	dir := t.TempDir()
	st, _ := store.Open(store.Options{Dir: dir, CacheSize: 4 << 20, MemTableSize: 4 << 20, MaxOpenFiles: 50})
	defer st.Close()
	ix, _ := indexer.New(st, indexer.Config{BatchSize: 10, Mode: "archive"}, nil)
	ix.ApplyBlock(syntheticGenesis(t))
	q := query.New(st, ix, cfg.MaxPageSize)
	// nil metrics
	srv, err := New(Options{Config: &cfg, Query: q, Store: st, Metrics: nil, Logger: newDiscard()})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	for _, p := range []string{"/", "/block/0", "/api/v1/tip"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.RemoteAddr = "5.5.5.5:1"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code >= 500 {
			t.Fatalf("%s: %d", p, rr.Code)
		}
	}
}

func TestStaticAssets(t *testing.T) {
	cfg := config.Default().HTTP
	cfg.RatePerSecond = 1000
	cfg.Burst = 1000
	srv, _ := testServer(t, &cfg)
	h := srv.Handler()
	for _, p := range []string{"/static/style.css", "/static/app.js", "/static/favicon.svg"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.RemoteAddr = "1.1.1.1:1"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Body.Len() == 0 {
			t.Fatalf("%s: status=%d len=%d", p, rr.Code, rr.Body.Len())
		}
		if cc := rr.Header().Get("Cache-Control"); cc == "" {
			t.Fatalf("%s: missing Cache-Control", p)
		}
	}
}
