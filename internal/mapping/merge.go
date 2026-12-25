package mapping

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
)

// Edge kinds: the classes of mapping for which sources are ranked.
const (
	EdgeEntry    = "anidb-entry"   // AniDB to AniList, MAL, Kitsu entries
	EdgeTVDBEp   = "anidb-tvdb-ep" // AniDB to TVDB episodes
	EdgeTMDBEp   = "anidb-tmdb-ep" // AniDB to TMDB TV episodes
	EdgeMovie    = "anidb-movie"   // AniDB to TMDB and IMDb movies
	EdgeAbsolute = "absolute"      // absolute numbering
)

// Origins of an effective segment.
const (
	OriginImport   = "import"
	OriginOverride = "override"
)

// Authority ranks sources per edge kind: the first name wins. A source that
// is not listed for an edge ranks after every listed one, in the order the
// datasets were passed to Merge.
type Authority map[string][]string

// DefaultAuthority returns the rank table: Animap first on every edge it
// covers, then the order of docs/research/mappings-and-parsing.md section
// 6.4. Animap is checked against AniDB's episode lists, TheTVDB's official
// order and TMDB before each release, and carries no TMDB TV placements or
// absolute numbering, so those two edges keep Anime-Lists first (ADR 0033).
func DefaultAuthority() Authority {
	return Authority{
		EdgeEntry:    {SourceAnimap, SourceAOD, SourceAniBridge},
		EdgeTVDBEp:   {SourceAnimap, SourceAnimeLists, SourceAniBridge},
		EdgeTMDBEp:   {SourceAnimeLists, SourceAniBridge},
		EdgeMovie:    {SourceAnimap, SourceAnimeLists, SourceAniBridge},
		EdgeAbsolute: {SourceAnimeLists},
	}
}

// yieldingAbsence reports whether an absence gives way to another source's
// placement whatever the ranks. Anime-Lists writes "-0" to cancel its own
// default, which is weaker evidence than another source naming an episode,
// and an Animap absence read from AniDB's episode list past the kind's last
// (NoteAnimapUnlisted) may be older than an episode AniDB lists now. Animap's
// other absences are stated placements and rank like any placement.
func yieldingAbsence(s *domain.Segment) bool {
	return s.State == StateAbsent && (s.Source != SourceAnimap || s.Note == NoteAnimapUnlisted)
}

// strength orders what one source says about an interval: 2 for a stated
// placement or absence, 1 for a placement that rests only on a default, 0
// for an absence that yields.
func (m *merger) strength(list []int) int {
	switch {
	case yieldingAbsence(m.segs[list[0]]):
		return 0
	case m.allDefault(list):
		return 1
	}
	return 2
}

// unlisted reports whether every row is an Animap absence read from AniDB's
// episode list. Such rows say nothing about a placement another source
// states, so they neither agree nor conflict with one.
func (m *merger) unlisted(list []int) bool {
	for _, i := range list {
		if s := m.segs[i]; s.State != StateAbsent || s.Source != SourceAnimap || s.Note != NoteAnimapUnlisted {
			return false
		}
	}
	return true
}

// EdgeKind returns the authority class of a segment.
func EdgeKind(s *domain.Segment) string {
	switch {
	case s.Ordering == OrderingAbsolute:
		return EdgeAbsolute
	case s.ObjKind == ObjMovie:
		return EdgeMovie
	case s.Provider == "tvdb":
		return EdgeTVDBEp
	case s.Provider == "tmdb":
		return EdgeTMDBEp
	}
	return EdgeEntry
}

// Override is a user correction keyed by AniDB coordinates.
//
// Action "replace" removes the effective segments in scope and adds Segments;
// "add" only adds; "suppress" only removes. The scope is AID plus Provider,
// narrowed by Kind (empty: every kind) and SrcStart..SrcEnd (both 0: every
// episode; SrcEnd 0 with SrcStart set: open ended).
type Override struct {
	Action           string // replace|add|suppress
	AID              int
	Kind             domain.EpKind
	SrcStart, SrcEnd int
	Provider         string
	Segments         []domain.Segment
	Reason           string
}

// EffectiveSegment is a segment the application resolves against.
type EffectiveSegment struct {
	domain.Segment
	Confidence string   // verified, agreed, single, default, conflict
	Origin     string   // "import" or "override"
	Sources    []string // every source that gives these coordinates, winner first
}

