package mapping

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"

	"github.com/crowquillx/kura/internal/domain"
)

// AnimapVersion is the animap.json schema version this parser reads.
const AnimapVersion = 2

type amAnime struct {
	AniDBID int            `json:"anidb_id"`
	Type    string         `json:"type"`
	TVDBID  int            `json:"tvdb_id"`
	MALIDs  []int          `json:"mal_ids"`
	Last    map[string]int `json:"last"`
	// Listed is episodes_listed: the runs name every episode AniDB lists.
	Listed   bool    `json:"episodes_listed"`
	Episodes []amRun `json:"episodes"`
}

type amRun struct {
	Kind  string `json:"kind"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	EIDs  []int  `json:"anidb_episode_ids"`
	// TVDB is nil when the key is missing (placement unknown) and an empty
	// list when the run is known to land nowhere on TVDB.
	TVDB       *[]amTarget `json:"tvdb"`
	TMDBMovies []int       `json:"tmdb_movies"`
}

type amTarget struct {
	Series     int   `json:"series"`
	Season     int   `json:"season"`
	Episode    int   `json:"episode"`
	EpisodeIDs []int `json:"episode_ids"`
	Default    bool  `json:"default"`
}

type amEntry struct {
	AniListID int    `json:"anilist_id"`
	Type      string `json:"type"`
	IDs       struct {
		AniDB []int `json:"anidb"`
		MAL   []int `json:"mal"`
	} `json:"ids"`
	Parts []amPart `json:"parts"`
}

type amPart struct {
	AniDBID  int    `json:"anidb_id"`
	Kind     string `json:"kind"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Combined bool   `json:"combined"`
}

var amKinds = map[string]domain.EpKind{
	"regular":   domain.KindRegular,
	"special":   domain.KindSpecial,
	"credit":    domain.KindCredit,
	"promotion": domain.KindTrailer,
	"parody":    domain.KindParody,
	"other":     domain.KindOther,
}

// NoteAnimapUnlisted marks an absence animap reads from AniDB's episode
// list rather than from a placement: a number past the kind's last on a row
// with episodes_listed, which AniDB did not list when the file was built.
// The list may have grown since, so Merge lets any placement beat it.
const NoteAnimapUnlisted = "animap: AniDB listed no such episode when the file was built"

// noteAnimapUnnamed marks an episode within the kind's last that no run names.
const noteAnimapUnnamed = "animap: no run names the episode"

var amTypes = map[string]string{
	"TV": "TV", "MOVIE": "Movie", "OVA": "OVA", "ONA": "ONA", "SPECIAL": "Special", "UNKNOWN": "",
}

type amParser struct {
	ds    *Dataset
	dec   *json.Decoder
	index map[int]int  // aid -> index in ds.Anime
	seen  map[int]bool // aids that had an anime row
}

// ParseAnimap parses cplieger/animap's animap.json, schema version 2. The
// two large arrays are decoded one row at a time.
//
// An error is returned when the JSON cannot be read or declares another
// schema version. Rows with unusable values are skipped and reported in
// Dataset.Warnings.
func ParseAnimap(r io.Reader) (*Dataset, error) {
	p := &amParser{
		ds:    &Dataset{Source: SourceAnimap, Stats: map[string]int{}},
		dec:   json.NewDecoder(bufio.NewReaderSize(r, 1<<16)),
		index: map[int]int{},
		seen:  map[int]bool{},
	}
	if err := p.parse(); err != nil {
		return nil, fmt.Errorf("animap: %w", err)
	}
	ds := p.ds
	for i := range ds.Anime {
		ds.Anime[i].Links = dedupeLinks(ds.Anime[i].Links)
	}
	// Anime known only through an entry are appended late; restore AID order.
	sort.SliceStable(ds.Anime, func(i, j int) bool { return ds.Anime[i].AID < ds.Anime[j].AID })
	sortSegments(ds.Segments)
	ds.finish()
	return ds, nil
}

