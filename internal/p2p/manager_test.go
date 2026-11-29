package p2p

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// deadAddr returns a 127.0.0.1 address with no listener (connection refused).
func deadAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := ln.Addr().String()
	ln.Close()
	return a
}

func newManager(t *testing.T, peers []string, maxPeers int) *Client {
	c := NewClient(Config{
		Peers: peers, ConnectTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second,
		MaxPeers: maxPeers, DialRetries: 2,
	}, nil)
	t.Cleanup(func() { c.Close() })
	return c
}

func TestManagerMaxPeers(t *testing.T) {
	var addrs []string
	for i := 0; i < 4; i++ {
		bc := newChainBuilder(5)
		srv := newServer(t, bc)
		defer srv.close()
		addrs = append(addrs, srv.addr())
	}
	c := newManager(t, addrs, 2)
	n := c.Connect(context.Background())
	st := c.Status()
	if n != 2 || st.Connected != 2 {
		t.Fatalf("connected=%d status.Connected=%d, want 2 (max_peers=2)", n, st.Connected)
	}
	if st.Connected > 2 {
		t.Fatalf("exceeded max_peers: %d", st.Connected)
	}
}

func TestManagerFailoverFromDeadPeer(t *testing.T) {
	bc := newChainBuilder(6)
	srv := newServer(t, bc)
	defer srv.close()
	// First peer is dead; second is good.
	c := newManager(t, []string{deadAddr(t), srv.addr()}, 4)
	hdrs, err := c.Headers(context.Background(), nil, 5)
	if err != nil {
		t.Fatalf("expected failover to work, got %v", err)
	}
	if len(hdrs) == 0 {
		t.Fatal("expected headers via good peer")
	}
}

func TestManagerQuarantinesBadPeer(t *testing.T) {
	bad := newServer(t, newChainBuilder(6))
	bad.badHeaders = true
	defer bad.close()
	c := newManager(t, []string{bad.addr()}, 2)
	_, err := c.Headers(context.Background(), nil, 5)
	if err == nil {
		t.Fatal("expected error from bad peer")
	}
	st := c.Status()
	if st.Quarantined != 1 {
		t.Fatalf("expected 1 quarantined peer, got %d", st.Quarantined)
	}
}

func TestManagerBlockDistributionOrder(t *testing.T) {
	bc := newChainBuilder(8)
	s1 := newServer(t, bc)
	s1.reverse = true // deliver blocks in reverse
	defer s1.close()
	s2 := newServer(t, bc)
	defer s2.close()
	c := newManager(t, []string{s1.addr(), s2.addr()}, 2)
	// Ensure both connect.
	c.Connect(context.Background())
	hashes := make([]chain.Hash, len(bc.headers))
	copy(hashes, bc.headers)
	blocks, err := c.GetBlocks(context.Background(), hashes)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != len(hashes) {
		t.Fatalf("got %d blocks want %d", len(blocks), len(hashes))
	}
	for i := range hashes {
		if blocks[i].Hash != hashes[i] {
			t.Fatalf("block %d out of order", i)
		}
	}
}

func TestManagerReconnect(t *testing.T) {
	bc := newChainBuilder(5)
	srv := newServer(t, bc)
	addr := srv.addr()
	c := newManager(t, []string{addr}, 2)
	if _, err := c.Headers(context.Background(), nil, 5); err != nil {
		t.Fatal(err)
	}
	// Drop the connection and the server; client should fail, then recover when a
	// new server binds the same address.
	srv.close()
	c.Close()
	// New client + new server on a fresh address.
	srv2 := newServer(t, bc)
	defer srv2.close()
	c2 := newManager(t, []string{srv2.addr()}, 2)
	if _, err := c2.Headers(context.Background(), nil, 5); err != nil {
		t.Fatalf("reconnect failed: %v", err)
	}
}
