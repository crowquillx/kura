package mapping

import (
	"sort"

	"github.com/crowquillx/kura/internal/domain"
)

// SeasonPlacement says where the episodes of one kind of one AniDB anime sit in
// a provider series: in an aired season, or in the series' absolute order.
type SeasonPlacement struct {
	AID  int
	Kind domain.EpKind
	// Ordering is OrderingAired (Season is meaningful) or OrderingAbsolute.
	Ordering string
	Season   int
	// Episodes counts the AniDB episodes the segments place there; OpenEnded is
	// true when a segment has no end, so the count is a floor.
	Episodes  int
	OpenEnded bool
	// Confidence is the weakest confidence of the segments: one
	// ConfConflict among them makes the placement ConfConflict.
	Confidence string
}

// SeriesPlacements lists where the datasets place the episodes of AniDB
// anime in one provider series (ObjSeries), grouped by anime, kind,
// ordering and season, and sorted by ordering (aired first), season, AID
// and kind. Segments known to be absent are left out. It answers "which
// AniDB anime make up season 2 of this TVDB series" without deciding
// anything: a season placed in two anime lists both.
func (ix *Index) SeriesPlacements(provider, externalID string) []SeasonPlacement {
	type key struct {
		aid      int
		kind     domain.EpKind
		ordering string
		season   int
	}
	byKey := map[key]*SeasonPlacement{}
	for _, i := range ix.byObj[objKey{provider, externalID}] {
		es := &ix.segs[i]
		s := &es.Segment
		if s.ObjKind != ObjSeries || s.State == StateAbsent {
			continue
		}
		var k key
		switch {
		case s.Ordering == OrderingAired && s.HasSeason:
			k = key{s.AID, s.Kind, OrderingAired, s.Season}
		case s.Ordering == OrderingAbsolute:
			k = key{s.AID, s.Kind, OrderingAbsolute, 0}
		default:
			continue
		}
		p := byKey[k]
		if p == nil {
			p = &SeasonPlacement{AID: s.AID, Kind: s.Kind, Ordering: k.ordering, Season: k.season, Confidence: es.Confidence}
			byKey[k] = p
		}
		if s.SrcEnd == 0 {
			p.OpenEnded = true
		} else if s.SrcEnd >= s.SrcStart {
			p.Episodes += s.SrcEnd - s.SrcStart + 1
		}
		// confidenceRank counts from the strongest: a higher rank is weaker.
		if confidenceRank(es.Confidence) > confidenceRank(p.Confidence) {
			p.Confidence = es.Confidence
		}
	}
	out := make([]SeasonPlacement, 0, len(byKey))
	for _, p := range byKey {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Ordering != b.Ordering {
			return a.Ordering == OrderingAired
		}
		if a.Season != b.Season {
			return a.Season < b.Season
		}
		if a.AID != b.AID {
			return a.AID < b.AID
		}
		return kindRank(a.Kind) < kindRank(b.Kind)
	})
	return out
}