// Conflict records a losing row next to the row that beat it. The two sources
// are Winner.Source and Loser.Source.
type Conflict struct {
	AID              int
	Kind             domain.EpKind
	SrcStart, SrcEnd int // the AniDB episodes in dispute; SrcEnd 0 = open
	Provider         string
	Winner           domain.Segment
	Loser            domain.Segment
}

// Effective is the merged view of every dataset plus overrides.
type Effective struct {
	Anime     []domain.AnimeRecord // one per AID, sorted by AID
	Episodes  []domain.EpisodeRecord
	Segments  []EffectiveSegment
	Conflicts []Conflict
	Warnings  []string
	Stats     map[string]int

	// base holds, for every anime an override names, its segments as the
	// datasets gave them, so that WithOverrides can start from them again.
	base map[int][]EffectiveSegment
}

// Options tunes Merge.
type Options struct {
	Authority Authority  // nil: DefaultAuthority()
	Overrides []Override // applied last, in order
}

// Merge combines datasets with the default authority table and no overrides.
func Merge(datasets ...*Dataset) *Effective {
	return MergeWith(Options{}, datasets...)
}

// MergeWith combines datasets. For every (anime, kind, provider) it compares
// what each source says per AniDB episode range, keeps the highest-ranked
// source's rows, assigns a confidence, and records the losing rows of every
// disagreement in Effective.Conflicts.
func MergeWith(opts Options, datasets ...*Dataset) *Effective {
	auth := opts.Authority
	if auth == nil {
		auth = DefaultAuthority()
	}
	m := &merger{eff: &Effective{Stats: map[string]int{}}, auth: auth}
	for _, d := range datasets {
		if d == nil {
			continue
		}
		di := len(m.names)
		m.names = append(m.names, d.Source)
		for i := range d.Segments {
			m.segs = append(m.segs, &d.Segments[i])
			m.ds = append(m.ds, di)
		}
	}
	m.eff.Segments = make([]EffectiveSegment, 0, len(m.segs)) // about as many; growing to it copies the list many times
	m.run()
	e := m.eff
	e.Anime = mergeAnime(datasets)
	e.Episodes = mergeEpisodes(datasets)
	sortEffective(e.Segments)
	e.sortConflicts()
	e.count()
	return e.WithOverrides(opts.Overrides)
}

type merger struct {
	eff   *Effective
	auth  Authority
	names []string
	segs  []*domain.Segment
	ds    []int // dataset index per segment
}

func (m *merger) rank(edge string, di int) int {
	for i, name := range m.auth[edge] {
		if name == m.names[di] {
			return i
		}
	}
	return len(m.auth[edge]) + di
}

type groupKey struct {
	aid      int
	kind     domain.EpKind
	provider string
	objKind  string
	absolute bool
}

func keyOf(s *domain.Segment) groupKey {
	return groupKey{s.AID, s.Kind, s.Provider, s.ObjKind, s.Ordering == OrderingAbsolute}
}

func (m *merger) run() {
	order := make([]int, len(m.segs))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool {
		a, b := keyOf(m.segs[order[x]]), keyOf(m.segs[order[y]])
		if a.aid != b.aid {
			return a.aid < b.aid
		}
		if a.kind != b.kind {
			return kindRank(a.kind) < kindRank(b.kind)
		}
		if a.provider != b.provider {
			return a.provider < b.provider
		}
		if a.objKind != b.objKind {
			return a.objKind < b.objKind
		}
		if a.absolute != b.absolute {
			return a.absolute
		}
		return false
	})
	for i := 0; i < len(order); {
		j := i + 1
		k := keyOf(m.segs[order[i]])
		for j < len(order) && keyOf(m.segs[order[j]]) == k {
			j++
		}
		m.group(order[i:j])
		i = j
	}
}

func singleConfidence(s *domain.Segment) string {
	if s.State == StateDefault {
		return ConfDefault
	}
	return ConfSingle
}

// piece is a winner segment cut to one compared interval.
type piece struct {
	seg     domain.Segment
	orig    int // index into m.segs
	conf    string
	sources string // joined source names
}

