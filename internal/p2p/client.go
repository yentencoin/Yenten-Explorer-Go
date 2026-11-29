package p2p

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"sort"
	"sync"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	appver "github.com/yentencoin/Yenten-Explorer-Go/internal/version"
)

// MSG flags (protocol.h).
const (
	msgTx    = 1
	msgBlock = 2
)

// maxHeadersPerRequest is the protocol cap for a headers message.
const maxHeadersPerRequest = 2000

// ErrPeerMisbehaving indicates a peer sent data that violates expectations
// (bad magic/checksum/format, broken header chain, bad PoW/nBits/hash/merkle).
// Such a peer is disconnected and quarantined.
var ErrPeerMisbehaving = errors.New("p2p: peer misbehaving")

// ErrNoPeers indicates no healthy peer is currently available.
var ErrNoPeers = errors.New("p2p: no healthy peers available")

// BlockMsg is a downloaded block with its parsed hash.
type BlockMsg struct {
	Hash chain.Hash
	Raw  []byte
}

// Config configures the P2P client / peer pool.
type Config struct {
	Peers          []string
	ConnectTimeout time.Duration
	ReadTimeout    time.Duration
	UserAgent      string
	MaxPeers       int
	StartHeight    int32
	// DialRetries is how many times a single peer is dialed (with exponential
	// backoff) within one connect cycle before it is considered unavailable.
	DialRetries int
}

// peerState is the per-peer connection state. Its mutex serializes request/
// response traffic on this connection so a single net.Conn is never read by two
// goroutines concurrently; different peers proceed in parallel.
type peerState struct {
	addr string

	mu   sync.Mutex
	conn *Peer

	advertisedHeight int32
	connectedAt      time.Time
	lastOK           time.Time
	lastErr          string
	lastErrAt        time.Time
	quarantinedUntil time.Time
	banReason        string
	backoffUntil     time.Time
	dialFails        int
}

func (ps *peerState) healthy(now time.Time) bool {
	return ps.conn != nil && now.After(ps.quarantinedUntil) && now.After(ps.backoffUntil)
}

// Client is a multi-peer P2P client. It maintains up to MaxPeers simultaneous
// connections and provides header/block download with failover. Chain selection
// is NOT done here — the Source validates headers and cumulative work.
type Client struct {
	peers       []string
	logger      *slog.Logger
	connectTO   time.Duration
	readTO      time.Duration
	userAgent   string
	maxPeers    int
	dialRetries int
	startHeight int32

	mu     sync.Mutex
	states map[string]*peerState
	order  []string
	rr     int
	closed bool
}

// NewClient creates a P2P client. It does not connect until used.
func NewClient(cfg Config, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 10 * time.Second
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 30 * time.Second
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = appver.UserAgent
	}
	if cfg.MaxPeers <= 0 {
		cfg.MaxPeers = 8
	}
	if cfg.MaxPeers > 64 {
		cfg.MaxPeers = 64 // hard upper bound to avoid fd exhaustion
	}
	if cfg.DialRetries <= 0 {
		cfg.DialRetries = 1
	}
	// De-duplicate peer addresses while preserving order.
	seen := make(map[string]bool, len(cfg.Peers))
	uniq := make([]string, 0, len(cfg.Peers))
	for _, p := range cfg.Peers {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		uniq = append(uniq, p)
	}
	c := &Client{
		peers:       uniq,
		logger:      logger,
		connectTO:   cfg.ConnectTimeout,
		readTO:      cfg.ReadTimeout,
		userAgent:   cfg.UserAgent,
		maxPeers:    cfg.MaxPeers,
		dialRetries: cfg.DialRetries,
		startHeight: cfg.StartHeight,
		states:      make(map[string]*peerState, len(uniq)),
		order:       uniq,
	}
	for _, p := range uniq {
		c.states[p] = &peerState{addr: p}
	}
	return c
}

// MaxPeers returns the effective connection cap.
func (c *Client) MaxPeers() int { return c.maxPeers }

// Connect dials peers in parallel up to maxPeers concurrent healthy connections.
// It returns the number of peers connected after the attempt.
func (c *Client) Connect(ctx context.Context) int {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0
	}
	now := time.Now()
	var toDial []*peerState
	connected := 0
	for _, addr := range c.order {
		ps := c.states[addr]
		ps.mu.Lock()
		if ps.conn != nil {
			connected++
			ps.mu.Unlock()
			continue
		}
		if now.Before(ps.quarantinedUntil) || now.Before(ps.backoffUntil) {
			ps.mu.Unlock()
			continue
		}
		toDial = append(toDial, ps)
		ps.mu.Unlock()
	}
	c.mu.Unlock()

	slots := c.maxPeers - connected
	if slots <= 0 || len(toDial) == 0 {
		return connected
	}
	if len(toDial) > slots {
		toDial = toDial[:slots]
	}

	var wg sync.WaitGroup
	var addMu sync.Mutex
	for _, ps := range toDial {
		wg.Add(1)
		go func(ps *peerState) {
			defer wg.Done()
			if err := c.dialPeer(ctx, ps); err == nil {
				addMu.Lock()
				connected++
				addMu.Unlock()
			}
		}(ps)
	}
	wg.Wait()
	c.logPoolStatus()
	return connected
}

