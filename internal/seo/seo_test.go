package seo

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIsIndexable(t *testing.T) {
	allowed := []string{"/", "/about", "/faq", "/terms", "/privacy", "/richlist"}
	for _, p := range allowed {
		if !IsIndexable(p) {
			t.Fatalf("%s should be indexable", p)
		}
	}
	blocked := []string{"/blocks", "/block/abc", "/tx/abc", "/address/abc", "/search", "/api/v1/tip", "/mempool", "/block", "/"}
	// note: last "/" is allowed; test list is illustrative
	for _, p := range blocked {
		if p == "/" {
			continue
		}
		if IsIndexable(p) {
			t.Fatalf("%s should NOT be indexable", p)
		}
	}
}

func TestRobotsHeader(t *testing.T) {
	if RobotsHeader("/about") != "index, follow" {
		t.Fatal("about should be index, follow")
	}
	if RobotsHeader("/tx/abc") != "noindex, nofollow" {
		t.Fatal("tx should be noindex")
	}
}

func TestRobotsTxt(t *testing.T) {
	txt := RobotsTxt("https://example.com")
	if !strings.Contains(txt, "Disallow: /api/") {
		t.Fatal("robots should disallow api")
	}
	if !strings.Contains(txt, "Sitemap: https://example.com/sitemap.xml") {
		t.Fatal("robots should include sitemap")
	}
	// Explorer pages should not be Disallow'd (so noindex can be read).
	if strings.Contains(txt, "Disallow: /block") || strings.Contains(txt, "Disallow: /tx") {
		t.Fatal("explorer pages should not be disallowed")
	}
}

func TestSitemapOnlyAllowed(t *testing.T) {
	sm := Sitemap("https://example.com", time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	for _, p := range AllowedPaths {
		if !strings.Contains(sm, "https://example.com"+p) {
			t.Fatalf("sitemap missing allowed path %s", p)
		}
	}
	for _, bad := range []string{"/block/", "/tx/", "/address/", "/api/"} {
		if strings.Contains(sm, bad) {
			t.Fatalf("sitemap must not contain %s", bad)
		}
	}
}

func TestVerifiedBot(t *testing.T) {
	v := NewBotVerifier(nil)
	// Inject resolvers: IP 1.2.3.4 reverse-resolves to crawl.googlebot.com and
	// forward-confirms; 5.6.7.8 is not a bot.
	v.SetResolvers(
		func(ip string) ([]string, error) {
			if ip == "1.2.3.4" {
				return []string{"crawl.googlebot.com."}, nil
			}
			return []string{"host.example.net."}, nil
		},
		func(name string) ([]string, error) {
			if name == "crawl.googlebot.com" {
				return []string{"1.2.3.4"}, nil
			}
			return []string{"9.9.9.9"}, nil
		},
	)
	if !v.IsVerifiedBot("1.2.3.4") {
		t.Fatal("googlebot should verify")
	}
	if v.IsVerifiedBot("5.6.7.8") {
		t.Fatal("non-bot should not verify")
	}
	// Forward-confirmation failure: name matches suffix but resolves elsewhere.
	v.SetResolvers(
		func(ip string) ([]string, error) { return []string{"crawl.googlebot.com."}, nil },
		func(name string) ([]string, error) { return []string{"9.9.9.9"}, nil },
	)
	v2 := NewBotVerifier(nil)
	v2.SetResolvers(
		func(ip string) ([]string, error) { return []string{"crawl.googlebot.com."}, nil },
		func(name string) ([]string, error) { return []string{"9.9.9.9"}, nil },
	)
	if v2.IsVerifiedBot("1.2.3.4") {
		t.Fatal("spoofed reverse DNS should not verify without forward confirmation")
	}
}

func TestBotVerifierSlowDNSTimesOut(t *testing.T) {
	v := NewBotVerifier(nil)
	v.lookupTimeout = 50 * time.Millisecond
	v.SetResolvers(
		func(ip string) ([]string, error) {
			time.Sleep(200 * time.Millisecond)
			return []string{"crawl.googlebot.com."}, nil
		},
		func(name string) ([]string, error) { return []string{"1.2.3.4"}, nil },
	)
	start := time.Now()
	if v.IsVerifiedBot("1.2.3.4") {
		t.Fatal("slow DNS should time out to unverified")
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("should time out quickly, took %s", time.Since(start))
	}
}

func TestBotVerifierDedup(t *testing.T) {
	v := NewBotVerifier(nil)
	var calls int32
	var mu sync.Mutex
	v.SetResolvers(
		func(ip string) ([]string, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			time.Sleep(50 * time.Millisecond)
			return []string{"crawl.googlebot.com."}, nil
		},
		func(name string) ([]string, error) { return []string{"1.2.3.4"}, nil },
	)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); v.IsVerifiedBot("1.2.3.4") }()
	}
	wg.Wait()
	mu.Lock()
	c := calls
	mu.Unlock()
	if c != 1 {
		t.Fatalf("concurrent checks should dedup to 1 DNS call, got %d", c)
	}
}

func TestBotVerifierNegativeCache(t *testing.T) {
	v := NewBotVerifier(nil)
	var calls int32
	var mu sync.Mutex
	v.SetResolvers(
		func(ip string) ([]string, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return []string{"host.example.net."}, nil
		},
		func(name string) ([]string, error) { return nil, nil },
	)
	v.IsVerifiedBot("9.9.9.9")
	v.IsVerifiedBot("9.9.9.9") // negative cached
	mu.Lock()
	c := calls
	mu.Unlock()
	if c != 1 {
		t.Fatalf("negative result should be cached, got %d lookups", c)
	}
}