func (p *amParser) parse() error {
	if err := p.expect('{'); err != nil {
		return err
	}
	sawVersion := false
	for p.dec.More() {
		tok, err := p.dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		switch key {
		case "version":
			var v json.Number
			if err := p.dec.Decode(&v); err != nil {
				return fmt.Errorf("version: %w", err)
			}
			if v.String() != strconv.Itoa(AnimapVersion) {
				return fmt.Errorf("unsupported schema version %s, want %d", v.String(), AnimapVersion)
			}
			sawVersion = true
			p.ds.Stats["version"] = AnimapVersion
		case "anime":
			if err := p.array("anime", p.anime); err != nil {
				return err
			}
		case "entries":
			if err := p.array("entries", p.entry); err != nil {
				return err
			}
		default:
			var skip json.RawMessage
			if err := p.dec.Decode(&skip); err != nil {
				return err
			}
		}
	}
	if err := p.expect('}'); err != nil {
		return err
	}
	if !sawVersion {
		p.ds.warnf("no version field; read as version %d", AnimapVersion)
	}
	return nil
}

func (p *amParser) expect(d json.Delim) error {
	tok, err := p.dec.Token()
	if err != nil {
		return err
	}
	if got, ok := tok.(json.Delim); !ok || got != d {
		return fmt.Errorf("expected %q, found %v", d, tok)
	}
	return nil
}

// array streams one top-level array, calling fn to read each element with
// element. An element that does not fit the schema becomes a warning.
func (p *amParser) array(name string, fn func() error) error {
	if err := p.expect('['); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	for i := 0; p.dec.More(); i++ {
		err := fn()
		var broken amStreamError
		if errors.As(err, &broken) {
			return fmt.Errorf("%s[%d]: %w", name, i, broken.error)
		}
		if err != nil {
			p.ds.warnf("%s[%d] skipped: %v", name, i, err)
		}
	}
	return p.expect(']')
}

// amStreamError is an error of the JSON itself, after which nothing more
// can be read, unlike one element with a value of the wrong type.
type amStreamError struct{ error }

// element decodes the next array element into v, straight from the stream:
// decoding to a json.RawMessage first would copy and parse every row twice.
func (p *amParser) element(v any) error {
	err := p.dec.Decode(v)
	var mismatch *json.UnmarshalTypeError
	if err == nil || errors.As(err, &mismatch) {
		return err // the decoder stands behind the element
	}
	return amStreamError{err}
}

// record returns the AnimeRecord for aid, creating a stub when needed.
func (p *amParser) record(aid int) *domain.AnimeRecord {
	i, ok := p.index[aid]
	if !ok {
		i = len(p.ds.Anime)
		p.index[aid] = i
		p.ds.Anime = append(p.ds.Anime, domain.AnimeRecord{AID: aid, Source: SourceAnimap})
	}
	return &p.ds.Anime[i]
}

func amLink(provider, kind string, id int) domain.AnimeLink {
	return domain.AnimeLink{Provider: provider, ObjKind: kind, ExternalID: strconv.Itoa(id), Source: SourceAnimap}
}

