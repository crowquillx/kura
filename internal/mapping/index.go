package mapping

import (
	"sort"

	"github.com/crowquillx/kura/internal/domain"
)

// Target is one answer to "where is this AniDB episode at the provider".
type Target struct {
	// Episodes lists the provider episodes the AniDB episode covers. It has
	// several elements when one AniDB episode spans several provider episodes
	// and is empty when State is "absent".
	Episodes []domain.ProviderEpisode
	// EpisodeIDs holds the provider's own episode IDs, parallel to Episodes,
	// when the datasets supply them; otherwise it is nil.
	EpisodeIDs []string
	State      string
	Confidence string
	Segment    domain.Segment
}

// Match is one answer to "which AniDB episode is this provider episode".
type Match struct {
	// Refs lists every AniDB episode of the matched segment that shares the
	// provider episode. It has several elements when several AniDB episodes
	// are one provider episode.
	Refs []domain.EpisodeRef
	// PartIndex and PartCount place the provider episode inside the AniDB
	// episode: 2 and 4 mean "the second of four provider episodes that
	// together are Refs[0]". Both are 1 unless one AniDB episode spans
	// several provider episodes.
	PartIndex, PartCount int
	State                string
	Confidence           string
	Segment              domain.Segment
}

type srcKey struct {
	aid  int
	kind domain.EpKind
}

type objKey struct{ provider, id string }

// Index answers lookups in both directions over a set of effective segments.
// It is immutable after NewIndex and safe for concurrent readers.
type Index struct {
	segs  []EffectiveSegment
	bySrc map[srcKey][]int32
	byObj map[objKey][]int32
	anime map[int]*domain.AnimeRecord
	byExt map[objKey][]int
	// byExtKind narrows byExt by object kind: TMDB uses separate ID spaces
	// for TV series and movies.
	byExtKind map[[3]string][]int
}

// NewIndex builds an Index. The Effective must not be modified afterwards.
func NewIndex(e *Effective) *Index {
	ix := &Index{
		segs:      e.Segments,
		bySrc:     make(map[srcKey][]int32, len(e.Anime)),
		byObj:     make(map[objKey][]int32, len(e.Anime)),
		anime:     make(map[int]*domain.AnimeRecord, len(e.Anime)),
		byExt:     map[objKey][]int{},
		byExtKind: map[[3]string][]int{},
	}
	addExt := func(provider, kind, id string, aid int) {
		if id == "" {
			return
		}
		k := objKey{provider, id}
		if l := ix.byExt[k]; len(l) == 0 || l[len(l)-1] != aid {
			ix.byExt[k] = append(l, aid)
		}
		k3 := [3]string{provider, kind, id}
		if l := ix.byExtKind[k3]; len(l) == 0 || l[len(l)-1] != aid {
			ix.byExtKind[k3] = append(l, aid)
		}
	}
	for i := range e.Anime {
		a := &e.Anime[i]
		ix.anime[a.AID] = a
		for _, l := range a.Links {
			addExt(l.Provider, l.ObjKind, l.ExternalID, a.AID)
		}
	}
	for i := range e.Segments {
		s := &e.Segments[i]
		sk := srcKey{s.AID, s.Kind}
		ix.bySrc[sk] = append(ix.bySrc[sk], int32(i))
		if s.ExternalID != "" {
			ok := objKey{s.Provider, s.ExternalID}
			ix.byObj[ok] = append(ix.byObj[ok], int32(i))
			if s.State != StateAbsent {
				addExt(s.Provider, s.ObjKind, s.ExternalID, s.AID)
			}
		}
	}
	for k, l := range ix.byExt {
		ix.byExt[k] = sortUnique(l)
	}
	for k, l := range ix.byExtKind {
		ix.byExtKind[k] = sortUnique(l)
	}
	return ix
}

