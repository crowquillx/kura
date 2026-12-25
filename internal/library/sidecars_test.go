package library

import (
	"encoding/xml"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/publish"
)

// The three structs below repeat the element names of Silo's NFO reader,
// read at silo-server commit a78b690f137e in internal/metadata/nfo/nfo.go:
// nfoCommon and nfoTVShow for <tvshow>, nfoSeason for <season>, nfoEpisode
// for <episodedetails>, and nfoUniqueID. Only the elements Kura writes are
// repeated. A sidecar that decodes into them with the expected values uses
// names Silo reads; nothing here was run against a Silo server.
type siloUniqueID struct {
	Type    string `xml:"type,attr"`
	Default string `xml:"default,attr"`
	Value   string `xml:",chardata"`
}

type siloTVShow struct {
	XMLName       xml.Name       `xml:"tvshow"`
	Title         string         `xml:"title"`
	OriginalTitle string         `xml:"originaltitle"`
	Year          string         `xml:"year"`
	Plot          string         `xml:"plot"`
	Premiered     string         `xml:"premiered"`
	Status        string         `xml:"status"`
	Genres        []string       `xml:"genre"`
	Tags          []string       `xml:"tag"`
	UniqueIDs     []siloUniqueID `xml:"uniqueid"`
	TmdbID        string         `xml:"tmdbid"`
	TvdbID        string         `xml:"tvdbid"`
	ImdbID        string         `xml:"imdbid"`
}

type siloSeason struct {
	XMLName      xml.Name `xml:"season"`
	Title        string   `xml:"title"`
	SeasonName   string   `xml:"seasonname"`
	Plot         string   `xml:"plot"`
	SeasonNumber string   `xml:"seasonnumber"`
	Premiered    string   `xml:"premiered"`
}

type siloEpisode struct {
	XMLName   xml.Name       `xml:"episodedetails"`
	Title     string         `xml:"title"`
	Season    string         `xml:"season"`
	Episode   string         `xml:"episode"`
	Plot      string         `xml:"plot"`
	Aired     string         `xml:"aired"`
	Runtime   string         `xml:"runtime"`
	UniqueIDs []siloUniqueID `xml:"uniqueid"`
}

// Silo's firstDate keeps a date only when it matches this pattern
// (nfoDatePattern), and its showstatus.Normalize knows these words.
var (
	siloDate     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	siloStatuses = map[string]bool{"continuing": true, "ended": true, "upcoming": true}
)

func shiroMeta() *Meta {
	return &Meta{Title: "The Storehouse Castle", OriginalTitle: "蔵の城", Plot: "A castle & its <keeper>.", StartDate: "2020-01-05", EndDate: "2020-01-19",
		Tags: []string{"castle", "slow life"},
		Episodes: map[EpisodeKey]EpisodeMeta{
			{domain.KindRegular, 1}: {EID: 8100001, Title: "The Gate", AirDate: "2020-01-05", Plot: "The gate opens.", Runtime: 24},
			{domain.KindRegular, 2}: {EID: 8100002, Title: "The Key", AirDate: "2020-01", Runtime: 24},
			{domain.KindSpecial, 1}: {EID: 8100101, Title: "Picnic", AirDate: "2020-03-01", Runtime: 12},
		}}
}

func shiroInputs(meta *Meta) Inputs {
	a := Anime{ID: 1, AID: 800001, Title: "Kura no Shiro", Last: map[domain.EpKind]int{"R": 4}, Meta: meta}
	return Inputs{Now: now, Anime: []Anime{a}, Items: []Item{
		item(10, "R", 1, "/media/remote/a/Shiro.01.mkv"),
		item(11, "R", 2, "/media/remote/a/Shiro.02-03.mkv"),
		item(11, "R", 3, "/media/remote/a/Shiro.02-03.mkv"),
		item(12, "R", 4, "/media/remote/a/Shiro.04.mkv"), // no metadata for episode 4
		item(13, "S", 1, "/media/remote/a/Shiro.SP1.mkv"),
	}}
}

func files(d publish.Desired) map[string]string {
	m := map[string]string{}
	for _, f := range d.Files {
		m[f.RelPath] = string(f.Content)
	}
	return m
}

