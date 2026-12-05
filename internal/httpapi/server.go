// Package httpapi implements the explorer's public web site, JSON API, load
// protection (rate limiting + adaptive CAPTCHA + concurrency caps) and SEO
// policy. It serves HTTPS directly via net/http; Nginx is not required.
package httpapi

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/captcha"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/config"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/metrics"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/query"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/ratelimit"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/seo"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

//go:embed web/templates/*.html
var templateFS embed.FS

//go:embed web/static/*
var staticFS embed.FS

// Server serves the explorer.
type Server struct {
	cfg     *config.HTTPConfig
	baseURL string
	q       *query.Service
	st      *store.Store
	logger  *slog.Logger
	tmpls   map[string]*template.Template
	met     *metrics.Metrics

	captcha *captcha.Service
	bots    *seo.BotVerifier

	// Limiters (bounded).
	pageLimit     *ratelimit.Limiter // normal pages
	apiLimit      *ratelimit.Limiter // public API
	searchLimit   *ratelimit.Limiter // search / history / richlist
	elevatedLimit *ratelimit.Limiter // elevated quota after captcha

	// Escalation tracker (bounded).
	esc *escalation

	// Global concurrency caps.
	inflight  chan struct{}
	expensive chan struct{}

	// Response cache (bounded, TTL).
	cache *respCache

	// Trusted proxies for X-Forwarded-For.
	trustedProxies []*net.IPNet

	snapshot bool // true when running only on archive data (no live source)
	started  time.Time
}

// Options configures the HTTP server.
type Options struct {
	Config         *config.HTTPConfig
	BaseURL        string
	Query          *query.Service
	Store          *store.Store
	Logger         *slog.Logger
	Metrics        *metrics.Metrics
	Snapshot       bool
	TrustedProxies []string
}

// New creates a Server.
func New(opts Options) (*Server, error) {
	funcs := template.FuncMap{
		"short": func(s string) string {
			if len(s) > 16 {
				return s[:8] + "…" + s[len(s)-6:]
			}
			return s
		},
		"age": func(t uint32) string {
			if t == 0 {
				return ""
			}
			return humanAge(time.Since(time.Unix(int64(t), 0)))
		},
		"fmtInt":      fmtInt,
		"fmtYTN":      fmtYTN,
		"fmtDiff":     fmtDiff,
		"fmtHashrate": fmtHashrate,
		"fmtCompact":  fmtCompact,
		"fmtTime":     formatTime,
		"truncate":    truncate,
		"modeLabel":   modeName,
	}
	// Each page defines "content"; parse layout+page together into a per-page
	// template so the definitions do not collide.
	pages := []string{"index", "blocks", "block", "tx", "address", "richlist",
		"about", "faq", "terms", "privacy", "search", "challenge"}
	tmpls := make(map[string]*template.Template, len(pages))
	for _, p := range pages {
		tt, err := template.New("layout").Funcs(funcs).ParseFS(templateFS,
			"web/templates/layout.html", "web/templates/"+p+".html")
		if err != nil {
			return nil, fmt.Errorf("httpapi: parse template %s: %w", p, err)
		}
		tmpls[p] = tt
	}
	s := &Server{
		cfg:      opts.Config,
		baseURL:  opts.BaseURL,
		q:        opts.Query,
		st:       opts.Store,
		logger:   opts.Logger,
		tmpls:    tmpls,
		met:      opts.Metrics,
		bots:     seo.NewBotVerifier(nil),
		started:  time.Now(),
		snapshot: opts.Snapshot,
	}
	if s.logger == nil {
		s.logger = slog.Default()
	}
	cc := opts.Config
	s.pageLimit = ratelimit.New(cc.RatePerSecond, float64(cc.Burst), 100_000)
	s.apiLimit = ratelimit.New(cc.RatePerSecond, float64(cc.Burst), 100_000)
	s.searchLimit = ratelimit.New(cc.RatePerSecond/2, float64(max(cc.Burst/2, 5)), 100_000)
	s.elevatedLimit = ratelimit.New(cc.ElevatedRate, float64(cc.ElevatedBurst), 100_000)
	s.esc = newEscalation(cc.EscalateAfter, cc.EscalateWindow.Std(), 100_000)
	s.inflight = make(chan struct{}, max(cc.MaxInFlight, 1))
	s.expensive = make(chan struct{}, max(cc.ExpensiveSlots, 1))
	s.cache = newRespCache(cc.CacheMaxSize, cc.CacheTTL.Std())
	s.cache.maxBytes = cc.CacheMaxBytes

	if cc.CaptchaEnabled {
		s.captcha = captcha.New(captcha.Config{
			Secret:    cc.CaptchaSecret,
			TTL:       cc.CaptchaTTL.Std(),
			MaxTries:  cc.CaptchaMaxTries,
			CookieTTL: cc.CaptchaCookieTTL.Std(),
		})
	}
	for _, cidr := range opts.TrustedProxies {
		_, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("httpapi: bad trusted proxy %q: %w", cidr, err)
		}
		s.trustedProxies = append(s.trustedProxies, ipnet)
	}

	if s.met != nil {
		s.met.Gauge("explorer_indexed_height", "indexed chain height", func() int64 {
			h, _ := s.q.Tip(context.Background())
			if h == nil {
				return -1
			}
			return h.Height
		})
	}
	return s, nil
}

