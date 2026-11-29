// Package rpc implements an optional Yenten Core JSON-RPC client used as an
// alternative block source and as a cross-check/verification tool. It is never
// exposed through the public HTTP API.
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/indexer"
)

// Client is a minimal Yenten Core RPC client.
type Client struct {
	url    string
	user   string
	pass   string
	http   *http.Client
	mu     sync.Mutex
	nextID int64
}

// Config configures the RPC client.
type Config struct {
	URL        string
	User       string
	Password   string
	CookieFile string
	Timeout    time.Duration
}

// New creates an RPC client, reading the cookie file if provided.
func New(cfg Config) (*Client, error) {
	if cfg.URL == "" {
		return nil, fmt.Errorf("rpc: URL required")
	}
	user, pass := cfg.User, cfg.Password
	if cfg.CookieFile != "" {
		b, err := os.ReadFile(cfg.CookieFile)
		if err != nil {
			return nil, fmt.Errorf("rpc: read cookie: %w", err)
		}
		parts := strings.SplitN(strings.TrimSpace(string(b)), ":", 2)
		if len(parts) == 2 {
			user, pass = parts[0], parts[1]
		}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &Client{
		url:  cfg.URL,
		user: user,
		pass: pass,
		http: &http.Client{Timeout: cfg.Timeout},
	}, nil
}

func (c *Client) call(ctx context.Context, method string, params interface{}, out interface{}) error {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	reqBody := map[string]interface{}{
		"jsonrpc": "1.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(c.user, c.pass)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("rpc: unauthorized")
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(respBody, &r); err != nil {
		return fmt.Errorf("rpc: decode response: %w", err)
	}
	if r.Error != nil {
		return fmt.Errorf("rpc: %s: error %d: %s", method, r.Error.Code, r.Error.Message)
	}
	if out != nil {
		if err := json.Unmarshal(r.Result, out); err != nil {
			return fmt.Errorf("rpc: decode %s result: %w", method, err)
		}
	}
	return nil
}

// BlockchainInfo holds the subset of getblockchaininfo we need.
type BlockchainInfo struct {
	Chain                string  `json:"chain"`
	Blocks               int64   `json:"blocks"`
	BestBlockHash        string  `json:"bestblockhash"`
	Pruned               bool    `json:"pruned"`
	VerificationProgress float64 `json:"verificationprogress"`
}

// GetBlockchainInfo calls getblockchaininfo.
func (c *Client) GetBlockchainInfo(ctx context.Context) (*BlockchainInfo, error) {
	var info BlockchainInfo
	if err := c.call(ctx, "getblockchaininfo", []interface{}{}, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// GetBestBlockHash calls getbestblockhash.
func (c *Client) GetBestBlockHash(ctx context.Context) (chain.Hash, error) {
	var s string
	if err := c.call(ctx, "getbestblockhash", []interface{}{}, &s); err != nil {
		return chain.Hash{}, err
	}
	return chain.FromDisplayHex(s)
}

// GetBlockHash calls getblockhash.
func (c *Client) GetBlockHash(ctx context.Context, height int64) (chain.Hash, error) {
	var s string
	if err := c.call(ctx, "getblockhash", []interface{}{height}, &s); err != nil {
		return chain.Hash{}, err
	}
	return chain.FromDisplayHex(s)
}

// GetBlockRaw calls getblock with verbosity 0 to obtain raw hex.
func (c *Client) GetBlockRaw(ctx context.Context, hash chain.Hash) ([]byte, error) {
	var hexStr string
	if err := c.call(ctx, "getblock", []interface{}{hash.String(), 0}, &hexStr); err != nil {
		return nil, err
	}
	return decodeHex(hexStr)
}

// Source adapts the RPC client to indexer.Source.
type Source struct {
	client *Client
}

// NewSource creates an RPC-backed indexer Source.
func NewSource(c *Client) *Source { return &Source{client: c} }

// TipHeight returns the node's current block height.
func (s *Source) TipHeight(ctx context.Context) (int64, error) {
	info, err := s.client.GetBlockchainInfo(ctx)
	if err != nil {
		return -1, err
	}
	return info.Blocks, nil
}

// NextBlocks returns blocks after from by resolving each height to a hash then
// fetching the raw block. This is intentionally simple (RPC is the optional,
// slower path) and bounded by max.
func (s *Source) NextBlocks(ctx context.Context, from int64, max int) ([]indexer.BlockData, error) {
	info, err := s.client.GetBlockchainInfo(ctx)
	if err != nil {
		return nil, err
	}
	if info.Pruned {
		return nil, fmt.Errorf("rpc: node is pruning; cannot use as full block source")
	}
	tip := info.Blocks
	if from >= tip {
		return nil, nil
	}
	end := from + int64(max)
	if end > tip {
		end = tip
	}
	out := make([]indexer.BlockData, 0, end-from)
	for h := from + 1; h <= end; h++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		hash, err := s.client.GetBlockHash(ctx, h)
		if err != nil {
			return out, err
		}
		raw, err := s.client.GetBlockRaw(ctx, hash)
		if err != nil {
			return out, err
		}
		out = append(out, indexer.BlockData{Height: h, Raw: raw, Hash: hash})
	}
	return out, nil
}

// CommonAncestor walks down from localTip comparing the local chain hash at each
// height (via localHashAt) against the remote getblockhash(height), returning the
// highest height at which they agree. This is the fork point for a reorg. It
// bounds the walk to a reasonable depth to avoid unbounded RPC calls.
func (s *Source) CommonAncestor(ctx context.Context, localTip int64, localHashAt func(int64) (chain.Hash, bool)) (int64, error) {
	info, err := s.client.GetBlockchainInfo(ctx)
	if err != nil {
		return -1, err
	}
	remoteTip := info.Blocks
	maxHeight := localTip
	if remoteTip < maxHeight {
		maxHeight = remoteTip
	}
	const maxScan = 100_000
	scanned := 0
	for h := maxHeight; h >= 0; h-- {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		scanned++
		if scanned > maxScan {
			return -1, fmt.Errorf("rpc: common ancestor not found within %d blocks", maxScan)
		}
		localHash, ok := localHashAt(h)
		if !ok {
			continue // local header gap (shouldn't happen); skip
		}
		remoteHash, err := s.client.GetBlockHash(ctx, h)
		if err != nil {
			return -1, fmt.Errorf("rpc: getblockhash(%d): %w", h, err)
		}
		if remoteHash == localHash {
			return h, nil
		}
	}
	return -1, fmt.Errorf("rpc: no common ancestor with remote node")
}

// Close is a no-op.
func (s *Source) Close() error { return nil }

func decodeHex(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if len(s)%2 != 0 {
		return nil, fmt.Errorf("rpc: odd hex length")
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		hi, err := unhex(s[2*i])
		if err != nil {
			return nil, err
		}
		lo, err := unhex(s[2*i+1])
		if err != nil {
			return nil, err
		}
		out[i] = hi<<4 | lo
	}
	return out, nil
}

func unhex(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, fmt.Errorf("rpc: invalid hex char %q", c)
}
