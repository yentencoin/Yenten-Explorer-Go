package p2p

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"sort"
	"sync"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/consensus"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/indexer"
)

// ForkError signals that the peer is on a *heavier* alternative branch that
// forks from the local chain at Ancestor. The indexer must roll back to Ancestor
// (subject to ReorgDepthGuard / undo window) and then call NextBlocks again; the
// new branch is then applied from Ancestor. No index/UTXO state is changed until
// the indexer performs the reorg.
type ForkError struct {
	Ancestor       int64
	PeerTipHeight  int64
	PeerTip        chain.Hash
	LocalTipHeight int64
}

// ForkAncestor returns the common-ancestor height (implements indexer.ForkSignal).
func (e *ForkError) ForkAncestor() int64 { return e.Ancestor }

func (e *ForkError) Error() string {
	return fmt.Sprintf("p2p: heavier fork detected (ancestor=%d peer_tip=%d local_tip=%d)", e.Ancestor, e.PeerTipHeight, e.LocalTipHeight)
}

// LocalChain provides read access to the already-indexed chain so the P2P source
// can build block locators from the REAL local tip and validate difficulty across
// the genesis boundary.
type LocalChain interface {
	LocalHeaderAt(height int64) (indexer.LocalChainHeader, bool)
	LocalTip() int64
}

// headerEntry is a validated header we learned from a peer (possibly on an
// alternative branch).
type headerEntry struct {
	Hash   chain.Hash
	Prev   chain.Hash
	Height int64
	Time   int64
	Bits   uint32
}

// Source adapts the multi-peer Client to the indexer.Source interface. It tracks
// validated peer headers (including alternative branches), detects forks at the
// header level, compares cumulative work, and only commits cache state after a
// full batch validates (transactional).
type Source struct {
	client *Client
	logger *slog.Logger
	local  LocalChain

	mu      sync.Mutex
	headers map[chain.Hash]*headerEntry // validated peer headers (all branches)

	// verifyPoW enables PoW + difficulty + timestamp validation.
	verifyPoW bool
	// maxReorgDepth bounds how deep a fork we will consider/accept. Deeper forks
	// are ignored (and would be refused by the indexer anyway).
	maxReorgDepth int64
}

// NewSource creates a P2P-backed indexer Source. local may be nil.
func NewSource(client *Client, local LocalChain, logger *slog.Logger) *Source {
	if logger == nil {
		logger = slog.Default()
	}
	return &Source{
		client:        client,
		logger:        logger,
		local:         local,
		headers:       make(map[chain.Hash]*headerEntry),
		verifyPoW:     true,
		maxReorgDepth: 100,
	}
}

// SetMaxReorgDepth sets the maximum fork depth the source will consider.
func (s *Source) SetMaxReorgDepth(d int64) {
	if d > 0 {
		s.maxReorgDepth = d
	}
}

func (s *Source) localTip() int64 {
	if s.local != nil {
		return s.local.LocalTip()
	}
	return -1
}

func (s *Source) localHashAt(height int64) (chain.Hash, bool) {
	if s.local == nil || height < 0 {
		return chain.Hash{}, false
	}
	if lh, ok := s.local.LocalHeaderAt(height); ok {
		return lh.Hash, true
	}
	return chain.Hash{}, false
}

// TipHeight returns the best height we know (local index tip, else peer hint).
func (s *Source) TipHeight(ctx context.Context) (int64, error) {
	if h := s.localTip(); h >= 0 {
		return h, nil
	}
	st := s.client.Status()
	var max int32 = -1
	for _, p := range st.Peers {
		if p.Connected && p.AdvertisedHeight > max {
			max = p.AdvertisedHeight
		}
	}
	if max >= 0 {
		return int64(max), nil
	}
	return -1, ErrNoPeers
}

// buildLocator builds a Bitcoin-style locator from the local chain tip.
func (s *Source) buildLocator() []chain.Hash {
	tip := s.localTip()
	if tip < 0 {
		return nil
	}
	var loc []chain.Hash
	step := int64(1)
	add := 0
	for h := tip; h >= 0; {
		if hh, ok := s.localHashAt(h); ok {
			loc = append(loc, hh)
			add++
			if add >= 10 {
				step *= 2
			}
		}
		h -= step
	}
	if g, ok := s.localHashAt(0); ok {
		if len(loc) == 0 || loc[len(loc)-1] != g {
			loc = append(loc, g)
		}
	}
	return loc
}

