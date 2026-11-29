package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStripJSONComments(t *testing.T) {
	in := []byte(`{
  // line comment
  "a": "http://x//not-a-comment", /* block */
  "b": 1 // trailing
}`)
	out := stripJSONComments(in)
	want := "{\n  \n  \"a\": \"http://x//not-a-comment\", \n  \"b\": 1 \n}"
	if string(out) != want {
		t.Fatalf("got %q want %q", string(out), want)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	p := filepath.Join("..", "..", "deploy", "config.example.json")
	if _, err := os.Stat(p); err != nil {
		t.Skip("example config not present")
	}
	// The example uses JSONC comments and a placeholder secret.
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("example config failed to load: %v", err)
	}
	if cfg.P2P.MaxPeers != 8 || cfg.P2P.DialRetries != 5 {
		t.Fatalf("unexpected p2p defaults: max=%d retries=%d", cfg.P2P.MaxPeers, cfg.P2P.DialRetries)
	}
}

func TestP2PRequiresVerifyPoW(t *testing.T) {
	cfg := Default()
	cfg.SourceMode = "p2p"
	cfg.P2P.Peers = []string{"127.0.0.1:9981"}
	cfg.Indexer.VerifyPoW = false
	if err := cfg.validate(); err == nil {
		t.Fatal("p2p without verify_pow should be rejected")
	}
	cfg.Indexer.VerifyPoW = true
	if err := cfg.validate(); err != nil {
		t.Fatalf("valid p2p config rejected: %v", err)
	}
}

func TestP2PRequiresPeers(t *testing.T) {
	cfg := Default()
	cfg.SourceMode = "p2p"
	cfg.Indexer.VerifyPoW = true
	cfg.P2P.Peers = nil
	if err := cfg.validate(); err == nil {
		t.Fatal("p2p without peers should be rejected")
	}
}

func TestP2PClamps(t *testing.T) {
	cfg := Default()
	cfg.SourceMode = "p2p"
	cfg.Indexer.VerifyPoW = true
	cfg.P2P.Peers = []string{"x:1"}
	cfg.P2P.MaxPeers = 1000
	cfg.P2P.DialRetries = 1000
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.P2P.MaxPeers != 64 {
		t.Fatalf("max_peers clamp = %d want 64", cfg.P2P.MaxPeers)
	}
	if cfg.P2P.DialRetries != 50 {
		t.Fatalf("dial_retries clamp = %d want 50", cfg.P2P.DialRetries)
	}
}
