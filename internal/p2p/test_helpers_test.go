package p2p

import (
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/indexer"
)

// chainBuilder builds a synthetic header chain (post-fork => SHA256d identity).
// bits[i] is used for block i; if bits is empty a very easy target is used.
type chainBuilder struct {
	headers []chain.Hash
	raws    [][]byte
}

func newChainBuilder(n int) *chainBuilder {
	return newChainBuilderBits(n, nil)
}

// newChainBuilderBits builds n headers, optionally using bits[i] for each block.
func newChainBuilderBits(n int, bits []uint32) *chainBuilder {
	bc := &chainBuilder{}
	prev := chain.Hash{}
	for i := 0; i < n; i++ {
		hdr := make([]byte, 80)
		binary.LittleEndian.PutUint32(hdr[0:], 2)
		copy(hdr[4:], prev[:])
		for j := 36; j < 68; j++ {
			hdr[j] = byte(i + 1)
		}
		binary.LittleEndian.PutUint32(hdr[68:], uint32(1700000000+i*120))
		b := uint32(0x207fffff)
		if i < len(bits) && bits[i] != 0 {
			b = bits[i]
		}
		binary.LittleEndian.PutUint32(hdr[72:], b)
		binary.LittleEndian.PutUint32(hdr[76:], uint32(i))
		h, _ := chain.BlockHash(hdr)
		bc.headers = append(bc.headers, h)
		bc.raws = append(bc.raws, hdr)
		prev = h
	}
	return bc
}

// forkAt builds an alternative chain from a shared prefix: it reuses
// base.headers[:forkHeight] and appends `extra` new headers on top, with a
// distinct nonce salt so hashes differ from the original branch.
func forkAt(base *chainBuilder, forkHeight, extra int) *chainBuilder {
	bc := &chainBuilder{}
	// Copy prefix [0..forkHeight) verbatim.
	for i := 0; i < forkHeight; i++ {
		bc.headers = append(bc.headers, base.headers[i])
		bc.raws = append(bc.raws, base.raws[i])
	}
	prev := base.headers[forkHeight-1]
	for i := 0; i < extra; i++ {
		hdr := make([]byte, 80)
		binary.LittleEndian.PutUint32(hdr[0:], 2)
		copy(hdr[4:], prev[:])
		for j := 36; j < 68; j++ {
			hdr[j] = byte(0xF0 + i)
		}
		binary.LittleEndian.PutUint32(hdr[68:], uint32(1700000000+(forkHeight+i)*120))
		binary.LittleEndian.PutUint32(hdr[72:], 0x207fffff)
		binary.LittleEndian.PutUint32(hdr[76:], uint32(0x8000+i)) // distinct nonce
		h, _ := chain.BlockHash(hdr)
		bc.headers = append(bc.headers, h)
		bc.raws = append(bc.raws, hdr)
		prev = h
	}
	return bc
}

// fakeLocal implements LocalChain, mirroring an indexer that has applied blocks.
type fakeLocal struct {
	mu      sync.Mutex
	headers map[int64]indexer.LocalChainHeader
	tip     int64
}

func newFakeLocal() *fakeLocal {
	return &fakeLocal{headers: map[int64]indexer.LocalChainHeader{}, tip: -1}
}

func (f *fakeLocal) LocalHeaderAt(h int64) (indexer.LocalChainHeader, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.headers[h]
	return e, ok
}
func (f *fakeLocal) LocalTip() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tip
}

// apply sets the fake local chain from a builder up to (and including) height.
func (f *fakeLocal) apply(bc *chainBuilder, height int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for h := int64(0); h <= height; h++ {
		raw := bc.raws[h]
		hh, _ := chain.BlockHash(raw)
		var prev chain.Hash
		copy(prev[:], raw[4:36])
		f.headers[h] = indexer.LocalChainHeader{
			Height: h, Hash: hh, Prev: prev,
			Time: int64(uint32(raw[68]) | uint32(raw[69])<<8 | uint32(raw[70])<<16 | uint32(raw[71])<<24),
			Bits: uint32(raw[72]) | uint32(raw[73])<<8 | uint32(raw[74])<<16 | uint32(raw[75])<<24,
		}
	}
	f.tip = height
}

// reorgTo drops heights above height from the fake local chain.
func (f *fakeLocal) reorgTo(height int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for h := range f.headers {
		if h > height {
			delete(f.headers, h)
		}
	}
	f.tip = height
}

// fakeServer serves getheaders/getdata from a chainBuilder.
type fakeServer struct {
	t          *testing.T
	bc         *chainBuilder
	ln         net.Listener
	mu         sync.Mutex
	reverse    bool
	dupIdx     int
	omitIdx    int
	silent     bool
	badHeaders bool
	maxHeaders int
}

func newServer(t *testing.T, bc *chainBuilder) *fakeServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{t: t, bc: bc, ln: ln, dupIdx: -1, omitIdx: -1, maxHeaders: 2000}
	go s.serve()
	return s
}

func (s *fakeServer) addr() string { return s.ln.Addr().String() }
func (s *fakeServer) close()       { s.ln.Close() }

