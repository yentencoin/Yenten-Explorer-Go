package p2p

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/consensus"
)

// TestSourceContinuationMultiPacket verifies sync continues across packets from
// the real local tip (simulated by fakeLocal advancing after each packet).
func TestSourceContinuationMultiPacket(t *testing.T) {
	bc := newChainBuilder(12)
	srv := newServer(t, bc)
	defer srv.close()
	local := newFakeLocal()
	src := newSourceForTest(t, srv, local)
	ctx := context.Background()

	all := map[int64]chain.Hash{}
	from := int64(-1)
	for i := 0; i < 12; i++ {
		blocks, err := src.NextBlocks(ctx, from, 5)
		if err != nil {
			t.Fatalf("packet %d: %v", i, err)
		}
		if len(blocks) == 0 {
			break
		}
		for _, b := range blocks {
			if b.Hash != bc.headers[b.Height] {
				t.Fatalf("height %d wrong hash", b.Height)
			}
			all[b.Height] = b.Hash
		}
		last := blocks[len(blocks)-1].Height
		local.apply(bc, last) // simulate indexer applying blocks
		from = last
		if from >= int64(len(bc.headers))-1 {
			break
		}
	}
	if len(all) != len(bc.headers) {
		t.Fatalf("got %d heights want %d", len(all), len(bc.headers))
	}
}

// TestSourceForkDepths verifies fork detection at depths 1, 10 and 100: a
// heavier fork yields a ForkError with the correct ancestor, and after the
// indexer rolls back to the ancestor the branch applies.
func TestSourceForkDepths(t *testing.T) {
	for _, depth := range []int64{1, 10, 100} {
		t.Run(forkName(depth), func(t *testing.T) {
			total := int(depth) + 20
			base := newChainBuilder(total)
			tip := depth + 19 // local tip
			local := newFakeLocal()
			local.apply(base, tip)
			// Fork shares heights [0..forkHeight) and adds enough to be heavier.
			forkHeight := int(tip - depth + 1)
			fork := forkAt(base, forkHeight, int(depth)+5)
			srv := newServer(t, fork)
			defer srv.close()
			src := newSourceForTest(t, srv, local)
			src.SetMaxReorgDepth(1000)

			_, err := src.NextBlocks(context.Background(), tip, 2000)
			var fe *ForkError
			if !errors.As(err, &fe) {
				t.Fatalf("expected ForkError, got %v", err)
			}
			wantAncestor := int64(forkHeight - 1)
			if fe.Ancestor != wantAncestor {
				t.Fatalf("ancestor=%d want %d", fe.Ancestor, wantAncestor)
			}
			// Simulate indexer reorg to ancestor, then continue on the fork.
			local.reorgTo(fe.Ancestor)
			// Point the source at the fork chain for subsequent fetches.
			srv.mu.Lock()
			srv.bc = fork
			srv.mu.Unlock()
			blocks, err := src.NextBlocks(context.Background(), fe.Ancestor, 200)
			if err != nil {
				t.Fatalf("after reorg: %v", err)
			}
			if len(blocks) == 0 {
				t.Fatal("expected fork blocks after reorg")
			}
			if blocks[0].Height != fe.Ancestor+1 {
				t.Fatalf("first height=%d want %d", blocks[0].Height, fe.Ancestor+1)
			}
			if blocks[0].Hash != fork.headers[blocks[0].Height] {
				t.Fatal("wrong fork block hash")
			}
		})
	}
}

func forkName(d int64) string {
	switch d {
	case 1:
		return "depth1"
	case 10:
		return "depth10"
	case 100:
		return "depth100"
	}
	return "depthN"
}

// TestSourceForkNotHeavier verifies a shorter/lighter fork is ignored (no reorg).
func TestSourceForkNotHeavier(t *testing.T) {
	base := newChainBuilder(30)
	local := newFakeLocal()
	local.apply(base, 19)
	fork := forkAt(base, 10, 3) // tip at height 12 < 19, fewer blocks -> less work
	srv := newServer(t, fork)
	defer srv.close()
	src := newSourceForTest(t, srv, local)
	blocks, err := src.NextBlocks(context.Background(), 19, 2000)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if blocks != nil {
		t.Fatalf("expected ignore (nil), got %d blocks", len(blocks))
	}
}

// TestSourceForkShorterButHeavier verifies a shorter but heavier fork triggers a
// reorg (chainwork, not height, decides).
func TestSourceForkShorterButHeavier(t *testing.T) {
	base := newChainBuilder(30) // easy bits 0x207fffff
	local := newFakeLocal()
	local.apply(base, 19)
	// Fork shares 0..9, adds 3 blocks with MUCH harder bits -> heavier work.
	fork := forkAtBits(base, 10, 3, 0x1d00ffff)
	srv := newServer(t, fork)
	defer srv.close()
	src := newSourceForTest(t, srv, local)
	src.SetMaxReorgDepth(1000)
	_, err := src.NextBlocks(context.Background(), 19, 2000)
	var fe *ForkError
	if !errors.As(err, &fe) {
		t.Fatalf("expected ForkError for heavier shorter fork, got %v", err)
	}
	if fe.Ancestor != 9 {
		t.Fatalf("ancestor=%d want 9", fe.Ancestor)
	}
}

