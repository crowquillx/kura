package mapping

import (
	"bufio"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
)

type alXMLAnime struct {
	AniDBID       string         `xml:"anidbid,attr"`
	TVDBID        string         `xml:"tvdbid,attr"`
	DefaultSeason string         `xml:"defaulttvdbseason,attr"`
	EpisodeOffset string         `xml:"episodeoffset,attr"`
	TMDBTV        string         `xml:"tmdbtv,attr"`
	TMDBSeason    string         `xml:"tmdbseason,attr"`
	TMDBOffset    string         `xml:"tmdboffset,attr"`
	TMDBID        string         `xml:"tmdbid,attr"`
	IMDBID        string         `xml:"imdbid,attr"`
	Name          string         `xml:"name"`
	Mappings      []alXMLMapping `xml:"mapping-list>mapping"`
}

type alXMLMapping struct {
	Attrs []xml.Attr `xml:",any,attr"`
	Text  string     `xml:",chardata"`
}

func (m *alXMLMapping) attr(name string) (string, bool) {
	for _, a := range m.Attrs {
		if a.Name.Local == name {
			return strings.TrimSpace(a.Value), true
		}
	}
	return "", false
}

// alTarget is one provider coordinate named by a pair. num == 0 means "not
// at this provider".
type alTarget struct{ season, num int }

// alRange is a start/end/offset row. end == inf for an open range.
type alRange struct{ start, end, season, tgtStart int }

type alKindData struct {
	pairs  map[int][]alTarget
	ranges []alRange
}

// alData holds the mapping rows of one anime for one provider, by AniDB kind.
type alData map[domain.EpKind]*alKindData

func (d alData) kind(k domain.EpKind) *alKindData {
	kd := d[k]
	if kd == nil {
		kd = &alKindData{pairs: map[int][]alTarget{}}
		d[k] = kd
	}
	return kd
}

// alMarkerTypes maps a non-numeric tvdbid marker to an anime type.
var alMarkerTypes = map[string]string{
	"movie":       "Movie",
	"ova":         "OVA",
	"tv special":  "Special",
	"web":         "ONA",
	"music video": "Music Video",
	"other":       "Other",
}

// decodeSeason0 turns a number from an anidbseason="0" row into an AniDB kind
// and number. Anime-Lists uses the AniDB/HAMA bands: 1-100 specials, 101-200
// credits, 201-300 trailers, 301-400 parodies, 401 and up others.
func decodeSeason0(n int) (domain.EpKind, int) {
	switch {
	case n <= 100:
		return domain.KindSpecial, n
	case n <= 200:
		return domain.KindCredit, n - 100
	case n <= 300:
		return domain.KindTrailer, n - 200
	case n <= 400:
		return domain.KindParody, n - 300
	}
	return domain.KindOther, n - 400
}

// ParseAnimeLists parses Anime-Lists' anime-list-master.xml (the shorter
// anime-list.xml and anime-list-full.xml have the same shape).
//
// An error is returned only when the XML itself cannot be read. Rows with
// unusable values are skipped and reported in Dataset.Warnings.
func ParseAnimeLists(r io.Reader) (*Dataset, error) {
	ds := &Dataset{Source: SourceAnimeLists, Stats: map[string]int{}}
	dec := xml.NewDecoder(bufio.NewReaderSize(r, 1<<16))
	sawRoot := false
	seen := map[int]bool{}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("anime-lists: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if !sawRoot {
			if se.Name.Local != "anime-list" {
				return nil, fmt.Errorf("anime-lists: root element is <%s>, want <anime-list>", se.Name.Local)
			}
			sawRoot = true
			continue
		}
		if se.Name.Local != "anime" {
			if err := dec.Skip(); err != nil {
				return nil, fmt.Errorf("anime-lists: %w", err)
			}
			continue
		}
		var a alXMLAnime
		if err := dec.DecodeElement(&a, &se); err != nil {
			return nil, fmt.Errorf("anime-lists: %w", err)
		}
		ds.Stats["anime_elements"]++
		aid, err := strconv.Atoi(strings.TrimSpace(a.AniDBID))
		if err != nil || aid <= 0 {
			ds.warnf("anime with anidbid=%q skipped: not a positive number", a.AniDBID)
			continue
		}
		if seen[aid] {
			ds.warnf("aid %d: duplicate <anime> element skipped", aid)
			continue
		}
		seen[aid] = true
		alAnime(ds, aid, &a)
	}
	if !sawRoot {
		return nil, fmt.Errorf("anime-lists: no <anime-list> element")
	}
	ds.finish()
	return ds, nil
}