func (p *amParser) anime() error {
	var a amAnime
	if err := p.element(&a); err != nil {
		return err
	}
	if a.AniDBID <= 0 {
		return fmt.Errorf("anidb_id %d is not positive", a.AniDBID)
	}
	ds := p.ds
	if p.seen[a.AniDBID] {
		return fmt.Errorf("duplicate anime row for aid %d", a.AniDBID)
	}
	p.seen[a.AniDBID] = true
	rec := p.record(a.AniDBID)
	if t, ok := amTypes[a.Type]; ok {
		rec.Type = t
	} else {
		rec.Type = a.Type
	}
	for name, n := range a.Last {
		k, ok := amKinds[name]
		if !ok || n < 0 || n > maxEpisode {
			ds.warnf("aid %d: last[%q]=%d ignored", a.AniDBID, name, n)
			continue
		}
		if rec.Last == nil {
			rec.Last = map[domain.EpKind]int{}
		}
		rec.Last[k] = n
	}
	if a.TVDBID > 0 {
		rec.Links = append(rec.Links, amLink("tvdb", ObjSeries, a.TVDBID))
	}
	for _, id := range a.MALIDs {
		if id > 0 {
			rec.Links = append(rec.Links, amLink("mal", ObjAnime, id))
		}
	}

	var tvdbSegs []domain.Segment
	var movieSegs []domain.Segment
	named := map[domain.EpKind][][2]int{} // the runs of each kind
	for ri := range a.Episodes {
		run := &a.Episodes[ri]
		kind, ok := amKinds[run.Kind]
		if !ok {
			ds.warnf("aid %d: run %d has kind %q, skipped", a.AniDBID, ri, run.Kind)
			continue
		}
		if run.Start < 1 || run.End < run.Start || run.End > maxEpisode {
			ds.warnf("aid %d: %s run %d-%d is not a valid range, skipped", a.AniDBID, kind, run.Start, run.End)
			continue
		}
		n := run.End - run.Start + 1
		named[kind] = append(named[kind], [2]int{run.Start, run.End})
		if len(run.EIDs) > 0 {
			eids := run.EIDs
			if len(eids) != n {
				ds.warnf("aid %d: %s run %d-%d has %d anidb_episode_ids", a.AniDBID, kind, run.Start, run.End, len(eids))
				if len(eids) > n {
					eids = eids[:n]
				}
			}
			for i, eid := range eids {
				if eid <= 0 {
					continue
				}
				ds.Episodes = append(ds.Episodes, domain.EpisodeRecord{
					Ref: domain.EpisodeRef{AID: a.AniDBID, Kind: kind, Number: run.Start + i},
					EID: eid, Source: SourceAnimap,
				})
			}
		}
		base := domain.Segment{
			AID: a.AniDBID, Kind: kind, SrcStart: run.Start, SrcEnd: run.End,
			SrcPerStep: 1, TgtPerStep: 1, Source: SourceAnimap,
		}
		switch {
		case run.TVDB != nil:
			tvdbSegs = append(tvdbSegs, p.tvdbRun(&a, run, base, n)...)
		case a.TVDBID <= 0:
			// No tvdb member on a row with no tvdb_id: not on TheTVDB.
			s := base
			s.Provider, s.ObjKind, s.Ordering, s.State = "tvdb", ObjSeries, OrderingAired, StateAbsent
			tvdbSegs = append(tvdbSegs, s)
		}
		seen := map[int]bool{}
		for _, id := range run.TMDBMovies {
			if id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			rec.Links = append(rec.Links, amLink("tmdb", ObjMovie, id))
			s := base
			s.Provider, s.ObjKind, s.ExternalID = "tmdb", ObjMovie, strconv.Itoa(id)
			s.Ordering, s.TgtStart, s.TgtEnd, s.State = OrderingEntry, 1, 1, StateMapped
			movieSegs = append(movieSegs, s)
		}
	}
	ds.Segments = append(ds.Segments, amCollapse(tvdbSegs)...)
	ds.Segments = append(ds.Segments, amUnnamed(&a, rec.Last, named)...)
	// Runs that share a movie become one segment per movie.
	sort.SliceStable(movieSegs, func(i, j int) bool {
		x, y := &movieSegs[i], &movieSegs[j]
		if x.Kind != y.Kind {
			return kindRank(x.Kind) < kindRank(y.Kind)
		}
		if x.ExternalID != y.ExternalID {
			return x.ExternalID < y.ExternalID
		}
		return x.SrcStart < y.SrcStart
	})
	for i, s := range movieSegs {
		if n := len(ds.Segments); i > 0 && ds.Segments[n-1].Kind == s.Kind && ds.Segments[n-1].ExternalID == s.ExternalID &&
			ds.Segments[n-1].ObjKind == ObjMovie && ds.Segments[n-1].AID == s.AID && ds.Segments[n-1].SrcEnd+1 == s.SrcStart {
			ds.Segments[n-1].SrcEnd = s.SrcEnd
			continue
		}
		ds.Segments = append(ds.Segments, s)
	}
	return nil
}

