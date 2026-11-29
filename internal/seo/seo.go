// Package seo implements the indexing policy: a central allowlist, per-response
// robots headers, robots.txt and sitemap generation. Only explicitly allowed
// routes are indexable; explorer pages are noindex.
package seo

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// AllowedPaths are the only routes that may appear in search indexes.
var AllowedPaths = []string{
	"/",
	"/about",
	"/faq",
	"/terms",
	"/privacy",
	"/richlist",
}

var allowedSet = func() map[string]bool {
	m := make(map[string]bool, len(AllowedPaths))
	for _, p := range AllowedPaths {
		m[p] = true
	}
	return m
}()

// IsIndexable reports whether a request path is on the SEO allowlist. Only exact
// matches are indexable (no parameters, no subtrees of /block, /tx, etc.).
func IsIndexable(path string) bool {
	return allowedSet[path]
}

// RobotsHeader returns the value for X-Robots-Tag for a path.
func RobotsHeader(path string) string {
	if IsIndexable(path) {
		return "index, follow"
	}
	return "noindex, nofollow"
}

// RobotsTxt returns the robots.txt body. Following the spec's nuance, explorer
// pages use noindex (so crawlers can read the directive) and are NOT Disallow'd,
// which would prevent reading noindex. Only API and challenge endpoints are
// disallowed to reduce load (they never need indexing).
func RobotsTxt(baseURL string) string {
	var b strings.Builder
	b.WriteString("# Yenten Explorer robots policy\n")
	b.WriteString("User-agent: *\n")
	// API, health and challenge endpoints are disallowed (no need to crawl).
	b.WriteString("Disallow: /api/\n")
	b.WriteString("Disallow: /healthz\n")
	b.WriteString("Disallow: /challenge\n")
	// Explorer data pages are noindex via header/meta but crawlable so bots see
	// the directive. They are intentionally not disallowed.
	b.WriteString("\n")
	if baseURL != "" {
		b.WriteString("Sitemap: " + strings.TrimRight(baseURL, "/") + "/sitemap.xml\n")
	}
	return b.String()
}

// SitemapEntry is a URL entry.
type SitemapEntry struct {
	Loc      string
	LastMod  time.Time
	Priority string
}

