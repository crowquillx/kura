package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/artwork"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
	"github.com/crowquillx/kura/internal/tmdb"
)

// metaRig is an installation whose AniList, ani.zip and image host are
// fakes. Nothing in it contacts a real service.
type metaRig struct {
	*anidbRig
	al  *testfakes.AniList
	az  *testfakes.AniZip
	img *testfakes.ImageHost
	// tm is TMDB, which stays off until a test stores a key.
	tm *testfakes.TMDB
}

const (
	alShiro, alMovie, alZoku, alNagai, alCameo = 880001, 880009, 880002, 880003, 880777
	shiro1                                     = "[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD0001].mkv"
	zoku1                                      = "[SubsPlease] Kura no Shiro Zoku - 01 (1080p) [0000AAA1].mkv"
	nagai1                                     = "[SubsPlease] Nagai Tabi (2019) - 01 (1080p) [0000BBB1].mkv"
)

func newMetaRig(t *testing.T, mode string) *metaRig {
	t.Helper()
	m := &metaRig{al: testfakes.NewAniList(), az: testfakes.NewAniZip(), img: testfakes.NewImageHost(), tm: testfakes.NewTMDB()}
	t.Cleanup(m.al.Close)
	t.Cleanup(m.az.Close)
	t.Cleanup(m.img.Close)
	t.Cleanup(m.tm.Close)
	host, _ := url.Parse(m.img.URL)
	m.anidbRig = newAniDBRigWith(t, func(o *Options) {
		o.Metadata = MetadataServices{AniListEndpoint: m.al.URL, AniZipURL: m.az.URL, ImageHosts: []string{host.Hostname()},
			Tune: func(al *anilist.Client, az *anizip.Client, images *artwork.Cache) {
				// No waiting in tests, and trust in the fake's certificate.
				nowait := func(context.Context, time.Duration) error { return nil }
				al.HTTP.Sleep, az.HTTP.Sleep, images.HTTP.Sleep = nowait, nowait, nowait
				images.HTTP.HTTP = m.img.Client()
			},
			TMDBURL: m.tm.URL + "/3", TMDBImageBase: m.img.URL + "/t/p/",
			TuneTMDB: func(c *tmdb.Client) { c.HTTP.Sleep = func(context.Context, time.Duration) error { return nil } }}
	})
	// The tests on this rig were written around AniList's titles and covers.
	// They keep AniList ahead of ani.zip on purpose; the default order
	// (ani.zip, AniList, AniDB) has its own tests in sourceorder_test.go.
	m.must(m.a.SetSettingText(m.ctx, SettingSourceOrder, "anilist,anizip,anidb"))
	if mode != library.ModeAniDB {
		m.must(m.a.Store.Q().SetPresentationMode(m.ctx, db.SetPresentationModeParams{Mode: mode, ID: m.pres.ID}))
		m.pres.Mode = mode
	}
	rel := func(typ string, id int) testfakes.AniListRel { return testfakes.AniListRel{Type: typ, ID: id} }
	// Shiro -> (a film the library does not hold, and no dataset knows)
	// -> Shiro Zoku. Shiro also shares a character with an unrelated show.
	shiro := testfakes.AniListMedia(alShiro, "Castle of the Storehouse", "Kura no Shiro", [3]int{2020, 1, 5}, "FINISHED",
		rel("SEQUEL", alMovie), rel("CHARACTER", alCameo), testfakes.AniListRel{Type: "ADAPTATION", ID: 5, Manga: true})
	shiro["coverImage"] = map[string]any{"extraLarge": m.img.Put("/cover/shiro.jpg", testfakes.TinyJPEG), "large": nil}
	shiro["bannerImage"] = m.img.Put("/banner/shiro.jpg", testfakes.TinyJPEG)
	m.al.Media[alShiro] = shiro
	m.al.Media[alMovie] = testfakes.AniListMedia(alMovie, "Castle of the Storehouse: The Film", "Kura no Shiro Movie", [3]int{2020, 8, 1}, "FINISHED", rel("PREQUEL", alShiro), rel("SEQUEL", alZoku))
	zoku := testfakes.AniListMedia(alZoku, "Castle of the Storehouse: Part 2", "Kura no Shiro Zoku", [3]int{2021, 4, 4}, "RELEASING", rel("PREQUEL", alMovie))
	zoku["coverImage"] = map[string]any{"extraLarge": m.img.Put("/cover/zoku.png", testfakes.TinyPNG), "large": nil}
	m.al.Media[alZoku] = zoku
	m.al.Media[alCameo] = testfakes.AniListMedia(alCameo, "Cameo Show", "Cameo", [3]int{2015, 1, 1}, "FINISHED", rel("CHARACTER", alNagai))
	m.al.Media[alNagai] = testfakes.AniListMedia(alNagai, "", "Nagai Tabi", [3]int{2019, 7, 1}, "FINISHED")
	m.az.Replies[testfakes.AIDShiro] = testfakes.AniZipReply(testfakes.AIDShiro, alShiro, "Zip Shiro",
		map[string]string{"Fanart": m.img.Put("/fanart/shiro.jpg", testfakes.TinyJPEG), "Poster": m.img.Put("/poster/zip.jpg", testfakes.TinyJPEG), "Clearlogo": "http://insecure.example/logo.png"},
		testfakes.AniZipEpisode{Label: "1", Title: "The Gate", AirDate: "2020-01-05", Overview: "They arrive.", Image: m.img.Put("/ep/1.jpg", testfakes.TinyJPEG), EID: 9001},
		testfakes.AniZipEpisode{Label: "2", Title: "The Key", AirDate: "2020-01-12", Image: m.img.Put("/ep/2.jpg", testfakes.TinyJPEG)},
		testfakes.AniZipEpisode{Label: "3", Title: "The Lock", AirDate: "2020-01-19", Overview: "It <i>holds</i>.", Image: "https://evil.example/ep3.jpg"},
		testfakes.AniZipEpisode{Label: "S1", Title: "Picture Drama", AirDate: "2020-03-01"})
	m.az.Replies[testfakes.AIDShiroZoku] = testfakes.AniZipReply(testfakes.AIDShiroZoku, alZoku, "Zip Zoku", nil,
		testfakes.AniZipEpisode{Label: "1", Title: "Return", AirDate: "2021-04-04"})
	// The datasets have no AniList link for Nagai Tabi; ani.zip supplies it.
	m.az.Replies[testfakes.AIDNagai] = testfakes.AniZipReply(testfakes.AIDNagai, alNagai, "The Long Journey", nil,
		testfakes.AniZipEpisode{Label: "1", Title: "Departure", AirDate: "2019-07-01"})
	return m
}