// tvdbRun turns the tvdb targets of one run into segments.
func (p *amParser) tvdbRun(a *amAnime, run *amRun, base domain.Segment, n int) []domain.Segment {
	ds := p.ds
	base.Provider, base.ObjKind, base.Ordering = "tvdb", ObjSeries, OrderingAired
	targets := *run.TVDB
	if len(targets) == 0 {
		s := base
		s.State = StateAbsent
		if a.TVDBID > 0 {
			s.ExternalID = strconv.Itoa(a.TVDBID)
		}
		return []domain.Segment{s}
	}
	type tgt struct {
		amTarget
		ext int
	}
	var valid []tgt
	for _, t := range targets {
		ext := t.Series
		if ext == 0 {
			ext = a.TVDBID
		}
		if ext <= 0 || t.Season < 0 || t.Season > 10000 || t.Episode < 0 || t.Episode > maxEpisode {
			ds.warnf("aid %d: %s run %d-%d has an unusable tvdb target (series %d, season %d, episode %d)",
				a.AniDBID, base.Kind, run.Start, run.End, ext, t.Season, t.Episode)
			continue
		}
		if len(t.EpisodeIDs) != 0 && len(t.EpisodeIDs) != n {
			ds.warnf("aid %d: %s run %d-%d has %d tvdb episode_ids, IDs dropped", a.AniDBID, base.Kind, run.Start, run.End, len(t.EpisodeIDs))
			t.EpisodeIDs = nil
		}
		valid = append(valid, tgt{t, ext})
	}
	mk := func(t tgt) domain.Segment {
		s := base
		s.ExternalID = strconv.Itoa(t.ext)
		s.Season, s.HasSeason = t.Season, true
		s.TgtStart, s.TgtEnd = t.Episode, t.Episode+n-1
		s.State = StateMapped
		if t.Default {
			s.State = StateDefault
		}
		for _, id := range t.EpisodeIDs {
			s.ProviderEpisodeIDs = append(s.ProviderEpisodeIDs, strconv.Itoa(id))
		}
		return s
	}
	var out []domain.Segment
	if n > 1 || len(valid) == 1 {
		for _, t := range valid {
			out = append(out, mk(t))
		}
		return out
	}
	// One AniDB episode with several targets: one 1:k segment per contiguous
	// group of provider episodes.
	sort.SliceStable(valid, func(i, j int) bool {
		x, y := valid[i], valid[j]
		if x.ext != y.ext {
			return x.ext < y.ext
		}
		if x.Season != y.Season {
			return x.Season < y.Season
		}
		return x.Episode < y.Episode
	})
	for i := 0; i < len(valid); {
		s := mk(valid[i])
		allIDs := len(valid[i].EpisodeIDs) == 1
		j := i + 1
		for j < len(valid) && valid[j].ext == valid[i].ext && valid[j].Season == valid[i].Season &&
			valid[j].Default == valid[i].Default && valid[j].Episode == valid[j-1].Episode+1 {
			if len(valid[j].EpisodeIDs) == 1 {
				s.ProviderEpisodeIDs = append(s.ProviderEpisodeIDs, strconv.Itoa(valid[j].EpisodeIDs[0]))
			} else {
				allIDs = false
			}
			j++
		}
		s.TgtEnd = valid[j-1].Episode
		s.TgtPerStep = j - i
		if !allIDs {
			s.ProviderEpisodeIDs = nil
		}
		out = append(out, s)
		i = j
	}
	return out
}

// amUnnamed applies animap's rule for the episodes no run names
// (docs/schema.md, "Reading an episode"). From 1 to the kind's last such an
// episode lands nowhere on the row's series, or is not on TheTVDB when the
// row has no tvdb_id. Past last it lands nowhere only on a row with
// episodes_listed, as a number AniDB did not list; those absences carry
// NoteAnimapUnlisted and the last of them is open. Past last on a row
// without the list the file places nothing, and no segment is made.
func amUnnamed(a *amAnime, last map[domain.EpKind]int, named map[domain.EpKind][][2]int) []domain.Segment {
	if len(last) == 0 && !a.Listed {
		return nil
	}
	var out []domain.Segment
	add := func(kind domain.EpKind, from, to int, note string) {
		s := domain.Segment{
			AID: a.AniDBID, Kind: kind, SrcStart: from, SrcEnd: to, SrcPerStep: 1, TgtPerStep: 1,
			Provider: "tvdb", ObjKind: ObjSeries, Ordering: OrderingAired, State: StateAbsent,
			Source: SourceAnimap, Note: note,
		}
		if a.TVDBID > 0 {
			s.ExternalID = strconv.Itoa(a.TVDBID)
		}
		out = append(out, s)
	}
	for _, kind := range kindOrder {
		runs := named[kind]
		sort.Slice(runs, func(i, j int) bool { return runs[i][0] < runs[j][0] })
		n := last[kind]
		// gap emits the unnamed numbers from..to (to 0: open), split at last.
		gap := func(from, to int) {
			if to != 0 && to < from {
				return
			}
			if from <= n {
				end := n
				if to != 0 && to < n {
					end = to
				}
				add(kind, from, end, noteAnimapUnnamed)
				from = end + 1
			}
			if a.Listed && (to == 0 || from <= to) {
				add(kind, from, to, NoteAnimapUnlisted)
			}
		}
		next := 1
		for _, r := range runs {
			if r[0] > next {
				gap(next, r[0]-1)
			}
			if r[1]+1 > next {
				next = r[1] + 1
			}
		}
		if a.Listed {
			gap(next, 0)
		} else if next <= n {
			gap(next, n)
		}
	}
	return out
}