// ancestorHeader returns bits/time for a height, consulting the pending batch
// (heights above the anchor) first, then the indexed local chain.
func (s *Source) ancestorHeader(height int64, pending map[int64]*headerEntry) (bits uint32, tm int64, ok bool) {
	if height < 0 {
		return 0, 0, false
	}
	if e, ok := pending[height]; ok {
		return e.Bits, e.Time, true
	}
	if s.local != nil {
		if lh, ok := s.local.LocalHeaderAt(height); ok {
			return lh.Bits, lh.Time, true
		}
	}
	return 0, 0, false
}

// NextBlocks fetches the next blocks after `from`. If the peer is on a heavier
// alternative branch it returns a *ForkError (without touching any index state);
// otherwise it returns blocks in height order. All validation happens on a
// pending batch that is committed to the cache only after the whole batch passes.
func (s *Source) NextBlocks(ctx context.Context, from int64, max int) ([]indexer.BlockData, error) {
	if max <= 0 {
		max = maxHeadersPerRequest
	}
	if max > maxHeadersPerRequest {
		max = maxHeadersPerRequest
	}
	locator := s.buildLocator()
	hdrs, err := s.client.Headers(ctx, locator, max)
	if err != nil {
		return nil, err
	}
	if len(hdrs) == 0 {
		return nil, nil // no new headers from peer
	}

	// Parse the raw headers.
	parsed := make([]rawHeader, len(hdrs))
	for i, raw := range hdrs {
		if len(raw) != chain.HeaderLen {
			return nil, fmt.Errorf("%w: bad header length", ErrPeerMisbehaving)
		}
		h, herr := chain.BlockHash(raw)
		if herr != nil {
			return nil, herr
		}
		var prev chain.Hash
		copy(prev[:], raw[4:36])
		parsed[i] = rawHeader{hash: h, prev: prev, bits: readU32LE(raw[72:]), time: int64(readU32LE(raw[68:])), raw: raw}
	}

	// Determine the anchor: the height of parsed[0].prev in our local chain.
	anchor, isGenesisAnchor, aerr := s.findAnchor(parsed[0].prev, from)
	if aerr != nil {
		return nil, aerr
	}
	// The locator may not include every height, so the peer can resume at a block
	// we already have. Skip leading headers that match our local chain so the
	// effective anchor is the last *common* block and parsed[0] is the first
	// genuinely divergent (or new) header.
	if !isGenesisAnchor {
		skip := 0
		for skip < len(parsed) {
			hh, ok := s.localHashAt(anchor + 1 + int64(skip))
			if !ok || hh != parsed[skip].hash {
				break
			}
			skip++
		}
		if skip == len(parsed) {
			return nil, nil // peer has nothing beyond what we already have
		}
		anchor += int64(skip)
		parsed = parsed[skip:]
	}

	genesisHash := chain.MustHash(indexer.GenesisHashMain)
	anchorForCompare := anchor
	valStart := 0
	fetchStart := 0
	heights := make([]int64, len(parsed))
	if isGenesisAnchor {
		if s.verifyPoW && parsed[0].hash != genesisHash {
			return nil, fmt.Errorf("%w: first header is not the Yenten genesis", ErrPeerMisbehaving)
		}
		if from >= 0 {
			// Peer starts at genesis while we already have history: it shares no
			// anchor with us (different/stale chain). Ignore, don't ban.
			s.logger.Warn("p2p: peer returned genesis while local has history; ignoring")
			return nil, nil
		}
		// Bootstrap from an empty index: parsed[0] is genesis (height 0).
		if s.verifyPoW {
			powHash, perr := chain.PoWHash(parsed[0].raw)
			if perr != nil || !powOK(powHash, parsed[0].bits) {
				return nil, fmt.Errorf("%w: invalid genesis PoW", ErrPeerMisbehaving)
			}
		}
		g := &headerEntry{Hash: parsed[0].hash, Prev: parsed[0].prev, Height: 0, Time: parsed[0].time, Bits: parsed[0].bits}
		pendingGenesis := g
		_ = pendingGenesis
		anchorForCompare = -1 // equals from (-1) for the continuation check
		valStart = 1
		fetchStart = 0 // include genesis in the fetched blocks
		heights[0] = 0
	}
	heightOf := func(i int) int64 {
		if isGenesisAnchor {
			return int64(i)
		}
		return anchor + int64(i) + 1
	}

	// Validate forward, building a transactional pending batch.
	pending := make(map[int64]*headerEntry, len(parsed))
	if isGenesisAnchor {
		pending[0] = &headerEntry{Hash: parsed[0].hash, Prev: parsed[0].prev, Height: 0, Time: parsed[0].time, Bits: parsed[0].bits}
	}
	for i := valStart; i < len(parsed); i++ {
		rh := parsed[i]
		height := heightOf(i)
		heights[i] = height
		// Connectivity: each header must extend the previous one in the batch.
		// For the first header its prev was matched to the anchor by findAnchor
		// (or to genesis for a genesis-anchored batch).
		if i > 0 && rh.prev != parsed[i-1].hash {
			return nil, fmt.Errorf("%w: header chain broken at height %d", ErrPeerMisbehaving, height)
		}
		if s.verifyPoW {
			if err := consensus.ValidateCompactTarget(rh.bits); err != nil {
				return nil, fmt.Errorf("%w: %v at height %d", ErrPeerMisbehaving, err, height)
			}
			powHash, perr := chain.PoWHash(rh.raw)
			if perr != nil || !powOK(powHash, rh.bits) {
				return nil, fmt.Errorf("%w: invalid PoW at height %d (%s)", ErrPeerMisbehaving, height, rh.hash.String())
			}
			if verr := s.checkNBits(height, rh.bits, pending); verr != nil {
				return nil, verr
			}
			if verr := s.checkTime(height, rh.time, pending); verr != nil {
				return nil, verr
			}
		}
		pending[height] = &headerEntry{Hash: rh.hash, Prev: rh.prev, Height: height, Time: rh.time, Bits: rh.bits}
	}

	// The batch validated fully. Decide: continuation vs fork.
	if anchorForCompare == from {
		// Continuation (or bootstrap): commit and fetch blocks.
		s.commit(pending)
		return s.fetchBlocks(ctx, parsed, heights, fetchStart)
	}

	// Alternative branch. Compare cumulative work over the divergence.
	peerWork := new(big.Int)
	for h := anchor + 1; ; h++ {
		e, ok := pending[h]
		if !ok {
			break
		}
		peerWork.Add(peerWork, consensus.BlockProof(e.Bits))
	}
	depth := from - anchor
	if depth > s.maxReorgDepth {
		s.logger.Warn("p2p: ignoring fork deeper than max reorg depth", "ancestor", anchor, "local_tip", from, "max", s.maxReorgDepth)
		return nil, nil
	}
	localWork := new(big.Int)
	for h := anchor + 1; h <= from; h++ {
		if lh, ok := s.local.LocalHeaderAt(h); ok {
			localWork.Add(localWork, consensus.BlockProof(lh.Bits))
		}
	}
	peerTipHeight := anchor + int64(len(parsed))
	s.logger.Info("p2p: chain fork detected", "ancestor", anchor, "local_tip", from, "peer_tip", peerTipHeight, "peer_heavier", peerWork.Cmp(localWork) > 0)
	if peerWork.Cmp(localWork) <= 0 {
		s.logger.Info("p2p: chainwork comparison: peer branch not heavier, ignoring")
		return nil, nil
	}
	s.logger.Info("p2p: chainwork comparison: peer branch heavier, signalling reorg", "ancestor", anchor)
	// Do NOT commit or apply; the branch is re-fetched after the indexer rolls
	// back to the ancestor.
	var peerTip chain.Hash
	if len(parsed) > 0 {
		peerTip = parsed[len(parsed)-1].hash
	}
	return nil, &ForkError{Ancestor: anchor, PeerTipHeight: peerTipHeight, PeerTip: peerTip, LocalTipHeight: from}
}