// group merges the segments of one (anime, kind, provider, object kind,
// ordering class).
func (m *merger) group(idx []int) {
	first := m.ds[idx[0]]
	multi := false
	for _, i := range idx[1:] {
		if m.ds[i] != first {
			multi = true
			break
		}
	}
	if !multi {
		for _, i := range idx {
			s := m.segs[i]
			m.eff.Segments = append(m.eff.Segments, EffectiveSegment{
				Segment: *s, Confidence: singleConfidence(s), Origin: OriginImport, Sources: []string{s.Source},
			})
		}
		return
	}

	edge := EdgeKind(m.segs[idx[0]])
	// Breakpoints: within one elementary interval the set of covering
	// segments does not change.
	var bps []int
	for _, i := range idx {
		s := m.segs[i]
		bps = append(bps, s.SrcStart)
		if e := segEnd(s); e < inf {
			bps = append(bps, e+1)
		}
	}
	sort.Ints(bps)
	uniq := bps[:1]
	for _, b := range bps[1:] {
		if b != uniq[len(uniq)-1] {
			uniq = append(uniq, b)
		}
	}
	bps = uniq

	var pieces []piece
	atomic := map[int]*piece{} // segments that cannot be clipped
	var atomicOrder []int
	type conflictRun struct {
		winner, loser int
		a, b          int
	}
	var conflicts []conflictRun

	bySource := map[int][]int{}
	var sources []int
	for bi, a := range bps {
		b := inf
		if bi+1 < len(bps) {
			b = bps[bi+1] - 1
		}
		for k := range bySource {
			delete(bySource, k)
		}
		sources = sources[:0]
		stepped := false
		for _, i := range idx {
			s := m.segs[i]
			if a < s.SrcStart || b > segEnd(s) {
				continue
			}
			if _, ok := bySource[m.ds[i]]; !ok {
				sources = append(sources, m.ds[i])
			}
			bySource[m.ds[i]] = append(bySource[m.ds[i]], i)
			if !clippable(s) {
				stepped = true
			}
		}
		if len(sources) == 0 {
			continue
		}
		// Within one source an explicit absence gives way to a placement.
		for _, di := range sources {
			list := bySource[di]
			real := list[:0:0]
			for _, i := range list {
				if m.segs[i].State != StateAbsent {
					real = append(real, i)
				}
			}
			if len(real) > 0 && len(real) < len(list) {
				bySource[di] = real
			}
		}
		sort.Slice(sources, func(x, y int) bool { return m.rank(edge, sources[x]) < m.rank(edge, sources[y]) })
		// The best-ranked of the strongest sources wins: a stated placement
		// or a stated absence beats a placement that rests only on an
		// inherited default, which beats an absence that yields
		// (yieldingAbsence). Animap marks a target carried over from
		// Anime-Lists' default as such, and a stated placement elsewhere is
		// better evidence than that.
		winner, best := sources[0], -1
		for _, di := range sources {
			if st := m.strength(bySource[di]); st > best {
				winner, best = di, st
			}
		}
		placed := m.segs[bySource[winner][0]].State != StateAbsent
		perEpisode := stepped || a == b
		wsig := m.signature(bySource[winner], a, b, perEpisode)
		allDefault := m.allDefault(bySource[winner])
		conf := ""
		agreeing := []int{winner}
		for _, di := range sources {
			if di == winner || (placed && m.unlisted(bySource[di])) {
				continue
			}
			if m.signature(bySource[di], a, b, perEpisode) != wsig {
				conf = ConfConflict
				recorded := len(conflicts)
				for _, li := range bySource[di] {
					wi := bySource[winner][0]
					// A losing row that repeats one of the winner's rows is
					// not itself in dispute.
					same := false
					lsig := m.signature([]int{li}, a, b, perEpisode)
					for _, x := range bySource[winner] {
						if m.signature([]int{x}, a, b, perEpisode) == lsig {
							same = true
						}
					}
					if same {
						continue
					}
					if n := len(conflicts); n > 0 && conflicts[n-1].winner == wi && conflicts[n-1].loser == li && conflicts[n-1].b+1 == a {
						conflicts[n-1].b = b
						continue
					}
					conflicts = append(conflicts, conflictRun{wi, li, a, b})
				}
				if len(conflicts) == recorded {
					// Every losing row repeats one of the winner's: the loser
					// says less, as when Anime-Lists names one of the movies
					// Animap lists. Record each winning row it lacks.
					li := bySource[di][0]
					for _, wi := range bySource[winner] {
						wsig1 := m.signature([]int{wi}, a, b, perEpisode)
						missing := true
						for _, x := range bySource[di] {
							if m.signature([]int{x}, a, b, perEpisode) == wsig1 {
								missing = false
							}
						}
						if !missing {
							continue
						}
						if n := len(conflicts); n > 0 && conflicts[n-1].winner == wi && conflicts[n-1].loser == li && conflicts[n-1].b+1 == a {
							conflicts[n-1].b = b
							continue
						}
						conflicts = append(conflicts, conflictRun{wi, li, a, b})
					}
				}
				continue
			}
			agreeing = append(agreeing, di)
			if !m.allDefault(bySource[di]) {
				allDefault = false
			}
		}
		switch {
		case conf == ConfConflict:
		case len(agreeing) > 1 && !allDefault:
			conf = ConfAgreed
		case allDefault:
			conf = ConfDefault
		default:
			conf = ConfSingle
		}
		names := make([]string, len(agreeing))
		for i, di := range agreeing {
			names[i] = m.names[di]
		}
		srcNames := strings.Join(names, ",")

		for _, wi := range bySource[winner] {
			ws := m.segs[wi]
			if !clippable(ws) {
				p := atomic[wi]
				if p == nil {
					p = &piece{seg: *ws, orig: wi, conf: conf, sources: srcNames}
					atomic[wi] = p
					atomicOrder = append(atomicOrder, wi)
				} else if confSeverity(conf) > confSeverity(p.conf) {
					p.conf, p.sources = conf, srcNames
				}
				if len(p.seg.ProviderEpisodeIDs) == 0 && conf == ConfAgreed {
					for _, di := range agreeing[1:] {
						for _, oi := range bySource[di] {
							o := m.segs[oi]
							if len(o.ProviderEpisodeIDs) > 0 && o.SrcStart == ws.SrcStart && o.SrcEnd == ws.SrcEnd &&
								o.ExternalID == ws.ExternalID && o.Season == ws.Season && o.TgtStart == ws.TgtStart && o.TgtEnd == ws.TgtEnd {
								p.seg.ProviderEpisodeIDs = o.ProviderEpisodeIDs
							}
						}
					}
				}
				continue
			}
			p := piece{seg: clip(ws, a, b), orig: wi, conf: conf, sources: srcNames}
			if conf == ConfAgreed && p.seg.State == StateDefault {
				// Another source states the same placement outright.
				p.seg.State = StateMapped
			}
			if b < inf && len(p.seg.ProviderEpisodeIDs) != b-a+1 {
				p.seg.ProviderEpisodeIDs = nil
				// Borrow the provider's episode IDs from a source that agrees.
				if linear(ws) {
					for _, di := range agreeing[1:] {
						for _, oi := range bySource[di] {
							o := m.segs[oi]
							if !linear(o) || len(o.ProviderEpisodeIDs) == 0 {
								continue
							}
							if c := clip(o, a, b); len(c.ProviderEpisodeIDs) == b-a+1 && c.TgtStart == p.seg.TgtStart && c.ExternalID == p.seg.ExternalID && c.Season == p.seg.Season {
								p.seg.ProviderEpisodeIDs = c.ProviderEpisodeIDs
							}
						}
					}
				}
			} else if b >= inf {
				p.seg.ProviderEpisodeIDs = nil
			}
			pieces = append(pieces, p)
		}
	}

	// Rejoin neighbouring pieces of the same row that ended up alike.
	sort.SliceStable(pieces, func(x, y int) bool {
		if pieces[x].orig != pieces[y].orig {
			return pieces[x].orig < pieces[y].orig
		}
		return pieces[x].seg.SrcStart < pieces[y].seg.SrcStart
	})
	emit := func(p *piece) {
		m.eff.Segments = append(m.eff.Segments, EffectiveSegment{
			Segment: p.seg, Confidence: p.conf, Origin: OriginImport, Sources: strings.Split(p.sources, ","),
		})
	}
	for i := 0; i < len(pieces); {
		cur := pieces[i]
		j := i + 1
		for j < len(pieces) {
			nx := &pieces[j]
			if nx.orig != cur.orig || nx.conf != cur.conf || nx.sources != cur.sources || nx.seg.State != cur.seg.State ||
				cur.seg.SrcEnd == 0 || nx.seg.SrcStart != cur.seg.SrcEnd+1 {
				break
			}
			curLen := cur.seg.SrcEnd - cur.seg.SrcStart + 1
			ids := []string(nil)
			if nx.seg.SrcEnd != 0 && len(cur.seg.ProviderEpisodeIDs) == curLen &&
				len(nx.seg.ProviderEpisodeIDs) == nx.seg.SrcEnd-nx.seg.SrcStart+1 {
				ids = append(append(make([]string, 0, curLen+len(nx.seg.ProviderEpisodeIDs)), cur.seg.ProviderEpisodeIDs...), nx.seg.ProviderEpisodeIDs...)
			}
			cur.seg.SrcEnd, cur.seg.TgtEnd = nx.seg.SrcEnd, nx.seg.TgtEnd
			cur.seg.ProviderEpisodeIDs = ids
			j++
		}
		emit(&cur)
		i = j
	}
	for _, wi := range atomicOrder {
		emit(atomic[wi])
	}
	for _, c := range conflicts {
		w, l := m.segs[c.winner], m.segs[c.loser]
		cf := Conflict{AID: w.AID, Kind: w.Kind, SrcStart: c.a, Provider: w.Provider, Winner: *w, Loser: *l}
		if c.b < inf {
			cf.SrcEnd = c.b
		}
		if clippable(w) {
			cf.Winner = clip(w, c.a, c.b)
		}
		if clippable(l) {
			cf.Loser = clip(l, c.a, c.b)
		}
		m.eff.Conflicts = append(m.eff.Conflicts, cf)
	}
}