// amCollapse joins consecutive single-episode runs that land on the same
// provider episode into one many-to-one segment. Animap writes "three AniDB
// parts are one TVDB episode" as three runs with the same target.
func amCollapse(segs []domain.Segment) []domain.Segment {
	single := func(s *domain.Segment) bool {
		return s.State != StateAbsent && s.SrcStart == s.SrcEnd && s.TgtStart == s.TgtEnd && s.TgtPerStep == 1
	}
	out := segs[:0]
	for i := 0; i < len(segs); {
		s := segs[i]
		j := i + 1
		if single(&s) {
			for j < len(segs) && single(&segs[j]) && segs[j].Kind == s.Kind && segs[j].SrcStart == segs[j-1].SrcStart+1 &&
				segs[j].ExternalID == s.ExternalID && segs[j].Season == s.Season && segs[j].TgtStart == s.TgtStart &&
				segs[j].State == s.State {
				j++
			}
			if j-i > 1 {
				s.SrcEnd = segs[j-1].SrcStart
				s.SrcPerStep = j - i
			}
		}
		out = append(out, s)
		i = j
	}
	return out
}

func (p *amParser) entry() error {
	var e amEntry
	if err := p.element(&e); err != nil {
		return err
	}
	if e.AniListID <= 0 {
		return fmt.Errorf("anilist_id %d is not positive", e.AniListID)
	}
	ds := p.ds
	ds.Stats["entries"]++
	for _, aid := range e.IDs.AniDB {
		if aid <= 0 {
			continue
		}
		rec := p.record(aid)
		rec.Links = append(rec.Links, amLink("anilist", ObjAnime, e.AniListID))
		for _, mal := range e.IDs.MAL {
			if mal > 0 {
				rec.Links = append(rec.Links, amLink("mal", ObjAnime, mal))
			}
		}
	}
	mal := 0
	if len(e.IDs.MAL) == 1 && e.IDs.MAL[0] > 0 {
		mal = e.IDs.MAL[0]
	}
	for i, part := range e.Parts {
		kind, ok := amKinds[part.Kind]
		if !ok || part.AniDBID <= 0 {
			ds.warnf("anilist %d: part %d (aid %d, kind %q) skipped", e.AniListID, i, part.AniDBID, part.Kind)
			continue
		}
		s := domain.Segment{
			AID: part.AniDBID, Kind: kind, SrcStart: 1,
			Provider: "anilist", ObjKind: ObjAnime, ExternalID: strconv.Itoa(e.AniListID),
			Ordering: OrderingEntry, SrcPerStep: 1, TgtPerStep: 1, State: StateMapped, Source: SourceAnimap,
		}
		if part.Start != 0 || part.End != 0 {
			if part.Start < 1 || part.End < part.Start || part.End > maxEpisode {
				ds.warnf("anilist %d: part %d range %d-%d skipped", e.AniListID, i, part.Start, part.End)
				continue
			}
			s.SrcStart, s.SrcEnd = part.Start, part.End
		}
		// Animap states which AniDB episodes belong to the entry, not where
		// they sit inside it. Only the first part of a non-combined entry is
		// numbered, from 1.
		switch {
		case part.Combined:
			s.Note = "combined entry; position inside the entry unknown"
		case i > 0:
			s.Note = "later part; position inside the entry unknown"
		default:
			s.TgtStart = 1
			if s.SrcEnd > 0 {
				s.TgtEnd = s.SrcEnd - s.SrcStart + 1
			}
			s.Note = "entry numbering inferred"
		}
		ds.Segments = append(ds.Segments, s)
		if mal > 0 {
			m := s
			m.Provider, m.ExternalID = "mal", strconv.Itoa(mal)
			ds.Segments = append(ds.Segments, m)
		}
	}
	return nil
}

func dedupeLinks(links []domain.AnimeLink) []domain.AnimeLink {
	if len(links) < 2 {
		return links
	}
	type key struct{ p, k, id string }
	seen := make(map[key]bool, len(links))
	out := links[:0]
	for _, l := range links {
		k := key{l.Provider, l.ObjKind, l.ExternalID}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, l)
	}
	return out
}