func alAnime(ds *Dataset, aid int, a *alXMLAnime) {
	rec := domain.AnimeRecord{AID: aid, Source: SourceAnimeLists}
	if name := strings.TrimSpace(a.Name); name != "" {
		rec.Titles = []domain.Title{{Type: "main", Value: name}}
	}
	addLink := func(provider, kind, id string) {
		rec.Links = append(rec.Links, domain.AnimeLink{Provider: provider, ObjKind: kind, ExternalID: id, Source: SourceAnimeLists})
	}

	tvdb := strings.TrimSpace(a.TVDBID)
	switch {
	case tvdb == "":
		ds.Stats["tvdb_empty"]++
		tvdb = ""
	case isDigits(tvdb):
		ds.Stats["tvdb_series"]++
		addLink("tvdb", ObjSeries, tvdb)
	default:
		ds.Stats["tvdb_marker"]++
		ds.Stats["tvdb_marker."+strings.ToLower(tvdb)]++
		rec.Type = alMarkerTypes[strings.ToLower(tvdb)]
		tvdb = ""
	}
	tmdbTV := strings.TrimSpace(a.TMDBTV)
	if tmdbTV != "" && !isDigits(tmdbTV) {
		ds.warnf("aid %d: tmdbtv=%q is not numeric, ignored", aid, tmdbTV)
		tmdbTV = ""
	}
	if tmdbTV != "" {
		addLink("tmdb", ObjSeries, tmdbTV)
	}

	// Split the mapping rows by the provider they speak for.
	tvdbRows := alData{}    // rows with tvdbseason
	tmdbRows := alData{}    // rows with tmdbseason
	tmdbInherit := alData{} // rows with tvdbseason and no tmdbseason
	for i := range a.Mappings {
		m := &a.Mappings[i]
		ds.Stats["mapping_rows"]++
		tvS, hasTV := m.attr("tvdbseason")
		tmS, hasTM := m.attr("tmdbseason")
		if !hasTV && !hasTM {
			ds.warnf("aid %d: mapping row %d has neither tvdbseason nor tmdbseason, skipped", aid, i+1)
			continue
		}
		if hasTV {
			if season, ok := alSeason(tvS); ok {
				alRow(ds, aid, i+1, m, season, tvdbRows)
				if !hasTM {
					// Do not report the same problems twice.
					q := quiet()
					alRow(q, aid, i+1, m, season, tmdbInherit)
				}
			} else {
				ds.warnf("aid %d: mapping row %d has tvdbseason=%q, skipped", aid, i+1, tvS)
			}
		}
		if hasTM {
			if season, ok := alSeason(tmS); ok {
				sink := ds
				if hasTV {
					sink = quiet()
				}
				alRow(sink, aid, i+1, m, season, tmdbRows)
			} else {
				ds.warnf("aid %d: mapping row %d has tmdbseason=%q, skipped", aid, i+1, tmS)
			}
		}
	}

	defSeason := strings.TrimSpace(a.DefaultSeason)
	defOffset := strings.TrimSpace(a.EpisodeOffset)
	tmSeason := strings.TrimSpace(a.TMDBSeason)
	tmOffset := strings.TrimSpace(a.TMDBOffset)

	if tvdb != "" {
		alProvider(ds, aid, alPlacement{
			provider: "tvdb", externalID: tvdb,
			season: defSeason, offset: defOffset,
			seasonAttr: "defaulttvdbseason", offsetAttr: "episodeoffset",
			explicit: tvdbRows,
		})
	} else if len(tvdbRows) > 0 {
		ds.Stats["tvdb_rows_without_series"]++
	}
	if tmdbTV != "" {
		p := alPlacement{
			provider: "tmdb", externalID: tmdbTV,
			season: tmSeason, offset: tmOffset,
			seasonAttr: "tmdbseason", offsetAttr: "tmdboffset",
			explicit: tmdbRows,
		}
		// A tvdbseason-only row speaks for TMDB only when the entry declares
		// its TMDB placement as a copy of the TVDB one.
		if tmSeason == defSeason && tmOffset == defOffset {
			p.inherited = tmdbInherit
		}
		alProvider(ds, aid, p)
	} else if len(tmdbRows) > 0 {
		ds.warnf("aid %d: tmdbseason mapping rows but no tmdbtv, rows ignored", aid)
	}

	alMovies(ds, aid, "tmdb", "tmdbid", a.TMDBID, &rec)
	alMovies(ds, aid, "imdb", "imdbid", a.IMDBID, &rec)
	ds.Anime = append(ds.Anime, rec)
}

