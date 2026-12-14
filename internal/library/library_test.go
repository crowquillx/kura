package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/publish"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

var now = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func naruto() Anime {
	return Anime{ID: 1, AID: 239, Title: "Naruto", Last: map[domain.EpKind]int{"R": 220, "S": 2}}
}

func item(asset int64, kind domain.EpKind, n int, target string) Item {
	return Item{AssetID: asset, AnimeID: 1, Kind: kind, Number: n, Target: target, State: "available", Size: 100}
}

func paths(d publish.Desired) map[string]string {
	m := map[string]string{}
	for _, l := range d.Links {
		m[l.RelPath] = l.Target
	}
	return m
}

func TestPlanShape(t *testing.T) {
	in := Inputs{Now: now, Anime: []Anime{
		naruto(),
		{ID: 2, AID: 12661, Title: "Boruto: Naruto Next Generations", OriginalTitle: "BORUTO", Year: 2017, Last: map[domain.EpKind]int{"R": 293}},
		{ID: 3, AID: 9, Title: "Long/Runner?", Last: map[domain.EpKind]int{"R": 1100}},
		{ID: 4, Title: "Provisional"},
	}, Items: []Item{
		item(10, "R", 3, "/media/remote/__all__/Rel/Naruto.003.v4.mkv"),
		item(11, "R", 103, "/media/remote/__all__/Rel/Naruto.103.v4.MKV"),
		item(12, "S", 1, "/media/remote/__all__/Rel/Naruto.SP1.mp4"),
		item(13, "C", 1, "/media/remote/__all__/Rel/Naruto.NCOP1.mkv"),
		item(13, "T", 2, "/media/remote/__all__/Rel/Naruto.PV2.mkv"),
		// one asset covering three consecutive episodes
		item(14, "R", 10, "/media/remote/__all__/Rel/Naruto.010-012.mkv"),
		item(14, "R", 11, "/media/remote/__all__/Rel/Naruto.010-012.mkv"),
		item(14, "R", 12, "/media/remote/__all__/Rel/Naruto.010-012.mkv"),
		{AssetID: 20, AnimeID: 2, Kind: "R", Number: 7, Target: "/media/remote/b7.mkv", State: "available"},
		{AssetID: 30, AnimeID: 3, Kind: "R", Number: 1001, Target: "/media/remote/l.mkv", State: "available"},
		{AssetID: 40, AnimeID: 4, Kind: "R", Number: 1, Target: "/media/remote/p.mkv", State: "available"},
	}}
	des, rep := Plan(in)
	got := paths(des)
	want := map[string]string{
		"Naruto [anidb-239]/Season 01/Naruto - S01E003.mkv":                                                       "/media/remote/__all__/Rel/Naruto.003.v4.mkv",
		"Naruto [anidb-239]/Season 01/Naruto - S01E103.mkv":                                                       "/media/remote/__all__/Rel/Naruto.103.v4.MKV",
		"Naruto [anidb-239]/Season 01/Naruto - S01E010-E012.mkv":                                                  "/media/remote/__all__/Rel/Naruto.010-012.mkv",
		"Naruto [anidb-239]/Season 00/Naruto - S00E01.mp4":                                                        "/media/remote/__all__/Rel/Naruto.SP1.mp4",
		"Boruto - Naruto Next Generations [anidb-12661]/Season 01/Boruto - Naruto Next Generations - S01E007.mkv": "/media/remote/b7.mkv",
		"Long Runner [anidb-9]/Season 01/Long Runner - S01E1001.mkv":                                              "/media/remote/l.mkv",
		// A provisional anime has no AniDB ID: no tag in the folder name.
		"Provisional/Season 01/Provisional - S01E01.mkv": "/media/remote/p.mkv",
	}
	if len(got) != len(want) {
		t.Errorf("links: %v", got)
	}
	for p, target := range want {
		if got[p] != target {
			t.Errorf("link %q -> %q, want %q", p, got[p], target)
		}
	}
	if rep.Shows != 4 || rep.Links != 7 || rep.Sidecars != 4 || rep.Provisional != 0 || rep.ProvisionalShows != 1 {
		t.Errorf("report: %+v", rep)
	}
	if rep.UnpublishedKinds["C"] != 1 || rep.UnpublishedKinds["T"] != 1 {
		t.Errorf("unpublished kinds: %v", rep.UnpublishedKinds)
	}
	if rep.NewFolderNames[1] != "Naruto [anidb-239]" || rep.NewFolderNames[4] != "Provisional" || len(rep.NewFolderNames) != 4 {
		t.Errorf("new folder names: %v", rep.NewFolderNames)
	}
	keys := map[string]bool{}
	for _, l := range des.Links {
		if keys[l.Key] {
			t.Errorf("duplicate key %s", l.Key)
		}
		keys[l.Key] = true
		for _, bad := range []string{"v4", "480p", "JySzE", "Rel"} {
			if strings.Contains(l.RelPath, bad) {
				t.Errorf("link name carries release details: %s", l.RelPath)
			}
		}
		if err := publish.ValidRelPath(l.RelPath); err != nil {
			t.Error(err)
		}
	}
	if !keys["ep:239:10-12"] || !keys["ep:239:S1"] {
		t.Errorf("keys: %v", keys)
	}

	// The names must parse in Silo's scanner. This is the labelled-episode
	// pattern and the range continuation from its internal/naming/episode.go
	// at commit a78b690f137e: any number of digits (at most five) after E,
	// and "-E<n>" directly after the first number for a range.
	silo := regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])s(?:eason)?[ ._-]*(\d{1,4})[ ._-]*(?:e(?:p(?:isode)?)?[ ._-]*|x[ ._-]*e?[ ._-]*)(\d+)(?:-E(\d+))?`)
	for _, l := range des.Links {
		base := strings.TrimSuffix(filepath.Base(l.RelPath), filepath.Ext(l.RelPath))
		m := silo.FindStringSubmatch(base)
		if m == nil || len(m[2]) > 5 {
			t.Errorf("Silo would not read %q", base)
			continue
		}
		season, _ := strconv.Atoi(m[1])
		if wantSeason := strings.Contains(l.RelPath, "/Season 00/"); (season == 0) != wantSeason {
			t.Errorf("%q: season %d", base, season)
		}
		if strings.Contains(l.Key, "10-12") && (m[2] != "010" || m[3] != "012") {
			t.Errorf("multi-episode name %q parsed as %v", base, m)
		}
	}
}

func TestTVShowNFO(t *testing.T) {
	nfo := string(TVShowNFO(Anime{AID: 12661, Title: "Boruto: Naruto <Next> & Generations", OriginalTitle: "BORUTO", Year: 2017}))
	for _, want := range []string{"<title>Boruto: Naruto &lt;Next&gt; &amp; Generations</title>", "<originaltitle>BORUTO</originaltitle>", "<year>2017</year>", `<uniqueid type="anidb" default="true">12661</uniqueid>`} {
		if !strings.Contains(nfo, want) {
			t.Errorf("nfo lacks %s:\n%s", want, nfo)
		}
	}
	// Silo merges shows across libraries on these IDs; they must not appear.
	for _, bad := range []string{"tvdb", "tmdb", "imdb", "<id>", "episodeguide"} {
		if strings.Contains(strings.ToLower(nfo), bad) {
			t.Errorf("nfo contains %q:\n%s", bad, nfo)
		}
	}
	if strings.Contains(string(TVShowNFO(Anime{AID: 1, Title: "X"})), "<year>") {
		t.Error("year written when unknown")
	}
}

func TestFolderNameIsStable(t *testing.T) {
	a := naruto()
	in := Inputs{Now: now, Anime: []Anime{a}, Items: []Item{item(10, "R", 3, "/media/remote/a.mkv")}}
	_, rep := Plan(in)
	if rep.NewFolderNames[1] != "Naruto [anidb-239]" {
		t.Fatalf("first name: %v", rep.NewFolderNames)
	}
	// The stored name wins even when the title later changes.
	in.Anime[0].FolderName = "Naruto [anidb-239]"
	in.Anime[0].Title = "NARUTO -ナルト-"
	des, rep := Plan(in)
	if len(rep.NewFolderNames) != 0 {
		t.Errorf("a stored folder name was reassigned: %v", rep.NewFolderNames)
	}
	if des.Links[0].RelPath != "Naruto [anidb-239]/Season 01/Naruto - S01E003.mkv" {
		t.Errorf("path moved with the title: %s", des.Links[0].RelPath)
	}
	if !strings.Contains(string(des.Files[0].Content), "NARUTO -ナルト-") {
		t.Error("the sidecar should carry the current title")
	}
	for title, want := range map[string]string{
		"Re:Zero kara Hajimeru Isekai Seikatsu":  "Re Zero kara Hajimeru Isekai Seikatsu [anidb-5]",
		"Fate/stay night: Unlimited Blade Works": "Fate stay night - Unlimited Blade Works [anidb-5]",
		"  ...  ":                                "Anime [anidb-5]",
		"K-On!!":                                 "K-On!! [anidb-5]",
	} {
		if got := FolderName(title, 5); got != want {
			t.Errorf("FolderName(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestAlternatesAndPreference(t *testing.T) {
	base := func() []Item {
		return []Item{
			{AssetID: 1, AnimeID: 1, Kind: "R", Number: 5, Target: "/media/remote/a480.mkv", State: "available", Resolution: 480, Version: 4, Size: 300},
			{AssetID: 2, AnimeID: 1, Kind: "R", Number: 5, Target: "/media/remote/b1080.mkv", State: "available", Resolution: 1080, Size: 100},
			{AssetID: 3, AnimeID: 1, Kind: "R", Number: 5, Target: "/media/remote/c1080v2.mkv", State: "available", Resolution: 1080, Version: 2, Size: 100},
			{AssetID: 4, AnimeID: 1, Kind: "R", Number: 5, Target: "/media/remote/d1080v2big.mkv", State: "available", Resolution: 1080, Version: 2, Size: 900},
			{AssetID: 5, AnimeID: 1, Kind: "R", Number: 5, Target: "/media/remote/e1080v2big.mkv", State: "available", Resolution: 1080, Version: 2, Size: 900},
		}
	}
	pick := func(items []Item) (string, Report) {
		des, rep := Plan(Inputs{Now: now, Anime: []Anime{naruto()}, Items: items})
		if len(des.Links) != 1 {
			t.Fatalf("exactly one link per episode, got %d", len(des.Links))
		}
		return des.Links[0].Target, rep
	}
	// resolution, then version, then size, then lowest asset ID
	target, rep := pick(base())
	if target != "/media/remote/d1080v2big.mkv" {
		t.Errorf("picked %s", target)
	}
	if len(rep.Alternates) != 1 || rep.Alternates[0].Published != 4 || len(rep.Alternates[0].Alternates) != 4 || rep.Alternates[0].Episodes != "5" {
		t.Errorf("alternates: %+v", rep.Alternates)
	}
	// a manual pin beats everything
	items := base()
	items[0].Manual = true
	if target, _ := pick(items); target != "/media/remote/a480.mkv" {
		t.Errorf("manual pin: picked %s", target)
	}
	// input order does not matter
	items = base()
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	if target, _ := pick(items); target != "/media/remote/d1080v2big.mkv" {
		t.Errorf("reversed input: picked %s", target)
	}
	// a missing asset loses to one that is there
	items = base()
	items[3].State, items[3].MissingSince = "missing", now.Add(-time.Hour)
	if target, _ := pick(items); target != "/media/remote/e1080v2big.mkv" {
		t.Errorf("missing preferred: picked %s", target)
	}
}

func TestMissingGraceAndMountOutage(t *testing.T) {
	items := []Item{
		{AssetID: 1, AnimeID: 1, Kind: "R", Number: 1, Target: "/media/remote/1.mkv", State: "mount_unavailable"},
		{AssetID: 2, AnimeID: 1, Kind: "R", Number: 2, Target: "/media/remote/2.mkv", State: "missing", MissingSince: now.Add(-71 * time.Hour)},
		{AssetID: 3, AnimeID: 1, Kind: "R", Number: 3, Target: "/media/remote/3.mkv", State: "missing", MissingSince: now.Add(-73 * time.Hour)},
	}
	des, rep := Plan(Inputs{Now: now, Anime: []Anime{naruto()}, Items: items})
	got := paths(des)
	if len(got) != 2 || got["Naruto [anidb-239]/Season 01/Naruto - S01E001.mkv"] == "" || got["Naruto [anidb-239]/Season 01/Naruto - S01E002.mkv"] == "" {
		t.Errorf("links: %v", got)
	}
	if rep.MountUnavailableKept != 1 || rep.MissingKept != 1 || rep.MissingExpired != 1 {
		t.Errorf("report: %+v", rep)
	}
	// A shorter grace period drops the second one too.
	des, rep = Plan(Inputs{Now: now, Anime: []Anime{naruto()}, Items: items, MissingGrace: time.Hour})
	if len(des.Links) != 1 || rep.MissingExpired != 2 {
		t.Errorf("grace 1h: %d links, %+v", len(des.Links), rep)
	}
}

func TestOverlappingMultiEpisode(t *testing.T) {
	items := []Item{
		{AssetID: 1, AnimeID: 1, Kind: "R", Number: 1, Target: "/media/remote/single.mkv", State: "available", Resolution: 1080},
		{AssetID: 2, AnimeID: 1, Kind: "R", Number: 1, Target: "/media/remote/double.mkv", State: "available", Resolution: 480},
		{AssetID: 2, AnimeID: 1, Kind: "R", Number: 2, Target: "/media/remote/double.mkv", State: "available", Resolution: 480},
		{AssetID: 3, AnimeID: 1, Kind: "R", Number: 4, Target: "/media/remote/gap.mkv", State: "available"},
		{AssetID: 3, AnimeID: 1, Kind: "R", Number: 6, Target: "/media/remote/gap.mkv", State: "available"},
	}
	des, rep := Plan(Inputs{Now: now, Anime: []Anime{naruto()}, Items: items})
	got := paths(des)
	// Episode 2 exists only in the double file, so it is published as well.
	if got["Naruto [anidb-239]/Season 01/Naruto - S01E001.mkv"] != "/media/remote/single.mkv" ||
		got["Naruto [anidb-239]/Season 01/Naruto - S01E001-E002.mkv"] != "/media/remote/double.mkv" ||
		got["Naruto [anidb-239]/Season 01/Naruto - S01E004.mkv"] != "/media/remote/gap.mkv" || len(got) != 3 {
		t.Errorf("links: %v", got)
	}
	if len(rep.Notes) != 2 {
		t.Errorf("notes: %+v", rep.Notes)
	}
}

// TestUpgradeRetargetsSamePath publishes a plan, then a better asset
// arrives, and the only change on disk is one atomic retarget.
func TestUpgradeRetargetsSamePath(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	pub, err := publish.New(publish.Config{Root: root, AllowedTargets: []string{"/media/remote"}})
	if err != nil {
		t.Fatal(err)
	}
	journal := publish.NewMemJournal(publish.NewOwned())
	a := naruto()
	a.FolderName = "Naruto [anidb-239]"
	items := []Item{{AssetID: 1, AnimeID: 1, Kind: "R", Number: 5, Target: "/media/remote/old.480p.mkv", State: "available", Resolution: 480}}
	apply := func() publish.Plan {
		des, _ := Plan(Inputs{Now: now, Anime: []Anime{a}, Items: items})
		plan, err := pub.Plan(ctx, des, journal.Owned())
		if err != nil {
			t.Fatal(err)
		}
		if res, err := pub.Apply(ctx, plan, journal, publish.Options{}); err != nil || res.Counts.Failed != 0 {
			t.Fatalf("apply: %+v %v", res.Counts, err)
		}
		return plan
	}
	apply()
	link := filepath.Join(root, "Naruto [anidb-239]/Season 01/Naruto - S01E005.mkv")
	if got, _ := os.Readlink(link); got != "/media/remote/old.480p.mkv" {
		t.Fatalf("first publish: %q", got)
	}
	if plan := apply(); !plan.Empty() {
		t.Fatalf("unchanged inputs gave ops: %v", plan.Ops)
	}
	items = append(items, Item{AssetID: 2, AnimeID: 1, Kind: "R", Number: 5, Target: "/media/remote/new.1080p.mkv", State: "available", Resolution: 1080})
	plan := apply()
	if len(plan.Ops) != 1 || plan.Ops[0].Kind != publish.OpRetargetLink || plan.Ops[0].RelPath != "Naruto [anidb-239]/Season 01/Naruto - S01E005.mkv" {
		t.Fatalf("upgrade plan: %v", plan.Ops)
	}
	if got, _ := os.Readlink(link); got != "/media/remote/new.1080p.mkv" {
		t.Fatalf("after upgrade: %q", got)
	}
	nfo, err := os.ReadFile(filepath.Join(root, "Naruto [anidb-239]/tvshow.nfo"))
	if err != nil || !strings.Contains(string(nfo), `type="anidb"`) {
		t.Errorf("sidecar: %q %v", nfo, err)
	}
}

// TestProvisionalAnime: an anime without an AniDB ID is published under an
// untagged folder, and keeps every path when it later gets its ID.
func TestProvisionalAnime(t *testing.T) {
	items := []Item{
		{AssetID: 1, AnimeID: 7, Kind: "R", Number: 3, Target: "/media/remote/new3.mkv", State: "available"},
		{AssetID: 2, AnimeID: 8, Kind: "R", Number: 1, Target: "/media/remote/other1.mkv", State: "available"},
	}
	in := Inputs{Now: now, Items: items, Anime: []Anime{
		{ID: 7, Title: "Brand New: Show", Last: map[domain.EpKind]int{"R": 12}},
		// Another provisional anime whose title makes the same folder name.
		{ID: 8, Title: "Brand New - Show"},
	}}
	des, rep := Plan(in)
	got := paths(des)
	if got["Brand New - Show/Season 01/Brand New - Show - S01E03.mkv"] != "/media/remote/new3.mkv" ||
		got["Brand New - Show [provisional-8]/Season 01/Brand New - Show - S01E01.mkv"] != "/media/remote/other1.mkv" || len(got) != 2 {
		t.Fatalf("links: %v", got)
	}
	if rep.NewFolderNames[7] != "Brand New - Show" || rep.NewFolderNames[8] != "Brand New - Show [provisional-8]" || rep.ProvisionalShows != 2 {
		t.Errorf("report: %+v", rep)
	}
	keys := map[string]string{}
	for _, l := range des.Links {
		keys[l.RelPath] = l.Key
	}
	if keys["Brand New - Show/Season 01/Brand New - Show - S01E03.mkv"] != "ep:p7:3" {
		t.Errorf("keys: %v", keys)
	}
	var nfo string
	for _, f := range des.Files {
		if f.RelPath == "Brand New - Show/tvshow.nfo" {
			nfo = string(f.Content)
		}
	}
	if !strings.Contains(nfo, "<title>Brand New: Show</title>") || strings.Contains(nfo, "uniqueid") {
		t.Errorf("NFO of a provisional anime must not state an AniDB ID:\n%s", nfo)
	}

	// Promotion: the row gets its AniDB ID and the dataset's title; the
	// folder name stored at first publish stays.
	in.Anime[0] = Anime{ID: 7, AID: 11827, Title: "Koyomimonogatari", FolderName: "Brand New - Show", Last: map[domain.EpKind]int{"R": 12}}
	in.Anime[1].FolderName = "Brand New - Show [provisional-8]"
	des2, rep2 := Plan(in)
	got2 := paths(des2)
	if len(rep2.NewFolderNames) != 0 || !reflect.DeepEqual(got, got2) {
		t.Fatalf("the tree moved at promotion:\n%v\n%v (new names %v)", got, got2, rep2.NewFolderNames)
	}
	for _, l := range des2.Links {
		if l.RelPath == "Brand New - Show/Season 01/Brand New - Show - S01E03.mkv" && l.Key != "ep:11827:3" {
			t.Errorf("key after the promotion: %s", l.Key)
		}
	}
	for _, f := range des2.Files {
		if f.RelPath == "Brand New - Show/tvshow.nfo" && !strings.Contains(string(f.Content), `<uniqueid type="anidb" default="true">11827</uniqueid>`) {
			t.Errorf("NFO after the promotion:\n%s", f.Content)
		}
	}
}

// TestQualityScoreOutranksTheHeuristics: when both assets of an episode
// carry a quality score, the higher score is published, whatever the
// resolution and the size say; an unscored asset is compared the old way.
func TestQualityScoreOutranksTheHeuristics(t *testing.T) {
	anime := []Anime{{ID: 1, AID: 7, Title: "Show", Last: map[domain.EpKind]int{domain.KindRegular: 12}}}
	item := func(asset int64, target string, resolution int, size int64, score int64, scored bool) Item {
		return Item{AssetID: asset, AnimeID: 1, Kind: domain.KindRegular, Number: 3, Target: target, State: "available",
			Resolution: resolution, Size: size, Score: score, HasScore: scored}
	}
	cases := []struct {
		name  string
		items []Item
		want  string
	}{
		{"the higher score wins against resolution and size",
			[]Item{item(1, "/m/web-1080p.mkv", 1080, 900, 100, true), item(2, "/m/bd-720p.mkv", 720, 500, 2000, true)}, "/m/bd-720p.mkv"},
		{"equal scores fall back to the heuristics",
			[]Item{item(1, "/m/a-720p.mkv", 720, 500, 100, true), item(2, "/m/b-1080p.mkv", 1080, 500, 100, true)}, "/m/b-1080p.mkv"},
		{"one unscored asset: the heuristics decide",
			[]Item{item(1, "/m/a-1080p.mkv", 1080, 900, 0, false), item(2, "/m/b-720p.mkv", 720, 500, 5000, true)}, "/m/a-1080p.mkv"},
		{"a manual pin still outranks a score",
			[]Item{func() Item { i := item(1, "/m/pinned.mkv", 480, 100, 1, true); i.Manual = true; return i }(), item(2, "/m/best.mkv", 1080, 900, 9000, true)}, "/m/pinned.mkv"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			des, rep := Plan(Inputs{Anime: anime, Items: c.items, Now: time.Unix(0, 0)})
			if len(des.Links) != 1 || des.Links[0].Target != c.want {
				t.Fatalf("published %+v, want %s", des.Links, c.want)
			}
			if len(rep.Alternates) != 1 {
				t.Errorf("alternates %+v", rep.Alternates)
			}
		})
	}
}

// TestReferenceAndReplacement covers what the planner does with an asset
// the external manager stopped using and with a missing asset that another
// one can replace.
func TestReferenceAndReplacement(t *testing.T) {
	const old, repl = "/media/remote/old.v4.mkv", "/media/remote/new.mkv"
	// The old asset wins every release criterion and has the lower ID.
	oldItem := Item{AssetID: 1, AnimeID: 1, Kind: "R", Number: 5, Target: old, State: "available", Resolution: 1080, Version: 4, Size: 900, Score: 50, HasScore: true}
	newItem := Item{AssetID: 2, AnimeID: 1, Kind: "R", Number: 5, Target: repl, State: "available", Resolution: 480, Size: 100, Score: 10, HasScore: true}
	cases := []struct {
		name            string
		edit            func(o, n *Item)
		want            string
		alternates      int
		kept, replaced  int
		unavailableKept int
	}{
		{name: "both referenced: the release decides", edit: func(o, n *Item) {}, want: old, alternates: 1},
		{name: "unreferenced loses to referenced", edit: func(o, n *Item) { o.Unreferenced = true }, want: repl, alternates: 1},
		{name: "both unreferenced: the release decides", edit: func(o, n *Item) { o.Unreferenced, n.Unreferenced = true, true }, want: old, alternates: 1},
		{name: "a manual pin outranks the reference", edit: func(o, n *Item) { o.Unreferenced, o.Manual = true, true }, want: old, alternates: 1},
		{name: "available unreferenced before unavailable referenced", edit: func(o, n *Item) { o.Unreferenced, n.State = true, "mount_unavailable" }, want: old, alternates: 1},
		{name: "a broken asset loses to its replacement", edit: func(o, n *Item) { o.Broken = true }, want: repl, alternates: 1},
		{name: "a broken asset keeps the link alone", edit: func(o, n *Item) { o.Broken, n.State = true, "mount_unavailable" }, want: old, alternates: 1},
		{name: "broken outranks unreferenced", edit: func(o, n *Item) { o.Broken, n.Unreferenced = true, true }, want: repl, alternates: 1},
		{name: "available before mount_unavailable", edit: func(o, n *Item) { o.State = "mount_unavailable" }, want: repl, alternates: 1},
		{name: "missing inside the grace period is replaced at once", edit: func(o, n *Item) { o.State, o.MissingSince = "missing", now.Add(-time.Minute) }, want: repl, replaced: 1},
		{name: "a pinned missing asset is replaced too", edit: func(o, n *Item) { o.State, o.MissingSince, o.Manual = "missing", now.Add(-time.Minute), true }, want: repl, replaced: 1},
		{name: "missing with no available alternate keeps its link", edit: func(o, n *Item) {
			o.State, o.MissingSince, n.State, n.Resolution = "missing", now.Add(-time.Minute), "mount_unavailable", 1080
			n.Version, n.Size, n.HasScore = 4, 900, false
		}, want: old, alternates: 1, kept: 1},
		{name: "missing alone keeps its link for the grace period", edit: func(o, n *Item) {
			o.State, o.MissingSince, n.Number = "missing", now.Add(-time.Minute), 6
		}, want: old, kept: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o, n := oldItem, newItem
			c.edit(&o, &n)
			for _, items := range [][]Item{{o, n}, {n, o}} {
				des, rep := Plan(Inputs{Now: now, Anime: []Anime{naruto()}, Items: items})
				got := paths(des)["Naruto [anidb-239]/Season 01/Naruto - S01E005.mkv"]
				if got != c.want {
					t.Errorf("episode 5 points at %s, want %s", got, c.want)
				}
				alts := 0
				for _, a := range rep.Alternates {
					alts += len(a.Alternates)
				}
				if alts != c.alternates || rep.MissingKept != c.kept || rep.MissingReplaced != c.replaced {
					t.Errorf("alternates %d, missing kept %d, missing replaced %d: %+v", alts, rep.MissingKept, rep.MissingReplaced, rep)
				}
			}
		})
	}
}

// TestMissingMultiEpisodeIsKeptForWhatOnlyItCovers: a missing file of two
// episodes is replaced only when available assets cover both.
func TestMissingMultiEpisodeIsKeptForWhatOnlyItCovers(t *testing.T) {
	double := func(n int) Item {
		return Item{AssetID: 1, AnimeID: 1, Kind: "R", Number: n, Target: "/media/remote/double.mkv", State: "missing", MissingSince: now.Add(-time.Minute)}
	}
	single := func(id int64, n int) Item {
		return Item{AssetID: id, AnimeID: 1, Kind: "R", Number: n, Target: fmt.Sprintf("/media/remote/%d.mkv", n), State: "available"}
	}
	des, rep := Plan(Inputs{Now: now, Anime: []Anime{naruto()}, Items: []Item{double(1), double(2), single(2, 1)}})
	if got := paths(des); len(got) != 2 || got["Naruto [anidb-239]/Season 01/Naruto - S01E001-E002.mkv"] == "" || rep.MissingReplaced != 0 || rep.MissingKept != 1 {
		t.Errorf("episode 2 has no other file: %v %+v", got, rep)
	}
	des, rep = Plan(Inputs{Now: now, Anime: []Anime{naruto()}, Items: []Item{double(1), double(2), single(2, 1), single(3, 2)}})
	if got := paths(des); len(got) != 2 || got["Naruto [anidb-239]/Season 01/Naruto - S01E001-E002.mkv"] != "" || rep.MissingReplaced != 1 || rep.MissingKept != 0 {
		t.Errorf("both episodes are covered: %v %+v", got, rep)
	}
}