func TestSidecarsUseTheNamesSiloReads(t *testing.T) {
	des, rep := Plan(shiroInputs(shiroMeta()))
	got := files(des)
	const folder = "Kura no Shiro [anidb-800001]"
	// File names: tvshow.nfo in the show folder, season.nfo in each season
	// folder, and <basename>.nfo beside each link (Silo: lookup.go
	// tvshowNFOName, series_depth.go "season.nfo" and
	// mediaBasename(mediaPath)+".nfo").
	want := []string{
		folder + "/tvshow.nfo",
		folder + "/Season 00/season.nfo",
		folder + "/Season 01/season.nfo",
		folder + "/Season 00/Kura no Shiro - S00E01.nfo",
		folder + "/Season 01/Kura no Shiro - S01E01.nfo",
		folder + "/Season 01/Kura no Shiro - S01E02-E03.nfo",
	}
	if len(got) != len(want) || rep.Sidecars != len(want) {
		t.Fatalf("sidecars: %v", reflect.ValueOf(got).MapKeys())
	}
	links := paths(des)
	for _, w := range want {
		body, ok := got[w]
		if !ok {
			t.Fatalf("missing sidecar %s", w)
		}
		if strings.HasSuffix(w, ".nfo") && !strings.HasSuffix(w, "season.nfo") && !strings.HasSuffix(w, "tvshow.nfo") {
			if _, ok := links[strings.TrimSuffix(w, ".nfo")+".mkv"]; !ok {
				t.Errorf("%s has no link of the same base name", w)
			}
		}
		for _, banned := range []string{"tvdb", "tmdb", "imdb"} {
			if strings.Contains(strings.ToLower(body), banned) {
				t.Errorf("%s mentions %s", w, banned)
			}
		}
	}

	var show siloTVShow
	if err := xml.Unmarshal([]byte(got[folder+"/tvshow.nfo"]), &show); err != nil {
		t.Fatal(err)
	}
	if show.Title != "The Storehouse Castle" || show.OriginalTitle != "蔵の城" || show.Plot != "A castle & its <keeper>." || show.Year != "2020" ||
		show.Premiered != "2020-01-05" || !siloDate.MatchString(show.Premiered) || show.Status != "Ended" || !siloStatuses[strings.ToLower(show.Status)] {
		t.Errorf("tvshow %+v", show)
	}
	if !reflect.DeepEqual(show.Tags, []string{"castle", "slow life"}) || len(show.Genres) != 0 {
		t.Errorf("tags %v genres %v", show.Tags, show.Genres)
	}
	if len(show.UniqueIDs) != 1 || show.UniqueIDs[0].Type != "anidb" || show.UniqueIDs[0].Value != "800001" || show.TmdbID+show.TvdbID+show.ImdbID != "" {
		t.Errorf("unique IDs %+v", show.UniqueIDs)
	}

	var s1, s0 siloSeason
	if err := xml.Unmarshal([]byte(got[folder+"/Season 01/season.nfo"]), &s1); err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal([]byte(got[folder+"/Season 00/season.nfo"]), &s0); err != nil {
		t.Fatal(err)
	}
	if s1.SeasonNumber != "1" || s1.Premiered != "2020-01-05" || s1.Title != "" || s0.SeasonNumber != "0" || s0.Title != "Specials" || s0.Premiered != "" {
		t.Errorf("seasons %+v %+v", s1, s0)
	}

	var e1, e2, sp siloEpisode
	for path, dst := range map[string]*siloEpisode{
		folder + "/Season 01/Kura no Shiro - S01E01.nfo":     &e1,
		folder + "/Season 01/Kura no Shiro - S01E02-E03.nfo": &e2,
		folder + "/Season 00/Kura no Shiro - S00E01.nfo":     &sp,
	} {
		if err := xml.Unmarshal([]byte(got[path]), dst); err != nil {
			t.Fatal(err)
		}
	}
	if e1.Title != "The Gate" || e1.Season != "1" || e1.Episode != "1" || e1.Aired != "2020-01-05" || e1.Plot != "The gate opens." || e1.Runtime != "24" ||
		len(e1.UniqueIDs) != 1 || e1.UniqueIDs[0].Type != "anidb" || e1.UniqueIDs[0].Value != "8100001" {
		t.Errorf("episode 1 %+v", e1)
	}
	// A file of two episodes carries the first one's details; a date that
	// is not a full date is left out, because Silo would drop it.
	if e2.Title != "The Key" || e2.Episode != "2" || e2.Aired != "" || e2.UniqueIDs[0].Value != "8100002" {
		t.Errorf("episode 2-3 %+v", e2)
	}
	if sp.Season != "0" || sp.Episode != "1" || sp.Title != "Picnic" {
		t.Errorf("special %+v", sp)
	}
}