// dialPeer dials one peer with retries/backoff, performing the handshake.
func (c *Client) dialPeer(ctx context.Context, ps *peerState) error {
	for attempt := 1; attempt <= c.dialRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.logger.Info("p2p: peer connecting", "peer", ps.addr, "attempt", attempt, "of", c.dialRetries)
		p, err := Dial(ps.addr, c.connectTO, c.readTO, c.userAgent, c.startHeight)
		if err == nil {
			ps.mu.Lock()
			ps.conn = p
			ps.advertisedHeight = p.StartHeight()
			ps.connectedAt = time.Now()
			ps.lastOK = time.Now()
			ps.dialFails = 0
			ps.mu.Unlock()
			c.logger.Info("p2p: peer connected", "peer", p.RemoteAddr(), "version", p.Version(), "advertised_height", p.StartHeight())
			return nil
		}
		ps.mu.Lock()
		ps.dialFails++
		ps.lastErr = err.Error()
		ps.lastErrAt = time.Now()
		ps.mu.Unlock()
		if attempt < c.dialRetries {
			d := backoff(attempt)
			c.logger.Warn("p2p: peer retry scheduled", "peer", ps.addr, "attempt", attempt, "delay", d, "err", err)
			if !sleepCtx(ctx, d) {
				return ctx.Err()
			}
		} else {
			c.logger.Warn("p2p: peer dial failed", "peer", ps.addr, "err", err)
		}
	}
	ps.mu.Lock()
	ps.backoffUntil = time.Now().Add(backoff(ps.dialFails + 1))
	ps.mu.Unlock()
	return errors.New("p2p: dial failed after retries")
}

// backoff returns an exponential backoff with jitter and a ceiling.
func backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 6 {
		attempt = 6
	}
	base := time.Duration(1<<uint(attempt-1)) * time.Second
	if base > 30*time.Second {
		base = 30 * time.Second
	}
	// +/- 20% jitter to avoid reconnect storms.
	j := time.Duration(rand.Int63n(int64(base)/5+1)) - base/10
	return base + j
}

// quarantine marks a peer as misbehaving for a period and closes its connection.
func (c *Client) quarantine(ps *peerState, reason string) {
	ps.mu.Lock()
	if ps.conn != nil {
		ps.conn.Close()
		ps.conn = nil
	}
	ps.quarantinedUntil = time.Now().Add(10 * time.Minute)
	ps.banReason = reason
	ps.lastErr = reason
	ps.lastErrAt = time.Now()
	ps.mu.Unlock()
	c.logger.Warn("p2p: peer quarantined", "peer", ps.addr, "reason", reason, "duration", "10m")
}

// markTransient records a transient failure (no ban) and closes the connection.
func (c *Client) markTransient(ps *peerState, reason string) {
	ps.mu.Lock()
	if ps.conn != nil {
		ps.conn.Close()
		ps.conn = nil
	}
	ps.backoffUntil = time.Now().Add(backoff(ps.dialFails + 1))
	ps.lastErr = reason
	ps.lastErrAt = time.Now()
	ps.mu.Unlock()
	c.logger.Warn("p2p: peer disconnected (transient)", "peer", ps.addr, "reason", reason)
}

// healthyPeers returns a snapshot of currently usable peers (round-robin order).
func (c *Client) healthyPeers() []*peerState {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	var out []*peerState
	n := len(c.order)
	for i := 0; i < n; i++ {
		addr := c.order[(c.rr+i)%n]
		ps := c.states[addr]
		ps.mu.Lock()
		ok := ps.healthy(now)
		ps.mu.Unlock()
		if ok {
			out = append(out, ps)
		}
	}
	if len(out) > 0 {
		c.rr = (c.rr + 1) % n
	}
	return out
}

// ensurePeers connects if needed and returns at least one healthy peer.
func (c *Client) ensurePeers(ctx context.Context) ([]*peerState, error) {
	if peers := c.healthyPeers(); len(peers) > 0 {
		return peers, nil
	}
	c.Connect(ctx)
	if peers := c.healthyPeers(); len(peers) > 0 {
		return peers, nil
	}
	return nil, ErrNoPeers
}

