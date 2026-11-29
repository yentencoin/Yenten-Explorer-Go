package script

import (
	"fmt"
	"strings"
)

// Minimal Bech32 (BIP-173) encoder for Yenten segwit addresses. Yenten uses
// bech32_hrp = "ytn" with witness version 0 (P2WPKH/P2WSH). Only encoding and
// basic validation are needed for the explorer; signature validation of bech32
// addresses is not performed.

const bech32Charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

func bech32Polymod(values []byte) uint32 {
	gen := []uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}
	chk := uint32(1)
	for _, v := range values {
		b := chk >> 25
		chk = (chk&0x1ffffff)<<5 ^ uint32(v)
		for i := 0; i < 5; i++ {
			if (b>>uint(i))&1 != 0 {
				chk ^= gen[i]
			}
		}
	}
	return chk
}

func bech32HRPExpand(hrp string) []byte {
	out := make([]byte, 0, len(hrp)*2+1)
	for i := 0; i < len(hrp); i++ {
		out = append(out, hrp[i]>>5)
	}
	out = append(out, 0)
	for i := 0; i < len(hrp); i++ {
		out = append(out, hrp[i]&31)
	}
	return out
}

func convertBits(data []byte, fromBits, toBits uint, pad bool) ([]byte, bool) {
	var acc uint32
	var bits uint
	maxv := uint32(1<<toBits) - 1
	var ret []byte
	for _, value := range data {
		acc = acc<<fromBits | uint32(value)
		bits += fromBits
		for bits >= toBits {
			bits -= toBits
			ret = append(ret, byte((acc>>bits)&maxv))
		}
	}
	if pad {
		if bits > 0 {
			ret = append(ret, byte((acc<<(toBits-bits))&maxv))
		}
	} else if bits >= fromBits || ((acc<<(toBits-bits))&maxv) != 0 {
		return nil, false
	}
	return ret, true
}

// Bech32Encode encodes a witness version and program into a bech32 string.
func Bech32Encode(hrp string, witVer byte, program []byte) string {
	data, _ := convertBits(program, 8, 5, true)
	values := make([]byte, 0, 1+len(data))
	values = append(values, witVer)
	values = append(values, data...)
	// checksum
	checksumInput := append(bech32HRPExpand(hrp), values...)
	checksumInput = append(checksumInput, 0, 0, 0, 0, 0, 0)
	mod := bech32Polymod(checksumInput) ^ 1
	var sb strings.Builder
	sb.WriteString(hrp)
	sb.WriteByte('1')
	for _, v := range values {
		sb.WriteByte(bech32Charset[v])
	}
	for i := 0; i < 6; i++ {
		sb.WriteByte(bech32Charset[(mod>>uint(5*(5-i)))&31])
	}
	return sb.String()
}

// bech32Decode decodes a bech32 string with the expected HRP, returning the
// witness version and program bytes. Only used to recognize explorer-shown
// addresses; not for consensus validation.
func bech32Decode(expectedHRP, s string) (byte, []byte, error) {
	pos := strings.LastIndexByte(s, '1')
	if pos < 1 || pos+7 > len(s) {
		return 0, nil, fmt.Errorf("bech32: malformed")
	}
	hrp := s[:pos]
	if hrp != expectedHRP {
		return 0, nil, fmt.Errorf("bech32: unexpected hrp")
	}
	var values []byte
	for i := pos + 1; i < len(s); i++ {
		idx := strings.IndexByte(bech32Charset, s[i])
		if idx < 0 {
			return 0, nil, fmt.Errorf("bech32: invalid char")
		}
		values = append(values, byte(idx))
	}
	if len(values) < 7 {
		return 0, nil, fmt.Errorf("bech32: too short")
	}
	// Verify checksum.
	expanded := bech32HRPExpand(hrp)
	if bech32Polymod(append(expanded, values...)) != 1 {
		return 0, nil, fmt.Errorf("bech32: bad checksum")
	}
	witVer := values[0]
	data := values[1 : len(values)-6]
	prog, ok := convertBits(data, 5, 8, false)
	if !ok {
		return 0, nil, fmt.Errorf("bech32: bad padding")
	}
	if witVer > 16 {
		return 0, nil, fmt.Errorf("bech32: bad witness version")
	}
	return witVer, prog, nil
}
