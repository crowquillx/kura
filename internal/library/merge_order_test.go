package library

import (
	"fmt"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

func orderFixture() (base *Meta, zip, list Facts) {
	ep := func(n int) EpisodeKey { return EpisodeKey{Kind: domain.EpKind("R"), Number: n} }
	base = &Meta{Title: "AniDB Title", OriginalTitle: "原題", Plot: "AniDB plot.", StartDate: "2020-01-05", Tags: []string{"castle"},
		Episodes: map[EpisodeKey]EpisodeMeta{
			ep(1): {EID: 11, Title: "AniDB One", AirDate: "2020-01-05", Runtime: 25},
			ep(2): {EID: 12, Title: "AniDB Two", AirDate: "2020-01-12"},
		}}
	zip = Facts{Source: "ani.zip", Titles: map[string]string{"en": "Zip Title"}, PosterURL: "https://img.example/zip.jpg",
		Episodes: map[EpisodeKey]EpisodeFacts{
			ep(1): {EID: 11, Titles: map[string]string{"en": "Zip One"}, AirDate: "2020-01-06", Plot: "They arrive.", ThumbURL: "https://img.example/1.jpg"},
			// A gap: ani.zip knows the episode and has no title for it.
			ep(2): {EID: 12},
			ep(3): {EID: 13, Titles: map[string]string{"en": "Zip Three"}},
		}}
	list = Facts{Source: "anilist", Titles: map[string]string{"en": "List Title", "ja": "リスト"}, Plot: "AniList plot.", StartDate: "2020-01-04", Status: "Ended",
		Genres: []string{"Action"}, PosterURL: "https://img.example/list.jpg", BannerURL: "https://img.example/banner.jpg"}
	return base, zip, list
}

// TestMergeOrderedDefault: ani.zip, AniList, AniDB. The first source that
// has a value for a field supplies it, and a gap is filled by the next.
func TestMergeOrderedDefault(t *testing.T) {
	base, zip, list := orderFixture()
	dataset := Facts{Source: "dataset", Titles: map[string]string{"x-jat": "Dataset Title"}}
	m := MergeOrdered(base, []string{"en"}, []Facts{zip, list}, []Facts{dataset})
	ep := func(n int) EpisodeMeta { return m.Episodes[EpisodeKey{Kind: "R", Number: n}] }
	for _, c := range []struct{ field, got, want, source string }{
		{"title", m.Title, "Zip Title", "ani.zip"},
		{"original_title", m.OriginalTitle, "リスト", "anilist"}, // ani.zip has no Japanese title
		{"plot", m.Plot, "AniList plot.", "anilist"},          // ani.zip has no show plot
		{"start_date", m.StartDate, "2020-01-04", "anilist"},
		{"status", m.Status, "Ended", "anilist"},
		{"poster", m.PosterURL, "https://img.example/zip.jpg", "ani.zip"},
		{"banner", m.BannerURL, "https://img.example/banner.jpg", "anilist"},
	} {
		if c.got != c.want || m.Sources[c.field] != c.source {
			t.Errorf("%s: %q from %q, want %q from %q", c.field, c.got, m.Sources[c.field], c.want, c.source)
		}
	}
	if len(m.Tags) != 1 || m.Tags[0] != "castle" {
		t.Errorf("tags %v: AniDB's tags are kept whatever the order", m.Tags)
	}
	// Every poster, in the order the sources are read: the second stands in
	// while the first is not downloaded.
	if got := fmt.Sprint(m.PosterURLs); got != "[https://img.example/zip.jpg https://img.example/list.jpg]" {
		t.Errorf("poster URLs %s", got)
	}
	if m := MergeOrdered(base, nil, []Facts{list}, []Facts{zip, list}); fmt.Sprint(m.PosterURLs) != "[https://img.example/list.jpg https://img.example/zip.jpg]" {
		t.Errorf("AniList first, a repeated URL once: %v", m.PosterURLs)
	}
	if e := ep(1); e.Title != "Zip One" || e.Sources["title"] != "ani.zip" || e.AirDate != "2020-01-06" || e.Plot != "They arrive." ||
		e.Runtime != 25 || e.Sources["runtime"] != "anidb" || e.EID != 11 {
		t.Errorf("episode 1: %+v", e)
	}
	// ani.zip's gap is filled by AniDB, which is last.
	if e := ep(2); e.Title != "AniDB Two" || e.Sources["title"] != "anidb" || e.AirDate != "2020-01-12" || e.Sources["air_date"] != "anidb" {
		t.Errorf("episode 2: %+v", e)
	}
	if e := ep(3); e.Title != "Zip Three" || e.EID != 13 {
		t.Errorf("episode 3: %+v", e)
	}
}

// TestMergeOrderedCustom: AniDB first is what Merge does, and what Kura did
// before the order was a setting; AniList ahead of ani.zip turns the title.
func TestMergeOrderedCustom(t *testing.T) {
	base, zip, list := orderFixture()
	m := MergeOrdered(base, []string{"en"}, nil, []Facts{list, zip})
	if m.Title != "AniDB Title" || m.Sources["title"] != "anidb" || m.Plot != "AniDB plot." || m.StartDate != "2020-01-05" ||
		m.Status != "Ended" || m.Sources["status"] != "anilist" || m.PosterURL != "https://img.example/list.jpg" {
		t.Errorf("AniDB first: %+v (sources %v)", m, m.Sources)
	}
	if e := m.Episodes[EpisodeKey{Kind: "R", Number: 1}]; e.Title != "AniDB One" || e.AirDate != "2020-01-05" || e.Plot != "They arrive." || e.Sources["plot"] != "ani.zip" {
		t.Errorf("AniDB first, episode 1: %+v", e)
	}
	same := Merge(base, []string{"en"}, list, zip)
	if same.Title != m.Title || same.Plot != m.Plot || same.PosterURL != m.PosterURL || len(same.Episodes) != len(m.Episodes) {
		t.Errorf("Merge and MergeOrdered with nothing ahead of AniDB differ: %+v / %+v", same, m)
	}
	m = MergeOrdered(base, []string{"en"}, []Facts{list}, []Facts{zip})
	if m.Title != "List Title" || m.Sources["title"] != "anilist" || m.Plot != "AniList plot." {
		t.Errorf("AniList, AniDB, ani.zip: %q/%q from %v", m.Title, m.Plot, m.Sources)
	}
	if e := m.Episodes[EpisodeKey{Kind: "R", Number: 1}]; e.Title != "AniDB One" || e.ThumbURL != "https://img.example/1.jpg" {
		t.Errorf("AniList, AniDB, ani.zip, episode 1: %+v", e)
	}
	// AniDB's cached poster stands until a source ahead of it has one.
	base.Poster, base.PosterExt = []byte("img"), "jpg"
	if m := MergeOrdered(base, nil, nil, []Facts{zip}); m.Sources["poster"] != "anidb" || len(m.Poster) == 0 {
		t.Errorf("AniDB first with a cached poster: source %q", m.Sources["poster"])
	}
	if m := MergeOrdered(base, nil, []Facts{zip}, nil); m.Sources["poster"] != "ani.zip" || m.PosterURL != zip.PosterURL || len(m.Poster) == 0 {
		t.Errorf("ani.zip first with a cached AniDB poster: source %q, URL %q", m.Sources["poster"], m.PosterURL)
	}
	if MergeOrdered(nil, nil, nil, nil) != nil {
		t.Error("no source gives a Meta")
	}
}
