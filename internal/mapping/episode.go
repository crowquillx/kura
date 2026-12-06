package mapping

import (
	"sort"
	"strconv"

	"github.com/crowquillx/kura/internal/domain"
)

// Shapes of a Resolution: how one AniDB episode lies on a provider's
// episodes.
const (
	// ShapeOneToOne: the AniDB episode is exactly one provider episode (or
	// one movie) and nothing else shares it.
	ShapeOneToOne = "one_to_one"
	// ShapeOneToMany: the AniDB episode spans several provider episodes.
	ShapeOneToMany = "one_to_many"
	// ShapeManyToOne: the AniDB episode is part of one provider episode;
	// the other parts may belong to another anime.
	ShapeManyToOne = "many_to_one"
	// ShapeAmbiguous: the datasets file the episode in two places.
	ShapeAmbiguous = "ambiguous"
	// ShapeNone: there is no placement to describe.
	ShapeNone = "none"
)

// StateUnknown is the state of a Resolution when no segment covers the
// episode at the provider. It is not a segment state.
const StateUnknown = "unknown"

// Placement is one episode of a provider series in the aired order.
type Placement struct {
	ExternalID string
	Season     int
	Number     int
	// EpisodeID is the provider's own ID of the episode, "" when the
	// datasets do not supply it.
	EpisodeID string
}

// Resolution is the normalised answer to "where is this AniDB episode at
// this provider, and does it stand alone there". A caller that needs the
// provider episode to be the same piece of video as the AniDB episode (for
// timings, say) uses Series only when Shape is ShapeOneToOne.
type Resolution struct {
	Provider string
	// State is StateMapped, StateDefault, StateAbsent or StateUnknown.
	State string
	// Confidence is the confidence of the segment the answer rests on, the
	// weakest one when several do, and "" when State is StateUnknown.
	Confidence string
	Shape      string
	// Series is set only for ShapeOneToOne on a series.
	Series *Placement
	// Episodes lists the provider episodes involved for ShapeOneToMany,
	// ShapeManyToOne and ShapeAmbiguous.
	Episodes []Placement
	// PartIndex and PartCount: for ShapeOneToMany, 1 and the number of
	// provider episodes the AniDB episode spans; for ShapeManyToOne, the
	// place of the AniDB episode among the AniDB episodes that share the
	// provider episode (ordered by anime, kind and number) and how many
	// they are. 0 otherwise.
	PartIndex, PartCount int
	// MovieID is the provider's movie ID when the episode is a movie there
	// and the datasets name exactly one movie.
	MovieID string
	// Sources are the datasets that state the placement, winner first.
	Sources []string
}

// confidenceRank orders confidences from strongest to weakest.
func confidenceRank(c string) int {
	for i, v := range []string{ConfVerified, ConfAgreed, ConfSingle, ConfDerived, ConfDefault, ConfConflict} {
		if v == c {
			return i
		}
	}
	return 99
}

func placementKey(ps []Placement) string {
	k := ""
	for _, p := range ps {
		k += p.ExternalID + "/" + strconv.Itoa(p.Season) + "/" + strconv.Itoa(p.Number) + ";"
	}
	return k
}