func confSeverity(c string) int {
	switch c {
	case ConfConflict:
		return 4
	case ConfDefault:
		return 3
	case ConfSingle:
		return 2
	case ConfAgreed:
		return 1
	}
	return 0
}

func (m *merger) allDefault(list []int) bool {
	for _, i := range list {
		if m.segs[i].State != StateDefault {
			return false
		}
	}
	return true
}

// perEpisodeCap bounds the episode-by-episode comparison of one interval.
const perEpisodeCap = 1024

// signature describes what a source says about source episodes a..b in a form
// that is equal for two sources exactly when they give the same coordinates.
func (m *merger) signature(list []int, a, b int, perEpisode bool) string {
	var parts []string
	if !perEpisode {
		for _, i := range list {
			s := m.segs[i]
			switch {
			case s.State == StateAbsent:
				parts = append(parts, "absent")
			case constTarget(s):
				parts = append(parts, "C|"+s.ExternalID+"|"+strconv.Itoa(s.TgtStart))
			default:
				parts = append(parts, "L|"+s.ExternalID+"|"+s.Ordering+"|"+seasonKey(s)+"|"+strconv.Itoa(s.TgtStart-s.SrcStart))
			}
		}
		sort.Strings(parts)
		return strings.Join(parts, ";")
	}
	end := b
	if end >= inf {
		end = a
	}
	if end-a > perEpisodeCap {
		end = a + perEpisodeCap
	}
	var sb strings.Builder
	for ep := a; ep <= end; ep++ {
		parts = parts[:0]
		for _, i := range list {
			s := m.segs[i]
			first, n, ok := targetRange(s, ep)
			if !ok {
				continue
			}
			for t := first; t < first+n; t++ {
				parts = append(parts, s.ExternalID+"|"+s.Ordering+"|"+seasonKey(s)+"|"+strconv.Itoa(t))
			}
		}
		if len(parts) == 0 {
			sb.WriteString("absent")
		} else {
			sort.Strings(parts)
			prev := ""
			for _, p := range parts {
				if p != prev {
					sb.WriteString(p)
					sb.WriteByte(';')
				}
				prev = p
			}
		}
		sb.WriteByte('/')
	}
	return sb.String()
}