// rawHeader is a parsed peer header.
type rawHeader struct {
	hash chain.Hash
	prev chain.Hash
	bits uint32
	time int64
	raw  []byte
}

// fetchBlocks downloads the blocks for parsed[startIdx:] and returns them in
// height order using the precomputed heights.
func (s *Source) fetchBlocks(ctx context.Context, parsed []rawHeader, heights []int64, startIdx int) ([]indexer.BlockData, error) {
	hashes := make([]chain.Hash, 0, len(parsed)-startIdx)
	hlist := make([]int64, 0, len(parsed)-startIdx)
	for i := startIdx; i < len(parsed); i++ {
		hashes = append(hashes, parsed[i].hash)
		hlist = append(hlist, heights[i])
	}
	blocks, err := s.client.GetBlocks(ctx, hashes)
	if err != nil {
		return nil, err
	}
	out := make([]indexer.BlockData, len(blocks))
	for i := range blocks {
		out[i] = indexer.BlockData{Height: hlist[i], Raw: blocks[i].Raw, Hash: blocks[i].Hash}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Height < out[j].Height })
	return out, nil
}

// commit publishes the validated pending headers into the cache.
func (s *Source) commit(pending map[int64]*headerEntry) {
	s.mu.Lock()
	for _, e := range pending {
		s.headers[e.Hash] = e
	}
	s.mu.Unlock()
}

