package anidb

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/testfakes"
)

// shiro is an invented anime in the shape of an HTTP API document.
func shiro() testfakes.AniDBXMLAnime {
	return testfakes.AniDBXMLAnime{AID: 800001, Type: "TV Series", EpisodeCount: 3, StartDate: "2020-01-05", EndDate: "2020-01-19",
		Titles: [][3]string{{"x-jat", "main", "Kura no Shiro"}, {"en", "official", "The Storehouse Castle"}, {"ja", "official", "蔵の城"},
			{"en", "synonym", "Castle of Kura"}, {"en", "short", "KnS"}},
		Description: "A castle & its keeper.\nSecond line.", Picture: "800001.jpg",
		Related: [][3]string{{"800002", "Sequel", "Kura no Shiro Zoku"}, {"800009", "Side Story", "Kura no Niwa"}},
		Tags:    map[string]int{"castle": 600, "slow life": 400, "maintenance": 0},
		Episodes: []testfakes.AniDBXMLEpisode{
			{EID: 8100002, Type: 1, EpNo: "2", Length: 24, AirDate: "2020-01-12", Titles: map[string]string{"en": "The Key", "ja": "鍵", "x-jat": "Kagi"}},
			{EID: 8100001, Type: 1, EpNo: "1", Length: 24, AirDate: "2020-01-05", Titles: map[string]string{"en": "The Gate"}, Summary: "The gate opens."},
			{EID: 8100003, Type: 1, EpNo: "3", Length: 25, AirDate: "2020-01-19", Titles: map[string]string{"x-jat": "Kura"}},
			{EID: 8100101, Type: 2, EpNo: "S1", Length: 12, AirDate: "2020-03-01", Titles: map[string]string{"en": "Picnic"}},
			{EID: 8100201, Type: 3, EpNo: "C1", Length: 2, Titles: map[string]string{"en": "Opening"}},
		}}
}

type httpRig struct {
	fake  *testfakes.AniDBHTTP
	clock *testfakes.FakeClock
	state *MemState
	cache *MemCache
	m     *Metrics
}

func newHTTPRig(t *testing.T) *httpRig {
	t.Helper()
	r := &httpRig{fake: testfakes.NewAniDBHTTP(), clock: testfakes.NewFakeClock(), state: &MemState{}, cache: &MemCache{}, m: &Metrics{}}
	r.fake.Now = r.clock.Now
	t.Cleanup(r.fake.Close)
	return r
}

func (r *httpRig) client(mod func(*HTTPConfig)) *HTTP {
	cfg := HTTPConfig{Enabled: true, Client: r.fake.Client, ClientVer: r.fake.ClientVer, BaseURL: r.fake.URL(), AllowPrivate: true}
	if mod != nil {
		mod(&cfg)
	}
	return NewHTTP(cfg, Deps{State: r.state, Cache: r.cache, Clock: r.clock, Metrics: r.m})
}

