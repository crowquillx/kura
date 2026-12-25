package indexer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/testfakes"
)

func TestNoContentReads(t *testing.T) {
	fsmeta.AssertNoContentReads(t, ".", "../testfakes", "../netguard")
}

const key = "prowlarr-test-key-0123456789"

func hash(c byte) string { return strings.Repeat(string(c), 40) }

func nyaaItems() []testfakes.Item {
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	return []testfakes.Item{
		{Title: "[SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234].mkv", InfoHash: hash('a'), Size: 700 << 20, Files: 1, Seeders: 50, IndexerID: 1, Indexer: "Nyaa", NyaaID: 101, Published: at},
		{Title: "[Erai-raws] Kura no Shiro - 03v2 [1080p][Multiple Subtitle].mkv", InfoHash: hash('b'), Size: 710 << 20, Files: 1, Seeders: 20, IndexerID: 1, Indexer: "Nyaa", NyaaID: 102, Published: at},
		{Title: "[Kulot] Kura no Shiro (01-04) [BD 1080p HEVC FLAC] [Batch]", InfoHash: hash('c'), Size: 4 << 30, Files: 4, Seeders: 9, IndexerID: 1, Indexer: "Nyaa", NyaaID: 103, Published: at},
		{Title: "[AniLibria] Kura no Shiro (01-04) [WEBRip 1080p] [RUS Dub]", InfoHash: hash('d'), Size: 3 << 30, Files: 4, Seeders: 5, IndexerID: 1, Indexer: "Nyaa", NyaaID: 104, Published: at},
		{Title: "[SubsPlease] Kura no Shiro Zoku - 03 (1080p) [0000AAAA].mkv", InfoHash: hash('e'), Size: 700 << 20, Files: 1, Seeders: 70, IndexerID: 1, Indexer: "Nyaa", NyaaID: 105, Published: at},
		{Title: "[Kulot] Kura no Shiro [BD 1080p] [Batch]", InfoHash: hash('f'), Size: 4 << 30, Files: 4, Seeders: 3, IndexerID: 1, Indexer: "Nyaa", NyaaID: 106, Published: at},
		{Title: "Kura.no.Shiro.S01E03.1080p.WEB-DL.AAC2.0.H.264-VARYG", Size: 800 << 20, IndexerID: 2, Indexer: "Usenet", NyaaID: 107, Usenet: true, Published: at},
	}
}

func prowlarr(t *testing.T, items ...testfakes.Item) (*testfakes.Prowlarr, *Client) {
	t.Helper()
	p := testfakes.NewProwlarr(key, items...)
	t.Cleanup(p.Close)
	c := New(Config{ID: 1, Name: "prowlarr", Kind: KindProwlarr, BaseURL: p.Server.URL, APIKey: key, RatePerMinute: -1}, true)
	c.HTTP().Sleep = func(context.Context, time.Duration) error { return nil }
	return p, c
}

func byTitle(rs []release.Release, prefix string) *release.Release {
	for i := range rs {
		if strings.HasPrefix(rs[i].Title, prefix) {
			return &rs[i]
		}
	}
	return nil
}

