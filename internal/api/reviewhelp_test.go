package api

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store/db"
)

// A made-up franchise: a TV series, its sequel, an OVA entry and a film.
func suggestIndex() (*mapping.Index, map[int]*library.Meta) {
	anime := func(aid int, typ, title string, last map[domain.EpKind]int) domain.AnimeRecord {
		return domain.AnimeRecord{AID: aid, Type: typ, Titles: []domain.Title{{Type: "main", Value: title}}, Last: last}
	}
	ix := mapping.NewIndex(&mapping.Effective{Anime: []domain.AnimeRecord{
		anime(1, "TV", "Kura Hunter", map[domain.EpKind]int{"R": 12, "S": 2}),
		anime(2, "TV", "Kura Hunter Second", map[domain.EpKind]int{"R": 12}),
		anime(3, "OVA", "Kura Hunter Extra", map[domain.EpKind]int{"R": 2}),
		anime(4, "Movie", "Kura Hunter the Film", map[domain.EpKind]int{"R": 1}),
		anime(5, "TV", "Kura Hunter Unknown", nil),
	}})
	meta := map[int]*library.Meta{
		2: {Episodes: map[library.EpisodeKey]library.EpisodeMeta{{Kind: "R", Number: 7}: {Title: "Kura Hunter"}}},
		3: {Episodes: map[library.EpisodeKey]library.EpisodeMeta{{Kind: "R", Number: 1}: {Title: "Episode 1"}, {Kind: "R", Number: 2}: {Title: "Pinto"}}},
	}
	return ix, meta
}

func TestSuggestEpisodes(t *testing.T) {
	ix, meta := suggestIndex()
	for _, tc := range []struct {
		name  string
		taken []domain.EpisodeRef
		want  []string
	}{
		// The episode's title comes first, then the number as an OVA and as
		// a special; the only episode of the film last.
		{"[Grp] Kura Hunter OVA - 02 - Pinto [BD 1080p]", nil,
			[]string{"aid 3 ep 2 episode_title", "aid 1 ep S2 same_number", "aid 4 ep 1 only_episode"}},
		// A candidate is not suggested again.
		{"[Grp] Kura Hunter OVA - 02 - Pinto [BD 1080p]", []domain.EpisodeRef{{AID: 3, Kind: "R", Number: 2}},
			[]string{"aid 1 ep S2 same_number", "aid 4 ep 1 only_episode"}},
		// A plain number is a regular episode of any anime that has it. The
		// title nearest the name's comes first.
		{"[Grp] Kura Hunter Second - 09 [1080p]", nil, []string{"aid 2 ep 9 same_number", "aid 1 ep 9 same_number"}},
		{"[Grp] Kura Hunter - 01-02 [1080p]", []domain.EpisodeRef{{AID: 1, Kind: "R", Number: 1}, {AID: 1, Kind: "R", Number: 2}},
			[]string{"aid 2 ep 1-2 same_number", "aid 3 ep 1-2 same_number"}},
		// No number: the film.
		{"[Grp] Kura Hunter the Film [1080p]", nil, []string{"aid 4 ep 1 only_episode"}},
		// Nothing has an episode 90.
		{"[Grp] Kura Hunter - 90 [1080p]", nil, nil},
	} {
		var taken []candidate
		if tc.taken != nil {
			taken = []candidate{{Refs: tc.taken}}
		}
		got := suggestEpisodes(suggestInput{name: tc.name, rel: parse.Parse(tc.name), pool: []int{1, 2, 3, 4, 5}, index: ix, meta: meta, taken: taken})
		var have []string
		for _, s := range got {
			have = append(have, s.Label+" "+s.Reason)
		}
		if fmt.Sprint(have) != fmt.Sprint(tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, have, tc.want)
		}
	}
}

func TestTitleInName(t *testing.T) {
	for _, tc := range []struct {
		title, name, show string
		want              bool
	}{
		{"Jack", "[Grp] Kura Hunter OVA - 01 - Jack [1080p]", "Kura Hunter OVA", true},
		{"Enter: the Hunter!", "Kura.Hunter.S01E01.Enter.the.Hunter.1080p", "Kura Hunter", true},
		{"Jack", "[Grp] Kura Hunter OVA - 01 - Jackal [1080p]", "Kura Hunter OVA", false},
		{"Kura Hunter", "[Grp] Kura Hunter - 01", "Kura Hunter", false}, // the show's own title
		{"Episode 1", "[Grp] Kura Hunter - Episode 1", "Kura Hunter", false},
		{"1080", "[Grp] Kura Hunter - 01 [1080]", "Kura Hunter", false},
		{"", "[Grp] Kura Hunter - 01", "Kura Hunter", false},
	} {
		if got := titleInName(tc.title, tc.name, tc.show); got != tc.want {
			t.Errorf("titleInName(%q, %q) = %v", tc.title, tc.name, got)
		}
	}
}

