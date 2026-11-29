// Package consensus implements Yenten consensus constants and helpers needed by
// the explorer: subsidy, difficulty targets, proof-of-work checking and the
// DarkGravityWave difficulty used for chainwork.
package consensus

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// COIN is the number of minimal units in one YTN (amount.h).
const COIN int64 = 100_000_000

// MaxMoney is the maximum representable money in minimal units.
const MaxMoney int64 = 80_000_000 * COIN

// SubsidyHalvingInterval matches chainparams.cpp (nSubsidyHalvingInterval).
const SubsidyHalvingInterval = 800_000

// PowLimit is the mainnet proof-of-work limit (0x3fff...).
var PowLimit = mustBig("3fffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")

func mustBig(hexStr string) *big.Int {
	b, ok := new(big.Int).SetString(hexStr, 16)
	if !ok {
		panic("consensus: bad big int constant")
	}
	return b
}

// BlockSubsidy returns the block reward in minimal units, matching
// GetBlockSubsidy.
func BlockSubsidy(height int64) int64 {
	halvings := height / SubsidyHalvingInterval
	if halvings >= 64 {
		return 0
	}
	subsidy := int64(50) * COIN
	return subsidy >> uint(halvings)
}

// TargetFromCompact decodes a compact "nBits" target into a big.Int.
func TargetFromCompact(bits uint32) (*big.Int, error) {
	mant := int64(bits & 0x007fffff)
	exp := uint(bits >> 24)
	negative := bits&0x00800000 != 0
	if negative {
		return nil, errors.New("consensus: negative target")
	}
	t := new(big.Int).SetInt64(mant)
	if exp <= 3 {
		t.Rsh(t, 8*(3-exp))
	} else {
		t.Lsh(t, 8*(exp-3))
	}
	if t.Sign() == 0 {
		return nil, errors.New("consensus: zero target")
	}
	return t, nil
}

// CompactFromTarget encodes a big.Int target as compact nBits.
func CompactFromTarget(t *big.Int) uint32 {
	if t.Sign() <= 0 {
		return 0
	}
	nSize := (t.BitLen() + 7) / 8
	var compact uint32
	if nSize <= 3 {
		compact = uint32(t.Int64() << uint(8*(3-nSize)))
	} else {
		tmp := new(big.Int).Rsh(t, uint(8*(nSize-3)))
		compact = uint32(tmp.Int64())
	}
	if compact&0x00800000 != 0 {
		compact >>= 8
		nSize++
	}
	return compact | uint32(nSize)<<24
}

// hashToBig converts a display-order hash to the big.Int used for target
// comparison (uint256 internal little-endian layout means the numeric value is
// the reverse of display order).
func hashToBig(h chain.Hash) *big.Int {
	// h is internal byte order; numeric value interprets it little-endian.
	b := make([]byte, 32)
	for i := 0; i < 32; i++ {
		b[i] = h[31-i] // put into big-endian for SetBytes numeric interpretation
	}
	return new(big.Int).SetBytes(b)
}

// CheckProofOfWork reports whether hash satisfies bits under PowLimit.
func CheckProofOfWork(hash chain.Hash, bits uint32) (bool, error) {
	target, err := TargetFromCompact(bits)
	if err != nil {
		return false, err
	}
	if target.Cmp(PowLimit) > 0 {
		return false, fmt.Errorf("consensus: target exceeds powLimit")
	}
	return hashToBig(hash).Cmp(target) <= 0, nil
}

// BlockProof returns the expected work of a block with the given bits, used to
// sum chainwork for fork choice (~2^256 / (target+1)).
func BlockProof(bits uint32) *big.Int {
	target, err := TargetFromCompact(bits)
	if err != nil || target.Sign() == 0 {
		return big.NewInt(0)
	}
	// work = 2^256 / (target+1)
	num := new(big.Int).Lsh(big.NewInt(1), 256)
	den := new(big.Int).Add(target, big.NewInt(1))
	return num.Div(num, den)
}