// Handler returns the fully-wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Service endpoints.
	mux.HandleFunc("GET /robots.txt", s.handleRobots)
	mux.HandleFunc("GET /sitemap.xml", s.handleSitemap)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("GET /challenge", s.handleChallenge)
	mux.HandleFunc("POST /challenge/verify", s.handleChallengeVerify)
	var staticFSys fs.FS = staticFS
	if sub, serr := fs.Sub(staticFS, "web/static"); serr == nil {
		staticFSys = sub
	}
	mux.Handle("GET /static/", staticCache(http.StripPrefix("/static/", http.FileServer(http.FS(staticFSys)))))

	// HTML pages. Expensive handlers acquire an expensive-op slot; read-only
	// pages use the bounded response cache.
	mux.HandleFunc("GET /{$}", s.cached(s.pageLimit, 1, true, s.handleIndex))
	mux.HandleFunc("GET /about", s.handleStatic("about"))
	mux.HandleFunc("GET /faq", s.handleStatic("faq"))
	mux.HandleFunc("GET /terms", s.handleStatic("terms"))
	mux.HandleFunc("GET /privacy", s.handleStatic("privacy"))
	mux.HandleFunc("GET /richlist", s.expensiveMW(s.searchLimit, 2, true, s.handleRichList))
	mux.HandleFunc("GET /blocks", s.cached(s.pageLimit, 1, false, s.handleBlocks))
	mux.HandleFunc("GET /block/{id}", s.cached(s.pageLimit, 1, false, s.handleBlock))
	mux.HandleFunc("GET /tx/{id}", s.cached(s.pageLimit, 1, false, s.handleTx))
	mux.HandleFunc("GET /address/{id}", s.expensiveMW(s.searchLimit, 3, false, s.handleAddress))
	mux.HandleFunc("GET /search", s.expensiveMW(s.searchLimit, 2, false, s.handleSearch))

	// JSON API.
	mux.HandleFunc("GET /api/v1/tip", s.apiTip)
	mux.HandleFunc("GET /api/v1/stats", s.apiStats)
	mux.HandleFunc("GET /api/v1/blocks", s.cached(s.apiLimit, 1, false, s.apiBlocks))
	mux.HandleFunc("GET /api/v1/block/{id}", s.cached(s.apiLimit, 1, false, s.apiBlock))
	mux.HandleFunc("GET /api/v1/tx/{id}", s.cached(s.apiLimit, 1, false, s.apiTx))
	mux.HandleFunc("GET /api/v1/address/{id}", s.expensiveMW(s.searchLimit, 3, false, s.apiAddress))
	mux.HandleFunc("GET /api/v1/richlist", s.expensiveMW(s.searchLimit, 2, false, s.apiRichList))
	mux.HandleFunc("GET /api/v1/search", s.expensiveMW(s.searchLimit, 2, false, s.apiSearch))

	return s.recoverMW(s.logMW(s.seoMW(s.securityMW(s.concurrencyMW(mux)))))
}

// ---- middleware ----

func (s *Server) recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("http: panic", "err", rec, "path", r.URL.Path)
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) logMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		if s.met != nil {
			s.met.Counter("explorer_http_requests_total", "total HTTP requests").Add(1)
			if sw.status >= 400 {
				s.met.Counter("explorer_http_errors_total", "HTTP error responses").Add(1)
			}
		}
		s.logger.Debug("http", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur", time.Since(start))
	})
}