func TestEvidenceAnime(t *testing.T) {
	got := evidenceAnime([]db.IdentificationEvidence{
		{Detail: `{"title":"x","anime":[7,9]}`, Candidates: "[]"},
		{Detail: `{"aid":5}`, Candidates: `[{"via":"x","refs":[{"aid":9,"kind":"R","number":1}]}]`},
		{Detail: `{"anime":"a name"}`, Candidates: "[]"},
		{Detail: `[]`, Candidates: "[]"},
	})
	if fmt.Sprint(got) != "[9 7 5]" {
		t.Errorf("evidence anime: %v", got)
	}
}

// TestReviewHelpThroughTheAPI: the candidates endpoint says what each
// candidate episode is, from stored metadata.
func TestReviewHelpThroughTheAPI(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	ep := func(n int) domain.EpisodeRef { return domain.EpisodeRef{AID: 239, Kind: "R", Number: n} }
	h.seedAirDates(239, map[domain.EpisodeRef]string{ep(103): "2004-10-06"})
	ctx := context.Background()
	var eid int64
	h.must(h.rt.Store.ReadDB().QueryRowContext(ctx, `SELECT eid FROM anidb_episodes WHERE aid = 239 AND number = 103`).Scan(&eid))
	h.must(h.rt.Store.Q().InsertAniDBEpisodeTitle(ctx, db.InsertAniDBEpisodeTitleParams{Eid: eid, Lang: "en", Value: "A Made-up Title"}))

	item := items(h.want(h.do("GET", "/identifications?status=review&reason=positional_conflict", nil), 200))[0]
	path := fmt.Sprintf("/identifications/%v/candidates", item["id"])
	got := h.want(h.do("GET", path, nil), 200)
	refs := map[float64]map[string]any{}
	for _, r := range got.Body["refs"].([]any) {
		m := r.(map[string]any)
		refs[m["number"].(float64)] = m
	}
	if r := refs[103]; r["title"] != "A Made-up Title" || r["air_date"] != "2004-10-06" || r["anidb_eid"] != float64(eid) || r["label"] != "103" || r["in_library"] != false || r["title_in_name"] != false {
		t.Errorf("episode 103: %v", r)
	}
	if r := refs[3]; r == nil || r["title"] != nil {
		t.Errorf("episode 3: %v", r)
	}
	anime := got.Body["anime"].([]any)
	if len(anime) != 1 || anime[0].(map[string]any)["aid"] != float64(239) || anime[0].(map[string]any)["title"] == "" || anime[0].(map[string]any)["poster_url"] != nil {
		t.Errorf("anime: %v", anime)
	}
	if _, ok := got.Body["suggestions"].([]any); !ok {
		t.Errorf("suggestions: %s", got.Raw)
	}
	for _, e := range items(got)[0]["episodes"].([]any) {
		if m := e.(map[string]any); m["kind"] == "R" && m["number"] == float64(103) && m["title"] != "A Made-up Title" {
			t.Errorf("episode list: %v", m)
		}
	}
	// A file counts until it is retired.
	inLibrary := func() any {
		t.Helper()
		for _, e := range items(h.want(h.do("GET", path, nil), 200))[0]["episodes"].([]any) {
			if m := e.(map[string]any); m["kind"] == "R" && m["number"] == float64(1) {
				return m["in_library"]
			}
		}
		t.Fatal("episode 1 is not listed")
		return nil
	}
	if inLibrary() != true {
		t.Error("episode 1 is in the library")
	}
	held, err := h.rt.Store.Q().ListEpisodeAssets(ctx, sql.NullInt64{Int64: 239, Valid: true})
	h.must(err)
	for _, a := range held {
		now := h.rt.Store.Now()
		h.must(h.rt.Store.Q().SetAssetState(ctx, db.SetAssetStateParams{State: "missing", MissingSince: sql.NullString{String: now, Valid: true}, LastSeenAt: now, ID: a.AssetID}))
	}
	if inLibrary() != false {
		t.Error("episode 1 is in the library, though its file is missing")
	}
	for _, a := range held {
		h.must(h.rt.Store.Q().SetAssetState(ctx, db.SetAssetStateParams{State: "retired", LastSeenAt: h.rt.Store.Now(), ID: a.AssetID}))
	}
	if inLibrary() != false {
		t.Error("episode 1 is in the library, though its file is retired")
	}
	// A search answers with the anime alone.
	if s := h.want(h.do("GET", path+"?q=naruto", nil), 200); len(s.Body["refs"].([]any)) != 0 || len(s.Body["suggestions"].([]any)) != 0 {
		t.Errorf("search: %s", s.Raw)
	}
}