func seasonKey(s *domain.Segment) string {
	if !s.HasSeason {
		return "-"
	}
	return strconv.Itoa(s.Season)
}

// WithOverrides returns the view with these overrides, applied in order, in
// place of the ones e was built with: the same as merging the datasets again
// with them, at the cost of one copy of the segment list. e does not change,
// so readers of it are not disturbed; the two share what no override touches.
// Build a new Index from the result.
func (e *Effective) WithOverrides(overrides []Override) *Effective {
	if len(overrides) == 0 && len(e.base) == 0 {
		return e
	}
	base := make(map[int][]EffectiveSegment)
	var segs []EffectiveSegment
	for _, ov := range overrides {
		if _, ok := base[ov.AID]; ok {
			continue
		}
		own, ok := e.base[ov.AID]
		if !ok {
			own = slices.Clone(e.SegmentsOf(ov.AID)) // a copy, not to keep all of e's segments alive
		}
		base[ov.AID] = own
		segs = append(segs, own...)
	}
	segs, warnings := applyOverrides(segs, overrides)
	changed := slices.Collect(maps.Keys(base))
	for aid, own := range e.base {
		if _, ok := base[aid]; !ok { // no longer overridden
			changed = append(changed, aid)
			segs = append(segs, own...)
		}
	}
	sortEffective(segs)
	slices.Sort(changed)

	out := &Effective{Anime: e.Anime, Episodes: e.Episodes, Conflicts: e.Conflicts, Warnings: warnings, base: base}
	out.Segments = make([]EffectiveSegment, 0, len(e.Segments)+len(segs))
	rest := e.Segments
	for _, aid := range changed {
		from, to := boundsOf(rest, aid)
		out.Segments = append(out.Segments, rest[:from]...)
		rest = rest[to:]
		from, to = boundsOf(segs, aid)
		out.Segments = append(out.Segments, segs[from:to]...)
	}
	out.Segments = append(out.Segments, rest...)
	out.count()
	out.Stats["episodes"] = e.Stats["episodes"] // the list itself may have been dropped
	return out
}

