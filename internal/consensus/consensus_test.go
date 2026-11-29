package consensus

import (
	"math"
	"math/big"
	"testing"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

func TestSubsidy(t *testing.T) {
	cases := []struct{ h, want int64 }{
		{0, 50 * COIN},
		{799999, 50 * COIN},
		{800000, 25 * COIN},
		{1600000, 12_50000000},
	}
	for _, c := range cases {
		if got := BlockSubsidy(c.h); got != c.want {
			t.Fatalf("subsidy(%d)=%d want %d", c.h, got, c.want)
		}
	}
}

func TestCompactRoundtrip(t *testing.T) {
	for _, bits := range []uint32{0x1e3fffff, 0x1d00ffff, 0x1b0404cb} {
		tgt, err := TargetFromCompact(bits)
		if err != nil {
			t.Fatal(err)
		}
		got := CompactFromTarget(tgt)
		if got != bits {
			t.Fatalf("bits %08x -> %08x", bits, got)
		}
	}
}

func TestCheckPoWGenesis(t *testing.T) {
	// Genesis PoW hash (display) < powLimit 0x3fff...
	h := chain.MustHash("00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab")
	ok, err := CheckProofOfWork(h, 0x1e3fffff)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("genesis should satisfy PoW")
	}
}

func TestBlockProofMonotonic(t *testing.T) {
	// Lower target (harder) => more work.
	easy := BlockProof(0x1e3fffff)
	hard := BlockProof(0x1d00ffff)
	if hard.Cmp(easy) <= 0 {
		t.Fatal("harder target should require more work")
	}
	if easy.Cmp(big.NewInt(0)) <= 0 {
		t.Fatal("work should be positive")
	}
}

func TestNextWorkRequiredEarlyReturnsPowLimit(t *testing.T) {
	// Heights <= 12 return powLimit compact.
	past := []Header{{Height: 5, Time: 1500000000, Bits: 0x1e3fffff}}
	want := CompactFromTarget(PowLimit)
	if got := NextWorkRequired(past); got != want {
		t.Fatalf("early height: got %08x want %08x", got, want)
	}
}

func TestNextWorkRequiredDeterministic(t *testing.T) {
	// Build 14 synthetic headers with constant bits/time spacing.
	past := make([]Header, 14)
	for i := range past {
		past[i] = Header{Height: int64(1000 - i), Time: int64(1700000000 - i*120), Bits: 0x1e3fffff}
	}
	a := NextWorkRequired(past)
	b := NextWorkRequired(past)
	if a != b {
		t.Fatalf("non-deterministic: %08x vs %08x", a, b)
	}
	// With constant 120s spacing and constant bits, result must be within powLimit
	// and a sane compact value.
	tgt, err := TargetFromCompact(a)
	if err != nil || tgt.Sign() == 0 {
		t.Fatalf("bad target from %08x: %v", a, err)
	}
	if tgt.Cmp(PowLimit) > 0 {
		t.Fatal("target exceeds powLimit")
	}
}

func TestNextWorkRequiredInsufficientPast(t *testing.T) {
	// Height > 12 but fewer than 13 past headers -> powLimit fallback.
	past := []Header{{Height: 100, Time: 1700000000, Bits: 0x1e3fffff}}
	want := CompactFromTarget(PowLimit)
	if got := NextWorkRequired(past); got != want {
		t.Fatalf("insufficient past: got %08x want %08x", got, want)
	}
}

