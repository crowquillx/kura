package identify

import (
	"fmt"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
)

// TestTitleTieBreak: the richer titles (English, native, synonyms, from
// whatever source stored them) break a tie between a film and a special of
// the series, and a year in the release name counts only next to a title.
func TestTitleTieBreak(t *testing.T) {
	ix, plain := fixture()
	// aid 2 is the film "Long Show Requiem"; a metadata source also knows
	// it by an English title and a synonym, and knows the years.
	recs := []domain.AnimeRecord{}
	for _, aid := range []int{1, 2, 3, 4} {
		r, _ := ix.Anime(aid)
		recs = append(recs, r)
	}
	rich := NewTitleIndexMeta(recs, map[int][]domain.Title{
		2: {{Lang: "en", Type: "official", Value: "Long Show: The Final Feature"}, {Lang: "ja", Type: "official", Value: "ロングショー 最終章"}, {Type: "synonym", Value: "LS Final"},
			{Type: "short", Value: "LS"}},
	}, map[int]int{2: 2005, 3: 2003})
	link := lib + "Specials/Long Show (2001) - S00E05 - Feature.mkv"
	low := Options{AutoThreshold: 0.5} // the film's segment is rated "default": 0.70 - 0.10
	cases := []struct {
		name    string
		release string
		titles  *TitleIndex
		context *Context
		opt     Options
		status  string
		reason  string
		refs    []domain.EpisodeRef
		// year is what the tie-break evidence must say about the year:
		// "agrees", "conflict", "silent" or "" for no tie-break evidence.
		year string
	}{
		{name: "romanised titles only: the tie stays", release: "Long.Show.The.Final.Feature.2005.1080p.BluRay-Grp.mkv", titles: plain,
			status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "the English title of one candidate breaks the tie, and the year supports it", release: "Long.Show.The.Final.Feature.2005.1080p.BluRay-Grp.mkv", titles: rich, opt: low,
			status: StatusAuto, refs: refs(2, "R", 1), year: "agrees"},
		{name: "the same file under the default threshold is a review for its confidence, not for the tie", release: "Long.Show.The.Final.Feature.2005.1080p.BluRay-Grp.mkv", titles: rich,
			status: StatusReview, reason: ReasonBelowThreshold, year: "agrees"},
		{name: "a native title breaks the tie too", release: "ロングショー 最終章 [1080p].mkv", titles: rich, opt: low,
			status: StatusAuto, refs: refs(2, "R", 1), year: "silent"},
		{name: "a synonym breaks the tie", release: "LS.Final.1080p.BluRay-Grp.mkv", titles: rich, opt: low,
			status: StatusAuto, refs: refs(2, "R", 1), year: "silent"},
		{name: "a short title is not indexed", release: "LS.1080p.BluRay-Grp.mkv", titles: rich, opt: low,
			status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "a year alone breaks nothing", release: "Some.Feature.Film.2005.1080p-Grp.mkv", titles: rich, opt: low,
			status: StatusReview, reason: ReasonAmbiguousAnime},
		{name: "the title names one candidate and the year another: a person decides", release: "Long.Show.The.Final.Feature.2003.1080p.BluRay-Grp.mkv", titles: rich, opt: low,
			status: StatusReview, reason: ReasonAmbiguousAnime, year: "conflict"},
		{name: "a search for one of them does not settle that contradiction", release: "Long.Show.The.Final.Feature.2003.1080p.BluRay-Grp.mkv", titles: rich, opt: low,
			context: &Context{AID: 2}, status: StatusReview, reason: ReasonAmbiguousAnime, year: "conflict"},
		{name: "a year that is nobody's does not stop the title", release: "Long.Show.The.Final.Feature.1999.1080p.BluRay-Grp.mkv", titles: rich, opt: low,
			status: StatusAuto, refs: refs(2, "R", 1), year: "silent"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := input(c.release, link)
			in.Context = c.context
			res := Identify(in, ix, c.titles, c.opt)
			if res.Status != c.status || (c.reason != "" && res.Reason != c.reason) {
				t.Fatalf("%s/%s, want %s/%s\n%s", res.Status, res.Reason, c.status, c.reason, res.Summary)
			}
			if c.status == StatusAuto && fmt.Sprint(res.Refs) != fmt.Sprint(c.refs) {
				t.Errorf("refs %v, want %v", res.Refs, c.refs)
			}
			year := ""
			for _, e := range res.Evidence {
				if e.Kind != KindTitleMatch || e.Detail["stage"] != "tie_break" {
					continue
				}
				if !strings.HasPrefix(e.Provenance, "release:") {
					t.Errorf("the tie-break evidence must name the release name as its origin: %q", e.Provenance)
				}
				switch {
				case e.Detail["year_agrees"] == true:
					year = "agrees"
				case e.Detail["year_conflict"] != nil:
					year = "conflict"
				default:
					year = "silent"
				}
				if c.status == StatusAuto && e.Verdict != VerdictSupports {
					t.Errorf("verdict %q", e.Verdict)
				}
			}
			if year != c.year {
				t.Errorf("year in the tie-break evidence: %q, want %q", year, c.year)
			}
			if again := Identify(in, ix, c.titles, c.opt); again.Hash() != res.Hash() {
				t.Error("not deterministic")
			}
		})
	}
	if rich.Year(2) != 2005 || rich.Year(9) != 0 || len(rich.ExtraTitles(2)) != 3 || len(plain.ExtraTitles(2)) != 0 {
		t.Errorf("index: year %d, extra %v", rich.Year(2), rich.ExtraTitles(2))
	}
}