func TestProwlarrSearch(t *testing.T) {
	p, c := prowlarr(t, nyaaItems()...)
	ctx := context.Background()
	rs, err := c.Search(ctx, Query{Text: "Kura no Shiro", Type: "search"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 7 {
		t.Fatalf("%d releases", len(rs))
	}
	r := byTitle(rs, "[SubsPlease] Kura no Shiro - 03")
	if r.InfoHash != hash('a') || !strings.HasPrefix(r.Magnet, "magnet:?xt=urn:btih:") || r.SourceIDs["nyaa"] != "101" ||
		r.Seeders != 50 || r.Size != 700<<20 || r.Indexer != "Nyaa" || r.IndexerID != "1:1" || r.Protocol != release.Torrent || r.PublishedAt.IsZero() {
		t.Errorf("release %+v", r)
	}
	if !strings.Contains(r.DownloadURL, "apikey=") {
		t.Fatal("the fake's download URL should carry the key, as Prowlarr's does")
	}
	if u := byTitle(rs, "Kura.no.Shiro.S01E03"); u.Protocol != release.Usenet || u.InfoHash != "" || u.Magnet != "" {
		t.Errorf("usenet release %+v", u)
	}
	// The second identical search is answered from the cache.
	before := p.Searches()
	if _, err := c.Search(ctx, Query{Text: "kura no shiro", Type: "search"}); err != nil {
		t.Fatal(err)
	}
	if p.Searches() != before {
		t.Error("the response cache was not used")
	}
	caps, err := c.Caps(ctx)
	if err != nil || len(caps.Indexers) != 2 || !caps.RSS {
		t.Errorf("caps %+v err %v", caps, err)
	}
}

func TestRetryAfterAndErrorsHideTheKey(t *testing.T) {
	p, c := prowlarr(t, nyaaItems()...)
	var waits []time.Duration
	c.HTTP().Sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	p.Fail = 2
	if _, err := c.Search(context.Background(), Query{Text: "Kura", Type: "search"}); err != nil {
		t.Fatalf("two 429 answers then success: %v", err)
	}
	if len(waits) != 2 || waits[0] != time.Second || waits[1] != time.Second {
		t.Errorf("waits %v: Retry-After of 1 s must be honoured", waits)
	}
	p.Fail, p.FailStatus = 10, 503
	_, err := c.Search(context.Background(), Query{Text: "other", Type: "search"})
	var ie *Error
	if !errors.As(err, &ie) || ie.Code != "unavailable" {
		t.Fatalf("err %v", err)
	}
	bad := New(Config{ID: 2, Name: "bad", Kind: KindProwlarr, BaseURL: p.Server.URL, APIKey: "wrong-key-wrong-key", RatePerMinute: -1}, true)
	p.Fail = 0
	if _, err := bad.Search(context.Background(), Query{Text: "x"}); !errors.As(err, &ie) || ie.Code != "auth" {
		t.Fatalf("err %v", err)
	}
	// A dead address: the error must not contain the URL or the key.
	gone := New(Config{ID: 3, Name: "gone", Kind: KindTorznab, BaseURL: "http://127.0.0.1:1", APIKey: "secret-key-secret-key", RatePerMinute: -1, Timeout: 2 * time.Second}, true)
	gone.HTTP().Sleep = func(context.Context, time.Duration) error { return nil }
	_, err = gone.Search(context.Background(), Query{Text: "x"})
	if err == nil || strings.Contains(err.Error(), "secret-key") || strings.Contains(err.Error(), "apikey") {
		t.Fatalf("error leaks the request URL: %v", err)
	}
	blocked := New(Config{ID: 4, Name: "blocked", Kind: KindTorznab, BaseURL: p.Server.URL, RatePerMinute: -1}, false)
	if _, err := blocked.Search(context.Background(), Query{Text: "x"}); !errors.As(err, &ie) || ie.Code != "blocked_address" {
		t.Fatalf("a loopback indexer with network.allow_private off: %v", err)
	}
}

func TestTorznabAndRSS(t *testing.T) {
	items := nyaaItems()
	tz := testfakes.NewTorznab("tz-key-0123456789", items...)
	t.Cleanup(tz.Close)
	c := New(Config{ID: 5, Name: "direct", Kind: KindTorznab, BaseURL: tz.Server.URL, APIKey: "tz-key-0123456789", RatePerMinute: -1}, true)
	ctx := context.Background()
	caps, err := c.Caps(ctx)
	if err != nil || !reflect.DeepEqual(caps.TVSearchParams, []string{"q", "season", "ep"}) || caps.LimitMax != 100 || !slices.Contains(caps.Categories, 5070) {
		t.Fatalf("caps %+v err %v", caps, err)
	}
	rs, err := c.Search(ctx, Query{Text: "Kura no Shiro", Type: "tvsearch", Season: 1, Episode: 3})
	if err != nil || len(rs) != 7 {
		t.Fatalf("%d releases, err %v", len(rs), err)
	}
	if last := tz.Requests[len(tz.Requests)-1]; !strings.Contains(last, "t=tvsearch") || !strings.Contains(last, "season=1") || !strings.Contains(last, "ep=3") {
		t.Errorf("tvsearch was not used: %s", last)
	}
	r := byTitle(rs, "[Kulot] Kura no Shiro (01-04)")
	if r.InfoHash != hash('c') || r.Files != 4 || r.Seeders != 9 || r.Leechers != 1 || !r.Attrs.Batch.Value || r.SourceIDs["nyaa"] != "103" {
		t.Errorf("release %+v", r)
	}
	if u := byTitle(rs, "Kura.no.Shiro.S01E03"); u.Protocol != release.Usenet || u.DownloadURL == "" {
		t.Errorf("usenet item %+v", u)
	}
	wrong := New(Config{ID: 6, Name: "wrong", Kind: KindTorznab, BaseURL: tz.Server.URL, APIKey: "nope-nope-nope", RatePerMinute: -1}, true)
	var ie *Error
	if _, err := wrong.Search(ctx, Query{Text: "x"}); !errors.As(err, &ie) || ie.Code != "auth" {
		t.Errorf("an error document with HTTP 200: %v", err)
	}
	if res := wrong.Test(ctx); res.OK || res.Code != "auth" {
		t.Errorf("test result %+v", res)
	}

	// RSS through Prowlarr reads the per-indexer feed, whose XML has the
	// hash and no magnet attribute: the magnet is built from the hash.
	p, pc := prowlarr(t, items...)
	rss, err := pc.RSS(ctx)
	if err != nil || len(rss) != 7 {
		t.Fatalf("%d rss items, err %v", len(rss), err)
	}
	if r := byTitle(rss, "[SubsPlease] Kura no Shiro - 03"); r.InfoHash != hash('a') || !strings.HasPrefix(r.Magnet, "magnet:?xt=urn:btih:"+hash('a')) || r.IndexerID != "1:1" {
		t.Errorf("rss release %+v", r)
	}
	feeds := 0
	for _, req := range p.Requests {
		if strings.HasSuffix(strings.SplitN(req, "?", 2)[0], "/api") {
			feeds++
		}
	}
	if feeds != 2 {
		t.Errorf("%d feed requests, want one per upstream indexer", feeds)
	}
}

func TestPlan(t *testing.T) {
	ix, _ := testfakes.Index()
	ts := IndexTitles{Index: ix}
	ep := func(aid, n int) domain.EpisodeRef {
		return domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n}
	}
	texts := func(qs []Query) []string {
		var out []string
		for _, q := range qs {
			out = append(out, q.Text)
		}
		return out
	}
	cases := []struct {
		name   string
		aid    int
		wanted []domain.EpisodeRef
		opt    PlanOptions
		want   []string
	}{
		{"one episode: the title, the relative number, SxxEyy, then batch forms", testfakes.AIDShiro, []domain.EpisodeRef{ep(testfakes.AIDShiro, 3)}, PlanOptions{},
			[]string{"Kura no Shiro", "Kura no Shiro 03", "Kura no Shiro S01E03", "Kura no Shiro Batch", "Kura no Shiro BD", "Kura no Shiro S01"}},
		{"many episodes: batch forms first, then episodes up to the cap", testfakes.AIDShiro,
			[]domain.EpisodeRef{ep(testfakes.AIDShiro, 1), ep(testfakes.AIDShiro, 2), ep(testfakes.AIDShiro, 3), ep(testfakes.AIDShiro, 4)}, PlanOptions{MaxQueries: 6},
			[]string{"Kura no Shiro", "Kura no Shiro Batch", "Kura no Shiro BD", "Kura no Shiro S01", "Kura no Shiro 01", "Kura no Shiro S01E01"}},
		{"the year AniDB adds is not searched, and the second TVDB season gives S02", testfakes.AIDNagai, []domain.EpisodeRef{ep(testfakes.AIDNagai, 15)}, PlanOptions{},
			[]string{"Nagai Tabi", "Nagai Tabi 15", "Nagai Tabi S02E03", "Nagai Tabi Batch", "Nagai Tabi BD", "Nagai Tabi S02"}},
		{"batch queries only", testfakes.AIDShiro,
			[]domain.EpisodeRef{ep(testfakes.AIDShiro, 1), ep(testfakes.AIDShiro, 2), ep(testfakes.AIDShiro, 3)}, PlanOptions{Only: OnlyBatch},
			[]string{"Kura no Shiro", "Kura no Shiro Batch", "Kura no Shiro BD", "Kura no Shiro S01"}},
		{"episode queries only", testfakes.AIDShiro,
			[]domain.EpisodeRef{ep(testfakes.AIDShiro, 1), ep(testfakes.AIDShiro, 2), ep(testfakes.AIDShiro, 3)}, PlanOptions{Only: OnlyEpisodes, MaxQueries: 4},
			[]string{"Kura no Shiro 01", "Kura no Shiro S01E01", "Kura no Shiro 02", "Kura no Shiro S01E02"}},
		{"nothing wanted, nothing asked", testfakes.AIDShiro, nil, PlanOptions{}, nil},
		{"an anime without titles cannot be searched", 123456, []domain.EpisodeRef{ep(123456, 1)}, PlanOptions{}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := texts(Plan(c.aid, ts, c.wanted, ix, c.opt))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestSearchResolvesAndFlags(t *testing.T) {
	_, c := prowlarr(t, nyaaItems()...)
	ix, titles := testfakes.Index()
	sc := &identify.Context{AID: testfakes.AIDShiro}
	results, failures, err := Search(context.Background(), []*Client{c},
		[]Query{{Text: "Kura no Shiro", Type: "search"}, {Text: "Kura no Shiro 03", Type: "search"}}, sc, ix, titles)
	if err != nil || len(failures) != 0 {
		t.Fatalf("err %v failures %v", err, failures)
	}
	if len(results) != 7 {
		t.Fatalf("%d results: the two queries overlap and must be deduplicated", len(results))
	}
	find := func(prefix string) Result {
		for _, r := range results {
			if strings.HasPrefix(r.Release.Title, prefix) {
				return r
			}
		}
		t.Fatalf("no result %q", prefix)
		return Result{}
	}
	ep := func(aid int, nums ...int) []domain.EpisodeRef {
		out := []domain.EpisodeRef{}
		for _, n := range nums {
			out = append(out, domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n})
		}
		return out
	}
	cases := []struct {
		prefix    string
		coverage  []domain.EpisodeRef
		offTarget bool
		assumed   bool
		conf      float64
	}{
		{"[SubsPlease] Kura no Shiro - 03", ep(testfakes.AIDShiro, 3), false, false, identify.ConfContext},
		{"[Erai-raws] Kura no Shiro - 03v2", ep(testfakes.AIDShiro, 3), false, false, identify.ConfContext},
		{"[Kulot] Kura no Shiro (01-04)", ep(testfakes.AIDShiro, 1, 2, 3, 4), false, false, identify.ConfContext},
		{"[AniLibria] Kura no Shiro (01-04)", ep(testfakes.AIDShiro, 1, 2, 3, 4), false, false, identify.ConfContext},
		{"[SubsPlease] Kura no Shiro Zoku - 03", ep(testfakes.AIDShiroZoku, 3), true, false, identify.ConfSingle},
		// A marked batch whose size fits the run (1 GiB an episode): 0.75
		// since the live search of 2026-12-01; it was 0.50 for every batch.
		{"[Kulot] Kura no Shiro [BD 1080p] [Batch]", ep(testfakes.AIDShiro, 1, 2, 3, 4), false, true, ConfBatchSized},
		{"Kura.no.Shiro.S01E03", ep(testfakes.AIDShiro, 3), false, false, identify.ConfContext},
	}
	for _, c := range cases {
		r := find(c.prefix)
		if !reflect.DeepEqual(r.Resolution.Coverage, c.coverage) || r.Resolution.OffTarget != c.offTarget || r.Resolution.Assumed != c.assumed || r.Resolution.Confidence != c.conf {
			t.Errorf("%s:\n got  %+v\n want coverage %v off_target %v assumed %v confidence %.2f", c.prefix, r.Resolution, c.coverage, c.offTarget, c.assumed, c.conf)
		}
	}
	if q := find("[SubsPlease] Kura no Shiro - 03").Queries; len(q) != 2 {
		t.Errorf("queries %v", q)
	}
	// Without a context nothing is off target, and the same titles resolve.
	zoku := find("[SubsPlease] Kura no Shiro Zoku - 03").Release
	plain := Resolve(&zoku, nil, ix, titles)
	if plain.OffTarget || plain.AID != testfakes.AIDShiroZoku || plain.Confidence != identify.ConfSingle {
		t.Errorf("no context: %+v", plain)
	}
	unknown := release.Release{Title: "[G] Some Unknown Show - 03 [1080p]"}
	unknown.Normalize()
	if r := Resolve(&unknown, sc, ix, titles); len(r.Coverage) != 0 || r.Reason != identify.ReasonUnknownAnime || r.OffTarget {
		t.Errorf("unknown title: %+v", r)
	}
}

// TestPlanWithRicherTitles: with AniDB's own titles merged in, the planner
// searches by the official English title as well as the dataset's main
// title, and a release named by that title resolves.
func TestPlanWithRicherTitles(t *testing.T) {
	ix, plain := testfakes.Index()
	extra := map[int][]domain.Title{testfakes.AIDShiro: {
		{Lang: "x-jat", Type: "main", Value: "Kura no Shiro"},
		{Lang: "en", Type: "official", Value: "The Storehouse Castle"},
		{Lang: "en", Type: "synonym", Value: "Castle of Kura"},
		{Lang: "ja", Type: "official", Value: "蔵の城"},
	}}
	ts := MergedTitles{Base: IndexTitles{Index: ix}, Extra: func(aid int) []domain.Title { return extra[aid] }}
	wanted := []domain.EpisodeRef{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 3}}
	var texts []string
	for _, q := range Plan(testfakes.AIDShiro, ts, wanted, ix, PlanOptions{MaxQueries: 12}) {
		texts = append(texts, q.Text)
	}
	joined := "|" + strings.Join(texts, "|") + "|"
	for _, want := range []string{"|The Storehouse Castle|", "|Kura no Shiro 03|"} {
		if !strings.Contains(joined, want) {
			t.Errorf("queries %v lack %s", texts, want)
		}
	}
	// The dataset's main title is still asked first, and the planner keeps
	// to two titles: the synonym and the Japanese title are not searched.
	if texts[0] != "Kura no Shiro" || strings.Contains(joined, "Castle of Kura") || strings.Contains(joined, "蔵") {
		t.Errorf("queries %v", texts)
	}
	// The dataset's main title stays the only main title.
	mains := 0
	for _, title := range ts.Titles(testfakes.AIDShiro) {
		if title.Type == "main" {
			mains++
		}
	}
	if mains != 1 || len(ts.Titles(testfakes.AIDShiro)) != 4 {
		t.Errorf("merged titles %+v", ts.Titles(testfakes.AIDShiro))
	}
	// A search result under the English title resolves with the richer
	// title index and not with the dataset one.
	var records []domain.AnimeRecord
	for _, aid := range []int{testfakes.AIDShiro, testfakes.AIDShiroZoku, testfakes.AIDNagai} {
		rec, _ := ix.Anime(aid)
		records = append(records, rec)
	}
	rich := identify.NewTitleIndexMeta(records, extra, nil)
	const title = "[SubsPlease] The Storehouse Castle - 03 (1080p) [ABCD1234].mkv"
	if res := identify.Identify(identify.Input{Release: parse.Parse(title), HasRelease: true}, ix, plain, identify.Options{}); res.Status != identify.StatusReview {
		t.Fatalf("resolved without the richer titles: %s", res.Summary)
	}
	res := identify.Identify(identify.Input{Release: parse.Parse(title), HasRelease: true}, ix, rich, identify.Options{})
	if res.Status != identify.StatusAuto || !reflect.DeepEqual(res.Refs, wanted) {
		t.Errorf("with the richer titles: %s %v (%s)", res.Status, res.Refs, res.Summary)
	}
}

// TestDownload: the NZB behind a download link comes through the polite
// client, counted like any request, and no failure names the link or its
// key.
func TestDownload(t *testing.T) {
	items := nyaaItems()
	usenet := items[len(items)-1]
	p, c := prowlarr(t, items...)
	ctx := context.Background()
	attempts := 0
	c.HTTP().OnAttempt = func(int, error) { attempts++ }
	doc := testfakes.NZBDoc(usenet.Title, testfakes.FakeFile{Name: usenet.Title + ".mkv", Size: 800})
	p.ServeNZB(usenet, doc)
	got, err := c.Download(ctx, p.DownloadURL(usenet))
	if err != nil || string(got) != string(doc) || attempts != 1 || p.Downloads() != 1 {
		t.Fatalf("download: %v, %d bytes, %d attempts, %d downloads", err, len(got), attempts, p.Downloads())
	}
	cases := map[string]struct {
		link string
		code string
	}{
		"no file behind it": {p.DownloadURL(items[0]), "bad_response"},
		"not http":          {"ftp://indexer.example/x?apikey=" + key, "bad_response"},
		"nowhere":           {"http://127.0.0.1:1/x?apikey=" + key, "unavailable"},
		"wrong key":         {strings.Replace(p.DownloadURL(usenet), key, "not-the-key", 1), "auth"},
	}
	for name, cs := range cases {
		_, err := c.Download(ctx, cs.link)
		var ie *Error
		if !errors.As(err, &ie) || ie.Code != cs.code {
			t.Errorf("%s: %v, want code %s", name, err, cs.code)
			continue
		}
		if strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "apikey") || strings.Contains(err.Error(), "download?") {
			t.Errorf("%s: the error names the link: %v", name, err)
		}
	}
}

type stubTitles []domain.Title

func (s stubTitles) Titles(int) []domain.Title { return s }

// TestPlanSeasonTitle: an AniDB title that ends in its season ("Season 2")
// is also searched the way release groups write it, "S2" and "S02", right
// after the titles; the season batch form is not added to the AniDB title.
func TestPlanSeasonTitle(t *testing.T) {
	ix, _ := testfakes.Index()
	ts := stubTitles{{Type: "main", Value: "Kura no Shiro Season 2"}}
	var wanted []domain.EpisodeRef
	for n := 1; n <= 4; n++ {
		wanted = append(wanted, domain.EpisodeRef{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: n})
	}
	var got []string
	for _, q := range Plan(testfakes.AIDShiro, ts, wanted, ix, PlanOptions{MaxQueries: 6}) {
		got = append(got, q.Text)
	}
	want := []string{"Kura no Shiro Season 2", "Kura no Shiro S2", "Kura no Shiro S02", "Kura no Shiro Season 2 Batch", "Kura no Shiro Season 2 BD", "Kura no Shiro Season 2 01"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestSeasonStem(t *testing.T) {
	for title, want := range map[string]string{
		"Vinland Saga Season 2":     "Vinland Saga|2",
		"Mob Psycho 100 2nd Season": "Mob Psycho 100|2",
		"Kaguya sama S3":            "Kaguya sama|3",
		"Vinland Saga":              "",
		"Saga Season 1":             "", // season 1 is the title itself
		"Mob Psycho 100":            "", // a number that is not a season
		"Season 2":                  "", // nothing before the season
		"Hunter x Hunter 2011":      "",
	} {
		stem, n, ok := SeasonStem(title)
		got := ""
		if ok {
			got = fmt.Sprintf("%s|%d", stem, n)
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", title, got, want)
		}
	}
}

// One upstream feed that fails neither hides the others' items nor goes
// unreported, and the partial answer is not cached.
func TestRSSReportsAFailingUpstream(t *testing.T) {
	fake := testfakes.NewProwlarr("rss-key-0123456789", nyaaItems()...)
	t.Cleanup(fake.Close)
	target, err := url.Parse(fake.Server.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	down := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down && r.URL.Path == "/1/api" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	c := New(Config{ID: 1, Name: "prowlarr", Kind: KindProwlarr, BaseURL: srv.URL, APIKey: "rss-key-0123456789", RatePerMinute: -1}, true)
	rs, err := c.RSS(context.Background())
	var ie *Error
	if !errors.As(err, &ie) || len(rs) == 0 || len(rs) >= 7 {
		t.Fatalf("one feed down: %d items, err %v", len(rs), err)
	}
	down = false
	if rs, err := c.RSS(context.Background()); err != nil || len(rs) != 7 {
		t.Errorf("both feeds up: %d items, err %v", len(rs), err)
	}
}