// ResolveEpisode says where one AniDB episode sits at a provider ("tmdb" or
// "tvdb") in the aired order, and what shares that place. It reads the
// index only and decides nothing a caller could not check: an episode filed
// in two places is ShapeAmbiguous, never the first of them.
func (ix *Index) ResolveEpisode(ref domain.EpisodeRef, provider string) Resolution {
	res := Resolution{Provider: provider, State: StateUnknown, Shape: ShapeNone, Sources: []string{}}
	type candidate struct {
		es  *EffectiveSegment
		eps []Placement
	}
	var series []candidate
	var movies, absent, other []*EffectiveSegment
	for _, i := range ix.bySrc[srcKey{ref.AID, ref.Kind}] {
		es := &ix.segs[i]
		s := &es.Segment
		if s.Provider != provider || !covers(s, ref.Number) {
			continue
		}
		switch {
		case s.State == StateAbsent:
			absent = append(absent, es)
		case s.ObjKind == ObjMovie:
			movies = append(movies, es)
		case s.ObjKind == ObjSeries && s.Ordering == OrderingAired && s.HasSeason:
			first, n, ok := targetRange(s, ref.Number)
			if !ok {
				continue
			}
			ids := s.ProviderEpisodeIDs
			if constTarget(s) {
				ids = nil
			}
			eps := make([]Placement, 0, n)
			for num := first; num < first+n; num++ {
				p := Placement{ExternalID: s.ExternalID, Season: s.Season, Number: num}
				if off := num - s.TgtStart; off >= 0 && off < len(ids) {
					p.EpisodeID = ids[off]
				}
				eps = append(eps, p)
			}
			series = append(series, candidate{es, eps})
		default:
			other = append(other, es)
		}
	}
	// rest sets the state, the confidence and the sources from the
	// segments an answer rests on.
	rest := func(segs ...*EffectiveSegment) {
		res.State, res.Confidence = StateMapped, ""
		seen := map[string]bool{}
		for _, es := range segs {
			if es.State == StateDefault || (es.State == StateAbsent && res.State == StateMapped) {
				res.State = es.State
			}
			if res.Confidence == "" || confidenceRank(es.Confidence) > confidenceRank(res.Confidence) {
				res.Confidence = es.Confidence
			}
			for _, src := range es.Sources {
				if !seen[src] {
					seen[src] = true
					res.Sources = append(res.Sources, src)
				}
			}
		}
	}

	// A movie, when the datasets name exactly one.
	movieIDs := map[string]bool{}
	for _, es := range movies {
		movieIDs[es.ExternalID] = true
	}
	if len(movieIDs) == 1 {
		res.MovieID = movies[0].ExternalID
	}

	if len(series) > 0 {
		distinct := map[string]bool{}
		var segs []*EffectiveSegment
		for _, c := range series {
			segs = append(segs, c.es)
			if k := placementKey(c.eps); !distinct[k] {
				distinct[k] = true
				res.Episodes = append(res.Episodes, c.eps...)
			}
		}
		rest(segs...)
		switch {
		case len(distinct) > 1:
			res.Shape = ShapeAmbiguous
		case len(res.Episodes) > 1:
			res.Shape, res.PartIndex, res.PartCount = ShapeOneToMany, 1, len(res.Episodes)
		default:
			ep := res.Episodes[0]
			sharers := ix.sharers(ref, ix.FromProvider(provider, ep.ExternalID, ep.Season, ep.Number))
			if len(sharers) > 1 {
				res.Shape, res.PartCount = ShapeManyToOne, len(sharers)
				res.PartIndex = indexOfRef(sharers, ref) + 1
			} else {
				res.Shape, res.Series, res.Episodes = ShapeOneToOne, &ep, nil
			}
		}
		return res
	}
	switch {
	case len(movieIDs) == 1:
		rest(movies...)
		sharers := ix.sharers(ref, ix.FromEntry(provider, ObjMovie, res.MovieID, 0))
		if len(sharers) > 1 {
			res.Shape, res.PartCount = ShapeManyToOne, len(sharers)
			res.PartIndex = indexOfRef(sharers, ref) + 1
		} else {
			res.Shape = ShapeOneToOne
		}
	case len(movieIDs) > 1:
		rest(movies...)
		res.Shape = ShapeAmbiguous
	case len(absent) > 0:
		rest(absent...)
		res.State = StateAbsent
	case len(other) > 0:
		// Placed in an absolute or entry numbering only: there is a state
		// to report and no aired episode to name.
		rest(other...)
	}
	return res
}

// sharers lists the AniDB episodes behind a provider object, ref among
// them, ordered by anime, kind and number.
func (ix *Index) sharers(ref domain.EpisodeRef, matches []Match) []domain.EpisodeRef {
	seen := map[domain.EpisodeRef]bool{ref: true}
	out := []domain.EpisodeRef{ref}
	for _, m := range matches {
		for _, r := range m.Refs {
			if !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.AID != b.AID {
			return a.AID < b.AID
		}
		if a.Kind != b.Kind {
			return kindRank(a.Kind) < kindRank(b.Kind)
		}
		return a.Number < b.Number
	})
	return out
}