// findAnchor finds the local height of prev. If prev is the zero hash, it
// indicates a genesis-anchored batch (isGenesis=true). Returns an error if prev
// is unknown (peer on an unrelated chain).
func (s *Source) findAnchor(prev chain.Hash, from int64) (anchor int64, isGenesis bool, err error) {
	if prev.IsZero() {
		return -1, true, nil
	}
	// Check the local chain from `from` downward, bounded by maxReorgDepth+some.
	limit := from - s.maxReorgDepth - 16
	if limit < 0 {
		limit = 0
	}
	for h := from; h >= limit; h-- {
		if hh, ok := s.localHashAt(h); ok && hh == prev {
			return h, false, nil
		}
	}
	// Also check our cached peer headers (e.g. continuing a previously seen
	// branch that is above the local tip).
	s.mu.Lock()
	if e, ok := s.headers[prev]; ok {
		h := e.Height
		s.mu.Unlock()
		return h, false, nil
	}
	s.mu.Unlock()
	return -1, false, fmt.Errorf("%w: cannot anchor peer headers (unknown prev %s)", ErrPeerMisbehaving, prev.String())
}

// checkNBits verifies nBits against Yenten's difficulty schedule for `height`,
// walking ancestors from the pending batch and the local chain. Early heights
// (<=13) must equal the powLimit compact (0x1e3fffff); later heights use DGW.
func (s *Source) checkNBits(height int64, bits uint32, pending map[int64]*headerEntry) error {
	// Build past = [H-1, H-2, ..., H-13] (parent first). For early heights the
	// DGW legacy branch returns powLimit compact, but we still compare exactly.
	past := make([]consensus.Header, 0, 13)
	for hh := height - 1; hh >= 0 && len(past) < 13; hh-- {
		b, tm, ok := s.ancestorHeader(hh, pending)
		if !ok {
			break
		}
		past = append(past, consensus.Header{Height: hh, Time: tm, Bits: b})
	}
	if height-1 <= 12 {
		// Early epoch: expected difficulty is the powLimit compact form.
		want := consensus.PowLimitCompact()
		if bits != want {
			return fmt.Errorf("%w: unexpected early difficulty at height %d: got %08x want %08x", ErrPeerMisbehaving, height, bits, want)
		}
		return nil
	}
	if len(past) < 13 {
		return fmt.Errorf("%w: insufficient ancestor headers for difficulty check at %d (have %d)", ErrPeerMisbehaving, height, len(past))
	}
	want := consensus.NextWorkRequired(past)
	if want != bits {
		return fmt.Errorf("%w: unexpected difficulty at height %d: got %08x want %08x", ErrPeerMisbehaving, height, bits, want)
	}
	return nil
}

// checkTime enforces the median-time-past rule (block time strictly greater than
// the median of the previous 11 ancestors).
func (s *Source) checkTime(height int64, tm int64, pending map[int64]*headerEntry) error {
	var times []int64
	for hh := height - 1; hh >= 0 && len(times) < 11; hh-- {
		_, t, ok := s.ancestorHeader(hh, pending)
		if !ok {
			break
		}
		times = append(times, t)
	}
	if len(times) == 0 {
		return nil
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	median := times[len(times)/2]
	if tm <= median {
		return fmt.Errorf("%w: block time %d not after median-time-past %d at height %d", ErrPeerMisbehaving, tm, median, height)
	}
	return nil
}

// powOK reports whether the PoW hash satisfies the (already validated) target.
func powOK(powHash chain.Hash, bits uint32) bool {
	ok, err := consensus.CheckProofOfWork(powHash, bits)
	return err == nil && ok
}

// CommonAncestor finds the highest height at which the local chain and the peer
// agree, using the peer's response to our locator. Used as a fallback when a
// block-level DisconnectError occurs.
func (s *Source) CommonAncestor(ctx context.Context, localTip int64, localHashAt func(int64) (chain.Hash, bool)) (int64, error) {
	locator := s.buildLocator()
	hdrs, err := s.client.Headers(ctx, locator, 1)
	if err != nil {
		return -1, err
	}
	if len(hdrs) == 0 {
		return localTip, nil
	}
	var prev chain.Hash
	copy(prev[:], hdrs[0][4:36])
	if prev.IsZero() {
		return 0, nil
	}
	for h := localTip; h >= 0; h-- {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		if lh, ok := localHashAt(h); ok && lh == prev {
			return h, nil
		}
	}
	return -1, fmt.Errorf("p2p: no common ancestor with peer")
}

// Close closes the underlying client.
func (s *Source) Close() error { return s.client.Close() }

func readU32LE(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

var _ = errors.Is