// TestSourceBrokenHeaderChain verifies a broken prev link inside a batch is
// rejected as misbehavior and leaves the cache unchanged (transactional).
func TestSourceBrokenHeaderChain(t *testing.T) {
	base := newChainBuilder(20)
	local := newFakeLocal()
	local.apply(base, 9)
	bad := forkAt(base, 10, 5)
	// Corrupt the 3rd new header's prev so the chain breaks mid-batch.
	idx := 12
	bad.raws[idx][4] ^= 0xff
	h, _ := chain.BlockHash(bad.raws[idx])
	bad.headers[idx] = h
	srv := newServer(t, bad)
	defer srv.close()
	src := newSourceForTest(t, srv, local)
	_, err := src.NextBlocks(context.Background(), 9, 50)
	if !errors.Is(err, ErrPeerMisbehaving) {
		t.Fatalf("expected ErrPeerMisbehaving, got %v", err)
	}
	// Transactional cache: nothing committed.
	src.mu.Lock()
	n := len(src.headers)
	src.mu.Unlock()
	if n != 0 {
		t.Fatalf("cache should be empty after failed batch, has %d", n)
	}
}

// TestSourceBadPoW verifies a header whose PoW does not satisfy the target is
// rejected (verifyPoW=true).
func TestSourceBadPoW(t *testing.T) {
	base := newChainBuilder(20)
	local := newFakeLocal()
	local.apply(base, 9)
	// New block at height 10 with a hard target but nonce 0 (almost surely fails).
	hdr := make([]byte, 80)
	binary.LittleEndian.PutUint32(hdr[0:], 2)
	copy(hdr[4:], base.headers[9][:])
	for j := 36; j < 68; j++ {
		hdr[j] = 0xAB
	}
	binary.LittleEndian.PutUint32(hdr[68:], 1700000000+10*120)
	binary.LittleEndian.PutUint32(hdr[72:], 0x1e3fffff) // hard
	binary.LittleEndian.PutUint32(hdr[76:], 0)
	bad := &chainBuilder{raws: append([][]byte{}, base.raws[:10]...)}
	bad.raws = append(bad.raws, hdr)
	for _, r := range bad.raws {
		h, _ := chain.BlockHash(r)
		bad.headers = append(bad.headers, h)
	}
	srv := newServer(t, bad)
	defer srv.close()
	client := NewClient(Config{Peers: []string{srv.addr()}, ConnectTimeout: 2e9, ReadTimeout: 2e9, MaxPeers: 4}, nil)
	defer client.Close()
	src := NewSource(client, local, nil) // verifyPoW=true
	_, err := src.NextBlocks(context.Background(), 9, 5)
	if !errors.Is(err, ErrPeerMisbehaving) {
		t.Fatalf("expected PoW rejection, got %v", err)
	}
}

// TestCheckNBitsDGW verifies the DGW difficulty schedule is enforced exactly
// (no mining needed — checkNBits validates bits against crafted ancestors).
func TestCheckNBitsDGW(t *testing.T) {
	local := newFakeLocal()
	// Craft 20 ancestors with varying bits and 120s spacing (post-fork times).
	for h := int64(0); h < 20; h++ {
		var b uint32 = 0x1e3fffff
		if h%3 == 0 {
			b = 0x1e00ffff
		}
		local.headers[h] = indexerLocal(h, b, 1700000000+h*120)
	}
	local.tip = 19
	src := &Source{verifyPoW: true, local: local}
	pending := map[int64]*headerEntry{}
	// Expected difficulty for height 20 from ancestors 19..7.
	past := make([]consensus.Header, 0, 13)
	for hh := int64(19); hh >= 0 && len(past) < 13; hh-- {
		lh, _ := local.LocalHeaderAt(hh)
		past = append(past, consensus.Header{Height: hh, Time: lh.Time, Bits: lh.Bits})
	}
	want := consensus.NextWorkRequired(past)
	if err := src.checkNBits(20, want, pending); err != nil {
		t.Fatalf("correct DGW bits rejected: %v", err)
	}
	if err := src.checkNBits(20, want^0x1, pending); err == nil {
		t.Fatal("wrong DGW bits should be rejected")
	}
}

// TestValidateCompactTarget covers malformed compact targets.
func TestValidateCompactTarget(t *testing.T) {
	good := []uint32{0x1e3fffff, 0x1d00ffff}
	for _, b := range good {
		if err := consensus.ValidateCompactTarget(b); err != nil {
			t.Fatalf("valid %08x rejected: %v", b, err)
		}
	}
	bad := []uint32{0x1e800000 /* negative */, 0x1e000000 /* zero mantissa */, 0xff7fffff /* overflow exp */, 0x207fffff /* target above powLimit */}
	for _, b := range bad {
		if err := consensus.ValidateCompactTarget(b); err == nil {
			t.Fatalf("invalid %08x accepted", b)
		}
	}
}

// TestCheckNBitsEarly verifies the early-epoch rule compares against powLimit
// compact exactly (no silent pass).
func TestCheckNBitsEarly(t *testing.T) {
	src := &Source{verifyPoW: true}
	pending := map[int64]*headerEntry{}
	if err := src.checkNBits(1, consensus.PowLimitCompact(), pending); err != nil {
		t.Fatalf("early correct bits rejected: %v", err)
	}
	if err := src.checkNBits(1, 0x207fffff, pending); err == nil {
		t.Fatal("early wrong bits should be rejected")
	}
	if consensus.PowLimitCompact() != 0x1e3fffff {
		t.Fatalf("powLimit compact = %08x want 1e3fffff", consensus.PowLimitCompact())
	}
}