func TestHTTPDisabledUntilConfigured(t *testing.T) {
	r := newHTTPRig(t)
	r.fake.Set(shiro())
	for name, c := range map[string]struct {
		mod  func(*HTTPConfig)
		want error
	}{
		"no client name":    {func(c *HTTPConfig) { c.Client = "" }, ErrNotConfigured},
		"no client version": {func(c *HTTPConfig) { c.ClientVer = 0 }, ErrNotConfigured},
		"switched off":      {func(c *HTTPConfig) { c.Enabled = false }, ErrDisabled},
	} {
		if _, _, err := r.client(c.mod).Anime(ctx, 800001, false); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	if r.fake.Count() != 0 {
		t.Errorf("%d requests were sent by an unconfigured client", r.fake.Count())
	}
}

func TestHTTPAnimeParse(t *testing.T) {
	r := newHTTPRig(t)
	r.fake.Set(shiro())
	a, info, err := r.client(nil).Anime(ctx, 800001, false)
	if err != nil || info.FromCache {
		t.Fatal(err, info)
	}
	q := r.fake.Requests[0]
	for _, part := range []string{"request=anime", "client=kurahttp", "clientver=1", "protover=1", "aid=800001"} {
		if !strings.Contains(q, part) {
			t.Errorf("query %q lacks %s", q, part)
		}
	}
	if a.AID != 800001 || a.Type != "TV Series" || a.EpisodeCount != 3 || a.StartDate != "2020-01-05" || a.EndDate != "2020-01-19" ||
		a.Picture != "800001.jpg" || a.Description != "A castle & its keeper.\nSecond line." || a.Ratings.Permanent != 7.51 || a.Ratings.PermanentVotes != 120 {
		t.Errorf("anime %+v", a)
	}
	wantTitles := []domain.Title{{Lang: "x-jat", Type: "main", Value: "Kura no Shiro"}, {Lang: "en", Type: "official", Value: "The Storehouse Castle"},
		{Lang: "ja", Type: "official", Value: "蔵の城"}, {Lang: "en", Type: "synonym", Value: "Castle of Kura"}, {Lang: "en", Type: "short", Value: "KnS"}}
	if !reflect.DeepEqual(a.Titles, wantTitles) {
		t.Errorf("titles %+v", a.Titles)
	}
	if !reflect.DeepEqual(a.Related, []Related{{800002, "sequel", "Kura no Shiro Zoku"}, {800009, "side_story", "Kura no Niwa"}}) {
		t.Errorf("related %+v", a.Related)
	}
	if !reflect.DeepEqual(a.Tags, []Tag{{"castle", 600}, {"slow life", 400}, {"maintenance", 0}}) {
		t.Errorf("tags %+v", a.Tags)
	}
	var labels []string
	for _, e := range a.Episodes {
		labels = append(labels, e.EpNo)
	}
	if strings.Join(labels, " ") != "1 2 3 S1 C1" {
		t.Errorf("episodes in order: %v", labels)
	}
	e1, sp := a.Episodes[0], a.Episodes[3]
	if e1.EID != 8100001 || e1.Kind != domain.KindRegular || e1.Number != 1 || e1.Length != 24 || e1.AirDate != "2020-01-05" || e1.Summary != "The gate opens." ||
		!reflect.DeepEqual(e1.Titles, []EpisodeTitle{{"en", "The Gate"}}) {
		t.Errorf("episode 1 %+v", e1)
	}
	if sp.EID != 8100101 || sp.Kind != domain.KindSpecial || sp.Number != 1 {
		t.Errorf("special %+v", sp)
	}
	if len(a.Episodes[1].Titles) != 3 {
		t.Errorf("episode 2 titles %+v", a.Episodes[1].Titles)
	}
	if !a.Finished(r.clock.Now()) {
		t.Error("an anime that ended in 2020 is not finished")
	}
}

func TestHTTPCacheAges(t *testing.T) {
	r := newHTTPRig(t)
	finished := shiro()
	airing := shiro()
	airing.AID, airing.EndDate = 800003, ""
	r.fake.Set(finished)
	r.fake.Set(airing)
	c := r.client(nil)
	get := func(aid int, force bool) {
		t.Helper()
		if _, _, err := c.Anime(ctx, aid, force); err != nil {
			t.Fatal(err)
		}
	}
	get(800001, false)
	get(800003, false)
	if r.fake.Count() != 2 {
		t.Fatalf("requests = %d", r.fake.Count())
	}
	steps := []struct {
		advance time.Duration
		aid     int
		force   bool
		want    int // total requests afterwards
		why     string
	}{
		{0, 800001, false, 2, "an immediate repeat is served from the cache"},
		{0, 800001, true, 2, "a forced refresh inside 24 h is served from the cache too"},
		{23 * time.Hour, 800003, false, 2, "an airing anime is not asked for again inside a day"},
		{0, 800003, true, 2, "nor when forced"},
		{2 * time.Hour, 800003, false, 3, "an airing anime is asked for again after a day"},
		{0, 800001, false, 3, "a finished anime is not asked for again after a day"},
		{0, 800001, true, 4, "a forced refresh after 24 h is sent"},
		{6 * 24 * time.Hour, 800001, false, 4, "six days later the finished anime is still cached"},
		{25 * time.Hour, 800001, false, 5, "after seven days it is asked for again"},
	}
	for _, s := range steps {
		r.clock.Advance(s.advance)
		get(s.aid, s.force)
		if r.fake.Count() != s.want {
			t.Fatalf("%s: %d requests, want %d", s.why, r.fake.Count(), s.want)
		}
	}
	if _, hits, _ := r.m.Snapshot(); len(hits) != 1 || hits[0].N != 6 {
		t.Errorf("cache hits %+v, want 6", hits)
	}
	// A new client over the same cache asks for nothing.
	if info := func() FetchInfo { _, i, _ := r.client(nil).Anime(ctx, 800001, false); return i }(); !info.FromCache || r.fake.Count() != 5 {
		t.Error("the cache did not survive a new client")
	}
	// A setting cannot lower the re-fetch age below 24 hours.
	low := r.client(func(c *HTTPConfig) { c.AgeAiring, c.AgeFinished = time.Minute, time.Minute })
	r.clock.Advance(23 * time.Hour)
	if _, _, err := low.Anime(ctx, 800001, true); err != nil || r.fake.Count() != 5 {
		t.Errorf("a one-minute cache age was honoured (%d requests, %v)", r.fake.Count(), err)
	}
}

func TestHTTPSpacingAndBudget(t *testing.T) {
	r := newHTTPRig(t)
	for i := 0; i < 6; i++ {
		a := shiro()
		a.AID = 800001 + i
		r.fake.Set(a)
	}
	c := r.client(func(c *HTTPConfig) { c.DailyBudget = 4 })
	for i := 0; i < 4; i++ {
		if _, _, err := c.Anime(ctx, 800001+i, false); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i < len(r.fake.Times); i++ {
		if d := r.fake.Times[i].Sub(r.fake.Times[i-1]); d < 4*time.Second {
			t.Errorf("request %d arrived %v after the one before it", i, d)
		}
	}
	if _, _, err := c.Anime(ctx, 800005, false); !errors.Is(err, ErrBudget) {
		t.Errorf("fifth request with a budget of four: %v", err)
	}
	if r.fake.Count() != 4 {
		t.Errorf("%d requests reached the server", r.fake.Count())
	}
	// A cached answer costs nothing, so it is still served.
	if _, info, err := c.Anime(ctx, 800001, false); err != nil || !info.FromCache {
		t.Errorf("cached answer with the budget used up: %v", err)
	}
	r.clock.Advance(24 * time.Hour)
	if _, _, err := c.Anime(ctx, 800005, false); err != nil {
		t.Errorf("next day: %v", err)
	}
}

func TestHTTPBanStopsAllTraffic(t *testing.T) {
	for name, ban := range map[string]func(*testfakes.AniDBHTTP){
		"error document": func(f *testfakes.AniDBHTTP) { f.Ban(true) },
		"status 500":     func(f *testfakes.AniDBHTTP) { f.FailWith(http.StatusInternalServerError) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newHTTPRig(t)
			for i := 0; i < 3; i++ {
				a := shiro()
				a.AID = 800001 + i
				r.fake.Set(a)
			}
			c := r.client(nil)
			if _, _, err := c.Anime(ctx, 800001, false); err != nil {
				t.Fatal(err)
			}
			ban(r.fake)
			_, _, err := c.Anime(ctx, 800002, false)
			var be *BackoffError
			if !errors.As(err, &be) || be.Kind != BackoffBanned || !be.Until.Equal(r.clock.Now().Add(24*time.Hour)) {
				t.Fatalf("ban reply: %v", err)
			}
			sent := r.fake.Count()
			// Nothing more is sent: not for another anime, not when forced,
			// not by a new client after a restart, not 23 hours later.
			r.fake.Ban(false)
			r.fake.FailWith(0)
			r.clock.Advance(23 * time.Hour)
			for _, cl := range []*HTTP{c, r.client(nil)} {
				for _, aid := range []int{800002, 800003} {
					if _, _, err := cl.Anime(ctx, aid, true); !IsBanned(err) {
						t.Errorf("anime %d during the back-off: %v", aid, err)
					}
				}
			}
			if r.fake.Count() != sent {
				t.Fatalf("%d requests were sent during the back-off", r.fake.Count()-sent)
			}
			// What is cached is still served.
			if _, info, err := c.Anime(ctx, 800001, false); err != nil || !info.FromCache {
				t.Errorf("cached answer during the back-off: %v", err)
			}
			r.clock.Advance(time.Hour + time.Second)
			if _, _, err := c.Anime(ctx, 800002, false); err != nil {
				t.Errorf("after the back-off: %v", err)
			}
		})
	}
}

func TestHTTPNotFoundAndRefusal(t *testing.T) {
	r := newHTTPRig(t)
	c := r.client(nil)
	if _, _, err := c.Anime(ctx, 899999, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown anime: %v", err)
	}
	if _, info, err := c.Anime(ctx, 899999, false); !errors.Is(err, ErrNotFound) || !info.FromCache || r.fake.Count() != 1 {
		t.Errorf("a miss was asked for again (%d requests, %v)", r.fake.Count(), err)
	}
	// A client name AniDB does not know: one request, then silence until
	// the operator changes the configuration.
	wrong := r.client(func(c *HTTPConfig) { c.Client = "someoneelse" })
	var re *RemoteError
	if _, _, err := wrong.Anime(ctx, 800001, false); !errors.As(err, &re) {
		t.Fatalf("refused client: %v", err)
	}
	var be *BackoffError
	if _, _, err := wrong.Anime(ctx, 800002, false); !errors.As(err, &be) || be.Kind != BackoffClient || r.fake.Count() != 2 {
		t.Errorf("after a refusal: %v (%d requests)", err, r.fake.Count())
	}
	if err := wrong.Limiter().ClearSoft(ctx); err != nil {
		t.Fatal(err)
	}
	r.fake.Set(shiro())
	if _, _, err := r.client(nil).Anime(ctx, 800001, false); err != nil {
		t.Errorf("after the configuration was corrected: %v", err)
	}
}

func TestHTTPGzipWithoutHeaderAndBadBodies(t *testing.T) {
	clock := testfakes.NewFakeClock()
	doc := testfakes.AniDBAnimeXML(shiro())
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	defer srv.Close()
	newClient := func() *HTTP {
		return NewHTTP(HTTPConfig{Enabled: true, Client: "c", ClientVer: 1, BaseURL: srv.URL, AllowPrivate: true}, Deps{Clock: clock})
	}
	body = gzipBytes(doc) // gzip bytes with no Content-Encoding header
	if a, _, err := newClient().Anime(ctx, 800001, false); err != nil || len(a.Episodes) != 5 {
		t.Fatalf("gzip body without the header: %v", err)
	}
	for name, b := range map[string][]byte{
		"not XML":           []byte("hello"),
		"another root":      []byte("<html><body>challenge</body></html>"),
		"anime without id":  []byte("<anime><type>TV</type></anime>"),
		"another anime":     testfakes.AniDBAnimeXML(testfakes.AniDBXMLAnime{AID: 5}),
		"broken gzip":       {0x1f, 0x8b, 0, 0},
		"truncated element": []byte(`<anime id="800001"><titles>`),
	} {
		body = b
		if _, _, err := newClient().Anime(ctx, 800001, false); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: err = %v, want ErrProtocol", name, err)
		}
	}
}