// boundsOf returns where the segments of one anime start and end in a sorted
// list.
func boundsOf(segs []EffectiveSegment, aid int) (from, to int) {
	from = sort.Search(len(segs), func(i int) bool { return segs[i].AID >= aid })
	to = from + sort.Search(len(segs)-from, func(i int) bool { return segs[from+i].AID > aid })
	return from, to
}

// SegmentsOf returns the segments of one anime, a part of Segments.
func (e *Effective) SegmentsOf(aid int) []EffectiveSegment {
	from, to := boundsOf(e.Segments, aid)
	return e.Segments[from:to:to]
}

// applyOverrides applies user overrides in order and returns the segments,
// unsorted, and a warning for every override or segment it ignored.
func applyOverrides(segs []EffectiveSegment, overrides []Override) (_ []EffectiveSegment, warnings []string) {
	for n, ov := range overrides {
		switch ov.Action {
		case "replace", "add", "suppress":
		default:
			warnings = append(warnings, fmt.Sprintf("override %d: unknown action %q ignored", n, ov.Action))
			continue
		}
		if ov.AID <= 0 || ov.Provider == "" {
			warnings = append(warnings, fmt.Sprintf("override %d: needs an AID and a provider, ignored", n))
			continue
		}
		if ov.Action != "add" {
			lo, hi := 1, inf
			if ov.SrcStart > 0 {
				lo = ov.SrcStart
				if ov.SrcEnd >= ov.SrcStart {
					hi = ov.SrcEnd
				}
			} else if ov.SrcEnd > 0 {
				hi = ov.SrcEnd
			}
			scope := intervalSet{{lo, hi}}
			kept := make([]EffectiveSegment, 0, len(segs))
			for _, es := range segs {
				if es.AID != ov.AID || es.Provider != ov.Provider || (ov.Kind != "" && es.Kind != ov.Kind) {
					kept = append(kept, es)
					continue
				}
				for _, rest := range cutAround(es.Segment, scope) {
					c := es
					c.Segment = rest
					kept = append(kept, c)
				}
			}
			segs = kept
		}
		if ov.Action == "suppress" {
			continue
		}
		for _, s := range ov.Segments {
			if s.AID == 0 {
				s.AID = ov.AID
			}
			if s.Kind == "" {
				s.Kind = ov.Kind
			}
			if s.Provider == "" {
				s.Provider = ov.Provider
			}
			if s.AID != ov.AID || s.Provider != ov.Provider || !domain.ValidKind(s.Kind) || s.SrcStart < 1 ||
				(s.SrcEnd != 0 && s.SrcEnd < s.SrcStart) {
				warnings = append(warnings, fmt.Sprintf("override %d: segment for aid %d %s %s %d-%d is outside the override or malformed, ignored",
					n, s.AID, s.Provider, s.Kind, s.SrcStart, s.SrcEnd))
				continue
			}
			if s.State == "" {
				s.State = StateMapped
			}
			if s.Source == "" {
				s.Source = SourceUser
			}
			if s.Note == "" {
				s.Note = ov.Reason
			}
			segs = append(segs, EffectiveSegment{
				Segment: s, Confidence: ConfVerified, Origin: OriginOverride, Sources: []string{s.Source},
			})
		}
	}
	return segs, warnings
}