func (m *metaRig) refreshAll() MetadataJobResult {
	m.t.Helper()
	_, _, err := m.a.enqueue(m.ctx, KindMetadataRefresh, KindMetadataRefresh, metadataPayload{}, store.EnqueueOptions{MaxAttempts: 1})
	m.must(err)
	var res MetadataJobResult
	m.must(json.Unmarshal(m.run(KindMetadataRefresh), &res))
	m.run(KindMetadataImages)
	return res
}

func (m *metaRig) plan() PublishOutcome {
	m.t.Helper()
	out, err := m.a.Publish(m.ctx, m.pres, PublishOptions{DryRun: true})
	m.must(err)
	return out
}

func keys(m map[string]string) []string {
	return slices.Sorted(maps.Keys(m))
}

func TestMetadataEndToEnd(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.acquire(shiro1, shiroSize+1, "")
	m.acquire(shiro3, shiroSize, "")
	m.acquire(zoku1, shiroSize+2, "")
	m.acquire(nagai1, shiroSize+3, "")
	due, err := m.a.DueMetadata(m.ctx)
	m.must(err)
	if !reflect.DeepEqual(due, []int{testfakes.AIDShiro, testfakes.AIDShiroZoku, testfakes.AIDNagai}) {
		t.Fatalf("due before the first refresh: %v", due)
	}
	res := m.refreshAll()
	if len(res.Refreshed) != 3 || res.Remaining != 0 {
		t.Fatalf("refresh: %+v", res)
	}
	by := map[int]SourceRefresh{}
	for _, r := range res.Refreshed {
		by[r.AID] = r
	}
	if r := by[testfakes.AIDShiro]; r.AniZip != "fetched" || r.AniList != "fetched" || r.LinkSource != "animap" || !reflect.DeepEqual(r.AniListIDs, []int{alShiro}) || r.Related != 3 || !r.Changed {
		t.Errorf("Shiro: %+v", r)
	}
	// No dataset link: ani.zip's AniList ID is used and recorded.
	if r := by[testfakes.AIDNagai]; r.LinkSource != SourceAniZip || !reflect.DeepEqual(r.AniListIDs, []int{alNagai}) || r.AniList != "fetched" {
		t.Errorf("Nagai: %+v", r)
	}
	// Nothing is due now, and a second run asks nobody.
	if due, _ := m.a.DueMetadata(m.ctx); len(due) != 0 {
		t.Errorf("due after the refresh: %v", due)
	}
	alBefore, azBefore, imgBefore := m.al.Requests(), m.az.Total(), m.img.Total()
	for _, aid := range []int{testfakes.AIDShiro, testfakes.AIDShiroZoku, testfakes.AIDNagai} {
		r, err := m.a.RefreshMetadata(m.ctx, aid, true)
		m.must(err)
		if r.Changed || r.AniZip != "cached" {
			t.Errorf("second refresh of %d: %+v", aid, r)
		}
	}
	if m.al.Requests() != alBefore || m.az.Total() != azBefore || m.img.Total() != imgBefore {
		t.Errorf("a refresh inside twelve hours sent requests: AniList %d, ani.zip %d, images %d", m.al.Requests()-alBefore, m.az.Total()-azBefore, m.img.Total()-imgBefore)
	}

	// The images: only allowed URLs were asked for; the others are refused
	// and recorded, not retried.
	rows, err := m.a.Store.Q().ListMetadataImages(m.ctx)
	m.must(err)
	states := map[string]string{}
	for _, r := range rows {
		u, _ := url.Parse(r.Url)
		states[u.Host+u.Path] = r.State
		if r.State == "ok" {
			if info, err := os.Lstat(filepath.Join(m.a.DataDir, "images")); err != nil || !info.IsDir() {
				t.Fatalf("image cache directory: %v", err)
			}
		}
	}
	host, _ := url.Parse(m.img.URL)
	for path, want := range map[string]string{"/cover/shiro.jpg": "ok", "/banner/shiro.jpg": "ok", "/fanart/shiro.jpg": "ok", "/cover/zoku.png": "ok", "/ep/1.jpg": "ok"} {
		if states[host.Host+path] != want {
			t.Errorf("image %s is %q, want %q (all: %v)", path, states[host.Host+path], want, states)
		}
	}
	// Episode 3's still is on a host that is not allowed; episode 2 is not
	// in the library, so its still was never queued.
	if states["evil.example/ep3.jpg"] != "refused" {
		t.Errorf("the still on a foreign host: %q", states["evil.example/ep3.jpg"])
	}
	if _, queued := states[host.Host+"/ep/2.jpg"]; queued {
		t.Error("a still was queued for an episode the library does not hold")
	}
	if m.img.Hits["/poster/zip.jpg"] != 0 {
		t.Error("ani.zip's poster was downloaded although AniList supplied one")
	}

	// Publish: Shiro and Zoku are one show, joined through the film the
	// library does not hold; the character relation joins nothing.
	out := m.publishAll()
	if out.Result.Counts.Failed != 0 || out.Library.Shows != 2 {
		t.Fatalf("publish: %+v, library %+v", out.Result.Counts, out.Library)
	}
	links, files := m.tree()
	show := "Castle of the Storehouse (2020)"
	wantLinks := []string{
		// AniList has no English title: its romanised one is used. The
		// dataset's "(2019)" is not in it, and the folder gets the year once.
		"Nagai Tabi (2019)/Season 01/Nagai Tabi - S01E01 [AniDB Anime=800003] [AniDB Episode=1].mkv",
		show + "/Season 01/Castle of the Storehouse - S01E01 [AniDB Anime=800001] [AniDB Episode=1].mkv",
		show + "/Season 01/Castle of the Storehouse - S01E03 [AniDB Anime=800001] [AniDB Episode=3].mkv",
		// "Part 2" is dropped from the file-name title, ":" becomes "_".
		show + "/Season 02/Castle of the Storehouse_ - S02E01 [AniDB Anime=800002] [AniDB Episode=1].mkv",
	}
	sort.Strings(wantLinks)
	if !reflect.DeepEqual(keys(links), wantLinks) {
		t.Errorf("links:\n got %q\nwant %q", keys(links), wantLinks)
	}
	stem1 := show + "/Season 01/Castle of the Storehouse - S01E01 [AniDB Anime=800001] [AniDB Episode=1]"
	stem3 := show + "/Season 01/Castle of the Storehouse - S01E03 [AniDB Anime=800001] [AniDB Episode=3]"
	wantFiles := []string{
		"Nagai Tabi (2019)/tvshow.nfo", "Nagai Tabi (2019)/Season 01/season.nfo",
		"Nagai Tabi (2019)/Season 01/Nagai Tabi - S01E01 [AniDB Anime=800003] [AniDB Episode=1].nfo",
		show + "/tvshow.nfo", show + "/poster.jpg", show + "/fanart.jpg", show + "/banner.jpg",
		show + "/Season 01/season.nfo", show + "/Season 01/poster.jpg", stem1 + ".nfo", stem1 + "-thumb.jpg", stem3 + ".nfo",
		show + "/Season 02/season.nfo", show + "/Season 02/poster.png",
		show + "/Season 02/Castle of the Storehouse_ - S02E01 [AniDB Anime=800002] [AniDB Episode=1].nfo",
	}
	sort.Strings(wantFiles)
	if !reflect.DeepEqual(keys(files), wantFiles) {
		t.Errorf("files:\n got %q\nwant %q", keys(files), wantFiles)
	}
	nfo := files[show+"/tvshow.nfo"]
	for _, want := range []string{"<title>Castle of the Storehouse</title>", "<originaltitle>ネイティブ880001</originaltitle>", "<year>2020</year>", "<premiered>2020-01-05</premiered>",
		"<plot>The story of Kura no Shiro.&#xA;&#xA;Second paragraph &amp; more.</plot>", "<status>Continuing</status>", "<genre>Action</genre>", "<studio>Fake Studio</studio>",
		`<rating name="anilist" max="10" default="true">`, "<value>7.9</value>"} {
		if !strings.Contains(nfo, want) {
			t.Errorf("tvshow.nfo lacks %q:\n%s", want, nfo)
		}
	}
	for _, bad := range []string{"tvdb", "tmdb", "imdb", "uniqueid", "<i>"} {
		if strings.Contains(nfo, bad) {
			t.Errorf("tvshow.nfo contains %q", bad)
		}
	}
	if s := files[show+"/Season 02/season.nfo"]; !strings.Contains(s, "<title>Castle of the Storehouse: Part 2</title>") || !strings.Contains(s, "<premiered>2021-04-04</premiered>") {
		t.Errorf("season.nfo: %s", s)
	}
	if e := files[stem1+".nfo"]; !strings.Contains(e, "<title>The Gate</title>") || !strings.Contains(e, "<aired>2020-01-05</aired>") || !strings.Contains(e, "<plot>They arrive.</plot>") ||
		!strings.Contains(e, "<runtime>24</runtime>") || !strings.Contains(e, "<season>1</season>") || !strings.Contains(e, "<episode>1</episode>") {
		t.Errorf("episode .nfo: %s", e)
	}
	if e := files[stem3+".nfo"]; !strings.Contains(e, "<plot>It holds.</plot>") {
		t.Errorf("episode 3 .nfo: %s", e)
	}
	if n := files["Nagai Tabi (2019)/tvshow.nfo"]; !strings.Contains(n, "<title>Nagai Tabi</title>") {
		t.Errorf("Nagai tvshow.nfo: %s", n)
	}
	// Every sidecar is a regular file and the images are copies.
	for rel := range files {
		if info, err := os.Lstat(filepath.Join(m.pub, rel)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s is not a regular file", rel)
		}
	}
	if files[show+"/poster.jpg"] != string(testfakes.TinyJPEG) || files[show+"/Season 02/poster.png"] != string(testfakes.TinyPNG) {
		t.Error("an image was not copied byte for byte")
	}
	// The manifest tracks every one of them, and nothing is left to do.
	owned, err := m.a.Store.Owned(m.ctx, m.pres.ID)
	m.must(err)
	if len(owned.Files) != len(wantFiles) || len(owned.Links) != len(wantLinks) {
		t.Errorf("manifest: %d files, %d links", len(owned.Files), len(owned.Links))
	}
	if again := m.plan(); len(again.Plan.Ops) != 0 {
		t.Errorf("a second plan has work: %v", again.OpCounts)
	}

	// A change of metadata: write_file operations only, through the
	// metadata publish, and the media server hears about the show.
	m.al.Media[alShiro]["description"] = "Rewritten."
	m.az.Replies[testfakes.AIDShiro] = strings.Replace(m.az.Replies[testfakes.AIDShiro], "The Gate", "The Great Gate", 1)
	m.clock.Advance(31 * 24 * time.Hour)
	res = m.refreshAll()
	if len(res.Refreshed) != 3 {
		t.Fatalf("scheduled refresh after a month: %+v", res)
	}
	links2, files2 := m.tree()
	if !reflect.DeepEqual(links, links2) {
		t.Error("a metadata change touched a link")
	}
	if !strings.Contains(files2[show+"/tvshow.nfo"], "<plot>Rewritten.</plot>") || !strings.Contains(files2[stem1+".nfo"], "The Great Gate") {
		t.Errorf("sidecars were not rewritten:\n%s\n%s", files2[show+"/tvshow.nfo"], files2[stem1+".nfo"])
	}
	// The changed show directory was queued for the media server.
	if len(res.Republished) == 0 || !strings.HasSuffix(res.Republished[0], "/"+show) {
		t.Errorf("the media server was not told about the changed show: %v", res.Republished)
	}
	if again := m.plan(); len(again.Plan.Ops) != 0 {
		t.Errorf("after the metadata publish a plan has work: %v", again.OpCounts)
	}
	// Events say what happened.
	var ops map[string]int
	evs, err := m.a.Store.Q().ListEventsAfter(m.ctx, db.ListEventsAfterParams{ID: 0, Limit: 10000})
	m.must(err)
	for _, e := range evs {
		if e.Kind == "publish.applied" && strings.Contains(e.Payload, `"cause":"metadata"`) {
			var p struct {
				Ops map[string]int `json:"ops"`
			}
			_ = json.Unmarshal([]byte(e.Payload), &p)
			ops = p.Ops
		}
	}
	if len(ops) != 1 || ops[string(publish.OpWriteFile)] == 0 {
		t.Errorf("the metadata publish applied %v", ops)
	}
}

