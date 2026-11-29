// Package config loads all runtime configuration from a JSON config file and
// environment variables. Environment variables override file values. No secrets
// are logged.
package config

import (
	"encoding/json"
	"fmt"
	appver "github.com/yentencoin/Yenten-Explorer-Go/internal/version"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the full application configuration.
type Config struct {
	// DataDir holds Pebble and (optionally) the extracted blocks.
	DataDir string `json:"data_dir"`

	// SourceMode is "archive", "p2p" or "rpc".
	SourceMode string `json:"source_mode"`

	// BlocksDir is the directory containing blk*.dat (and blocks/index) for
	// archive mode. If empty, DataDir/blocks is used.
	BlocksDir string `json:"blocks_dir"`

	// BootstrapArchive is the path to the official .7z archive. When set and the
	// blocks are not yet extracted, the bootstrap command extracts it.
	BootstrapArchive string `json:"bootstrap_archive"`

	Pebble PebbleConfig `json:"pebble"`

	P2P  P2PConfig  `json:"p2p"`
	RPC  RPCConfig  `json:"rpc"`
	HTTP HTTPConfig `json:"http"`

	Indexer IndexerConfig `json:"indexer"`

	LogLevel string `json:"log_level"`

	// TrustedProxies is the list of CIDRs whose X-Forwarded-For is trusted
	// (e.g. Cloudflare ranges). Empty means never trust XFF.
	TrustedProxies []string `json:"trusted_proxies"`
}

// PebbleConfig controls the embedded database.
type PebbleConfig struct {
	CacheBytes    int64  `json:"cache_bytes"`
	MemTableBytes uint64 `json:"memtable_bytes"`
	MaxOpenFiles  int    `json:"max_open_files"`
}

// P2PConfig controls the embedded P2P client.
type P2PConfig struct {
	// Peers are host:port seeds. Yenten mainnet port is 9981.
	Peers []string `json:"peers"`
	// MaxPeers bounds simultaneous outbound connections.
	MaxPeers int `json:"max_peers"`
	// ConnectTimeout bounds dialing a peer.
	ConnectTimeout Duration `json:"connect_timeout"`
	// ReadTimeout bounds reads from a peer.
	ReadTimeout Duration `json:"read_timeout"`
	// DialRetries is the per-peer reconnect backoff multiplier attempts.
	DialRetries int `json:"dial_retries"`
	// UserAgent is sent in the version message.
	UserAgent string `json:"user_agent"`
	// EnableLive starts a live sync goroutine at boot.
	EnableLive bool `json:"enable_live"`
}

// RPCConfig is the optional Yenten Core RPC source/verifier.
type RPCConfig struct {
	URL      string `json:"url"`
	User     string `json:"user"`
	Password string `json:"password"`
	// CookieFile, if set, is read for user:password (overrides User/Password).
	CookieFile string   `json:"cookie_file"`
	Timeout    Duration `json:"timeout"`
}

// HTTPConfig controls the web server.
type HTTPConfig struct {
	BindAddr       string   `json:"bind_addr"`
	TLSCertFile    string   `json:"tls_cert_file"`
	TLSKeyFile     string   `json:"tls_key_file"`
	ReadTimeout    Duration `json:"read_timeout"`
	WriteTimeout   Duration `json:"write_timeout"`
	IdleTimeout    Duration `json:"idle_timeout"`
	HeaderTimeout  Duration `json:"header_timeout"`
	MaxHeaderBytes int      `json:"max_header_bytes"`
	MaxBodyBytes   int64    `json:"max_body_bytes"`
	MaxConns       int      `json:"max_conns"`

	// Rate limiting.
	RatePerSecond float64 `json:"rate_per_second"`
	Burst         int     `json:"burst"`
	// Elevated quota after solving CAPTCHA.
	ElevatedRate  float64 `json:"elevated_rate"`
	ElevatedBurst int     `json:"elevated_burst"`
	// Global concurrency cap and expensive-op semaphore.
	MaxInFlight    int `json:"max_in_flight"`
	ExpensiveSlots int `json:"expensive_slots"`

	// Response cache.
	CacheTTL      Duration `json:"cache_ttl"`
	CacheMaxSize  int      `json:"cache_max_size"`
	CacheMaxBytes int64    `json:"cache_max_bytes"`

	// CAPTCHA.
	CaptchaEnabled   bool     `json:"captcha_enabled"`
	CaptchaTTL       Duration `json:"captcha_ttl"`
	CaptchaMaxTries  int      `json:"captcha_max_tries"`
	CaptchaSecret    string   `json:"captcha_secret"`
	CaptchaCookieTTL Duration `json:"captcha_cookie_ttl"`
	// Escalation threshold: requests within window before challenge.
	EscalateAfter  int      `json:"escalate_after"`
	EscalateWindow Duration `json:"escalate_window"`

	// Max page size for paginated endpoints.
	MaxPageSize    int      `json:"max_page_size"`
	RequestTimeout Duration `json:"request_timeout"`
}

// IndexerConfig controls indexing behaviour.
type IndexerConfig struct {
	// BatchSize is the number of blocks applied per Pebble batch during bulk import.
	BatchSize int `json:"batch_size"`
	// Workers is the number of parallel blk parse workers.
	Workers int `json:"workers"`
	// ReorgDepthGuard aborts rollback if a reorg is deeper than this.
	ReorgDepthGuard int `json:"reorg_depth_guard"`
	// UndoWindow is how many recent blocks keep undo data (reorg rollback). Older
	// undo is pruned to bound database size. Must be >= ReorgDepthGuard.
	UndoWindow int `json:"undo_window"`
	// VerifyPoW enables full proof-of-work verification (expensive with Yespower).
	VerifyPoW bool `json:"verify_pow"`
}

// Default returns a configuration with safe defaults.
func Default() *Config {
	return &Config{
		DataDir:    "./data",
		SourceMode: "archive",
		Pebble: PebbleConfig{
			CacheBytes:    256 << 20,
			MemTableBytes: 64 << 20,
			MaxOpenFiles:  512,
		},
		P2P: P2PConfig{
			MaxPeers:       8,
			ConnectTimeout: Duration(10 * time.Second),
			ReadTimeout:    Duration(30 * time.Second),
			DialRetries:    5,
			UserAgent:      appver.UserAgent,
		},
		RPC: RPCConfig{Timeout: Duration(15 * time.Second)},
		HTTP: HTTPConfig{
			BindAddr:         "127.0.0.1:8080",
			ReadTimeout:      Duration(15 * time.Second),
			WriteTimeout:     Duration(30 * time.Second),
			IdleTimeout:      Duration(120 * time.Second),
			HeaderTimeout:    Duration(10 * time.Second),
			MaxHeaderBytes:   1 << 16,
			MaxBodyBytes:     1 << 20,
			MaxConns:         512,
			RatePerSecond:    5,
			Burst:            20,
			ElevatedRate:     20,
			ElevatedBurst:    60,
			MaxInFlight:      256,
			ExpensiveSlots:   16,
			CacheTTL:         Duration(30 * time.Second),
			CacheMaxSize:     4096,
			CacheMaxBytes:    64 << 20,
			CaptchaEnabled:   true,
			CaptchaTTL:       Duration(2 * time.Minute),
			CaptchaMaxTries:  3,
			CaptchaCookieTTL: Duration(30 * time.Minute),
			EscalateAfter:    30,
			EscalateWindow:   Duration(time.Minute),
			MaxPageSize:      100,
			RequestTimeout:   Duration(10 * time.Second),
		},
		Indexer: IndexerConfig{
			BatchSize:       1000,
			Workers:         4,
			ReorgDepthGuard: 100,
			UndoWindow:      5000,
			VerifyPoW:       false,
		},
		LogLevel: "info",
	}
}

// Load reads config from path (JSON, optional) then applies environment
// overrides (YENTEN_EXPLORER_*).
func Load(path string) (*Config, error) {
	cfg := Default()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("config: read %s: %w", path, err)
		}
		if err := json.Unmarshal(stripJSONComments(b), cfg); err != nil {
			return nil, fmt.Errorf("config: parse %s: %w", path, err)
		}
	}
	if err := cfg.applyEnv(); err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) applyEnv() error {
	setStr := func(env string, dst *string) {
		if v, ok := os.LookupEnv(env); ok {
			*dst = v
		}
	}
	setInt := func(env string, dst *int) error {
		if v, ok := os.LookupEnv(env); ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("config: %s: %w", env, err)
			}
			*dst = n
		}
		return nil
	}
	setInt64 := func(env string, dst *int64) error {
		if v, ok := os.LookupEnv(env); ok {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return fmt.Errorf("config: %s: %w", env, err)
			}
			*dst = n
		}
		return nil
	}
	setBool := func(env string, dst *bool) error {
		if v, ok := os.LookupEnv(env); ok {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("config: %s: %w", env, err)
			}
			*dst = b
		}
		return nil
	}
	setDur := func(env string, dst *Duration) error {
		if v, ok := os.LookupEnv(env); ok {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("config: %s: %w", env, err)
			}
			*dst = Duration(d)
		}
		return nil
	}

	setStr("YENTEN_EXPLORER_DATA_DIR", &c.DataDir)
	setStr("YENTEN_EXPLORER_SOURCE_MODE", &c.SourceMode)
	setStr("YENTEN_EXPLORER_BLOCKS_DIR", &c.BlocksDir)
	setStr("YENTEN_EXPLORER_BOOTSTRAP_ARCHIVE", &c.BootstrapArchive)
	setStr("YENTEN_EXPLORER_LOG_LEVEL", &c.LogLevel)
	setStr("YENTEN_EXPLORER_HTTP_BIND", &c.HTTP.BindAddr)
	setStr("YENTEN_EXPLORER_HTTP_TLS_CERT", &c.HTTP.TLSCertFile)
	setStr("YENTEN_EXPLORER_HTTP_TLS_KEY", &c.HTTP.TLSKeyFile)
	setStr("YENTEN_EXPLORER_RPC_URL", &c.RPC.URL)
	setStr("YENTEN_EXPLORER_RPC_USER", &c.RPC.User)
	setStr("YENTEN_EXPLORER_RPC_PASSWORD", &c.RPC.Password)
	setStr("YENTEN_EXPLORER_RPC_COOKIEFILE", &c.RPC.CookieFile)
	setStr("YENTEN_EXPLORER_CAPTCHA_SECRET", &c.HTTP.CaptchaSecret)
	if v, ok := os.LookupEnv("YENTEN_EXPLORER_P2P_PEERS"); ok {
		c.P2P.Peers = splitTrim(v)
	}
	if v, ok := os.LookupEnv("YENTEN_EXPLORER_TRUSTED_PROXIES"); ok {
		c.TrustedProxies = splitTrim(v)
	}

	for _, e := range []struct {
		env string
		fn  func() error
	}{
		{"YENTEN_EXPLORER_HTTP_RATE", func() error { return setFloat("YENTEN_EXPLORER_HTTP_RATE", &c.HTTP.RatePerSecond) }},
	} {
		if err := e.fn(); err != nil {
			return err
		}
	}

	if err := setInt("YENTEN_EXPLORER_HTTP_BURST", &c.HTTP.Burst); err != nil {
		return err
	}
	if err := setInt("YENTEN_EXPLORER_HTTP_MAX_INFLIGHT", &c.HTTP.MaxInFlight); err != nil {
		return err
	}
	if err := setInt("YENTEN_EXPLORER_P2P_MAXPEERS", &c.P2P.MaxPeers); err != nil {
		return err
	}
	if err := setBool("YENTEN_EXPLORER_P2P_ENABLE_LIVE", &c.P2P.EnableLive); err != nil {
		return err
	}
	if err := setBool("YENTEN_EXPLORER_VERIFY_POW", &c.Indexer.VerifyPoW); err != nil {
		return err
	}
	if err := setInt64("YENTEN_EXPLORER_PEBBLE_CACHE", &c.Pebble.CacheBytes); err != nil {
		return err
	}
	if err := setInt("YENTEN_EXPLORER_INDEXER_BATCH", &c.Indexer.BatchSize); err != nil {
		return err
	}
	if err := setInt("YENTEN_EXPLORER_INDEXER_WORKERS", &c.Indexer.Workers); err != nil {
		return err
	}
	if err := setDur("YENTEN_EXPLORER_HTTP_REQUEST_TIMEOUT", &c.HTTP.RequestTimeout); err != nil {
		return err
	}
	if err := setDur("YENTEN_EXPLORER_HTTP_CACHE_TTL", &c.HTTP.CacheTTL); err != nil {
		return err
	}
	return nil
}