func TestMetadataChangesSidecarsOnly(t *testing.T) {
	without, _ := Plan(shiroInputs(nil))
	with, _ := Plan(shiroInputs(shiroMeta()))
	changed := shiroMeta()
	changed.Title, changed.Plot, changed.Poster, changed.PosterExt = "Another Title", "Another plot.", []byte("\x89PNG\r\n\x1a\n"), "png"
	changed.Episodes[EpisodeKey{domain.KindRegular, 1}] = EpisodeMeta{EID: 8100001, Title: "Renamed"}
	again, _ := Plan(shiroInputs(changed))
	if !reflect.DeepEqual(without.Links, with.Links) || !reflect.DeepEqual(with.Links, again.Links) {
		t.Fatalf("links depend on metadata:\n%v\n%v\n%v", without.Links, with.Links, again.Links)
	}
	// Without metadata the tree is what it was before this feature: one
	// tvshow.nfo, byte for byte.
	if len(without.Files) != 1 || string(without.Files[0].Content) != string(tvShowNFO(Anime{ID: 1, AID: 800001, Title: "Kura no Shiro"}, time.Time{})) {
		t.Errorf("sidecars without metadata: %+v", files(without))
	}
	if got := files(again); got["Kura no Shiro [anidb-800001]/poster.png"] == "" || !strings.Contains(got["Kura no Shiro [anidb-800001]/tvshow.nfo"], "Another Title") {
		t.Errorf("changed metadata is not in the sidecars: %v", reflect.ValueOf(got).MapKeys())
	}
}

func TestStatusFollowsTheDates(t *testing.T) {
	for _, c := range []struct{ start, end, want string }{
		{"2020-01-05", "2020-01-19", "Ended"},
		{"2026-10-01", "", "Continuing"},
		{"2026-10-01", "2027-03-01", "Continuing"},
		{"2027-01-01", "", "Upcoming"},
		{"2026", "", ""},
		{"2002-10-03", "2007-02", "Ended"},
		{"2002-10-03", "2007", "Ended"},
		{"2026-10-01", now.Format("2006-01"), "Continuing"},
		{"2026-10-01", now.Format("2006"), "Continuing"},
		{"", "", ""},
	} {
		if got := status(&Meta{StartDate: c.start, EndDate: c.end}, now); got != c.want {
			t.Errorf("status(%q, %q) = %q, want %q", c.start, c.end, got, c.want)
		}
	}
}

func TestPreferredTitle(t *testing.T) {
	titles := []domain.Title{{Lang: "x-jat", Type: "main", Value: "Kura no Shiro"}, {Lang: "en", Type: "official", Value: "The Storehouse Castle"},
		{Lang: "ja", Type: "official", Value: "蔵の城"}, {Lang: "en", Type: "synonym", Value: "Castle of Kura"}, {Lang: "de", Type: "synonym", Value: "Burg"}}
	for _, c := range []struct {
		order []string
		want  string
	}{
		{[]string{"en", "x-jat", "ja"}, "The Storehouse Castle"},
		{[]string{"x-jat", "en"}, "Kura no Shiro"},
		{[]string{"ja"}, "蔵の城"},
		{[]string{"de", "fr"}, "Kura no Shiro"}, // a synonym is never chosen; the main title is the fallback
		{nil, "Kura no Shiro"},
	} {
		if got := PreferredTitle(titles, c.order, "fallback"); got != c.want {
			t.Errorf("order %v: %q, want %q", c.order, got, c.want)
		}
	}
	if got := PreferredTitle(nil, DefaultTitleOrder, "fallback"); got != "fallback" {
		t.Errorf("no titles: %q", got)
	}
	ep := map[string]string{"ja": "鍵", "x-jat": "Kagi", "de": "Schluessel"}
	if got := PreferredEpisodeTitle(ep, []string{"en", "x-jat"}); got != "Kagi" {
		t.Errorf("episode title %q", got)
	}
	if got := PreferredEpisodeTitle(map[string]string{"fr": "Clef", "de": "Schluessel"}, []string{"ja"}); got != "Schluessel" {
		t.Errorf("episode title with no preferred language: %q", got)
	}
}

func TestCleanDescription(t *testing.T) {
	in := "The keeper http://anidb.net/ch123 [Kura] guards [i]the[/i] gate.\r\nSource: https://anidb.net/cr9 [someone]  "
	want := "The keeper Kura guards the gate.\nSource: someone"
	if got := CleanDescription(in); got != want {
		t.Errorf("got %q", got)
	}
}
