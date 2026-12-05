package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/testfakes"
	"github.com/crowquillx/kura/internal/worker"
)

// TMDB gives each season folder of a franchise show its own poster and
// Season 00 the poster of the specials, once an operator stored a key.
// Without one nothing is asked and the posters are the anime's own. The
// synthetic datasets map no special, so Season 00 is checked through the
// interface's season poster, which follows the same rule; the folder
// itself is library's TestSeasonPostersFromTMDB.
func TestTMDBSeasonPosters(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	// The synthetic datasets put Shiro in TMDB series 990101 season 1 and
	// Zoku in season 2.
	m.tm.Series[990101] = testfakes.TMDBSeriesRecord(990101, "Castle of the Storehouse", "/show.jpg",
		testfakes.TMDBSeason{Number: 0, Name: "Specials", Poster: "/specials.png"},
		testfakes.TMDBSeason{Number: 1, Name: "Season 1", Poster: "/season1.jpg"},
		testfakes.TMDBSeason{Number: 2, Name: "Season 2"})
	m.img.Put("/t/p/w780/specials.png", append(append([]byte(nil), testfakes.TinyPNG...), "specials"...))
	m.img.Put("/t/p/w780/season1.jpg", append(append([]byte(nil), testfakes.TinyJPEG...), "season 1"...))
	m.acquire(shiro1, shiroSize+1, "")
	m.acquire(zoku1, shiroSize+2, "")

	// No key: TMDB is not asked, and the season folders show the covers.
	res := m.refreshAll()
	for _, r := range res.Refreshed {
		if r.TMDB != "disabled" {
			t.Errorf("TMDB without a key: %+v", r)
		}
	}
	if m.tm.Total() != 0 || len(m.tm.Auth) != 0 {
		t.Fatalf("TMDB was asked without a key: %d", len(m.tm.Auth))
	}
	m.publishAll()
	show := "Castle of the Storehouse (2020)"
	_, files := m.tree()
	cover := files[show+"/poster.jpg"]
	if cover == "" || files[show+"/Season 01/poster.jpg"] != cover {
		t.Fatalf("posters without TMDB: %q", keys(files))
	}

	// A key, stored sealed and never returned.
	m.must(m.a.SetSettingText(m.ctx, "tmdb.api_key", testfakes.TMDBToken))
	var raw json.RawMessage
	_, err := m.a.Store.Setting(m.ctx, SettingKeyTMDB, &raw)
	m.must(err)
	if strings.Contains(string(raw), testfakes.TMDBToken) {
		t.Fatal("the TMDB key is stored in clear")
	}
	e, err := m.a.SettingEntryOf(m.ctx, "tmdb.api_key")
	m.must(err)
	if !e.Secret || !e.IsSet || e.Value != nil {
		t.Errorf("the key as a setting: %+v", e)
	}

	// The key queued a refresh of the library: nothing is due, and the
	// posters still arrive.
	if due, _ := m.a.DueMetadata(m.ctx); len(due) != 0 {
		t.Fatalf("due: %v", due)
	}
	by := map[int]SourceRefresh{}
	for i := 0; i < 20; i++ {
		l, err := m.a.Store.LeaseJob(m.ctx, KindMetadataRefresh, "test", time.Minute)
		if err != nil || l == nil {
			break
		}
		out, err := m.a.Handlers()[KindMetadataRefresh](m.ctx, worker.Job{ID: l.JobID, Kind: l.Kind, Payload: []byte(l.Payload), Beat: func(context.Context) error { return nil }})
		m.must(err)
		m.must(m.a.Store.CompleteJob(m.ctx, l, out))
		for _, r := range out.(MetadataJobResult).Refreshed {
			by[r.AID] = r
		}
	}
	m.run(KindMetadataImages)
	if by[testfakes.AIDShiro].TMDB != "fetched" || by[testfakes.AIDShiroZoku].TMDB != "cached" || !by[testfakes.AIDShiro].Changed {
		t.Errorf("refresh with a key: Shiro %+v, Zoku %+v", by[testfakes.AIDShiro], by[testfakes.AIDShiroZoku])
	}
	if m.tm.Hits[990101] != 1 || m.tm.Auth[0] != "bearer" {
		t.Errorf("TMDB requests: %v, auth %v", m.tm.Hits, m.tm.Auth)
	}
	_, files = m.tree()
	if files[show+"/Season 01/poster.jpg"] != string(m.img.Files["/t/p/w780/season1.jpg"]) {
		t.Errorf("Season 01 does not show TMDB's season poster")
	}
	// TMDB has no poster for season 2: Zoku's own cover stays.
	if files[show+"/Season 02/poster.png"] != string(testfakes.TinyPNG) {
		t.Errorf("Season 02 lost its cover: %q", keys(files))
	}
	if files[show+"/poster.jpg"] != cover {
		t.Error("the show's poster changed")
	}
	// The interface's season poster route shows the same.
	pres := m.pres
	shows, err := m.a.Store.Q().ListPresentationShows(m.ctx, pres.ID)
	m.must(err)
	if len(shows) != 1 {
		t.Fatalf("shows: %+v", shows)
	}
	for season, want := range map[int]string{0: "/t/p/w780/specials.png", 1: "/t/p/w780/season1.jpg"} {
		data, _, ok, err := m.a.SeasonPosterOf(m.ctx, pres, shows[0].ID, season)
		if err != nil || !ok || string(data) != string(m.img.Files[want]) {
			t.Errorf("SeasonPosterOf season %d: %v %v", season, ok, err)
		}
	}

	// A month later the cached reply is used; the prune keeps it until it
	// is six months old.
	if n, err := m.a.pruneTMDB(m.ctx); err != nil || n != 0 {
		t.Errorf("prune of a young reply: %d %v", n, err)
	}
	m.clock.Advance(181 * 24 * time.Hour)
	if n, err := m.a.pruneTMDB(m.ctx); err != nil || n != 1 {
		t.Errorf("prune of an old reply: %d %v", n, err)
	}

	// Clearing the key switches TMDB off again.
	m.must(m.a.UnsetSetting(m.ctx, "tmdb.api_key"))
	if cfg, _ := m.a.TMDBSettings(m.ctx); cfg.APIKey != "" || m.a.TMDBEnabled(m.ctx) {
		t.Error("the key was not cleared")
	}
}
