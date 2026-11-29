// Package p2p implements a minimal Yenten P2P client sufficient to follow the
// chain header-first and download full blocks without a running yentend.
//
// Wire format matches Bitcoin Core 0.17 (used by Yenten Core 6.0.4):
//
//	message header (24 bytes):
//	  magic[4] command[12] payload_size(u32 LE) checksum[4]
//	checksum = first 4 bytes of SHA256(SHA256(payload))
//
// The client performs version/verack, sends getheaders to pull headers, then
// getdata to fetch blocks. It never trusts peers: all blocks are validated by
// the indexer (hash, merkle, connection, optional PoW).
package p2p

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// Mainnet network constants (chainparams.cpp).
var (
	Magic           = [4]byte{0xad, 0x5a, 0xeb, 0x9f}
	DefaultPort     = 9981
	ProtocolVersion = int32(70016)
)

const (
	commandSize  = 12
	headerSize   = 24
	maxPayload   = 32 << 20 // Bitcoin MAX_SIZE (32MB)
	checksumSize = 4
)

// Message is a decoded P2P message.
type Message struct {
	Command string
	Payload []byte
}

// Peer is a single connected peer connection.
type Peer struct {
	conn        net.Conn
	readTimeout time.Duration
	version     int32
	services    uint64
	startHeight int32
	userAgent   string
}

// Dial connects to addr and performs the version/verack handshake.
func Dial(addr string, connectTimeout, readTimeout time.Duration, userAgent string, startHeight int32) (*Peer, error) {
	conn, err := net.DialTimeout("tcp", addr, connectTimeout)
	if err != nil {
		return nil, err
	}
	p := &Peer{conn: conn, readTimeout: readTimeout}
	if err := p.handshake(userAgent, startHeight); err != nil {
		conn.Close()
		return nil, err
	}
	return p, nil
}

// RemoteAddr returns the peer's address.
func (p *Peer) RemoteAddr() string { return p.conn.RemoteAddr().String() }

// Version returns the negotiated protocol version.
func (p *Peer) Version() int32 { return p.version }

// StartHeight returns the peer's advertised chain height.
func (p *Peer) StartHeight() int32 { return p.startHeight }

// Close closes the connection.
func (p *Peer) Close() error { return p.conn.Close() }

func (p *Peer) handshake(userAgent string, startHeight int32) error {
	if err := p.send("version", buildVersionMsg(ProtocolVersion, userAgent, startHeight)); err != nil {
		return fmt.Errorf("p2p: send version: %w", err)
	}
	// Expect version then verack (order can vary; handle both).
	gotVersion, gotVerack := false, false
	deadline := time.Now().Add(p.readTimeout)
	for !(gotVersion && gotVerack) {
		if time.Now().After(deadline) {
			return fmt.Errorf("p2p: handshake timeout")
		}
		msg, err := p.readMessage()
		if err != nil {
			return fmt.Errorf("p2p: handshake read: %w", err)
		}
		switch msg.Command {
		case "version":
			if err := p.handleVersion(msg.Payload); err != nil {
				return err
			}
			gotVersion = true
			// Respond with verack and send our version if we haven't (we did).
			if err := p.send("verack", nil); err != nil {
				return err
			}
		case "verack":
			gotVerack = true
		case "ping":
			p.send("pong", msg.Payload)
		default:
			// Ignore other messages during handshake.
		}
	}
	return nil
}

func (p *Peer) handleVersion(payload []byte) error {
	c := &wireReader{b: payload}
	ver, err := c.i32()
	if err != nil {
		return err
	}
	p.version = ver
	services, err := c.u64()
	if err != nil {
		return err
	}
	p.services = services
	if _, err := c.i64(); err != nil { // timestamp
		return err
	}
	// addr_recv: services(8) + ip(16) + port(2 BE)
	if _, err := c.bytes(8 + 16 + 2); err != nil {
		return err
	}
	// addr_from: same
	if _, err := c.bytes(8 + 16 + 2); err != nil {
		return err
	}
	if _, err := c.bytes(8); err != nil { // nonce
		return err
	}
	ualen, err := c.compactSize()
	if err != nil {
		return err
	}
	ua, err := c.bytes(int(ualen))
	if err != nil {
		return err
	}
	p.userAgent = string(ua)
	sh, err := c.i32()
	if err == nil {
		p.startHeight = sh
	}
	return nil
}

