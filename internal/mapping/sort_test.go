package mapping

import (
	"math/rand"
	"slices"
	"sort"
	"testing"
)

// TestSortLarge compares sortLarge with sort.SliceStable, whose result it
// has to give, ties included.
func TestSortLarge(t *testing.T) {
	type row struct {
		key, seq int
		pad      [25]int
	}
	r := rand.New(rand.NewSource(1))
	for round := 0; round < 500; round++ {
		rows := make([]row, r.Intn(300))
		keys := 1 + r.Intn(1+len(rows))
		for i := range rows {
			rows[i] = row{key: r.Intn(keys), seq: i}
		}
		want := slices.Clone(rows)
		sort.SliceStable(want, func(i, j int) bool { return want[i].key < want[j].key })
		sortLarge(rows, func(a, b *row) bool { return a.key < b.key })
		if !slices.Equal(rows, want) {
			t.Fatalf("round %d (%d rows, %d keys): the order differs from sort.SliceStable", round, len(rows), keys)
		}
	}
}