func TestPublishDoesNotWaitForMetadata(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.al.Broken, m.az.Broken = true, true
	m.acquire(shiro1, shiroSize+1, "")
	// Both sources are down: the refresh ends, records the failure and
	// schedules another try; the publish goes ahead with dataset titles.
	res := m.refreshAll()
	if len(res.Refreshed) != 1 || res.Refreshed[0].AniZip != "error" || res.Refreshed[0].AniList != "error" || res.Refreshed[0].Changed {
		t.Fatalf("refresh with both sources down: %+v", res)
	}
	out := m.publishAll()
	links, files := m.tree()
	want := "Kura no Shiro/Season 01/Kura no Shiro - S01E01 [AniDB Anime=800001] [AniDB Episode=1].mkv"
	if _, ok := links[want]; !ok || out.Result.Counts.Failed != 0 {
		t.Fatalf("links without metadata: %v", keys(links))
	}
	// Minimal sidecars: the show's and the season's names, nothing else.
	if !reflect.DeepEqual(keys(files), []string{"Kura no Shiro/Season 01/season.nfo", "Kura no Shiro/tvshow.nfo"}) || strings.Contains(files["Kura no Shiro/tvshow.nfo"], "<plot>") {
		t.Errorf("sidecars without metadata: %v", keys(files))
	}
	st, err := m.a.Store.Q().GetMetadataState(m.ctx, testfakes.AIDShiro)
	m.must(err)
	next, _ := time.Parse(time.RFC3339Nano, st.NextAt)
	if st.Error == "" || next.Sub(m.clock.Now()) != failedRefreshAge {
		t.Errorf("state after a failure: %+v", st)
	}
	// The sources come back. The metadata fills in; the names that were
	// published stay, and the plan says what a rename would change.
	m.al.Broken, m.az.Broken = false, false
	m.clock.Advance(7 * time.Hour)
	m.refreshAll()
	links2, files2 := m.tree()
	if !reflect.DeepEqual(keys(links), keys(links2)) {
		t.Errorf("metadata moved a link: %v", keys(links2))
	}
	if !strings.Contains(files2["Kura no Shiro/tvshow.nfo"], "<plot>") || files2["Kura no Shiro/poster.jpg"] == "" ||
		files2["Kura no Shiro/Season 01/Kura no Shiro - S01E01 [AniDB Anime=800001] [AniDB Episode=1].nfo"] == "" {
		t.Errorf("sidecars after the sources came back: %v", keys(files2))
	}
	plan := m.plan()
	if len(plan.Plan.Ops) != 0 || len(plan.Library.TitleChanges) != 2 {
		t.Fatalf("plan: ops %v, title changes %+v", plan.OpCounts, plan.Library.TitleChanges)
	}
	// The explicit rename: links move, each with one rename, none removed.
	shows, err := m.a.PresentationShows(m.ctx, m.pres)
	m.must(err)
	if len(shows) != 1 || !shows[0].Renamed || shows[0].CurrentFolder != "Castle of the Storehouse (2020)" {
		t.Fatalf("shows: %+v", shows)
	}
	renamed, err := m.a.RenameShow(m.ctx, m.pres, shows[0].ID, RenameInput{})
	m.must(err)
	if renamed.Folder != "Castle of the Storehouse (2020)" || renamed.Renamed {
		t.Errorf("renamed: %+v", renamed)
	}
	out = m.publishAll()
	if out.OpCounts[string(publish.OpMoveLink)] != 1 || out.OpCounts[string(publish.OpRemoveLink)] != 0 || out.OpCounts[string(publish.OpCreateLink)] != 0 {
		t.Errorf("rename ops: %v", out.OpCounts)
	}
	links3, _ := m.tree()
	want = "Castle of the Storehouse (2020)/Season 01/Castle of the Storehouse - S01E01 [AniDB Anime=800001] [AniDB Episode=1].mkv"
	if links3[want] != links[keys(links)[0]] {
		t.Errorf("after the rename: %v", links3)
	}
	if _, err := os.Lstat(filepath.Join(m.pub, "Kura no Shiro")); !os.IsNotExist(err) {
		t.Errorf("the old show folder is still there: %v", err)
	}
}