// Headers fetches up to count headers after the locator from a healthy peer,
// failing over to another peer on transient errors and quarantining peers that
// send invalid data.
func (c *Client) Headers(ctx context.Context, locator []chain.Hash, count int) ([][]byte, error) {
	if count <= 0 || count > maxHeadersPerRequest {
		count = maxHeadersPerRequest
	}
	peers, err := c.ensurePeers(ctx)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, ps := range peers {
		hdrs, err := c.headersFrom(ctx, ps, locator, count)
		if err == nil {
			return hdrs, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		if errors.Is(err, ErrPeerMisbehaving) {
			c.quarantine(ps, err.Error())
		} else {
			c.markTransient(ps, err.Error())
		}
	}
	return nil, fmt.Errorf("p2p: headers from all peers failed: %w", lastErr)
}

func (c *Client) headersFrom(ctx context.Context, ps *peerState, locator []chain.Hash, count int) ([][]byte, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p := ps.conn
	if p == nil {
		return nil, errors.New("p2p: peer not connected")
	}
	payload := buildGetHeaders(locator)
	if err := p.send("getheaders", payload); err != nil {
		return nil, err
	}
	for {
		msg, err := p.readMessageCtx(ctx)
		if err != nil {
			return nil, err
		}
		switch msg.Command {
		case "headers":
			hdrs, perr := parseHeaders(msg.Payload)
			if perr != nil {
				return nil, fmt.Errorf("%w: headers: %v", ErrPeerMisbehaving, perr)
			}
			if len(hdrs) > count {
				hdrs = hdrs[:count]
			}
			ps.lastOK = time.Now()
			c.logger.Debug("p2p: headers received", "peer", ps.addr, "count", len(hdrs))
			return hdrs, nil
		case "ping":
			p.send("pong", msg.Payload)
		default:
			continue
		}
	}
}

// buildGetHeaders builds a getheaders payload from a block locator.
func buildGetHeaders(locator []chain.Hash) []byte {
	b := make([]byte, 0, 4+9+len(locator)*32+32)
	b = binary.LittleEndian.AppendUint32(b, uint32(ProtocolVersion))
	if len(locator) == 0 {
		b = chain.PutCompactSize(b, 1)
		b = append(b, make([]byte, 32)...)
	} else {
		b = chain.PutCompactSize(b, uint64(len(locator)))
		for _, h := range locator {
			b = append(b, h[:]...)
		}
	}
	b = append(b, make([]byte, 32)...) // stop hash = zero
	return b
}

func parseHeaders(payload []byte) ([][]byte, error) {
	r := &wireReader{b: payload}
	n, err := r.compactSize()
	if err != nil {
		return nil, err
	}
	if n > maxHeadersPerRequest {
		return nil, fmt.Errorf("too many headers: %d", n)
	}
	out := make([][]byte, 0, n)
	for i := uint64(0); i < n; i++ {
		hdr, err := r.bytes(chain.HeaderLen)
		if err != nil {
			return nil, err
		}
		if _, err := r.compactSize(); err != nil {
			return nil, err
		}
		cp := make([]byte, chain.HeaderLen)
		copy(cp, hdr)
		out = append(out, cp)
	}
	return out, nil
}

// GetBlocks downloads the given hashes, distributing them across healthy peers
// for parallelism. Results are returned in the SAME order as `hashes`, exactly
// once each. A peer that misbehaves is quarantined; its slice is retried on
// another peer. Transient failures fail over without banning.
func (c *Client) GetBlocks(ctx context.Context, hashes []chain.Hash) ([]BlockMsg, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	peers, err := c.ensurePeers(ctx)
	if err != nil {
		return nil, err
	}
	// Distribute chunks across up to len(peers) peers.
	nchunks := len(peers)
	if nchunks > 8 {
		nchunks = 8
	}
	if nchunks < 1 {
		nchunks = 1
	}
	chunks := make([][]chain.Hash, nchunks)
	for i, h := range hashes {
		chunks[i%nchunks] = append(chunks[i%nchunks], h)
	}
	received := make(map[chain.Hash][]byte, len(hashes))
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	for ci, chunk := range chunks {
		wg.Add(1)
		go func(ci int, chunk []chain.Hash) {
			defer wg.Done()
			ps := peers[ci%len(peers)]
			got, err := c.blocksFrom(ctx, ps, chunk)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if errors.Is(err, ErrPeerMisbehaving) {
					c.quarantine(ps, err.Error())
				} else {
					c.markTransient(ps, err.Error())
				}
				// Retry this chunk on any other healthy peer.
				got, err = c.retryChunk(ctx, chunk, ps)
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
			}
			mu.Lock()
			for h, raw := range got {
				received[h] = raw
			}
			mu.Unlock()
		}(ci, chunk)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if firstErr != nil && len(received) < len(hashes) {
		return nil, firstErr
	}
	out := make([]BlockMsg, len(hashes))
	for i, h := range hashes {
		raw, ok := received[h]
		if !ok {
			return nil, fmt.Errorf("p2p: missing block %s after distribution", h.String())
		}
		out[i] = BlockMsg{Hash: h, Raw: raw}
	}
	return out, nil
}

// retryChunk fetches a chunk from any healthy peer other than the excluded one.
func (c *Client) retryChunk(ctx context.Context, chunk []chain.Hash, exclude *peerState) (map[chain.Hash][]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		for _, ps := range c.healthyPeers() {
			if ps == exclude {
				continue
			}
			got, err := c.blocksFrom(ctx, ps, chunk)
			if err == nil {
				return got, nil
			}
			lastErr = err
			if errors.Is(err, ErrPeerMisbehaving) {
				c.quarantine(ps, err.Error())
			} else {
				c.markTransient(ps, err.Error())
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if _, err := c.ensurePeers(ctx); err != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = ErrNoPeers
	}
	return nil, lastErr
}

// blocksFrom requests a set of block hashes from one peer and returns them keyed
// by hash. Reads honor ctx; the peer's mutex serializes the exchange.
func (c *Client) blocksFrom(ctx context.Context, ps *peerState, hashes []chain.Hash) (map[chain.Hash][]byte, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p := ps.conn
	if p == nil {
		return nil, errors.New("p2p: peer not connected")
	}
	b := make([]byte, 0, 9+len(hashes)*36)
	b = chain.PutCompactSize(b, uint64(len(hashes)))
	for _, h := range hashes {
		b = binary.LittleEndian.AppendUint32(b, msgBlock)
		b = append(b, h[:]...)
	}
	if err := p.send("getdata", b); err != nil {
		return nil, err
	}
	want := make(map[chain.Hash]bool, len(hashes))
	for _, h := range hashes {
		want[h] = true
	}
	received := make(map[chain.Hash][]byte, len(hashes))
	for len(received) < len(hashes) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		msg, err := p.readMessageCtx(ctx)
		if err != nil {
			return nil, err
		}
		switch msg.Command {
		case "block":
			blk, _, perr := chain.ParseBlock(msg.Payload)
			if perr != nil {
				return nil, fmt.Errorf("%w: malformed block: %v", ErrPeerMisbehaving, perr)
			}
			h := blk.Header.Hash
			if !want[h] {
				return nil, fmt.Errorf("%w: unrequested block %s", ErrPeerMisbehaving, h.String())
			}
			if _, dup := received[h]; dup {
				continue
			}
			raw := make([]byte, len(msg.Payload))
			copy(raw, msg.Payload)
			received[h] = raw
		case "ping":
			p.send("pong", msg.Payload)
		case "notfound":
			return nil, fmt.Errorf("%w: peer reported notfound", ErrPeerMisbehaving)
		default:
			continue
		}
	}
	ps.lastOK = time.Now()
	return received, nil
}

// PoolStatus returns a snapshot for diagnostics/logging.
type PoolStatus struct {
	Connected   int
	Healthy     int
	Total       int
	Quarantined int
	Peers       []PeerStatus
}

type PeerStatus struct {
	Addr             string
	Connected        bool
	AdvertisedHeight int32
	Quarantined      bool
	BanReason        string
	LastError        string
}

// Status returns the current pool status.
func (c *Client) Status() PoolStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	st := PoolStatus{Total: len(c.order)}
	for _, addr := range c.order {
		ps := c.states[addr]
		ps.mu.Lock()
		ps2 := PeerStatus{
			Addr:             ps.addr,
			Connected:        ps.conn != nil,
			AdvertisedHeight: ps.advertisedHeight,
			Quarantined:      now.Before(ps.quarantinedUntil),
			BanReason:        ps.banReason,
			LastError:        ps.lastErr,
		}
		healthy := ps.healthy(now)
		ps.mu.Unlock()
		if ps2.Connected {
			st.Connected++
		}
		if ps2.Quarantined {
			st.Quarantined++
		}
		if healthy {
			st.Healthy++
		}
		st.Peers = append(st.Peers, ps2)
	}
	sort.Slice(st.Peers, func(i, j int) bool { return st.Peers[i].Addr < st.Peers[j].Addr })
	return st
}

func (c *Client) logPoolStatus() {
	st := c.Status()
	c.logger.Info("p2p: peer pool status", "connected", st.Connected, "healthy", st.Healthy, "total", st.Total, "quarantined", st.Quarantined)
}

// Close closes all connections.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	states := make([]*peerState, 0, len(c.states))
	for _, ps := range c.states {
		states = append(states, ps)
	}
	c.mu.Unlock()
	for _, ps := range states {
		ps.mu.Lock()
		if ps.conn != nil {
			ps.conn.Close()
			ps.conn = nil
		}
		ps.mu.Unlock()
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