func alSeason(s string) (int, bool) {
	n, ok := parseNum(s)
	if !ok || n < 0 || n > 10000 {
		return 0, false
	}
	return n, true
}

// alRow reads one <mapping> row into data.
func alRow(ds *Dataset, aid, rowNo int, m *alXMLMapping, season int, data alData) {
	as, _ := m.attr("anidbseason")
	var special bool
	switch as {
	case "1":
	case "0":
		special = true
	default:
		ds.warnf("aid %d: mapping row %d has anidbseason=%q, skipped", aid, rowNo, as)
		return
	}
	decode := func(n int) (domain.EpKind, int) {
		if special {
			return decodeSeason0(n)
		}
		return domain.KindRegular, n
	}

	startS, hasStart := m.attr("start")
	endS, hasEnd := m.attr("end")
	offS, hasOff := m.attr("offset")
	if hasStart || hasEnd || hasOff {
		alRangeRow(ds, aid, rowNo, season, data, decode, startS, hasStart, endS, hasEnd, offS, hasOff)
	}

	for _, tok := range strings.Split(m.Text, ";") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		left, right, ok := strings.Cut(tok, "-")
		src, okSrc := parseNum(left)
		if !ok || !okSrc || src < 1 {
			ds.warnf("aid %d: mapping row %d pair %q skipped: bad AniDB episode", aid, rowNo, tok)
			continue
		}
		var tgts []int
		bad := false
		for _, part := range strings.Split(right, "+") {
			n, ok := parseNum(part)
			if !ok || n < 0 {
				bad = true
				break
			}
			tgts = append(tgts, n)
		}
		if bad {
			ds.warnf("aid %d: mapping row %d pair %q skipped: bad provider episode", aid, rowNo, tok)
			continue
		}
		kind, num := decode(src)
		kd := data.kind(kind)
		for _, t := range tgts {
			if t == 0 && len(tgts) > 1 {
				ds.warnf("aid %d: mapping row %d pair %q mixes 0 with episodes, 0 ignored", aid, rowNo, tok)
				continue
			}
			kd.pairs[num] = append(kd.pairs[num], alTarget{season, t})
		}
	}
}

func alRangeRow(ds *Dataset, aid, rowNo, season int, data alData, decode func(int) (domain.EpKind, int),
	startS string, hasStart bool, endS string, hasEnd bool, offS string, hasOff bool) {
	start, end, offset := 1, inf, 0
	var ok bool
	if hasStart && startS != "" {
		if start, ok = parseNum(startS); !ok || start < 1 {
			ds.warnf("aid %d: mapping row %d has start=%q, range skipped", aid, rowNo, startS)
			return
		}
	}
	if hasEnd && endS != "" {
		if end, ok = parseNum(endS); !ok || end < start {
			ds.warnf("aid %d: mapping row %d has end=%q before start=%d, range skipped", aid, rowNo, endS, start)
			return
		}
	}
	if hasOff && offS != "" {
		if offset, ok = parseNum(offS); !ok {
			ds.warnf("aid %d: mapping row %d has offset=%q, range skipped", aid, rowNo, offS)
			return
		}
	}
	if start+offset < 1 {
		// "start=1 offset=-1" is an idiom for "episode 1 is not there, the
		// rest shift down". Keep the part that lands on real episodes.
		trimmed := 1 - offset
		if trimmed > end {
			ds.warnf("aid %d: mapping row %d maps episodes %d-%d before episode 1, range skipped", aid, rowNo, start, end)
			return
		}
		start = trimmed
		ds.Stats["ranges_trimmed"]++
	}
	kind, s := decode(start)
	e := inf
	if end < inf {
		var k2 domain.EpKind
		if k2, e = decode(end); k2 != kind {
			ds.warnf("aid %d: mapping row %d range %d-%d crosses AniDB episode types, skipped", aid, rowNo, start, end)
			return
		}
	}
	kd := data.kind(kind)
	kd.ranges = append(kd.ranges, alRange{start: s, end: e, season: season, tgtStart: start + offset})
}