func buildVersionMsg(proto int32, userAgent string, startHeight int32) []byte {
	b := make([]byte, 0, 128)
	b = binary.LittleEndian.AppendUint32(b, uint32(proto))
	b = binary.LittleEndian.AppendUint64(b, 0) // services: none required
	b = binary.LittleEndian.AppendUint64(b, uint64(time.Now().Unix()))
	// addr_recv services(8), ip(16) all zeros, port(2 BE)=0
	b = append(b, make([]byte, 8+16)...)
	b = append(b, 0, 0)
	// addr_from
	b = append(b, make([]byte, 8+16)...)
	b = append(b, 0, 0)
	// nonce
	var nonce [8]byte
	rand.Read(nonce[:])
	b = append(b, nonce[:]...)
	// user agent
	b = chain.PutCompactSize(b, uint64(len(userAgent)))
	b = append(b, userAgent...)
	// start height
	b = binary.LittleEndian.AppendUint32(b, uint32(startHeight))
	// relay
	b = append(b, 0)
	return b
}

// send writes a framed message.
func (p *Peer) send(command string, payload []byte) error {
	hdr := make([]byte, headerSize)
	copy(hdr[0:4], Magic[:])
	cmd := make([]byte, commandSize)
	copy(cmd, command)
	copy(hdr[4:16], cmd)
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(len(payload)))
	sum := sha256.Sum256(payload)
	sum2 := sha256.Sum256(sum[:])
	copy(hdr[20:24], sum2[:checksumSize])
	p.conn.SetWriteDeadline(time.Now().Add(p.readTimeout))
	if _, err := p.conn.Write(hdr); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := p.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// readMessage reads one framed message, verifying magic, length and checksum.
func (p *Peer) readMessage() (*Message, error) {
	p.conn.SetReadDeadline(time.Now().Add(p.readTimeout))
	hdr := make([]byte, headerSize)
	if _, err := io.ReadFull(p.conn, hdr); err != nil {
		return nil, err
	}
	if hdr[0] != Magic[0] || hdr[1] != Magic[1] || hdr[2] != Magic[2] || hdr[3] != Magic[3] {
		return nil, fmt.Errorf("p2p: bad magic %x", hdr[0:4])
	}
	cmd := string(bytes.TrimRight(hdr[4:16], "\x00"))
	size := binary.LittleEndian.Uint32(hdr[16:20])
	if size > maxPayload {
		return nil, fmt.Errorf("p2p: payload too large: %d", size)
	}
	payload := make([]byte, size)
	if size > 0 {
		if _, err := io.ReadFull(p.conn, payload); err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256(payload)
	sum2 := sha256.Sum256(sum[:])
	if !bytes.Equal(sum2[:checksumSize], hdr[20:24]) {
		return nil, fmt.Errorf("p2p: bad checksum for %s", cmd)
	}
	return &Message{Command: cmd, Payload: payload}, nil
}

// readMessageCtx reads a message, aborting if ctx is cancelled by interrupting
// the blocking read (closes the connection, which unblocks ReadFull). On ctx
// cancellation the peer must be considered broken.
func (p *Peer) readMessageCtx(ctx context.Context) (*Message, error) {
	type result struct {
		msg *Message
		err error
	}
	done := make(chan result, 1)
	go func() {
		m, err := p.readMessage()
		done <- result{m, err}
	}()
	select {
	case r := <-done:
		return r.msg, r.err
	case <-ctx.Done():
		p.conn.SetReadDeadline(time.Now()) // unblock the reader goroutine
		<-done
		return nil, ctx.Err()
	}
}

// wireReader reads little-endian primitives and CompactSize from a payload.
type wireReader struct {
	b   []byte
	pos int
}

func (r *wireReader) bytes(n int) ([]byte, error) {
	if r.pos+n > len(r.b) {
		return nil, io.ErrUnexpectedEOF
	}
	s := r.b[r.pos : r.pos+n]
	r.pos += n
	return s, nil
}

func (r *wireReader) i32() (int32, error) {
	b, err := r.bytes(4)
	if err != nil {
		return 0, err
	}
	return int32(binary.LittleEndian.Uint32(b)), nil
}

func (r *wireReader) u32() (uint32, error) {
	b, err := r.bytes(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

func (r *wireReader) i64() (int64, error) {
	b, err := r.bytes(8)
	if err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b)), nil
}

func (r *wireReader) u64() (uint64, error) {
	b, err := r.bytes(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b), nil
}

func (r *wireReader) compactSize() (uint64, error) {
	b, err := r.bytes(1)
	if err != nil {
		return 0, err
	}
	switch b[0] {
	case 0xfd:
		v, err := r.bytes(2)
		if err != nil {
			return 0, err
		}
		return uint64(binary.LittleEndian.Uint16(v)), nil
	case 0xfe:
		v, err := r.bytes(4)
		if err != nil {
			return 0, err
		}
		return uint64(binary.LittleEndian.Uint32(v)), nil
	case 0xff:
		v, err := r.bytes(8)
		if err != nil {
			return 0, err
		}
		return binary.LittleEndian.Uint64(v), nil
	default:
		return uint64(b[0]), nil
	}
}