func TestParseAnimeLeavesOutWhatItCannotRead(t *testing.T) {
	a, err := ParseAnime([]byte(`<anime id="800001"><picture>../../etc/passwd</picture>
		<relatedanime><anime id="x" type="Sequel">bad</anime><anime id="800002" type="Parent Story">ok</anime></relatedanime>
		<episodes><episode id="1"><epno type="7">Q1</epno></episode><episode id="2"><epno type="1">S1</epno></episode>
		<episode id="3"><epno type="1">1</epno></episode><episode id="3"><epno type="1">2</epno></episode></episodes></anime>`))
	if err != nil {
		t.Fatal(err)
	}
	if a.Picture != "" || len(a.Related) != 1 || a.Related[0].Type != "parent_story" || len(a.Episodes) != 1 || len(a.Warnings) != 5 {
		t.Errorf("%+v", a)
	}
}

// TestImagesServerErrorIsNotABan: a gateway error of the image CDN is a short
// back-off; a refusal stops the channel like a ban.
func TestImagesServerErrorIsNotABan(t *testing.T) {
	for status, want := range map[int]struct {
		kind string
		wait time.Duration
	}{
		http.StatusServiceUnavailable:  {BackoffServer, 15 * time.Minute},
		http.StatusInternalServerError: {BackoffBanned, DefaultBanBackoff},
		http.StatusTooManyRequests:     {BackoffBanned, DefaultBanBackoff},
	} {
		clock := testfakes.NewFakeClock()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		i := NewImages(ImagesConfig{Enabled: true, BaseURL: srv.URL, Dir: t.TempDir(), AllowPrivate: true}, Deps{State: &MemState{}, Clock: clock})
		if _, _, err := i.Poster(ctx, "800001.jpg"); err == nil {
			t.Errorf("HTTP %d: no error", status)
		}
		var be *BackoffError
		if _, _, err := i.Poster(ctx, "800001.jpg"); !errors.As(err, &be) || be.Kind != want.kind || be.Until.Sub(clock.Now()) != want.wait {
			t.Errorf("HTTP %d: %v", status, err)
		}
		srv.Close()
	}
}