// ninja is a 220-episode series on TVDB series 300 in five seasons, with an
// absolute ordering: the shape of a long show released as "Title.NNN".
func ninja() (*mapping.Index, *TitleIndex) {
	link := []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "300"}}
	s := func(aid int, from, to, season int) mapping.EffectiveSegment {
		x := seg(aid, domain.KindRegular, from, to, season, 1, mapping.ConfAgreed)
		x.ExternalID = "300"
		return x
	}
	abs := seg(10, domain.KindRegular, 1, 0, 0, 1, mapping.ConfDefault)
	abs.ExternalID, abs.Ordering, abs.HasSeason, abs.State = "300", mapping.OrderingAbsolute, false, mapping.StateDefault
	eff := &mapping.Effective{
		Anime: []domain.AnimeRecord{
			{AID: 10, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Ninja Show"}}, Last: map[domain.EpKind]int{"R": 220}, Links: link},
			{AID: 11, Type: "OVA", Titles: []domain.Title{{Type: "main", Value: "Ninja Show Special"}}, Last: map[domain.EpKind]int{"R": 2}, Links: link},
		},
		Segments: []mapping.EffectiveSegment{s(10, 1, 35, 1), s(10, 36, 83, 2), s(10, 84, 131, 3), s(10, 132, 183, 4), s(10, 184, 220, 5), abs},
	}
	return mapping.NewIndex(eff), NewTitleIndex(eff.Anime)
}

const (
	ninjaFolder = "Ninja.Show.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-Grp"
	ninjaLib    = "Ninja Show (2002) [tvdbid-300]/"
)

// ninjaLink is the library link name of absolute episode n.
func ninjaLink(n int) string {
	season, first := 1, 1
	for i, start := range []int{1, 36, 84, 132, 184} {
		if n >= start {
			season, first = i+1, start
		}
	}
	return fmt.Sprintf("%sSeason %02d/Ninja Show (2002) - S%02dE%02d - %03d - Title [DVD v4]-Grp.mkv", ninjaLib, season, season, n-first+1, n)
}

func ninjaFile(n int) string {
	return fmt.Sprintf("%s/Ninja.Show.%03d.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-Grp.mkv", ninjaFolder, n)
}