func (s *Server) seoMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", seo.RobotsHeader(r.URL.Path))
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) concurrencyMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Global in-flight cap.
		select {
		case s.inflight <- struct{}{}:
			defer func() { <-s.inflight }()
		default:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "server busy", http.StatusServiceUnavailable)
			return
		}
		// Per-request timeout.
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.RequestTimeout.Std())
		defer cancel()
		r = r.WithContext(ctx)
		next.ServeHTTP(w, r)
	})
}

// clientIP extracts the client IP, honoring X-Forwarded-For only from trusted
// proxies (e.g. Cloudflare ranges).
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remote := net.ParseIP(host)
	if remote == nil {
		return host
	}
	if len(s.trustedProxies) > 0 && s.isTrusted(remote) {
		xff := r.Header.Get("X-Forwarded-For")
		if xff != "" {
			parts := strings.Split(xff, ",")
			// Take the last untrusted hop (rightmost) that is not a trusted proxy.
			for i := len(parts) - 1; i >= 0; i-- {
				ip := net.ParseIP(strings.TrimSpace(parts[i]))
				if ip == nil {
					continue
				}
				if s.isTrusted(ip) {
					continue
				}
				return ip.String()
			}
			// All hops trusted: use leftmost as best effort.
			ip := net.ParseIP(strings.TrimSpace(parts[0]))
			if ip != nil {
				return ip.String()
			}
		}
		h := r.Header.Get("CF-Connecting-IP")
		if h != "" {
			if ip := net.ParseIP(strings.TrimSpace(h)); ip != nil {
				return ip.String()
			}
		}
	}
	return host
}

func (s *Server) isTrusted(ip net.IP) bool {
	for _, n := range s.trustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// gateResult describes whether a request may proceed or must solve a challenge.
type gateResult struct {
	allow      bool
	challenge  bool
	retryAfter int
}

// gate applies the two-tier access model: normal limits first; if exceeded and
// captcha enabled, escalate to a challenge; verified elevation grants a higher
// (still bounded) quota. Verified search bots bypass challenges on SEO pages.
func (s *Server) gate(w http.ResponseWriter, r *http.Request, limiter *ratelimit.Limiter, cost float64, isSEO bool) *gateResult {
	ip := s.clientIP(r)
	// Once escalation has shown a challenge, keep this IP on the challenge page
	// until it successfully verifies, even if a quota bucket later refills.
	if s.captcha != nil && s.esc.isPending(ip) {
		return &gateResult{challenge: true, retryAfter: 2}
	}
	// Always-on global in-flight already applied. Elevated tokens get the elevated
	// bucket; everyone still subject to global caps.
	elevated := false
	if s.captcha != nil {
		if c, err := r.Cookie("explorer_elev"); err == nil && s.captcha.VerifyToken(c.Value) {
			elevated = true
		}
	}
	if elevated {
		if s.elevatedLimit.AllowN(ip, cost) {
			return &gateResult{allow: true}
		}
		s.esc.markPending(ip)
		return &gateResult{challenge: true, retryAfter: 1}
	}

	// Verified bot on an SEO-eligible page: exempt from CAPTCHA but still rate
	// limited by the normal bucket (generous enough for crawl). Never trust UA.
	if isSEO && s.bots.IsVerifiedBot(ip) {
		if limiter.AllowN(ip, cost) {
			return &gateResult{allow: true}
		}
		return &gateResult{allow: false, retryAfter: 2}
	}

	if limiter.AllowN(ip, cost) {
		return &gateResult{allow: true}
	}
	// Exceeded basic quota.
	if s.captcha == nil {
		return &gateResult{allow: false, retryAfter: 1}
	}
	// Escalate only if the escalation tracker says so; otherwise plain 429.
	if s.esc.shouldChallenge(ip) {
		s.esc.markPending(ip)
		return &gateResult{challenge: true, retryAfter: 2}
	}
	return &gateResult{allow: false, retryAfter: 2}
}

// enforceGate writes the appropriate denial or returns true if allowed.
func (s *Server) enforceGate(w http.ResponseWriter, r *http.Request, limiter *ratelimit.Limiter, cost float64, isSEO bool) bool {
	res := s.gate(w, r, limiter, cost, isSEO)
	if res.allow {
		return true
	}
	ra := res.retryAfter
	if ra <= 0 {
		ra = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(ra))
	if res.challenge {
		s.renderChallenge(w, r, http.StatusTooManyRequests)
		return false
	}
	if s.met != nil {
		s.met.Counter("explorer_http_ratelimited_total", "rate limited requests").Add(1)
	}
	http.Error(w, "rate limit exceeded; please retry shortly", http.StatusTooManyRequests)
	return false
}

// ---- helpers ----

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func humanAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int64(d.Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%ds ago", s)
	case s < 3600:
		return fmt.Sprintf("%dm ago", s/60)
	case s < 86400:
		return fmt.Sprintf("%dh ago", s/3600)
	default:
		return fmt.Sprintf("%dd ago", s/86400)
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// writeJSON writes a JSON response with safe headers.
func (s *Server) writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	enc.Encode(v)
}

// apiError is the standard API error shape.
type apiError struct {
	Error string `json:"error"`
	Code  int    `json:"code"`
}

func (s *Server) writeAPIError(w http.ResponseWriter, status int, msg string) {
	s.writeJSON(w, status, apiError{Error: msg, Code: status})
}

// WrapListener enforces the configured MaxConns at the TCP listener level.
// Callers should wrap their net.Listener before serving.
func (s *Server) WrapListener(l net.Listener) net.Listener {
	return newConnLimitListener(l, s.cfg.MaxConns)
}

// useExpensive acquires a slot from the expensive-operations semaphore or returns
// false if the request should be rejected (too many concurrent expensive ops).
// The returned release function must be called when the operation completes.
func (s *Server) useExpensive(ctx context.Context) (release func(), ok bool) {
	select {
	case s.expensive <- struct{}{}:
		return func() { <-s.expensive }, true
	case <-ctx.Done():
		return func() {}, false
	default:
		return func() {}, false
	}
}

// cached wraps a GET handler with rate-limit gating and a bounded response cache.
// The gate ALWAYS runs first (even on cache hits) so cached responses cannot
// bypass rate limiting or CAPTCHA escalation. Only 200 OK responses are cached;
// the cache is flushed on new-block/reorg by the indexer callback.
func (s *Server) cached(limiter *ratelimit.Limiter, cost float64, isSEO bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.enforceGate(w, r, limiter, cost, isSEO) {
			return
		}
		if r.Method != http.MethodGet {
			next(w, r)
			return
		}
		key := r.Method + " " + r.URL.RequestURI()
		if body, ok := s.cache.get(key); ok {
			w.Header().Set("X-Cache", "hit")
			w.Header().Set("Content-Type", detectContentType(body))
			w.Write(body)
			return
		}
		rec := &cacheRecorder{ResponseWriter: w, status: 200}
		next(rec, r)
		if rec.status == http.StatusOK && rec.buf.Len() > 0 {
			s.cache.set(key, rec.buf.Bytes())
		}
	}
}

