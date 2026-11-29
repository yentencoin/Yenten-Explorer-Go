package p2p

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// fakePeer is a minimal in-process peer that speaks the Yenten wire protocol.
type fakePeer struct {
	t    *testing.T
	conn net.Conn
}

func newFakePeerPair(t *testing.T) (client net.Conn, peer *fakePeer) {
	t.Helper()
	c1, c2 := net.Pipe()
	return c1, &fakePeer{t: t, conn: c2}
}

func (fp *fakePeer) writeMsg(command string, payload []byte) error {
	var buf bytes.Buffer
	hdr := make([]byte, headerSize)
	copy(hdr[0:4], Magic[:])
	copy(hdr[4:16], command)
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(len(payload)))
	sum := sha256.Sum256(payload)
	sum2 := sha256.Sum256(sum[:])
	copy(hdr[20:24], sum2[:4])
	buf.Write(hdr)
	buf.Write(payload)
	_, err := fp.conn.Write(buf.Bytes())
	return err
}

func (fp *fakePeer) readMsg() (*Message, error) {
	hdr := make([]byte, headerSize)
	if _, err := readFull(fp.conn, hdr); err != nil {
		return nil, err
	}
	cmd := string(bytes.TrimRight(hdr[4:16], "\x00"))
	size := binary.LittleEndian.Uint32(hdr[16:20])
	payload := make([]byte, size)
	if size > 0 {
		if _, err := readFull(fp.conn, payload); err != nil {
			return nil, err
		}
	}
	return &Message{Command: cmd, Payload: payload}, nil
}

func readFull(c net.Conn, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		m, err := c.Read(b[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func buildVersionPayload(ver int32, userAgent string, height int32) []byte {
	b := make([]byte, 0, 128)
	b = binary.LittleEndian.AppendUint32(b, uint32(ver))
	b = binary.LittleEndian.AppendUint64(b, 1)
	b = binary.LittleEndian.AppendUint64(b, uint64(time.Now().Unix()))
	b = append(b, make([]byte, 8+16)...)
	b = append(b, 0, 0)
	b = append(b, make([]byte, 8+16)...)
	b = append(b, 0, 0)
	b = append(b, make([]byte, 8)...)
	b = chain.PutCompactSize(b, uint64(len(userAgent)))
	b = append(b, userAgent...)
	b = binary.LittleEndian.AppendUint32(b, uint32(height))
	b = append(b, 0)
	return b
}

func TestHandshake(t *testing.T) {
	clientConn, fp := newFakePeerPair(t)
	peer := &Peer{conn: clientConn, readTimeout: 2 * time.Second}

	go func() {
		// Expect client's version, reply with ours, wait for client's verack,
		// then send verack. net.Pipe is synchronous, so interleave carefully.
		msg, err := fp.readMsg()
		if err != nil || msg.Command != "version" {
			t.Errorf("expected version, got %v %v", msg, err)
			return
		}
		fp.writeMsg("version", buildVersionPayload(70016, "/FakePeer:1.0/", 12345))
		msg, _ = fp.readMsg()
		if msg == nil || msg.Command != "verack" {
			t.Errorf("expected verack, got %v", msg)
			return
		}
		fp.writeMsg("verack", nil)
	}()

	if err := peer.handshake("/TestClient:1.0/", 0); err != nil {
		t.Fatalf("handshake failed: %v", err)
	}
	if peer.Version() != 70016 {
		t.Fatalf("version = %d", peer.Version())
	}
	if peer.StartHeight() != 12345 {
		t.Fatalf("startHeight = %d", peer.StartHeight())
	}
}

func buildHeadersPayload(headers [][]byte) []byte {
	b := make([]byte, 0, 64)
	b = chain.PutCompactSize(b, uint64(len(headers)))
	for _, h := range headers {
		b = append(b, h...)
		b = append(b, 0) // tx count 0
	}
	return b
}

func TestParseHeaders(t *testing.T) {
	h1 := make([]byte, 80)
	h1[0] = 2
	h2 := make([]byte, 80)
	h2[0] = 2
	h2[4] = 1
	payload := buildHeadersPayload([][]byte{h1, h2})
	hdrs, err := parseHeaders(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(hdrs) != 2 {
		t.Fatalf("got %d headers", len(hdrs))
	}
}

func TestParseHeadersTooMany(t *testing.T) {
	// Claim 5000 headers.
	b := chain.PutCompactSize(nil, 5000)
	b = append(b, make([]byte, 81*10)...)
	if _, err := parseHeaders(b); err == nil {
		t.Fatal("expected error for too many headers")
	}
}

func TestReadMessageBadChecksum(t *testing.T) {
	clientConn, fp := newFakePeerPair(t)
	peer := &Peer{conn: clientConn, readTimeout: 2 * time.Second}
	go func() {
		hdr := make([]byte, headerSize)
		copy(hdr[0:4], Magic[:])
		copy(hdr[4:16], "verack")
		binary.LittleEndian.PutUint32(hdr[16:20], 0)
		// Intentionally bad checksum.
		copy(hdr[20:24], []byte{0xde, 0xad, 0xbe, 0xef})
		fp.conn.Write(hdr)
	}()
	if _, err := peer.readMessage(); err == nil {
		t.Fatal("expected checksum error")
	}
}

func TestReadMessageBadMagic(t *testing.T) {
	clientConn, fp := newFakePeerPair(t)
	peer := &Peer{conn: clientConn, readTimeout: 2 * time.Second}
	go func() {
		hdr := make([]byte, headerSize)
		copy(hdr[0:4], []byte{1, 2, 3, 4})
		fp.conn.Write(hdr)
	}()
	if _, err := peer.readMessage(); err == nil {
		t.Fatal("expected magic error")
	}
}

func TestReadMessageOversize(t *testing.T) {
	clientConn, fp := newFakePeerPair(t)
	peer := &Peer{conn: clientConn, readTimeout: 2 * time.Second}
	go func() {
		hdr := make([]byte, headerSize)
		copy(hdr[0:4], Magic[:])
		copy(hdr[4:16], "block")
		binary.LittleEndian.PutUint32(hdr[16:20], 0xffffffff) // huge
		fp.conn.Write(hdr)
	}()
	if _, err := peer.readMessage(); err == nil {
		t.Fatal("expected oversize error")
	}
}

func TestBuildVersionMsg(t *testing.T) {
	b := buildVersionMsg(70016, "/Test/", 100)
	r := &wireReader{b: b}
	ver, _ := r.i32()
	if ver != 70016 {
		t.Fatalf("version %d", ver)
	}
}
