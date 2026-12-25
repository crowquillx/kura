package datasets

import (
	"math"
	"math/rand"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

// TestEIDIndex compares the index with a map filled in the same order, which
// is what it replaced.
func TestEIDIndex(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	kinds := []domain.EpKind{domain.KindRegular, domain.KindSpecial, domain.KindCredit, domain.KindTrailer, domain.KindParody, domain.KindOther}
	for round := 0; round < 200; round++ {
		var eps []domain.EpisodeRecord
		want := map[domain.EpisodeRef]int{}
		for i := 0; i < r.Intn(120); i++ {
			ref := domain.EpisodeRef{AID: 1 + r.Intn(4), Kind: kinds[r.Intn(len(kinds))], Number: 1 + r.Intn(8)}
			e := domain.EpisodeRecord{Ref: ref, EID: r.Intn(40) - 5} // some without an ID, some twice
			eps = append(eps, e)
			if e.EID > 0 {
				want[ref] = e.EID
			}
		}
		x := NewEIDIndex(eps)
		if x.Len() != len(want) {
			t.Fatalf("round %d: %d rows, want %d", round, x.Len(), len(want))
		}
		eids := map[int]bool{}
		for aid := 0; aid < 6; aid++ {
			for _, k := range kinds {
				for n := 0; n < 10; n++ {
					ref := domain.EpisodeRef{AID: aid, Kind: k, Number: n}
					if got := x.Get(ref); got != want[ref] {
						t.Fatalf("round %d: Get(%+v) = %d, want %d", round, ref, got, want[ref])
					}
					eids[want[ref]] = true
				}
			}
		}
		for eid := 1; eid < 40; eid++ {
			ref, ok := x.Ref(eid)
			if ok != eids[eid] || (ok && want[ref] != eid) {
				t.Fatalf("round %d: Ref(%d) = %+v %v", round, eid, ref, ok)
			}
		}
	}
	// What the rows cannot hold is unknown, not another episode's ID.
	x := NewEIDIndex([]domain.EpisodeRecord{
		{Ref: domain.EpisodeRef{AID: 1, Kind: "R", Number: 1}, EID: math.MaxInt32 + 2},
		{Ref: domain.EpisodeRef{AID: math.MaxInt32 + 2, Kind: "R", Number: 1}, EID: 7},
		{Ref: domain.EpisodeRef{AID: 1, Kind: "RR", Number: 2}, EID: 8},
	})
	for _, ref := range []domain.EpisodeRef{{AID: 1, Kind: "R", Number: 1}, {AID: 1, Kind: "R", Number: 2}, {AID: 1, Kind: "RR", Number: 2}, {AID: math.MaxInt32 + 2, Kind: "R", Number: 1}, {}} {
		if got := x.Get(ref); got != 0 {
			t.Errorf("Get(%+v) = %d, want 0", ref, got)
		}
	}
	if x.Len() != 0 || (EIDIndex{}).Get(domain.EpisodeRef{AID: 1, Kind: "R", Number: 1}) != 0 {
		t.Errorf("unpackable records were kept: %d", x.Len())
	}
}