// ninjaResults identifies files 1..count. wrongOnly maps a file to the
// episode its single link claims instead; alsoWrong adds a second, wrong
// link next to the right one.
func ninjaResults(ix *mapping.Index, titles *TitleIndex, count int, wrongOnly, alsoWrong map[int]int) []Result {
	var out []Result
	for n := 1; n <= count; n++ {
		links := []string{ninjaLink(n)}
		if w, ok := wrongOnly[n]; ok {
			links = []string{ninjaLink(w)}
		}
		if w, ok := alsoWrong[n]; ok {
			links = append(links, ninjaLink(w))
		}
		out = append(out, Identify(input(ninjaFile(n), links...), ix, titles, Options{}))
	}
	return out
}

func countStatus(results []Result) map[string]int {
	m := map[string]int{}
	for _, r := range results {
		k := r.Status
		if r.Reason != "" {
			k += "/" + r.Reason
		}
		m[k]++
	}
	return m
}

// TestFolderConsensus has the real shape: 220 files "Title.NNN.v4…" in one
// release folder, 4 of which have only a wrong library link.
func TestFolderConsensus(t *testing.T) {
	ix, titles := ninja()
	wrongOnly := map[int]int{103: 3, 104: 4, 111: 11, 153: 53}
	alsoWrong := map[int]int{105: 5, 106: 6, 120: 20}
	first := ninjaResults(ix, titles, 220, wrongOnly, alsoWrong)
	if got := countStatus(first); got["auto"] != 213 || got["auto/"+ReasonSourceLinkConflict] != 3 || got["review/"+ReasonPositionalConflict] != 4 {
		t.Fatalf("first pass: %v", got)
	}
	out := FolderConsensus(ninjaFolder, first, FolderOptions{})
	if got := countStatus(out); got["auto"] != 213 || got["auto/"+ReasonSourceLinkConflict] != 3 || got["auto/"+ReasonFolderConsensus] != 4 || len(got) != 3 {
		t.Fatalf("after the consensus: %v", got)
	}
	for i, res := range out {
		n := i + 1
		w, target := wrongOnly[n]
		if !target {
			if res.Hash() != first[i].Hash() {
				t.Errorf("file %d was changed although it is not a target", n)
			}
			continue
		}
		if res.Status != StatusAuto || res.Tier != domain.TierInferred || res.Confidence != ConfFolderConsensus || res.Reason != ReasonFolderConsensus ||
			fmt.Sprint(res.Refs) != fmt.Sprint(refs(10, "R", n)) {
			t.Errorf("file %d: %s %s %.2f %q %v", n, res.Status, res.Tier, res.Confidence, res.Reason, res.Refs)
		}
		if len(res.SourceFindings) != 1 {
			t.Fatalf("file %d: findings %+v", n, res.SourceFindings)
		}
		f := res.SourceFindings[0]
		if f.Kind != FindingWrongLink || f.Link != ninjaLink(w) || fmt.Sprint(f.Claims) != fmt.Sprint(refs(10, "R", w)) || fmt.Sprint(f.Is) != fmt.Sprint(res.Refs) {
			t.Errorf("file %d: finding %+v", n, f)
		}
		var ev *Evidence
		for j := range res.Evidence {
			e := &res.Evidence[j]
			switch e.Kind {
			case KindFolderConsensus:
				ev = e
			case KindReleaseNumbering:
				if e.Verdict != VerdictSupports {
					t.Errorf("file %d: the release name must support the claim, got %s", n, e.Verdict)
				}
			case KindLibraryNumbering, KindLibraryAbsolute:
				if e.Verdict != VerdictConflicts {
					t.Errorf("file %d: the wrong link must conflict, got %s", n, e.Verdict)
				}
			}
		}
		if ev == nil {
			t.Fatalf("file %d: no folder_consensus evidence", n)
		}
		d := ev.Detail
		if d["files"] != 220 || d["numbered_files"] != 220 || d["identified"] != 216 || d["with_library_links"] != 220 || d["links_agree"] != 216 || d["links_disagree"] != 4 ||
			d["min_files"] != 8 || d["min_agreement"] != 0.95 || ev.Provenance != "folder:"+ninjaFolder || ev.Verdict != VerdictSupports {
			t.Errorf("file %d: evidence %v", n, d)
		}
		if rd := d["reading"].(map[string]any); rd["aid"] != 10 || rd["kind"] != "R" || rd["offset"] != 0 {
			t.Errorf("file %d: reading %v", n, rd)
		}
		if !strings.Contains(res.Summary, "216 of the folder's 220") || !strings.Contains(res.Summary, "0.85") {
			t.Errorf("file %d: summary %q", n, res.Summary)
		}
	}
	// Pure: the same input gives the same output, and the input is intact.
	again := FolderConsensus(ninjaFolder, first, FolderOptions{})
	for i := range out {
		if out[i].Hash() != again[i].Hash() {
			t.Fatalf("file %d: not deterministic", i+1)
		}
	}
	if got := countStatus(first); got["review/"+ReasonPositionalConflict] != 4 {
		t.Errorf("the input was modified: %v", got)
	}
}