func indexOfRef(refs []domain.EpisodeRef, ref domain.EpisodeRef) int {
	for i, r := range refs {
		if r == ref {
			return i
		}
	}
	return -1
}

// TMDBSeries returns the TMDB series an anime is tied to by its links, ""
// when the datasets name none. With several, the first in dataset order is
// returned.
func (ix *Index) TMDBSeries(aid int) string {
	a := ix.anime[aid]
	if a == nil {
		return ""
	}
	for _, l := range a.Links {
		if l.Provider == "tmdb" && l.ObjKind == ObjSeries && l.ExternalID != "" {
			return l.ExternalID
		}
	}
	return ""
}

// TMDBSeason returns the TMDB series and season that hold an anime's first
// regular episode in TMDB's aired order, and whether a regular episode of
// another AniDB anime is placed in that season too. ok is false when the
// datasets place that episode in no TMDB season, in two places, or in
// season 0: an anime TMDB files among the specials has no season of its
// own.
func (ix *Index) TMDBSeason(aid int) (series string, season int, shared, ok bool) {
	for _, t := range ix.ToProvider(domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: 1}, "tmdb", OrderingAired) {
		s := t.Segment
		if t.State == StateAbsent || len(t.Episodes) == 0 || !s.HasSeason || s.ObjKind != ObjSeries {
			continue
		}
		if ok && (s.ExternalID != series || s.Season != season) {
			return "", 0, false, false
		}
		series, season, ok = s.ExternalID, s.Season, true
	}
	if !ok || season == 0 {
		return "", 0, false, false
	}
	for _, i := range ix.byObj[objKey{"tmdb", series}] {
		s := &ix.segs[i].Segment
		if s.AID != aid && s.Kind == domain.KindRegular && s.Ordering == OrderingAired && s.HasSeason && s.Season == season && s.State != StateAbsent {
			shared = true
			break
		}
	}
	return series, season, shared, true
}

// TMDBSeasonExact returns the TMDB series and season that hold every
// regular episode 1..last of an anime under its AniDB number, with no
// other anime's regular episodes in that season. A media server that
// numbers the anime's files by TMDB then puts each file on the episode it
// is. ok is false when any episode is placed elsewhere, twice, under
// another number, not at all, or when last is below 1.
func (ix *Index) TMDBSeasonExact(aid, last int) (series string, season int, ok bool) {
	series, season, shared, ok := ix.TMDBSeason(aid)
	if !ok || shared || last < 1 || last > 5000 {
		return "", 0, false
	}
	for n := 1; n <= last; n++ {
		placed := false
		for _, t := range ix.ToProvider(domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n}, "tmdb", OrderingAired) {
			if t.State == StateAbsent || t.Segment.ObjKind != ObjSeries {
				continue
			}
			if t.Segment.ExternalID != series || len(t.Episodes) != 1 || t.Episodes[0].Season != season || t.Episodes[0].Number != n {
				return "", 0, false
			}
			placed = true
		}
		if !placed {
			return "", 0, false
		}
	}
	return series, season, true
}

// TMDBSeriesSeasons lists the seasons above 0 of a TMDB series in which the
// datasets place regular episodes of any anime (aired order), sorted, and
// whether they place a regular episode of aid in one of those seasons.
// Season 0 is left out: an anime TMDB files among the specials has no
// numbered season there that a file could land on.
func (ix *Index) TMDBSeriesSeasons(series string, aid int) (seasons []int, placesAID bool) {
	seen := map[int]bool{}
	for _, p := range ix.SeriesPlacements("tmdb", series) {
		if p.Kind != domain.KindRegular || p.Ordering != OrderingAired {
			continue
		}
		if p.Season < 1 {
			continue
		}
		placesAID = placesAID || p.AID == aid
		if !seen[p.Season] {
			seen[p.Season] = true
			seasons = append(seasons, p.Season)
		}
	}
	sort.Ints(seasons)
	return seasons, placesAID
}