// DifficultyFromBits returns the pool/RPC-style difficulty for nBits, matching
// Yenten Core's GetDifficulty (RPC getdifficulty). It is normalized to the
// Bitcoin genesis target 0x1d00ffff (difficulty 1), NOT to Yenten's powLimit, so
// values are small (e.g. ~0.004) and match what users see from the network.
func DifficultyFromBits(bits uint32) float64 {
	shift := int((bits >> 24) & 0xff)
	mant := float64(bits & 0x00ffffff)
	if mant == 0 {
		return 0
	}
	d := float64(0x0000ffff) / mant
	for shift < 29 {
		d *= 256.0
		shift++
	}
	for shift > 29 {
		d /= 256.0
		shift--
	}
	return d
}

// PowTargetSpacing is Yenten's target block spacing in seconds
// (chainparams.cpp nPowTargetSpacing).
const PowTargetSpacing = 120

// maxUint256 is 2^256 - 1, used to emulate arith_uint256 truncation.
var maxUint256 = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))

// Header is the minimal view of a block needed for difficulty calculation.
type Header struct {
	Height int64
	Time   int64
	Bits   uint32
}

// NextWorkRequired computes the expected nBits for the block after prevHeight,
// faithfully porting Yenten's DarkGravityWaveYTN. past must be ordered from the
// block at (prevHeight) back to earlier blocks (index 0 = prevHeight, index 1 =
// prevHeight-1, ...). It must contain at least 13 entries for heights > 12;
// otherwise the powLimit compact form is returned (Yenten legacy rule).
func NextWorkRequired(past []Header) uint32 {
	const nPastBlocks = 12
	powLimitCompact := CompactFromTarget(PowLimit)
	if len(past) == 0 {
		return powLimitCompact
	}
	last := past[0]
	if last.Height <= nPastBlocks {
		return powLimitCompact
	}
	if len(past) < nPastBlocks+1 {
		// Not enough context; caller must supply >= 13 headers for heights > 12.
		return powLimitCompact
	}
	// bnPastTargetAvg = sum(target(bits[0..11])) / 12, truncated to uint256.
	avg := new(big.Int)
	for i := 0; i < nPastBlocks; i++ {
		t, err := TargetFromCompact(past[i].Bits)
		if err != nil {
			return powLimitCompact
		}
		avg.Add(avg, t)
	}
	avg.Div(avg, big.NewInt(nPastBlocks))
	avg.And(avg, maxUint256)

	bnNew := new(big.Int).Set(avg)

	// pindex after the loop points at past[nPastBlocks].
	nActualTimespan := last.Time - past[nPastBlocks].Time
	nTargetTimespan := int64(nPastBlocks) * PowTargetSpacing
	if nActualTimespan < nTargetTimespan/3 {
		nActualTimespan = nTargetTimespan / 3
	}
	if nActualTimespan > nTargetTimespan*3 {
		nActualTimespan = nTargetTimespan * 3
	}
	bnNew.Mul(bnNew, big.NewInt(nActualTimespan))
	bnNew.And(bnNew, maxUint256)
	bnNew.Div(bnNew, big.NewInt(nTargetTimespan))
	if bnNew.Cmp(PowLimit) > 0 {
		bnNew = new(big.Int).Set(PowLimit)
	}
	return CompactFromTarget(bnNew)
}

// ValidateCompactTarget rejects malformed compact targets: negative, zero,
// overflow, or a target above PowLimit. This mirrors the range checks in
// CheckProofOfWork and is used by header validation before trusting nBits.
func ValidateCompactTarget(bits uint32) error {
	if bits&0x00800000 != 0 {
		return errors.New("consensus: negative compact target")
	}
	if bits&0x007fffff == 0 {
		return errors.New("consensus: zero compact target")
	}
	// Overflow: exponent too large for a 256-bit value.
	if bits>>24 > 34 {
		return fmt.Errorf("consensus: compact target overflow (exp %d)", bits>>24)
	}
	t, err := TargetFromCompact(bits)
	if err != nil {
		return err
	}
	if t.Cmp(PowLimit) > 0 {
		return fmt.Errorf("consensus: target %08x exceeds powLimit", bits)
	}
	return nil
}

// PowLimitCompact is the compact encoding of PowLimit (the early-epoch difficulty
// and the DGW ceiling). Equals the genesis nBits (0x1e3fffff).
func PowLimitCompact() uint32 { return CompactFromTarget(PowLimit) }