// expensiveMW gates the request and acquires an expensive-op slot around the
// handler, returning 503 with Retry-After when all slots are busy (limits
// concurrent heavy queries). The gate runs first so limits are always enforced.
func (s *Server) expensiveMW(limiter *ratelimit.Limiter, cost float64, isSEO bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.enforceGate(w, r, limiter, cost, isSEO) {
			return
		}
		release, ok := s.useExpensive(r.Context())
		if !ok {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "server busy: too many expensive requests", http.StatusServiceUnavailable)
			return
		}
		defer release()
		next(w, r)
	}
}

// cacheRecorder buffers a response body and records the status code.
type cacheRecorder struct {
	http.ResponseWriter
	buf       bytes.Buffer
	status    int
	wroteHead bool
}

func (c *cacheRecorder) WriteHeader(code int) {
	c.status = code
	c.wroteHead = true
	c.ResponseWriter.WriteHeader(code)
}

func (c *cacheRecorder) Write(b []byte) (int, error) {
	c.buf.Write(b)
	return c.ResponseWriter.Write(b)
}

func detectContentType(b []byte) string {
	if len(b) > 0 && b[0] == '<' {
		return "text/html; charset=utf-8"
	}
	if len(b) > 0 && (b[0] == '{' || b[0] == '[') {
		return "application/json; charset=utf-8"
	}
	return "application/octet-stream"
}

// InvalidateCache clears the response cache (call on new block / reorg).
func (s *Server) InvalidateCache() { s.cache.flush() }

// staticCache serves embedded static files with a long, immutable cache header.
func staticCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400, immutable")
		next.ServeHTTP(w, r)
	})
}