// TestFolderConsensusDoesNotFire lists the nearest things the rule must
// leave alone.
func TestFolderConsensusDoesNotFire(t *testing.T) {
	ix, titles := ninja()
	conflicts := func(rs []Result) int { return countStatus(rs)["review/"+ReasonPositionalConflict] }
	fired := func(rs []Result) int { return countStatus(rs)["auto/"+ReasonFolderConsensus] }
	cases := []struct {
		name  string
		build func() []Result
		opt   FolderOptions
		// reviews is how many positional conflicts go in, and must come out.
		reviews int
	}{
		{name: "too few identified files", reviews: 1, build: func() []Result {
			return ninjaResults(ix, titles, 8, map[int]int{3: 13}, nil) // 7 identified
		}},
		{name: "agreement below the floor", reviews: 3, build: func() []Result {
			return ninjaResults(ix, titles, 20, map[int]int{3: 13, 4: 14, 5: 15}, nil) // 17 of 20
		}},
		{name: "the folder's files disagree among themselves", reviews: 4, build: func() []Result {
			rs := ninjaResults(ix, titles, 220, map[int]int{103: 3, 104: 4, 111: 11, 153: 53}, nil)
			// One file of the folder reads as another anime altogether.
			return append(rs, Identify(input(fmt.Sprintf("%s/Ninja.Show.%03d.v4.480p-Grp.mkv", ninjaFolder, 1), ninjaLib+"x.mkv"), mustOther(), titles, Options{}))
		}},
		{name: "a threshold above the rule's confidence", reviews: 4, opt: FolderOptions{AutoThreshold: 0.9}, build: func() []Result {
			return ninjaResults(ix, titles, 220, map[int]int{103: 3, 104: 4, 111: 11, 153: 53}, nil)
		}},
		{name: "switched off", reviews: 4, opt: FolderOptions{MinFiles: -1}, build: func() []Result {
			return ninjaResults(ix, titles, 220, map[int]int{103: 3, 104: 4, 111: 11, 153: 53}, nil)
		}},
		{name: "a higher file floor than the folder has", reviews: 4, opt: FolderOptions{MinFiles: 500}, build: func() []Result {
			return ninjaResults(ix, titles, 220, map[int]int{103: 3, 104: 4, 111: 11, 153: 53}, nil)
		}},
		{name: "a multi-episode name is never settled", reviews: 1, build: func() []Result {
			rs := ninjaResults(ix, titles, 40, nil, nil)
			return append(rs, Identify(input(ninjaFolder+"/Ninja.Show.041-042.v4.480p-Grp.mkv", ninjaLink(1)), ix, titles, Options{}))
		}},
		{name: "two links that both disagree", reviews: 1, build: func() []Result {
			rs := ninjaResults(ix, titles, 40, nil, nil)
			return append(rs, Identify(input(ninjaFile(41), ninjaLink(1), ninjaLink(2)), ix, titles, Options{}))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.build()
			if got := conflicts(in); got != c.reviews {
				t.Fatalf("the case is not what it says: %d positional conflicts, want %d: %v", got, c.reviews, countStatus(in))
			}
			out := FolderConsensus(ninjaFolder, in, c.opt)
			if fired(out) != 0 || conflicts(out) != c.reviews {
				t.Errorf("the rule fired: %v", countStatus(out))
			}
			for i := range in {
				if in[i].Hash() != out[i].Hash() {
					t.Errorf("result %d changed", i)
				}
			}
		})
	}
}

