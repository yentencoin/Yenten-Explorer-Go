package query

import (
	"math/rand"
	"sort"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"testing"
)

// TestInsertTopMatchesFullSort verifies the bounded min-heap keeps the same top-K
// as a full sort for a small random set.
func TestInsertTopMatchesFullSort(t *testing.T) {
	rand.Seed(42)
	const n = 500
	const k = 50
	all := make([]balanceEntry, n)
	for i := range all {
		all[i] = balanceEntry{aid: schema.AddrID(i), balance: int64(rand.Intn(1000))}
	}
	h := make(balanceHeap, 0, k)
	for _, e := range all {
		insertTop(&h, e, k)
	}
	got := make([]balanceEntry, len(h))
	copy(got, h)

	// Reference: full sort desc, take k.
	ref := make([]balanceEntry, n)
	copy(ref, all)
	sort.Slice(ref, func(i, j int) bool {
		if ref[i].balance != ref[j].balance {
			return ref[i].balance > ref[j].balance
		}
		return ref[i].aid > ref[j].aid
	})
	ref = ref[:k]

	// Sort got the same way and compare.
	sort.Slice(got, func(i, j int) bool {
		if got[i].balance != got[j].balance {
			return got[i].balance > got[j].balance
		}
		return got[i].aid > got[j].aid
	})
	if len(got) != len(ref) {
		t.Fatalf("len %d != %d", len(got), len(ref))
	}
	for i := range ref {
		if got[i].balance != ref[i].balance {
			t.Fatalf("rank %d: %d != %d", i, got[i].balance, ref[i].balance)
		}
	}
}

func BenchmarkInsertTopMillions(b *testing.B) {
	const k = 1000
	h := make(balanceHeap, 0, k)
	r := rand.New(rand.NewSource(1))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		insertTop(&h, balanceEntry{aid: schema.AddrID(i), balance: int64(r.Int63())}, k)
	}
}