func TestSourcesCanBeSwitchedOff(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.acquire(shiro1, shiroSize+1, "")
	set := func(kv map[string]json.RawMessage) {
		t.Helper()
		if bad, err := m.a.SetSettings(m.ctx, kv); err != nil || len(bad) != 0 {
			t.Fatalf("settings: %v %v", bad, err)
		}
	}
	// Both are on by default.
	if al, az := m.a.MetadataSources(m.ctx); !al || !az {
		t.Fatalf("defaults: AniList %v, ani.zip %v", al, az)
	}
	set(map[string]json.RawMessage{SettingAniZipEnabled: raw(false), SettingMetadataImages: raw(false)})
	r, err := m.a.RefreshMetadata(m.ctx, testfakes.AIDShiro, false)
	m.must(err)
	if r.AniZip != "disabled" || r.AniList != "fetched" || m.az.Total() != 0 || r.Images != 0 || m.img.Total() != 0 {
		t.Errorf("with ani.zip and images off: %+v, %d ani.zip requests, %d image requests", r, m.az.Total(), m.img.Total())
	}
	set(map[string]json.RawMessage{SettingAniListEnabled: raw(false)})
	before := m.al.Requests()
	m.clock.Advance(40 * 24 * time.Hour)
	r, err = m.a.RefreshMetadata(m.ctx, testfakes.AIDShiro, true)
	m.must(err)
	if r.AniList != "disabled" || m.al.Requests() != before {
		t.Errorf("with everything off: %+v", r)
	}
	if s := m.a.metadataSchedules(m.ctx); len(s) != 0 {
		t.Errorf("schedules with everything off: %+v", s)
	}
	// What was stored is still used.
	meta, err := m.a.MergedMeta(m.ctx)
	m.must(err)
	if meta[testfakes.AIDShiro] == nil || meta[testfakes.AIDShiro].Title != "Castle of the Storehouse" || meta[testfakes.AIDShiro].Sources["title"] != SourceAniList {
		t.Errorf("stored metadata: %+v", meta[testfakes.AIDShiro])
	}
	// Without a configured service address nothing is ever enabled: the
	// default of a test.
	plain := newAniDBRig(t)
	if al, az := plain.a.MetadataSources(plain.ctx); al || az {
		t.Error("a rig without service addresses has a metadata source enabled")
	}
	// The relation set is a setting.
	set(map[string]json.RawMessage{SettingFranchiseRelations: raw("prequel, sequel")})
	if got := m.a.franchiseRelations(m.ctx); len(got) != 2 || !got["PREQUEL"] || !got["SEQUEL"] {
		t.Errorf("relations: %v", got)
	}
	if bad, _ := m.a.SetSettings(m.ctx, map[string]json.RawMessage{SettingFranchiseRelations: raw([]string{"not a type!"})}); len(bad) != 1 {
		t.Error("a malformed relation type was accepted")
	}
}

