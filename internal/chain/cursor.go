package chain

import (
	"fmt"
)

// readCursor is a bounds-checked reader over a byte slice for Yenten's
// Bitcoin-derived serialization. All multi-byte integers are little-endian;
// vectors are prefixed with a CompactSize (varint).
type readCursor struct {
	b   []byte
	pos int
}

func newCursor(b []byte) *readCursor { return &readCursor{b: b} }

func (c *readCursor) remaining() int { return len(c.b) - c.pos }

func (c *readCursor) EOF() bool { return c.pos >= len(c.b) }

func (c *readCursor) Bytes(n int) ([]byte, error) {
	if n < 0 || c.pos+n > len(c.b) {
		return nil, fmt.Errorf("chain: out of bounds read of %d bytes at %d (have %d)", n, c.pos, len(c.b))
	}
	s := c.b[c.pos : c.pos+n]
	c.pos += n
	return s, nil
}

func (c *readCursor) U8() (byte, error) {
	b, err := c.Bytes(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

func (c *readCursor) U16LE() (uint16, error) {
	b, err := c.Bytes(2)
	if err != nil {
		return 0, err
	}
	return uint16(b[0]) | uint16(b[1])<<8, nil
}

func (c *readCursor) U32LE() (uint32, error) {
	b, err := c.Bytes(4)
	if err != nil {
		return 0, err
	}
	return readU32LE(b), nil
}

func (c *readCursor) I32LE() (int32, error) {
	v, err := c.U32LE()
	return int32(v), err
}

func (c *readCursor) U64LE() (uint64, error) {
	b, err := c.Bytes(8)
	if err != nil {
		return 0, err
	}
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56, nil
}

func (c *readCursor) I64LE() (int64, error) {
	v, err := c.U64LE()
	return int64(v), err
}

// CompactSize reads a Bitcoin CompactSize varint. Non-canonical encodings are
// rejected to keep offsets and hashing deterministic.
func (c *readCursor) CompactSize() (uint64, error) {
	b, err := c.Bytes(1)
	if err != nil {
		return 0, err
	}
	switch b[0] {
	case 0xfd:
		v, err := c.U16LE()
		if err != nil {
			return 0, err
		}
		if v < 0xfd {
			return 0, fmt.Errorf("chain: non-canonical compactsize 0xfd %d", v)
		}
		return uint64(v), nil
	case 0xfe:
		v, err := c.U32LE()
		if err != nil {
			return 0, err
		}
		if v < 0x10000 {
			return 0, fmt.Errorf("chain: non-canonical compactsize 0xfe %d", v)
		}
		return uint64(v), nil
	case 0xff:
		v, err := c.U64LE()
		if err != nil {
			return 0, err
		}
		if v < 0x100000000 {
			return 0, fmt.Errorf("chain: non-canonical compactsize 0xff %d", v)
		}
		return v, nil
	default:
		return uint64(b[0]), nil
	}
}

// CompactSizeLen returns the encoded length in bytes of a CompactSize value.
func CompactSizeLen(v uint64) int {
	switch {
	case v < 0xfd:
		return 1
	case v <= 0xffff:
		return 3
	case v <= 0xffffffff:
		return 5
	default:
		return 9
	}
}

// PutCompactSize appends the CompactSize encoding of v to dst.
func PutCompactSize(dst []byte, v uint64) []byte {
	switch {
	case v < 0xfd:
		return append(dst, byte(v))
	case v <= 0xffff:
		return append(dst, 0xfd, byte(v), byte(v>>8))
	case v <= 0xffffffff:
		return append(dst, 0xfe, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
	default:
		return append(dst, 0xff,
			byte(v), byte(v>>8), byte(v>>16), byte(v>>24),
			byte(v>>32), byte(v>>40), byte(v>>48), byte(v>>56))
	}
}