// mustOther is an index in which the series is another anime with other
// numbering: a file identified under it cannot be read as the folder's
// consensus reading.
func mustOther() *mapping.Index {
	link := []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "300"}}
	eff := &mapping.Effective{Anime: []domain.AnimeRecord{
		{AID: 77, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Ninja Show"}}, Last: map[domain.EpKind]int{"R": 5}, Links: link},
	}}
	return mapping.NewIndex(eff)
}

// TestFolderConsensusOffset: a folder numbered with series-absolute numbers
// that land in a later AniDB entry is read with a constant offset.
func TestFolderConsensusOffset(t *testing.T) {
	link := []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: "400"}}
	s1 := seg(20, domain.KindRegular, 1, 24, 1, 1, mapping.ConfAgreed)
	s2 := seg(21, domain.KindRegular, 1, 24, 2, 1, mapping.ConfAgreed)
	a1 := seg(20, domain.KindRegular, 1, 24, 0, 1, mapping.ConfAgreed)
	a2 := seg(21, domain.KindRegular, 1, 24, 0, 25, mapping.ConfAgreed)
	for _, s := range []*mapping.EffectiveSegment{&s1, &s2, &a1, &a2} {
		s.ExternalID = "400"
	}
	for _, s := range []*mapping.EffectiveSegment{&a1, &a2} {
		s.Ordering, s.HasSeason = mapping.OrderingAbsolute, false
	}
	eff := &mapping.Effective{
		Anime: []domain.AnimeRecord{
			{AID: 20, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Split Show"}}, Last: map[domain.EpKind]int{"R": 24}, Links: link},
			{AID: 21, Type: "TV", Titles: []domain.Title{{Type: "main", Value: "Split Show 2"}}, Last: map[domain.EpKind]int{"R": 24}, Links: link},
		},
		Segments: []mapping.EffectiveSegment{s1, s2, a1, a2},
	}
	ix, titles := mapping.NewIndex(eff), NewTitleIndex(eff.Anime)
	const folder = "Split.Show.S2.BD.1080p-Grp"
	lib := "Split Show (2010) [tvdbid-400]/Season 02/Split Show (2010) - S02E%02d - %03d - Title.mkv"
	var first []Result
	for n := 25; n <= 48; n++ {
		l := fmt.Sprintf(lib, n-24, n)
		if n == 32 {
			l = fmt.Sprintf(lib, 2, 26) // the only link of file 32 says episode 26
		}
		first = append(first, Identify(input(fmt.Sprintf("%s/Split.Show.%02d.BD.1080p-Grp.mkv", folder, n), l), ix, titles, Options{}))
	}
	if got := countStatus(first); got["auto"] != 23 || got["review/"+ReasonPositionalConflict] != 1 {
		t.Fatalf("first pass: %v\n%s", got, first[7].Summary)
	}
	out := FolderConsensus(folder, first, FolderOptions{})
	res := out[7]
	if res.Reason != ReasonFolderConsensus || fmt.Sprint(res.Refs) != fmt.Sprint(refs(21, "R", 8)) {
		t.Fatalf("file 32: %s %q %v\n%s", res.Status, res.Reason, res.Refs, res.Summary)
	}
	for _, e := range res.Evidence {
		if e.Kind == KindFolderConsensus {
			if rd := e.Detail["reading"].(map[string]any); rd["aid"] != 21 || rd["offset"] != -24 {
				t.Errorf("reading %v", rd)
			}
		}
	}
}