func TestFranchiseGroups(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.acquire(shiro1, shiroSize+1, "")
	m.acquire(zoku1, shiroSize+2, "")
	m.acquire(nagai1, shiroSize+3, "")
	m.refreshAll()
	groups := func() map[int]int {
		t.Helper()
		ext, err := m.a.loadExternal(m.ctx)
		m.must(err)
		data, _, err := m.a.Data(m.ctx)
		m.must(err)
		g, err := m.a.franchiseGroups(m.ctx, ext, data)
		m.must(err)
		return g
	}
	// Joined through the absent film; the lowest AniDB ID names the group.
	g := groups()
	if g[testfakes.AIDShiro] != testfakes.AIDShiro || g[testfakes.AIDShiroZoku] != testfakes.AIDShiro {
		t.Errorf("groups: %v", g)
	}
	// Nagai Tabi is reachable only through a character relation.
	if g[testfakes.AIDNagai] == testfakes.AIDShiro {
		t.Errorf("a character relation formed a franchise: %v", g)
	}
	f, err := m.a.FranchiseOf(m.ctx, testfakes.AIDShiroZoku)
	m.must(err)
	if f.ID != testfakes.AIDShiro || !reflect.DeepEqual(f.Members, []int{testfakes.AIDShiro, testfakes.AIDShiroZoku}) {
		t.Errorf("FranchiseOf: %+v", f)
	}
	// The relation set decides: with CHARACTER included, all three join
	// (Shiro - Cameo - Nagai), once the walk has fetched the records.
	m.must(m.a.SetSettingText(m.ctx, SettingFranchiseRelations, `["PREQUEL","SEQUEL","CHARACTER"]`))
	m.clock.Advance(13 * time.Hour)
	if _, err := m.a.RefreshMetadata(m.ctx, testfakes.AIDShiro, true); err != nil {
		t.Fatal(err)
	}
	if g := groups(); g[testfakes.AIDNagai] != testfakes.AIDShiro || g[testfakes.AIDShiroZoku] != testfakes.AIDShiro {
		t.Errorf("with CHARACTER included: %v", g)
	}
	// Without sequels nothing joins.
	m.must(m.a.SetSettingText(m.ctx, SettingFranchiseRelations, `["SUMMARY"]`))
	if g := groups(); g[testfakes.AIDShiroZoku] == g[testfakes.AIDShiro] && g[testfakes.AIDShiro] != 0 {
		t.Errorf("with SUMMARY only: %v", g)
	}
	m.must(m.a.SetSettingText(m.ctx, SettingFranchiseRelations, strings.Join(DefaultFranchiseRelations, ",")))
	// Overrides: Zoku as a show of its own, then Nagai into Shiro's.
	m.must(m.a.SetFranchiseOverride(m.ctx, testfakes.AIDShiroZoku, testfakes.AIDShiroZoku, "own show"))
	if g := groups(); g[testfakes.AIDShiroZoku] == g[testfakes.AIDShiro] {
		t.Errorf("own-show override: %v", g)
	}
	m.must(m.a.SetFranchiseOverride(m.ctx, testfakes.AIDNagai, testfakes.AIDShiroZoku, "joins the own show"))
	if g := groups(); g[testfakes.AIDNagai] != g[testfakes.AIDShiroZoku] || g[testfakes.AIDNagai] == g[testfakes.AIDShiro] {
		t.Errorf("override onto an own show: %v", g)
	}
	m.must(m.a.SetFranchiseOverride(m.ctx, testfakes.AIDShiroZoku, 0, ""))
	m.must(m.a.SetFranchiseOverride(m.ctx, testfakes.AIDNagai, testfakes.AIDShiroZoku, "joins Shiro through Zoku"))
	if g := groups(); g[testfakes.AIDNagai] != testfakes.AIDShiro {
		t.Errorf("override onto a member: %v", g)
	}
	// The planner follows: one show with three seasons.
	out := m.plan()
	if out.Library.Shows != 1 || len(out.Library.NewSeasons) != 3 {
		t.Errorf("plan with the override: %+v", out.Library)
	}
}

func TestAniDBRelationsArePreferred(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.acquire(shiro1, shiroSize+1, "")
	m.acquire(zoku1, shiroSize+2, "")
	m.refreshAll()
	// AniDB has both anime and states no relation between them: AniList's
	// chain no longer joins the two.
	now := m.a.Store.Now()
	for _, aid := range []int{testfakes.AIDShiro, testfakes.AIDShiroZoku} {
		m.must(m.a.Store.Q().UpsertAniDBAnime(m.ctx, db.UpsertAniDBAnimeParams{Aid: int64(aid), Ratings: "{}", Tags: "[]", Source: "anidb-http", FetchedAt: now, ChangedAt: now}))
	}
	ids, err := m.a.FranchiseIDs(m.ctx)
	m.must(err)
	if ids[testfakes.AIDShiroZoku] == testfakes.AIDShiro {
		t.Errorf("AniList joined two anime AniDB keeps apart: %v", ids)
	}
	// AniDB states the relation: joined.
	m.must(m.a.Store.Q().InsertAniDBRelation(m.ctx, db.InsertAniDBRelationParams{Aid: testfakes.AIDShiroZoku, RelatedAid: testfakes.AIDShiro, Type: "prequel"}))
	ids, err = m.a.FranchiseIDs(m.ctx)
	m.must(err)
	if ids[testfakes.AIDShiroZoku] != testfakes.AIDShiro {
		t.Errorf("AniDB's relation did not join: %v", ids)
	}
}