// alPlacement is what one <anime> says about one provider series.
type alPlacement struct {
	provider, externalID   string
	season, offset         string // anime-level default season and offset
	seasonAttr, offsetAttr string
	explicit               alData // rows naming this provider
	inherited              alData // tvdbseason rows applied to TMDB
}

// alProvider emits the segments of one anime at one provider. Layers are
// applied from most to least specific; each layer only places the AniDB
// episodes that no earlier layer covers.
func alProvider(ds *Dataset, aid int, p alPlacement) {
	base := domain.Segment{
		AID: aid, Provider: p.provider, ObjKind: ObjSeries, ExternalID: p.externalID,
		Ordering: OrderingAired, SrcPerStep: 1, TgtPerStep: 1, Source: SourceAnimeLists,
	}
	offset := 0
	if p.offset != "" {
		var ok bool
		if offset, ok = parseNum(p.offset); !ok {
			ds.warnf("aid %d: %s=%q is not a number, treated as 0", aid, p.offsetAttr, p.offset)
			offset = 0
		}
	}

	for _, kind := range kindOrder {
		var covered intervalSet
		var out []domain.Segment
		base.Kind = kind

		// Layer 1: explicit pairs. Layer 2: explicit ranges.
		var absent []interval
		if kd := p.explicit[kind]; kd != nil {
			segs, cov, abs := alPairs(base, kd.pairs, StateMapped, "")
			out = append(out, segs...)
			absent = abs
			covered = covered.union(cov)
			segs, cov = alRanges(ds, aid, base, kd.ranges, StateMapped, "", covered)
			out = append(out, segs...)
			covered = covered.union(cov)
		}
		// Layers 3 and 4: tvdbseason rows applied to TMDB. "Not on TVDB" says
		// nothing about TMDB, so inherited absences are not emitted.
		if kd := p.inherited[kind]; kd != nil {
			const note = "inherited from tvdbseason row"
			segs, cov, _ := alPairs(base, kd.pairs, StateDefault, note)
			var kept []domain.Segment
			var keptCov []interval
			for _, s := range segs {
				if s.State == StateAbsent {
					continue
				}
				keptCov = append(keptCov, segInterval(&s))
				kept = append(kept, cutAround(s, covered)...)
			}
			_ = cov
			out = append(out, kept...)
			covered = covered.union(keptCov)
			segs, cov = alRanges(quiet(), aid, base, kd.ranges, StateDefault, note, covered)
			out = append(out, segs...)
			covered = covered.union(cov)
		}
		// Layer 5: the anime-level default, regular episodes only.
		if kind == domain.KindRegular {
			switch {
			case p.season == "":
			case p.season == "a":
				s := base
				s.SrcStart, s.Ordering, s.State = 1, OrderingAbsolute, StateDefault
				if offset < 0 {
					s.SrcStart = 1 - offset
					ds.Stats["defaults_trimmed"]++
				}
				s.TgtStart = s.SrcStart + offset
				s.Note = p.seasonAttr + `="a"`
				// The absolute row stands next to the per-season rows; only
				// episodes stated to be missing are cut out of it.
				out = append(out, cutAround(s, normalize(absent))...)
			default:
				season, ok := alSeason(p.season)
				if !ok {
					ds.warnf("aid %d: %s=%q is neither a number nor \"a\", default skipped", aid, p.seasonAttr, p.season)
					break
				}
				// A negative offset leaves the first episodes without a
				// counterpart; the default starts where targets start.
				s := base
				s.SrcStart, s.State = 1, StateDefault
				if offset < 0 {
					s.SrcStart = 1 - offset
					ds.Stats["defaults_trimmed"]++
				}
				s.Season, s.HasSeason = season, true
				s.TgtStart = s.SrcStart + offset
				s.Note = p.seasonAttr
				out = append(out, cutAround(s, covered)...)
			}
		}
		sortSegments(out)
		ds.Segments = append(ds.Segments, out...)
	}
}