func sortUnique(l []int) []int {
	sort.Ints(l)
	out := l[:0]
	for i, v := range l {
		if i == 0 || v != l[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// ToProvider returns where an AniDB episode sits at a provider. An empty
// provider or ordering matches any. Every effective segment that covers the
// episode yields one Target, so an episode filed in two places, or known to
// be absent, is reported as such; nil means the datasets say nothing.
func (ix *Index) ToProvider(ref domain.EpisodeRef, provider, ordering string) []Target {
	var out []Target
	for _, i := range ix.bySrc[srcKey{ref.AID, ref.Kind}] {
		es := &ix.segs[i]
		s := &es.Segment
		if (provider != "" && s.Provider != provider) || (ordering != "" && s.Ordering != ordering) || !covers(s, ref.Number) {
			continue
		}
		t := Target{State: s.State, Confidence: es.Confidence, Segment: *s}
		if first, n, ok := targetRange(s, ref.Number); ok {
			t.Episodes = make([]domain.ProviderEpisode, 0, n)
			ids := s.ProviderEpisodeIDs
			haveIDs := len(ids) > 0 && !constTarget(s)
			for num := first; num < first+n; num++ {
				pe := domain.ProviderEpisode{Provider: s.Provider, ExternalID: s.ExternalID, Ordering: s.Ordering, Number: num}
				if s.HasSeason {
					pe.Season = s.Season
				}
				t.Episodes = append(t.Episodes, pe)
				if off := num - s.TgtStart; haveIDs && off >= 0 && off < len(ids) {
					t.EpisodeIDs = append(t.EpisodeIDs, ids[off])
				} else {
					haveIDs = false
				}
			}
			if !haveIDs {
				t.EpisodeIDs = nil
			}
		} else if s.State != StateAbsent {
			continue
		}
		out = append(out, t)
	}
	return out
}

// FromProvider returns the AniDB episodes behind one aired episode of a
// provider series. Matches may lie in several AniDB anime, and one anime may
// match through several segments; all are returned, ordered by AID, kind and
// episode. The caller decides, the resolver never picks.
func (ix *Index) FromProvider(provider, externalID string, season, number int) []Match {
	var out []Match
	for _, i := range ix.byObj[objKey{provider, externalID}] {
		es := &ix.segs[i]
		s := &es.Segment
		if s.ObjKind != ObjSeries || s.Ordering != OrderingAired || !s.HasSeason || s.Season != season {
			continue
		}
		if m, ok := matchAt(es, number); ok {
			out = append(out, m)
		}
	}
	return ix.settle(out)
}

// extrapolated reports whether a match lies on the open tail of a segment,
// past the last episode the anime is known to have.
func (ix *Index) extrapolated(m *Match) bool {
	if m.Segment.SrcEnd != 0 {
		return false
	}
	a := ix.anime[m.Segment.AID]
	return a != nil && a.Last != nil && m.Refs[0].Number > a.Last[m.Segment.Kind]
}

// settle orders matches and drops extrapolated ones when a match on known
// episodes exists. An open-ended default such as "season 1, from episode 1"
// runs past the end of a first cour and would otherwise claim every episode
// of the second. When nothing else matches, the extrapolated match is kept:
// the anime may have gained episodes since the dataset was built.
func (ix *Index) settle(ms []Match) []Match {
	solid := 0
	for i := range ms {
		if !ix.extrapolated(&ms[i]) {
			solid++
		}
	}
	if solid > 0 && solid < len(ms) {
		kept := ms[:0]
		for i := range ms {
			if !ix.extrapolated(&ms[i]) {
				kept = append(kept, ms[i])
			}
		}
		ms = kept
	}
	sortMatches(ms)
	return ms
}

func matchAt(es *EffectiveSegment, number int) (Match, bool) {
	s := &es.Segment
	first, n, pi, pc, ok := sourceRange(s, number)
	if !ok {
		return Match{}, false
	}
	m := Match{PartIndex: pi, PartCount: pc, State: s.State, Confidence: es.Confidence, Segment: *s}
	m.Refs = make([]domain.EpisodeRef, n)
	for k := range m.Refs {
		m.Refs[k] = domain.EpisodeRef{AID: s.AID, Kind: s.Kind, Number: first + k}
	}
	return m, true
}

func sortMatches(ms []Match) {
	sort.SliceStable(ms, func(i, j int) bool {
		a, b := ms[i].Refs[0], ms[j].Refs[0]
		if a.AID != b.AID {
			return a.AID < b.AID
		}
		if a.Kind != b.Kind {
			return kindRank(a.Kind) < kindRank(b.Kind)
		}
		return a.Number < b.Number
	})
}

// FromAbsolute returns the AniDB episodes behind an absolute episode number
// of a provider series.
//
// When the series has segments with ordering "absolute" they alone answer.
// Otherwise the position is derived: the series' aired seasons 1..N are
// walked in order, each season's length taken from the furthest provider
// episode its segments reach (open-ended segments are closed with
// AnimeRecord.Last), and the season and episode found that way are looked up
// as in FromProvider. Derived matches carry Confidence "derived". The walk
// stops, and nil is returned, at a season whose length is unknown or missing;
// only the last season may be open ended.
func (ix *Index) FromAbsolute(provider, externalID string, absolute int) []Match {
	if absolute < 1 {
		return nil
	}
	idx := ix.byObj[objKey{provider, externalID}]
	var out []Match
	hasAbsolute := false
	for _, i := range idx {
		es := &ix.segs[i]
		if es.ObjKind != ObjSeries || es.Ordering != OrderingAbsolute {
			continue
		}
		hasAbsolute = true
		if m, ok := matchAt(es, absolute); ok {
			out = append(out, m)
		}
	}
	if hasAbsolute {
		return ix.settle(out)
	}

	type seasonInfo struct {
		length  int
		open    bool // some segment has no stated end
		unknown bool // ... and the anime's episode count is not known either
	}
	seasons := map[int]*seasonInfo{}
	maxSeason := 0
	for _, i := range idx {
		s := &ix.segs[i].Segment
		if s.ObjKind != ObjSeries || s.Ordering != OrderingAired || !s.HasSeason || s.Season < 1 || s.State == StateAbsent {
			continue
		}
		si := seasons[s.Season]
		if si == nil {
			si = &seasonInfo{}
			seasons[s.Season] = si
		}
		if s.Season > maxSeason {
			maxSeason = s.Season
		}
		if s.SrcEnd == 0 {
			si.open = true
		}
		end, ok := ix.targetEnd(s)
		if !ok {
			si.unknown = true
			continue
		}
		if end == 0 {
			continue // the anime has no episodes in this segment
		}
		if end > si.length {
			si.length = end
		}
	}
	rest := absolute
	for season := 1; season <= maxSeason; season++ {
		si := seasons[season]
		if si == nil {
			return nil
		}
		last := season == maxSeason
		if si.unknown && !last {
			return nil
		}
		// An open last season may have grown past what the datasets know:
		// nothing follows it, so the remainder is an episode of it.
		if !si.unknown && rest > si.length && !(last && si.open) {
			rest -= si.length
			continue
		}
		out = ix.FromProvider(provider, externalID, season, rest)
		for k := range out {
			out[k].Confidence = ConfDerived
		}
		return out
	}
	return nil
}

// targetEnd returns the last provider episode a segment reaches. An
// open-ended segment is closed with AnimeRecord.Last; the result is 0 when
// the anime is known to have no episode in the segment, and ok is false when
// the end cannot be known.
func (ix *Index) targetEnd(s *domain.Segment) (end int, ok bool) {
	if s.TgtEnd > 0 {
		return s.TgtEnd, true
	}
	last := s.SrcEnd
	if last == 0 {
		a := ix.anime[s.AID]
		if a == nil || a.Last == nil {
			return 0, false
		}
		if last = a.Last[s.Kind]; last < s.SrcStart {
			return 0, true
		}
	}
	first, n, ok := targetRange(s, last)
	if !ok {
		return 0, false
	}
	return first + n - 1, true
}

// maxEntryRefs bounds the episodes listed for a whole-object match.
const maxEntryRefs = 2000

// FromEntry returns the AniDB episodes behind an object addressed as a whole
// rather than by season: a movie ("tmdb" or "imdb", objKind "movie") or an
// entry ("anilist" or "mal", objKind "anime"). number selects one episode
// inside an entry whose inner numbering is known; 0 asks for the whole
// object. For a whole object each segment yields one Match whose Refs list
// its AniDB episodes; an open-ended segment is closed with AnimeRecord.Last,
// or lists only its first episode when that is unknown.
func (ix *Index) FromEntry(provider, objKind, externalID string, number int) []Match {
	var out []Match
	for _, i := range ix.byObj[objKey{provider, externalID}] {
		es := &ix.segs[i]
		s := &es.Segment
		if s.ObjKind != objKind || s.Ordering != OrderingEntry || s.State == StateAbsent {
			continue
		}
		if number > 0 && !constTarget(s) {
			if m, ok := matchAt(es, number); ok {
				out = append(out, m)
			}
			continue
		}
		end := s.SrcEnd
		if end == 0 {
			end = s.SrcStart
			if a := ix.anime[s.AID]; a != nil && a.Last[s.Kind] > end {
				end = a.Last[s.Kind]
			}
		}
		if end-s.SrcStart >= maxEntryRefs {
			end = s.SrcStart + maxEntryRefs - 1
		}
		m := Match{PartIndex: 1, PartCount: 1, State: s.State, Confidence: es.Confidence, Segment: *s}
		for ep := s.SrcStart; ep <= end; ep++ {
			m.Refs = append(m.Refs, domain.EpisodeRef{AID: s.AID, Kind: s.Kind, Number: ep})
		}
		out = append(out, m)
	}
	sortMatches(out)
	return out
}

// AnimeByExternal returns the AniDB anime tied to a provider object, by link
// or by any episode placed there, sorted by AID. TMDB numbers TV series and
// movies separately; use AnimeByExternalKind to tell them apart.
func (ix *Index) AnimeByExternal(provider, externalID string) []int {
	return append([]int(nil), ix.byExt[objKey{provider, externalID}]...)
}

// AnimeByExternalKind is AnimeByExternal narrowed to one object kind
// ("series", "movie" or "anime").
func (ix *Index) AnimeByExternalKind(provider, objKind, externalID string) []int {
	return append([]int(nil), ix.byExtKind[[3]string{provider, objKind, externalID}]...)
}

// Links returns the provider objects an AniDB anime is tied to.
func (ix *Index) Links(aid int) []domain.AnimeLink {
	a := ix.anime[aid]
	if a == nil {
		return nil
	}
	return append([]domain.AnimeLink(nil), a.Links...)
}

// Anime returns the merged record of an AniDB anime.
func (ix *Index) Anime(aid int) (domain.AnimeRecord, bool) {
	a := ix.anime[aid]
	if a == nil {
		return domain.AnimeRecord{}, false
	}
	return *a, true
}
