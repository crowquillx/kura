package datasets

import (
	"cmp"
	"math"
	"slices"

	"github.com/crowquillx/kura/internal/domain"
)

// EIDIndex answers which AniDB episode ID an episode has. The datasets name
// about 300,000 episodes; a sorted list of 16-byte rows holds them in a tenth
// of the memory of a map.
type EIDIndex struct{ rows []eidRow }

type eidRow struct {
	aid, number, eid int32
	kind             kindCode
}

// kindCode is an episode kind as one byte: every valid kind is one letter.
type kindCode byte

func codeOf(k domain.EpKind) kindCode {
	if len(k) != 1 {
		return 0
	}
	return kindCode(k[0])
}

func (r eidRow) compare(o eidRow) int {
	return cmp.Or(cmp.Compare(r.aid, o.aid), cmp.Compare(r.kind, o.kind), cmp.Compare(r.number, o.number))
}

func (r eidRow) ref() domain.EpisodeRef {
	return domain.EpisodeRef{AID: int(r.aid), Kind: domain.EpKind(rune(r.kind)), Number: int(r.number)}
}

// rowOf packs a reference. It reports false for one no index can hold: an
// unknown kind, or a number outside the ID range of AniDB and of the parsers.
func rowOf(ref domain.EpisodeRef) (eidRow, bool) {
	k := codeOf(ref.Kind)
	if k == 0 || ref.AID < 0 || ref.AID > math.MaxInt32 || ref.Number < 0 || ref.Number > math.MaxInt32 {
		return eidRow{}, false
	}
	return eidRow{aid: int32(ref.AID), number: int32(ref.Number), kind: k}, true
}

// NewEIDIndex indexes the records that carry an episode ID. Of two records
// for one episode the later one counts.
func NewEIDIndex(eps []domain.EpisodeRecord) EIDIndex {
	n := 0
	for i := range eps {
		if eps[i].EID > 0 {
			n++
		}
	}
	rows := make([]eidRow, 0, n)
	for i := range eps {
		if r, ok := rowOf(eps[i].Ref); ok && eps[i].EID > 0 && eps[i].EID <= math.MaxInt32 {
			r.eid = int32(eps[i].EID)
			rows = append(rows, r)
		}
	}
	slices.SortStableFunc(rows, eidRow.compare)
	out := rows[:0]
	for _, r := range rows {
		if n := len(out); n > 0 && out[n-1].compare(r) == 0 {
			out[n-1] = r
			continue
		}
		out = append(out, r)
	}
	return EIDIndex{rows: out}
}

// Get returns the AniDB episode ID of an episode, 0 when no dataset has it.
func (x EIDIndex) Get(ref domain.EpisodeRef) int {
	want, ok := rowOf(ref)
	if !ok {
		return 0
	}
	i, found := slices.BinarySearchFunc(x.rows, want, eidRow.compare)
	if !found {
		return 0
	}
	return int(x.rows[i].eid)
}

// Ref returns the episode with an AniDB episode ID. It reads the whole list,
// a fraction of a millisecond, because the question is rare.
func (x EIDIndex) Ref(eid int) (domain.EpisodeRef, bool) {
	for _, r := range x.rows {
		if int(r.eid) == eid {
			return r.ref(), true
		}
	}
	return domain.EpisodeRef{}, false
}

// Len returns the number of episodes with an ID.
func (x EIDIndex) Len() int { return len(x.rows) }