// alPairs turns explicit pairs into segments. It returns the segments, the
// source episodes they cover, and the subset stated to be absent.
func alPairs(base domain.Segment, pairs map[int][]alTarget, state, note string) (segs []domain.Segment, cov, absent []interval) {
	if len(pairs) == 0 {
		return nil, nil, nil
	}
	srcs := make([]int, 0, len(pairs))
	for s := range pairs {
		srcs = append(srcs, s)
	}
	sort.Ints(srcs)

	type single struct {
		src int
		t   alTarget
	}
	var singles []single
	var absentSrcs []int
	mk := func(srcStart, srcEnd int, t alTarget, tgtEnd, sps, tps int) domain.Segment {
		s := base
		s.SrcStart, s.SrcEnd = srcStart, srcEnd
		s.Season, s.HasSeason = t.season, true
		s.TgtStart, s.TgtEnd = t.num, tgtEnd
		s.SrcPerStep, s.TgtPerStep = sps, tps
		s.State, s.Note = state, note
		return s
	}
	for _, src := range srcs {
		cov = append(cov, interval{src, src})
		// Distinct real targets, sorted.
		var real []alTarget
		for _, t := range pairs[src] {
			if t.num == 0 {
				continue
			}
			dup := false
			for _, r := range real {
				if r == t {
					dup = true
					break
				}
			}
			if !dup {
				real = append(real, t)
			}
		}
		switch len(real) {
		case 0:
			absentSrcs = append(absentSrcs, src)
		case 1:
			singles = append(singles, single{src, real[0]})
		default:
			// One AniDB episode, several provider episodes: one 1:k segment
			// per contiguous group of targets.
			sort.Slice(real, func(i, j int) bool {
				if real[i].season != real[j].season {
					return real[i].season < real[j].season
				}
				return real[i].num < real[j].num
			})
			for i := 0; i < len(real); {
				j := i + 1
				for j < len(real) && real[j].season == real[i].season && real[j].num == real[j-1].num+1 {
					j++
				}
				segs = append(segs, mk(src, src, real[i], real[j-1].num, 1, j-i))
				i = j
			}
		}
	}

	// Absent runs.
	for i := 0; i < len(absentSrcs); {
		j := i + 1
		for j < len(absentSrcs) && absentSrcs[j] == absentSrcs[j-1]+1 {
			j++
		}
		s := base
		s.SrcStart, s.SrcEnd = absentSrcs[i], absentSrcs[j-1]
		s.State, s.Note = StateAbsent, note
		segs = append(segs, s)
		absent = append(absent, interval{absentSrcs[i], absentSrcs[j-1]})
		i = j
	}

	// Single-target pairs. An episode that shares its target with a
	// neighbouring episode belongs to a many-to-one run; the rest collapse
	// into linear runs.
	shared := func(i int) bool {
		return (i > 0 && singles[i-1].src+1 == singles[i].src && singles[i-1].t == singles[i].t) ||
			(i+1 < len(singles) && singles[i+1].src == singles[i].src+1 && singles[i+1].t == singles[i].t)
	}
	for i := 0; i < len(singles); {
		j := i + 1
		if shared(i) {
			for j < len(singles) && singles[j].src == singles[j-1].src+1 && singles[j].t == singles[i].t {
				j++
			}
			segs = append(segs, mk(singles[i].src, singles[j-1].src, singles[i].t, singles[i].t.num, j-i, 1))
		} else {
			for j < len(singles) && !shared(j) && singles[j].src == singles[j-1].src+1 &&
				singles[j].t.season == singles[i].t.season && singles[j].t.num == singles[j-1].t.num+1 {
				j++
			}
			segs = append(segs, mk(singles[i].src, singles[j-1].src, singles[i].t, singles[j-1].t.num, 1, 1))
		}
		i = j
	}
	return segs, cov, absent
}