func setFloat(env string, dst *float64) error {
	if v, ok := os.LookupEnv(env); ok {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fmt.Errorf("config: %s: %w", env, err)
		}
		*dst = f
	}
	return nil
}

func splitTrim(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (c *Config) validate() error {
	switch c.SourceMode {
	case "archive", "p2p", "rpc":
	default:
		return fmt.Errorf("config: invalid source_mode %q (want archive|p2p|rpc)", c.SourceMode)
	}
	if c.DataDir == "" {
		return fmt.Errorf("config: data_dir is required")
	}
	if c.BlocksDir == "" {
		c.BlocksDir = c.DataDir + "/blocks"
	}
	if c.Pebble.CacheBytes <= 0 {
		c.Pebble.CacheBytes = 256 << 20
	}
	if c.Pebble.MemTableBytes == 0 {
		c.Pebble.MemTableBytes = 64 << 20
	}
	if c.HTTP.MaxPageSize <= 0 {
		c.HTTP.MaxPageSize = 100
	}
	if c.HTTP.MaxInFlight <= 0 {
		c.HTTP.MaxInFlight = 256
	}
	if c.HTTP.ExpensiveSlots <= 0 {
		c.HTTP.ExpensiveSlots = 16
	}
	// Normalize and validate P2P pool settings.
	if c.P2P.MaxPeers <= 0 {
		c.P2P.MaxPeers = 8
	}
	if c.P2P.MaxPeers > 64 {
		c.P2P.MaxPeers = 64
	}
	if c.P2P.DialRetries <= 0 {
		c.P2P.DialRetries = 1
	}
	if c.P2P.DialRetries > 50 {
		c.P2P.DialRetries = 50
	}
	if c.SourceMode == "p2p" && len(c.P2P.Peers) == 0 {
		return fmt.Errorf("config: source_mode=p2p requires at least one p2p.peers entry")
	}

	// P2P is an experimental source that must not be trusted without full
	// proof-of-work and difficulty-schedule validation. Refuse to run P2P with
	// PoW verification disabled (the default is false for archive mode, where
	// blocks come from the official signed snapshot).
	if c.SourceMode == "p2p" && !c.Indexer.VerifyPoW {
		return fmt.Errorf("config: source_mode=p2p requires indexer.verify_pow=true (P2P blocks are untrusted)")
	}
	// Undo window must cover the reorg depth guard; otherwise a permitted reorg
	// could lack undo data. Normalise by raising the window to the guard.
	if c.Indexer.ReorgDepthGuard <= 0 {
		c.Indexer.ReorgDepthGuard = 100
	}
	if c.Indexer.UndoWindow <= 0 {
		c.Indexer.UndoWindow = 5000
	}
	if c.Indexer.UndoWindow < c.Indexer.ReorgDepthGuard {
		return fmt.Errorf("config: indexer.undo_window (%d) must be >= indexer.reorg_depth_guard (%d)",
			c.Indexer.UndoWindow, c.Indexer.ReorgDepthGuard)
	}
	if c.HTTP.CaptchaSecret == "" {
		// Generate a deterministic-but-random secret for this process if not set.
		// In production, set YENTEN_EXPLORER_CAPTCHA_SECRET so cookies survive restart.
		c.HTTP.CaptchaSecret = randomSecret()
	}
	// Bind defaults to localhost.
	if c.HTTP.BindAddr == "" {
		c.HTTP.BindAddr = "127.0.0.1:8080"
	}
	return nil
}

// PebblePath returns the Pebble directory.
func (c *Config) PebblePath() string { return c.DataDir + "/pebble" }

// stripJSONComments removes // line comments and /* */ block comments from a
// JSON document so the example config can carry explanatory comments. Comment
// markers inside string literals are preserved. Newlines are kept so line
// numbers in parse errors remain meaningful.
func stripJSONComments(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inString := false
	escaped := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inString {
			out = append(out, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
			out = append(out, c)
		case '/':
			if i+1 < len(b) && b[i+1] == '/' {
				// line comment: skip to end of line, keep the newline
				for i < len(b) && b[i] != '\n' {
					i++
				}
				if i < len(b) {
					out = append(out, b[i])
				}
			} else if i+1 < len(b) && b[i+1] == '*' {
				// block comment: skip to */
				i += 2
				for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
					if b[i] == '\n' {
						out = append(out, '\n')
					}
					i++
				}
				i++ // skip the '/'
			} else {
				out = append(out, c)
			}
		default:
			out = append(out, c)
		}
	}
	return out
}