// TestNextWorkRequiredRealVectors pins NextWorkRequired to real Yenten block
// headers (from the official chain) across the early-epoch and DGW eras.
func TestNextWorkRequiredRealVectors(t *testing.T) {
	// Validating block 1: past = [genesis]. Expect powLimit compact (0x1e3fffff).
	if got := NextWorkRequired([]Header{{Height: 0, Time: 1507032424, Bits: 0x1e3fffff}}); got != 0x1e3fffff {
		t.Fatalf("block1 expected 1e3fffff, got %08x", got)
	}
	// Validating block 14 (first DGW block): past = blocks 13..1, all bits
	// 0x1e3fffff. Real block 14 nBits = 0x1e262d82.
	times := map[int64]int64{
		1: 1509218461, 2: 1509218655, 3: 1509218763, 4: 1509218790, 5: 1509218922,
		6: 1509219044, 7: 1509219089, 8: 1509219163, 9: 1509219200, 10: 1509219229,
		11: 1509219299, 12: 1509219306, 13: 1509219320,
	}
	past := make([]Header, 0, 13)
	for h := int64(13); h >= 1; h-- {
		past = append(past, Header{Height: h, Time: times[h], Bits: 0x1e3fffff})
	}
	if got := NextWorkRequired(past); got != 0x1e262d82 {
		t.Fatalf("block14 expected 1e262d82, got %08x", got)
	}
	// Validating block 2332483: past = blocks 2332482..2332470. Real nBits =
	// 0x1e008869.
	type hv struct {
		h    int64
		t    int64
		bits uint32
	}
	vec := []hv{
		{2332482, 1795827663, 0x1e0084db}, {2332481, 1795827598, 0x1e0090c7},
		{2332480, 1795827557, 0x1e0097f7}, {2332479, 1795827553, 0x1e00987d},
		{2332478, 1795827444, 0x1e00882d}, {2332477, 1795827201, 0x1e008d6a},
		{2332476, 1795827147, 0x1e008557}, {2332475, 1795826856, 0x1e00836c},
		{2332474, 1795826793, 0x1e00859f}, {2332473, 1795826700, 0x1e0081d8},
		{2332472, 1795826619, 0x1e00808c}, {2332471, 1795826528, 0x1d709054},
		{2332470, 1795826216, 0x1e00991f},
	}
	past2 := make([]Header, 0, 13)
	for _, v := range vec {
		past2 = append(past2, Header{Height: v.h, Time: v.t, Bits: v.bits})
	}
	if got := NextWorkRequired(past2); got != 0x1e008869 {
		t.Fatalf("block 2332483 expected 1e008869, got %08x", got)
	}
}

func TestPowLimitCompactMatchesGenesis(t *testing.T) {
	if PowLimitCompact() != 0x1e3fffff {
		t.Fatalf("PowLimitCompact = %08x want 1e3fffff (genesis nBits)", PowLimitCompact())
	}
}

// TestBlockProofMatchesDifficulty ensures BlockProof (work) is consistent with
// the displayed difficulty and yields a sane KH/s-scale hashrate for Yenten
// (the old difficulty*2^32 formula wrongly produced GH/s).
func TestBlockProofMatchesDifficulty(t *testing.T) {
	// Yenten uses GetDifficulty normalized to 0x1d00ffff (difficulty 1 => work
	// ~2^32). BlockProof(bits) should therefore be ~ difficulty*2^32.
	bits := uint32(0x1e008869)
	proof := BlockProof(bits)
	d := DifficultyFromBits(bits)
	got, _ := new(big.Float).SetInt(proof).Float64()
	exp := d * 4294967296.0
	if exp == 0 {
		t.Fatal("expected work is zero")
	}
	ratio := got / exp
	if ratio < 0.99 || ratio > 1.01 {
		t.Fatalf("BlockProof inconsistent with difficulty: got=%g exp=%g ratio=%g", got, exp, ratio)
	}
	hr := got / float64(PowTargetSpacing)
	if hr <= 0 || hr > 1e9 {
		t.Fatalf("hashrate out of expected KH/s range: %g H/s", hr)
	}
	// Difficulty must match Yenten Core's GetDifficulty for a known value.
	if math.Abs(DifficultyFromBits(0x1d00ffff)-1.0) > 1e-9 {
		t.Fatalf("difficulty(0x1d00ffff)=%g want 1", DifficultyFromBits(0x1d00ffff))
	}
}