func (s *fakeServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *fakeServer) handle(conn net.Conn) {
	defer conn.Close()
	p := &Peer{conn: conn, readTimeout: 5 * time.Second}
	if _, err := p.readMessage(); err != nil {
		return
	}
	p.send("version", buildVersionPayload(70016, "/fake/", int32(len(s.bc.headers))))
	p.send("verack", nil)
	if _, err := p.readMessage(); err != nil { // verack
		return
	}
	for {
		msg, err := p.readMessage()
		if err != nil {
			return
		}
		s.mu.Lock()
		silent := s.silent
		s.mu.Unlock()
		if silent {
			continue
		}
		switch msg.Command {
		case "getheaders":
			s.handleGetHeaders(p, msg.Payload)
		case "getdata":
			s.handleGetData(p, msg.Payload)
		}
	}
}

func (s *fakeServer) handleGetHeaders(p *Peer, payload []byte) {
	s.mu.Lock()
	bad := s.badHeaders
	s.mu.Unlock()
	if bad {
		// Claim a huge number of headers -> parseHeaders rejects (>2000).
		b := chain.PutCompactSize(nil, 3000)
		p.send("headers", b)
		return
	}
	r := &wireReader{b: payload}
	r.u32()
	n, _ := r.compactSize()
	var locHashes []chain.Hash
	for i := uint64(0); i < n; i++ {
		b, _ := r.bytes(32)
		var h chain.Hash
		copy(h[:], b)
		locHashes = append(locHashes, h)
	}
	start := -1
	for _, lh := range locHashes {
		for i, hh := range s.bc.headers {
			if hh == lh {
				start = i
				break
			}
		}
		if start >= 0 {
			break
		}
	}
	from := start + 1
	if start < 0 {
		from = 0
	}
	var out [][]byte
	mh := s.maxHeaders
	if mh <= 0 {
		mh = 2000
	}
	for i := from; i < len(s.bc.headers) && len(out) < mh; i++ {
		out = append(out, s.bc.raws[i])
	}
	b := chain.PutCompactSize(nil, uint64(len(out)))
	for _, h := range out {
		b = append(b, h...)
		b = append(b, 0)
	}
	p.send("headers", b)
}

func (s *fakeServer) handleGetData(p *Peer, payload []byte) {
	r := &wireReader{b: payload}
	n, _ := r.compactSize()
	type req struct {
		typ  uint32
		hash chain.Hash
	}
	var reqs []req
	for i := uint64(0); i < n; i++ {
		typ, _ := r.u32()
		hb, _ := r.bytes(32)
		var h chain.Hash
		copy(h[:], hb)
		reqs = append(reqs, req{typ, h})
	}
	send := func(h chain.Hash) {
		for i, hh := range s.bc.headers {
			if hh == h {
				if s.omitIdx == i {
					return
				}
				blk := buildFullBlock(s.bc.raws[i])
				p.send("block", blk)
				if s.dupIdx == i {
					p.send("block", blk)
				}
				return
			}
		}
	}
	order := reqs
	if s.reverse {
		order = make([]req, len(reqs))
		for i := range reqs {
			order[i] = reqs[len(reqs)-1-i]
		}
	}
	for _, rq := range order {
		send(rq.hash)
	}
}

func buildFullBlock(hdr []byte) []byte {
	tx := make([]byte, 0, 10)
	tx = binary.LittleEndian.AppendUint32(tx, 1)
	tx = append(tx, 0x00, 0x00)
	tx = binary.LittleEndian.AppendUint32(tx, 0)
	b := make([]byte, len(hdr))
	copy(b, hdr)
	b = chain.PutCompactSize(b, 1)
	b = append(b, tx...)
	return b
}

func newSourceForTest(t *testing.T, srv *fakeServer, local LocalChain) *Source {
	client := NewClient(Config{Peers: []string{srv.addr()}, ConnectTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second, MaxPeers: 4, DialRetries: 2}, nil)
	src := NewSource(client, local, nil)
	src.verifyPoW = false // synthetic headers are not mined
	t.Cleanup(func() { client.Close() })
	return src
}

// forkAtBits is like forkAt but uses `bits` for the new branch blocks.
func forkAtBits(base *chainBuilder, forkHeight, extra int, bits uint32) *chainBuilder {
	bc := &chainBuilder{}
	for i := 0; i < forkHeight; i++ {
		bc.headers = append(bc.headers, base.headers[i])
		bc.raws = append(bc.raws, base.raws[i])
	}
	prev := base.headers[forkHeight-1]
	for i := 0; i < extra; i++ {
		hdr := make([]byte, 80)
		binary.LittleEndian.PutUint32(hdr[0:], 2)
		copy(hdr[4:], prev[:])
		for j := 36; j < 68; j++ {
			hdr[j] = byte(0xE0 + i)
		}
		binary.LittleEndian.PutUint32(hdr[68:], uint32(1700000000+(forkHeight+i)*120))
		binary.LittleEndian.PutUint32(hdr[72:], bits)
		binary.LittleEndian.PutUint32(hdr[76:], uint32(0x4000+i))
		h, _ := chain.BlockHash(hdr)
		bc.headers = append(bc.headers, h)
		bc.raws = append(bc.raws, hdr)
		prev = h
	}
	return bc
}

func indexerLocal(h int64, bits uint32, tm int64) indexer.LocalChainHeader {
	return indexer.LocalChainHeader{Height: h, Time: tm, Bits: bits}
}