// alRanges turns start/end/offset rows into linear segments, cut around the
// episodes already covered by more specific rows.
func alRanges(ds *Dataset, aid int, base domain.Segment, ranges []alRange, state, note string, covered intervalSet) (segs []domain.Segment, cov []interval) {
	for i, r := range ranges {
		for _, o := range ranges[:i] {
			if r.start <= o.end && o.start <= r.end && (r.season != o.season || r.tgtStart-r.start != o.tgtStart-o.start) {
				ds.warnf("aid %d: %s %s range rows starting at %d and %d overlap; both kept", aid, base.Provider, base.Kind, o.start, r.start)
				break
			}
		}
		s := base
		s.SrcStart = r.start
		s.Season, s.HasSeason = r.season, true
		s.TgtStart = r.tgtStart
		if r.end < inf {
			s.SrcEnd = r.end
			s.TgtEnd = r.tgtStart + (r.end - r.start)
		}
		s.State, s.Note = state, note
		cov = append(cov, interval{r.start, r.end})
		segs = append(segs, cutAround(s, covered)...)
	}
	return segs, cov
}

// alMovies emits links and entry segments for the tmdbid and imdbid
// attributes. A single ID covers every regular episode of the entry. A list
// of k IDs is read positionally: regular episode i is ID i.
func alMovies(ds *Dataset, aid int, provider, attr, value string, rec *domain.AnimeRecord) {
	var ids []string
	for _, id := range strings.Split(value, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		valid := isDigits(id)
		if provider == "imdb" {
			valid = len(id) > 2 && len(id) <= 16 && strings.HasPrefix(id, "tt") && isDigits(id[2:])
		}
		if !valid {
			ds.warnf("aid %d: %s value %q ignored", aid, attr, id)
			continue
		}
		dup := false
		for _, x := range ids {
			if x == id {
				dup = true
			}
		}
		if !dup {
			ids = append(ids, id)
		}
	}
	for i, id := range ids {
		rec.Links = append(rec.Links, domain.AnimeLink{Provider: provider, ObjKind: ObjMovie, ExternalID: id, Source: SourceAnimeLists})
		s := domain.Segment{
			AID: aid, Kind: domain.KindRegular, Provider: provider, ObjKind: ObjMovie, ExternalID: id,
			Ordering: OrderingEntry, TgtStart: 1, TgtEnd: 1, SrcPerStep: 1, TgtPerStep: 1,
			State: StateMapped, Source: SourceAnimeLists,
		}
		if len(ids) == 1 {
			s.SrcStart = 1 // open: every regular episode is part of the one movie
		} else {
			s.SrcStart, s.SrcEnd = i+1, i+1
			s.Note = fmt.Sprintf("positional: %s %d of %d", attr, i+1, len(ids))
		}
		ds.Segments = append(ds.Segments, s)
	}
}

// sortSegments orders segments by source start, then target.
func sortSegments(segs []domain.Segment) {
	sort.SliceStable(segs, func(i, j int) bool { return segLess(&segs[i], &segs[j]) })
}

func segLess(a, b *domain.Segment) bool {
	if a.AID != b.AID {
		return a.AID < b.AID
	}
	if ka, kb := kindRank(a.Kind), kindRank(b.Kind); ka != kb {
		return ka < kb
	}
	if a.Provider != b.Provider {
		return a.Provider < b.Provider
	}
	if a.ObjKind != b.ObjKind {
		return a.ObjKind > b.ObjKind // "series" before "movie" before "anime"
	}
	if a.Ordering != b.Ordering {
		return a.Ordering < b.Ordering // absolute, aired, entry
	}
	if a.SrcStart != b.SrcStart {
		return a.SrcStart < b.SrcStart
	}
	if a.ExternalID != b.ExternalID {
		return a.ExternalID < b.ExternalID
	}
	if a.Season != b.Season {
		return a.Season < b.Season
	}
	if a.TgtStart != b.TgtStart {
		return a.TgtStart < b.TgtStart
	}
	return a.Source < b.Source
}

// quiet returns a throwaway Dataset for a second pass over a row whose
// problems were already reported.
func quiet() *Dataset { return &Dataset{Stats: map[string]int{}} }