// TestLayoutActions runs in a presentation whose season order is frozen,
// as ADR 0015 decided; the default, release order, is in
// seasonorder_test.go.
func TestLayoutActions(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	var err error
	m.pres, err = m.a.SetSeasonOrder(m.ctx, m.pres, library.SeasonOrderFrozen)
	m.must(err)
	// Zoku arrives first and is published alone.
	m.acquire(zoku1, shiroSize+2, "")
	m.refreshAll()
	m.publishAll()
	first, _ := m.tree()
	// Shiro, which aired earlier, arrives later: appended as season 2.
	m.acquire(shiro1, shiroSize+1, "")
	m.refreshAll()
	out := m.publishAll()
	if len(out.Library.OutOfOrder) != 2 || out.OpCounts[string(publish.OpMoveLink)] != 0 {
		t.Fatalf("after the earlier member arrived: out of order %+v, ops %v", out.Library.OutOfOrder, out.OpCounts)
	}
	second, _ := m.tree()
	for p, target := range first {
		if second[p] != target {
			t.Errorf("a published link moved by itself: %s", p)
		}
	}
	shows, err := m.a.PresentationShows(m.ctx, m.pres)
	m.must(err)
	if len(shows) != 1 || !shows[0].OutOfOrder || len(shows[0].Seasons) != 2 {
		t.Fatalf("shows: %+v", shows)
	}
	show := shows[0]
	// The show was named after its first member at the time; the plan
	// reports that the franchise's first anime is now another.
	if show.Folder != "Castle of the Storehouse_ Part 2 (2021)" || !show.Renamed || show.CurrentFolder != "Castle of the Storehouse (2020)" {
		t.Errorf("show naming: %+v", show)
	}
	// Renumber, knowingly.
	renumbered, err := m.a.RenumberShow(m.ctx, m.pres, show.ID)
	m.must(err)
	if renumbered.OutOfOrder {
		t.Errorf("after renumber: %+v", renumbered)
	}
	seasons := map[int]int{}
	for _, s := range renumbered.Seasons {
		seasons[s.AID] = s.Season
	}
	if seasons[testfakes.AIDShiro] != 1 || seasons[testfakes.AIDShiroZoku] != 2 {
		t.Errorf("season numbers: %v", seasons)
	}
	out = m.publishAll()
	if out.OpCounts[string(publish.OpMoveLink)] != 2 || out.OpCounts[string(publish.OpRemoveLink)] != 0 || len(out.Library.OutOfOrder) != 0 || out.Result.Counts.Failed != 0 {
		t.Errorf("publish after renumber: %v, %+v", out.OpCounts, out.Library.OutOfOrder)
	}
	third, _ := m.tree()
	folder := "Castle of the Storehouse_ Part 2 (2021)"
	for _, p := range []string{
		folder + "/Season 01/Castle of the Storehouse - S01E01 [AniDB Anime=800001] [AniDB Episode=1].mkv",
		folder + "/Season 02/Castle of the Storehouse_ - S02E01 [AniDB Anime=800002] [AniDB Episode=1].mkv",
	} {
		if _, ok := third[p]; !ok {
			t.Errorf("after renumber, missing %s in %v", p, keys(third))
		}
	}
	// Manual placement: Zoku becomes its own show; a taken season number
	// and an unknown show are refused; a title can be set.
	zoku, err := m.a.Store.Q().GetAnimeByAID(m.ctx, nullAID(testfakes.AIDShiroZoku))
	m.must(err)
	shiro, err := m.a.Store.Q().GetAnimeByAID(m.ctx, nullAID(testfakes.AIDShiro))
	m.must(err)
	one := 1
	if _, err := m.a.PlaceSeason(m.ctx, m.pres, zoku.ID, PlaceInput{Season: &one}); err != ErrSeasonTaken {
		t.Errorf("a taken season: %v", err)
	}
	missing := int64(999)
	if _, err := m.a.PlaceSeason(m.ctx, m.pres, zoku.ID, PlaceInput{ShowID: &missing}); err != ErrNoSuchShow {
		t.Errorf("an unknown show: %v", err)
	}
	own, err := m.a.PlaceSeason(m.ctx, m.pres, zoku.ID, PlaceInput{OwnShow: true})
	m.must(err)
	if own.ID == show.ID || len(own.Seasons) != 1 || own.Seasons[0].Season != 1 || !own.Seasons[0].Manual || own.Folder != "Castle of the Storehouse_ Part 2 (2021) [anidb-800002]" {
		t.Errorf("own show: %+v", own)
	}
	// The limit is 200 characters, whatever their size in bytes.
	long, tooLong := strings.Repeat("蔵", 200), strings.Repeat("蔵", 201)
	for title, want := range map[string]error{long: nil, tooLong: ErrInvalidLayout} {
		if _, err := m.a.PreviewPlaceSeason(m.ctx, m.pres, zoku.ID, PlaceInput{Title: &title}); !errors.Is(err, want) {
			t.Errorf("a season title of %d characters: %v", utf8.RuneCountInString(title), err)
		}
		for _, in := range []RenameInput{{Title: &title}, {Title: ptr("Zoku"), SeasonTitles: map[int64]string{zoku.ID: title}}} {
			if _, err := m.a.PreviewRenameShow(m.ctx, m.pres, own.ID, in); !errors.Is(err, want) {
				t.Errorf("a rename to %d characters: %v", utf8.RuneCountInString(title), err)
			}
		}
	}
	title := "Storehouse: One"
	five := 5
	placed, err := m.a.PlaceSeason(m.ctx, m.pres, shiro.ID, PlaceInput{Season: &five, Title: &title})
	m.must(err)
	if placed.Seasons[0].Season != 5 || placed.Seasons[0].Title != "Storehouse_ One" {
		t.Errorf("season and title: %+v", placed.Seasons)
	}
	out = m.publishAll()
	if out.OpCounts[string(publish.OpMoveLink)] != 2 || out.OpCounts[string(publish.OpRemoveLink)] != 0 || out.Result.Counts.Failed != 0 {
		t.Errorf("publish after the placements: %v", out.OpCounts)
	}
	fourth, _ := m.tree()
	for _, p := range []string{
		folder + "/Season 05/Storehouse_ One - S05E01 [AniDB Anime=800001] [AniDB Episode=1].mkv",
		folder + " [anidb-800002]/Season 01/Castle of the Storehouse_ - S01E01 [AniDB Anime=800002] [AniDB Episode=1].mkv",
	} {
		if _, ok := fourth[p]; !ok {
			t.Errorf("after the placements, missing %s in %v", p, keys(fourth))
		}
	}
	// Moving Zoku back into the first show deletes the emptied one.
	back, err := m.a.PlaceSeason(m.ctx, m.pres, zoku.ID, PlaceInput{ShowID: &show.ID})
	m.must(err)
	if back.ID != show.ID || len(back.Seasons) != 2 {
		t.Errorf("moved back: %+v", back)
	}
	if shows, _ := m.a.PresentationShows(m.ctx, m.pres); len(shows) != 1 {
		t.Errorf("the emptied show was kept: %+v", shows)
	}
	// The layout actions are for franchise presentations.
	other := m.pres
	other.Mode = library.ModeAniDB
	if _, err := m.a.PresentationShows(m.ctx, other); err != ErrNotFranchise {
		t.Errorf("shows of an anidb presentation: %v", err)
	}
}

