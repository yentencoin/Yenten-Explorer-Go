// Package yespower provides a thin cgo binding to the Yespower proof-of-work
// hash function used by Yenten. The C sources in ./csrc are the unmodified
// yespower reference/optimized implementation vendored from Yenten Core 6.0.4
// (src/crypto/yespower). Yespower is used to compute Yenten block hashes before
// the 2023-01-30 block-identity hard fork and to verify proof-of-work for every
// block.
package yespower

/*
#cgo CFLAGS: -O2 -w
#include <stdint.h>
#include <stddef.h>
#include "csrc/yespower.h"

static int yenten_yespower_hash(const unsigned char *in, size_t inlen, unsigned char *out,
                                int version, uint32_t N, uint32_t r,
                                const unsigned char *pers, size_t perslen) {
	yespower_params_t params;
	params.version = (yespower_version_t)version;
	params.N = N;
	params.r = r;
	params.pers = pers;
	params.perslen = perslen;
	return yespower_tls(in, inlen, &params, (yespower_binary_t *)out);
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

// Algorithm versions, matching yespower_version_t.
const (
	Version05 = 5
	Version10 = 10
)

// Hash computes yespower of input with the given parameters, returning 32 bytes.
func Hash(input []byte, version int, n, r uint32, pers []byte) ([]byte, error) {
	if len(input) == 0 {
		return nil, errors.New("yespower: empty input")
	}
	out := make([]byte, 32)
	var persPtr *C.uchar
	if len(pers) > 0 {
		persPtr = (*C.uchar)(unsafe.Pointer(&pers[0]))
	}
	rc := C.yenten_yespower_hash(
		(*C.uchar)(unsafe.Pointer(&input[0])), C.size_t(len(input)),
		(*C.uchar)(unsafe.Pointer(&out[0])),
		C.int(version), C.uint32_t(n), C.uint32_t(r),
		persPtr, C.size_t(len(pers)),
	)
	if rc != 0 {
		return nil, errors.New("yespower: computation failed")
	}
	return out, nil
}

// YentenPoWHash reproduces Yenten CBlockHeader::GetPoWHash / yespower_hash for an
// 80-byte serialized block header. The active parameter set depends on the header
// timestamp (bytes 68..71, little-endian): before 2019-03-30 the v0.5/"Client Key"
// parameters are used, from that time on the v1.0 parameters are used.
func YentenPoWHash(header80 []byte) ([]byte, error) {
	return YentenYespowerHash(header80)
}

// YentenYespowerHash matches yespower_hash() in Yenten's crypto/yespower/yespower.c.
func YentenYespowerHash(header80 []byte) ([]byte, error) {
	if len(header80) < 72 {
		return nil, errors.New("yespower: header too short")
	}
	t := uint32(header80[68]) | uint32(header80[69])<<8 | uint32(header80[70])<<16 | uint32(header80[71])<<24
	if t > 1553904000 {
		return Hash(header80, Version10, 4096, 16, nil)
	}
	return Hash(header80, Version05, 4096, 16, []byte("Client Key"))
}