func sortEffective(segs []EffectiveSegment) {
	sortLarge(segs, func(a, b *EffectiveSegment) bool { return segLess(&a.Segment, &b.Segment) })
}

func (e *Effective) sortConflicts() {
	sort.SliceStable(e.Conflicts, func(i, j int) bool {
		a, b := &e.Conflicts[i], &e.Conflicts[j]
		if a.AID != b.AID {
			return a.AID < b.AID
		}
		if a.Kind != b.Kind {
			return kindRank(a.Kind) < kindRank(b.Kind)
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		return a.SrcStart < b.SrcStart
	})
}

// count fills Stats.
func (e *Effective) count() {
	stats := map[string]int{
		"anime": len(e.Anime), "episodes": len(e.Episodes),
		"segments": len(e.Segments), "conflicts": len(e.Conflicts),
	}
	for i := range e.Segments {
		s := &e.Segments[i]
		stats["segments."+s.Provider+"."+s.State]++
		stats["confidence."+s.Confidence]++
	}
	for i := range e.Conflicts {
		stats["conflicts."+e.Conflicts[i].Provider]++
	}
	e.Stats = stats
}

// mergeAnime folds every dataset's records into one record per AID.
func mergeAnime(datasets []*Dataset) []domain.AnimeRecord {
	index := map[int]int{}
	var out []domain.AnimeRecord
	for _, d := range datasets {
		if d == nil {
			continue
		}
		for i := range d.Anime {
			a := &d.Anime[i]
			oi, ok := index[a.AID]
			if !ok {
				index[a.AID] = len(out)
				c := *a
				c.Titles = append([]domain.Title(nil), a.Titles...)
				c.Links = append([]domain.AnimeLink(nil), a.Links...)
				if a.Last != nil {
					c.Last = make(map[domain.EpKind]int, len(a.Last))
					for k, v := range a.Last {
						c.Last[k] = v
					}
				}
				out = append(out, c)
				continue
			}
			o := &out[oi]
			if o.Type == "" {
				o.Type = a.Type
			}
			if o.Year == 0 {
				o.Year = a.Year
			}
			if !strings.Contains(","+o.Source+",", ","+a.Source+",") {
				o.Source += "," + a.Source
			}
		titles:
			for _, t := range a.Titles {
				for _, x := range o.Titles {
					if x == t {
						continue titles
					}
				}
				o.Titles = append(o.Titles, t)
			}
			for k, v := range a.Last {
				if o.Last == nil {
					o.Last = map[domain.EpKind]int{}
				}
				if v > o.Last[k] {
					o.Last[k] = v
				}
			}
			o.Links = dedupeLinks(append(o.Links, a.Links...))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].AID < out[j].AID })
	return out
}

// mergeEpisodes unions episode records, keeping the first record with an EID.
func mergeEpisodes(datasets []*Dataset) []domain.EpisodeRecord {
	var with []*Dataset
	for _, d := range datasets {
		if d != nil && len(d.Episodes) > 0 {
			with = append(with, d)
		}
	}
	if len(with) == 0 {
		return nil
	}
	if len(with) == 1 {
		return append([]domain.EpisodeRecord(nil), with[0].Episodes...)
	}
	index := map[domain.EpisodeRef]int{}
	var out []domain.EpisodeRecord
	for _, d := range with {
		for _, ep := range d.Episodes {
			if i, ok := index[ep.Ref]; ok {
				if out[i].EID == 0 && ep.EID != 0 {
					out[i] = ep
				}
				continue
			}
			index[ep.Ref] = len(out)
			out = append(out, ep)
		}
	}
	return out
}