// Sitemap returns the sitemap XML for the allowlisted pages only.
func Sitemap(baseURL string, lastMod time.Time) string {
	base := strings.TrimRight(baseURL, "/")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, p := range AllowedPaths {
		b.WriteString("  <url><loc>")
		b.WriteString(xmlEscape(base + p))
		b.WriteString("</loc>")
		if !lastMod.IsZero() {
			b.WriteString("<lastmod>" + lastMod.UTC().Format("2006-01-02") + "</lastmod>")
		}
		prio := "0.5"
		if p == "/" {
			prio = "1.0"
		}
		b.WriteString("<priority>" + prio + "</priority></url>\n")
	}
	b.WriteString("</urlset>\n")
	return b.String()
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// BotVerifier verifies known search engine crawlers by reverse+forward DNS and/or
// official IP ranges, never by User-Agent alone.
type BotVerifier struct {
	// cache maps IP -> result with a bounded size and TTL (positive and
	// negative cached separately via the bot flag + expires).
	mu    sync.Mutex
	cache map[string]cacheEntry
	max   int
	// ttl for positive (verified bot) results; negTTL for negative (not a bot).
	ttl    time.Duration
	negTTL time.Duration

	// inflight deduplicates concurrent verifications of the same IP so a burst
	// triggers only one DNS lookup; waiters block on the done channel.
	inflight map[string]*verifyCall
	// sem bounds the number of concurrent DNS verifications (external load).
	sem chan struct{}

	// lookupTimeout bounds each reverse/forward DNS call.
	lookupTimeout time.Duration

	// resolver/forward are injectable for tests.
	resolver func(ip string) ([]string, error)
	forward  func(name string) ([]string, error)

	// suffixes lists DNS suffixes that identify verified crawlers.
	suffixes []string
}

type verifyCall struct {
	done chan struct{}
	bot  bool
}

type cacheEntry struct {
	bot     bool
	expires time.Time
}

// NewBotVerifier creates a verifier with default resolvers. extraSuffixes are
// appended to the built-in list.
func NewBotVerifier(extraSuffixes []string) *BotVerifier {
	v := &BotVerifier{
		cache:         make(map[string]cacheEntry),
		max:           10_000,
		ttl:           10 * time.Minute,
		negTTL:        2 * time.Minute,
		inflight:      make(map[string]*verifyCall),
		sem:           make(chan struct{}, 4), // at most 4 concurrent DNS verifications
		lookupTimeout: 2 * time.Second,
		resolver:      defaultLookupAddr,
		forward:       defaultLookupHost,
		suffixes:      []string{"googlebot.com", "google.com", "search.msn.com", "crawl.baidu.com", "yandex.com", "yandex.net", "search.yahoo.com", "applebot.apple.com"},
	}
	v.suffixes = append(v.suffixes, extraSuffixes...)
	return v
}

// SetResolvers overrides DNS resolvers (tests).
func (v *BotVerifier) SetResolvers(rev func(string) ([]string, error), fwd func(string) ([]string, error)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.resolver = rev
	v.forward = fwd
}

// IsVerifiedBot reports whether ip is a verified crawler. Unknown or unverified
// clients return false (they remain subject to rate limits and CAPTCHA). DNS work
// is bounded by a semaphore and per-lookup timeout, and concurrent checks of the
// same IP are deduplicated. It never blocks a request indefinitely.
func (v *BotVerifier) IsVerifiedBot(ip string) bool {
	v.mu.Lock()
	if e, ok := v.cache[ip]; ok && time.Now().Before(e.expires) {
		v.mu.Unlock()
		return e.bot
	}
	if call, ok := v.inflight[ip]; ok {
		v.mu.Unlock()
		<-call.done // wait for the in-progress verification
		return call.bot
	}
	call := &verifyCall{done: make(chan struct{})}
	v.inflight[ip] = call
	resolver, forward, suffixes := v.resolver, v.forward, v.suffixes
	v.mu.Unlock()

	// Acquire a DNS slot with a bounded wait; if saturated, treat as unverified
	// (safe: unverified clients are still rate-limited) without blocking.
	var acquired bool
	select {
	case v.sem <- struct{}{}:
		acquired = true
	default:
	}
	var bot bool
	if acquired {
		bot = v.verify(ip, resolver, forward, suffixes)
		<-v.sem
	}

	v.mu.Lock()
	ttl := v.negTTL
	if bot {
		ttl = v.ttl
	}
	if len(v.cache) >= v.max {
		for k := range v.cache {
			delete(v.cache, k)
			if len(v.cache) < v.max/2 {
				break
			}
		}
	}
	v.cache[ip] = cacheEntry{bot: bot, expires: time.Now().Add(ttl)}
	delete(v.inflight, ip)
	v.mu.Unlock()

	call.bot = bot
	close(call.done)
	return bot
}

// lookupReverse / lookupForward run a DNS call with a timeout.
func (v *BotVerifier) lookupReverse(ip string) ([]string, error) {
	type res struct {
		names []string
		err   error
	}
	ch := make(chan res, 1)
	resolver := v.resolver
	go func() { n, e := resolver(ip); ch <- res{n, e} }()
	select {
	case r := <-ch:
		return r.names, r.err
	case <-time.After(v.lookupTimeout):
		return nil, errorTimeout
	}
}

func (v *BotVerifier) lookupForward(name string) ([]string, error) {
	type res struct {
		addrs []string
		err   error
	}
	ch := make(chan res, 1)
	forward := v.forward
	go func() { a, e := forward(name); ch <- res{a, e} }()
	select {
	case r := <-ch:
		return r.addrs, r.err
	case <-time.After(v.lookupTimeout):
		return nil, errorTimeout
	}
}

type seoError string

func (e seoError) Error() string { return string(e) }

const errorTimeout = seoError("seo: dns lookup timeout")

func (v *BotVerifier) verify(ip string, _ func(string) ([]string, error), _ func(string) ([]string, error), suffixes []string) bool {
	names, err := v.lookupReverse(ip)
	if err != nil {
		return false
	}
	for _, name := range names {
		name = strings.TrimSuffix(strings.ToLower(name), ".")
		matched := false
		for _, suf := range suffixes {
			if strings.HasSuffix(name, "."+suf) || name == suf {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		addrs, err := v.lookupForward(name)
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if a == ip {
				return true
			}
		}
	}
	return false
}

func defaultLookupAddr(ip string) ([]string, error) {
	return net.LookupAddr(ip)
}

func defaultLookupHost(name string) ([]string, error) {
	return net.LookupHost(name)
}

// Middleware sets X-Robots-Tag based on the allowlist for HTML responses.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", RobotsHeader(r.URL.Path))
		next.ServeHTTP(w, r)
	})
}