func TestConvertPresentation(t *testing.T) {
	m := newMetaRig(t, library.ModeAniDB)
	m.acquire(shiro1, shiroSize+1, "")
	m.acquire(shiro3, shiroSize, "")
	m.acquire(zoku1, shiroSize+2, "")
	m.acquire(nagai1, shiroSize+3, "")
	m.refreshAll()
	m.publishAll()
	before, beforeFiles := m.tree()
	if _, ok := before["Kura no Shiro [anidb-800001]/Season 01/Kura no Shiro - S01E01.mkv"]; !ok || len(before) != 4 {
		t.Fatalf("anidb tree: %v", keys(before))
	}
	// Mode "anidb" gets the metadata too: episode files and artwork.
	if beforeFiles["Kura no Shiro [anidb-800001]/poster.jpg"] == "" || beforeFiles["Kura no Shiro [anidb-800001]/Season 01/Kura no Shiro - S01E01.nfo"] == "" ||
		beforeFiles["Kura no Shiro [anidb-800001]/Season 01/Kura no Shiro - S01E01-thumb.jpg"] == "" {
		t.Errorf("anidb sidecars: %v", keys(beforeFiles))
	}
	// A foreign file and a foreign folder inside the tree.
	foreign := filepath.Join(m.pub, "Kura no Shiro [anidb-800001]", "notes.txt")
	m.must(os.WriteFile(foreign, []byte("mine"), 0o644))
	m.must(os.MkdirAll(filepath.Join(m.pub, "Unrelated"), 0o755))
	m.must(os.WriteFile(filepath.Join(m.pub, "Unrelated", "keep.txt"), []byte("mine too"), 0o644))

	// Dry run: nothing changes, on disk or in the database.
	dry, err := m.a.ConvertPresentation(m.ctx, m.pres, library.ModeFranchise, PublishOptions{DryRun: true})
	m.must(err)
	if dry.OpCounts[string(publish.OpMoveLink)] != 4 || dry.OpCounts[string(publish.OpRemoveLink)] != 0 || dry.OpCounts[string(publish.OpCreateLink)] != 0 || dry.FromMode != library.ModeAniDB {
		t.Errorf("dry run: %v", dry.OpCounts)
	}
	if dry.Plan.Removals() != 0 || dry.Plan.RemoveFraction() != 0 {
		t.Errorf("a conversion counts as removals: %d", dry.Plan.Removals())
	}
	after, _ := m.tree()
	if p, _ := m.a.Store.Q().GetPresentation(m.ctx, m.pres.ID); p.Mode != library.ModeAniDB || !reflect.DeepEqual(before, after) {
		t.Fatal("the dry run changed something")
	}
	if shows, _ := m.a.Store.Q().ListPresentationShows(m.ctx, m.pres.ID); len(shows) != 0 {
		t.Error("the dry run stored a layout")
	}

	// The conversion, without force: the gate sees moves, not removals.
	out, err := m.a.ConvertPresentation(m.ctx, m.pres, library.ModeFranchise, PublishOptions{})
	m.must(err)
	if out.Result.Counts.Failed != 0 || out.OpCounts[string(publish.OpMoveLink)] != 4 || out.OpCounts[string(publish.OpRemoveLink)] != 0 {
		t.Fatalf("convert: %v, %+v", out.OpCounts, out.Result.Counts)
	}
	pres, err := m.a.Store.Q().GetPresentation(m.ctx, m.pres.ID)
	m.must(err)
	if pres.Mode != library.ModeFranchise {
		t.Fatalf("mode after the conversion: %s", pres.Mode)
	}
	m.pres = pres
	links, files := m.tree()
	// Every target is where it was: the same set of targets, each under
	// its episode's new name.
	targets := func(l map[string]string) []string {
		var out []string
		for _, v := range l {
			out = append(out, v)
		}
		sort.Strings(out)
		return out
	}
	if !reflect.DeepEqual(targets(before), targets(links)) {
		t.Errorf("targets changed:\n%v\n%v", targets(before), targets(links))
	}
	show := "Castle of the Storehouse (2020)"
	for old, new := range map[string]string{
		"Kura no Shiro [anidb-800001]/Season 01/Kura no Shiro - S01E01.mkv":           show + "/Season 01/Castle of the Storehouse - S01E01 [AniDB Anime=800001] [AniDB Episode=1].mkv",
		"Kura no Shiro [anidb-800001]/Season 01/Kura no Shiro - S01E03.mkv":           show + "/Season 01/Castle of the Storehouse - S01E03 [AniDB Anime=800001] [AniDB Episode=3].mkv",
		"Kura no Shiro Zoku [anidb-800002]/Season 01/Kura no Shiro Zoku - S01E01.mkv": show + "/Season 02/Castle of the Storehouse_ - S02E01 [AniDB Anime=800002] [AniDB Episode=1].mkv",
		"Nagai Tabi (2019) [anidb-800003]/Season 01/Nagai Tabi (2019) - S01E01.mkv":   "Nagai Tabi (2019)/Season 01/Nagai Tabi - S01E01 [AniDB Anime=800003] [AniDB Episode=1].mkv",
	} {
		if links[new] != before[old] || before[old] == "" {
			t.Errorf("%s did not move to %s", old, new)
		}
	}
	// The old show folders are gone when empty; the one with a foreign
	// file stays with that file only; the foreign folder is untouched.
	for _, gone := range []string{"Kura no Shiro Zoku [anidb-800002]", "Nagai Tabi (2019) [anidb-800003]"} {
		if _, err := os.Lstat(filepath.Join(m.pub, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is still there", gone)
		}
	}
	if files["Kura no Shiro [anidb-800001]/notes.txt"] != "mine" || files["Unrelated/keep.txt"] != "mine too" {
		t.Error("a foreign file was touched")
	}
	for rel := range files {
		if strings.HasPrefix(rel, "Kura no Shiro [anidb-800001]/") && rel != "Kura no Shiro [anidb-800001]/notes.txt" {
			t.Errorf("an old sidecar was left: %s", rel)
		}
	}
	if files[show+"/tvshow.nfo"] == "" || files[show+"/Season 02/poster.png"] == "" {
		t.Errorf("new sidecars: %v", keys(files))
	}
	// A second run is a no-op.
	again, err := m.a.ConvertPresentation(m.ctx, m.pres, library.ModeFranchise, PublishOptions{})
	m.must(err)
	if len(again.Plan.Ops) != 0 {
		t.Errorf("second conversion: %v", again.OpCounts)
	}
	links2, files2 := m.tree()
	if !reflect.DeepEqual(links, links2) || !reflect.DeepEqual(files, files2) {
		t.Error("the second conversion changed the tree")
	}
	// And back again: the stored folder names of mode "anidb" are reused.
	back, err := m.a.ConvertPresentation(m.ctx, m.pres, library.ModeAniDB, PublishOptions{})
	m.must(err)
	if back.OpCounts[string(publish.OpMoveLink)] != 4 || back.OpCounts[string(publish.OpRemoveLink)] != 0 {
		t.Errorf("converting back: %v", back.OpCounts)
	}
	if links3, _ := m.tree(); !reflect.DeepEqual(before, links3) {
		t.Errorf("after converting back: %v", keys(links3))
	}
	if _, err := m.a.ConvertPresentation(m.ctx, m.pres, "tvdb", PublishOptions{}); err != ErrUnknownMode {
		t.Errorf("an unknown mode: %v", err)
	}
}

func nullAID(aid int) sql.NullInt64 { return sql.NullInt64{Int64: int64(aid), Valid: true} }

// An episode that arrives after its anime's metadata was refreshed gets
// its still: the refresh queued stills only for the episodes the library
// held then, and no refresh is due when the file arrives. The show gets
// ani.zip's clear logo as clearlogo.<ext>.
func TestLaterEpisodeGetsItsStill(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	host, _ := url.Parse(m.img.URL)
	m.az.Replies[testfakes.AIDShiro] = strings.Replace(m.az.Replies[testfakes.AIDShiro], "http://insecure.example/logo.png", m.img.Put("/logo/shiro.png", testfakes.TinyPNG), 1)
	m.acquire(shiro1, shiroSize+1, "")
	m.refreshAll()
	m.publishAll()
	if _, err := m.a.Store.Q().GetMetadataImage(m.ctx, m.img.URL+"/ep/2.jpg"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("the still of an episode the library does not hold was queued: %v", err)
	}

	m.acquire("[SubsPlease] Kura no Shiro - 02 (1080p) [ABCD0002].mkv", shiroSize+5, "")
	if due, _ := m.a.DueMetadata(m.ctx); len(due) != 0 {
		t.Fatalf("a refresh is due, so the test does not test the gap: %v", due)
	}
	m.publishAll()
	row, err := m.a.Store.Q().GetMetadataImage(m.ctx, m.img.URL+"/ep/2.jpg")
	if err != nil || row.Kind != "thumb" {
		t.Fatalf("the publish did not queue the new episode's still: %+v, %v", row, err)
	}
	m.run(KindMetadataImages)
	_, files := m.tree()
	show := "Castle of the Storehouse (2020)"
	if files[show+"/Season 01/Castle of the Storehouse - S01E02 [AniDB Anime=800001] [AniDB Episode=2]-thumb.jpg"] != string(testfakes.TinyJPEG) {
		t.Errorf("the new episode's still was not published: %q", keys(files))
	}
	if files[show+"/clearlogo.png"] != string(testfakes.TinyPNG) || m.img.Hits["/logo/shiro.png"] != 1 {
		t.Errorf("the clear logo was not published (%d downloads of %s): %q", m.img.Hits["/logo/shiro.png"], host.Host, keys(files))
	}
}

// TestScanPublishesBesideAScheduledRefresh: a scan that asks for metadata
// and a publish while the scheduled refresh is queued or running still gets
// its publish.
func TestScanPublishesBesideAScheduledRefresh(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.must(m.a.SetSettingText(m.ctx, SettingPublishAuto, "true"))
	m.acquire(shiro1, shiroSize+1, "")
	_, _, err := m.a.enqueue(m.ctx, KindMetadataRefresh, KindMetadataRefresh, metadataPayload{}, store.EnqueueOptions{MaxAttempts: 1})
	m.must(err)
	if queued, err := m.a.metadataBeforePublish(m.ctx); err != nil || !queued {
		t.Fatalf("the refresh before the publish: %v %v", queued, err)
	}
	m.run(KindMetadataRefresh)
	m.run(KindPublish)
	if links, _ := m.tree(); len(links) != 1 {
		t.Fatalf("published: %v", keys(links))
	}
}

// TestInterruptedImageDownload: a run that is out of time still reports the
// anime it got images for, and queues the next poster for one that failed
// for good.
func TestInterruptedImageDownload(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.acquire(shiro1, shiroSize+1, "")
	_, err := m.a.RefreshMetadata(m.ctx, testfakes.AIDShiro, false)
	m.must(err)
	cover, next := m.img.URL+"/cover/shiro.jpg", m.img.URL+"/poster/zip.jpg"
	delete(m.img.Files, "/cover/shiro.jpg")
	for range imageMaxAttempts - 1 {
		m.must(m.a.Store.Q().SetMetadataImage(m.ctx, db.SetMetadataImageParams{State: "pending", Error: "down", UpdatedAt: m.a.Store.Now(), Url: cover}))
	}
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	done := 0
	res, err := m.a.DownloadImages(ctx, -1, func(context.Context) error {
		if done++; done == 2 { // the banner and the cover
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || res.Downloaded != 1 || res.Failed != 1 || res.Remaining == 0 {
		t.Fatalf("interrupted run: %+v, %v", res, err)
	}
	if !reflect.DeepEqual(res.AIDs, []int{testfakes.AIDShiro}) {
		t.Errorf("anime with a new image: %v", res.AIDs)
	}
	if row, err := m.a.Store.Q().GetMetadataImage(m.ctx, next); err != nil || row.State != "pending" {
		t.Errorf("the next source's poster: %+v, %v", row, err)
	}
}

// TestFailingImagesDoNotBlockOthers: a page full of images that fail does
// not keep the images behind it from being tried in the same run.
func TestFailingImagesDoNotBlockOthers(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	now := m.a.Store.Now()
	queue := func(u string, aid int) {
		m.must(m.a.Store.Q().InsertMetadataImage(m.ctx, db.InsertMetadataImageParams{Url: u, Aid: int64(aid), Kind: "poster", CreatedAt: now, UpdatedAt: now}))
	}
	for i := range 2 * imagesPage {
		queue(fmt.Sprintf("%s/missing/%03d.jpg", m.img.URL, i), 1)
	}
	queue(m.img.Put("/good.jpg", testfakes.TinyJPEG), 2)
	res, err := m.a.DownloadImages(m.ctx, -1, nil)
	m.must(err)
	if res.Downloaded != 1 || res.Failed != 2*imagesPage || res.Remaining != 2*imagesPage || !reflect.DeepEqual(res.AIDs, []int{2}) {
		t.Fatalf("run behind failing images: %+v", res)
	}
}
