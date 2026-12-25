package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestNewShowWaitsForRelations: two anime of one franchise that arrive
// before any relations are read would each start a show, and a stored show
// is never moved. They wait instead; the publish queues their metadata, and
// the publish after that makes one show of two seasons (ADR 0032).
func TestNewShowWaitsForRelations(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.acquire(shiro1, shiroSize+1, "")
	m.acquire(zoku1, shiroSize+2, "")
	out := m.publishAll()
	if len(out.Library.Deferred) != 2 || len(out.Library.NewShows) != 0 || len(out.Library.NewSeasons) != 0 {
		t.Fatalf("publish before the relations: deferred %+v, new shows %+v, seasons %+v", out.Library.Deferred, out.Library.NewShows, out.Library.NewSeasons)
	}
	if n := m.countEvents("publish.new_show_deferred"); n != 1 {
		t.Errorf("%d new_show_deferred events", n)
	}
	if links, _ := m.tree(); len(links) != 0 {
		t.Errorf("the waiting anime were published: %v", keys(links))
	}
	// The publish at the end of the wait is queued whatever the refresh does.
	var runAfter string
	m.must(m.a.Store.ReadDB().QueryRow(`SELECT run_after FROM jobs WHERE kind = ? AND dedupe_key = ? AND state = 'queued'`,
		KindPublish, fmt.Sprintf("%s:%d:deferred", KindPublish, m.pres.ID)).Scan(&runAfter))
	if at, err := store.ParseTime(runAfter); err != nil || at.Sub(m.clock.Now()) < 59*time.Minute || at.Sub(m.clock.Now()) > 61*time.Minute {
		t.Errorf("the publish at the end of the wait runs at %s (now %s)", runAfter, m.clock.Now())
	}

	// The queued refresh reads the relations and queues the publish that
	// places both in one show.
	m.run(KindMetadataRefresh)
	m.run(KindPublish)
	shows, err := m.a.PresentationShows(m.ctx, m.pres)
	m.must(err)
	if len(shows) != 1 || len(shows[0].Seasons) != 2 {
		t.Fatalf("shows after the refresh: %+v", shows)
	}
	for _, s := range shows[0].Seasons {
		if s.FranchiseShowID != 0 {
			t.Errorf("season in its franchise's show flagged: %+v", s)
		}
	}
}

// TestWaitEndsAndTheShowIsFlagged: after publish.new_show_wait_minutes the
// anime get shows of their own as before. When the relations then put them
// in one franchise, the season in the show that does not hold the
// first-released anime names that show, and moving it there clears the
// flag.
func TestWaitEndsAndTheShowIsFlagged(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.acquire(shiro1, shiroSize+1, "")
	m.acquire(zoku1, shiroSize+2, "")
	if out := m.publishAll(); len(out.Library.Deferred) != 2 {
		t.Fatalf("not deferred: %+v", out.Library.NewShows)
	}
	m.clock.Advance(61 * time.Minute)
	out := m.publishAll()
	if len(out.Library.Deferred) != 0 || len(out.Library.NewShows) != 2 {
		t.Fatalf("after the wait: deferred %+v, new shows %+v", out.Library.Deferred, out.Library.NewShows)
	}

	m.refreshAll()
	shows, err := m.a.PresentationShows(m.ctx, m.pres)
	m.must(err)
	if len(shows) != 2 {
		t.Fatalf("shows: %+v", shows)
	}
	var home, stray ShowView
	for _, sh := range shows {
		if sh.Seasons[0].AID == testfakes.AIDShiro {
			home = sh
		} else {
			stray = sh
		}
	}
	if s := home.Seasons[0]; s.FranchiseShowID != 0 {
		t.Errorf("the franchise's own show is flagged: %+v", s)
	}
	s := stray.Seasons[0]
	if s.FranchiseShowID != home.ID || s.FranchiseShow != home.Folder {
		t.Fatalf("stray season: %+v, want show %d %q", s, home.ID, home.Folder)
	}

	// The one-step move the flag offers.
	moved, err := m.a.PlaceSeason(m.ctx, m.pres, s.AnimeID, PlaceInput{ShowID: &home.ID})
	m.must(err)
	if len(moved.Seasons) != 2 {
		t.Fatalf("after the move: %+v", moved)
	}
	for _, s := range moved.Seasons {
		if s.FranchiseShowID != 0 {
			t.Errorf("flag after the move: %+v", s)
		}
	}
}

// TestNoWait: with publish.new_show_wait_minutes 0 a new anime gets its
// show at once, as before.
func TestNoWait(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.must(m.a.SetSettingText(m.ctx, SettingNewShowWait, "0"))
	m.acquire(zoku1, shiroSize+2, "")
	if out := m.publishAll(); len(out.Library.Deferred) != 0 || len(out.Library.NewShows) != 1 {
		t.Fatalf("deferred %+v, new shows %+v", out.Library.Deferred, out.Library.NewShows)
	}
}

// TestStaggeredWaits: two anime that arrive apart, with only AniDB to ask
// and no answer from it, are each published at the end of their own wait.
func TestStaggeredWaits(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	m.must(m.a.SetSettingText(m.ctx, SettingAniListEnabled, "false"))
	m.must(m.a.SetSettingText(m.ctx, SettingAniZipEnabled, "false"))
	m.configure(nil)
	m.acquire(nagai1, shiroSize+3, "")
	m.clock.Advance(30 * time.Minute)
	m.acquire(zoku1, shiroSize+2, "")
	if out := m.publishAll(); len(out.Library.Deferred) != 2 {
		t.Fatalf("not deferred: %+v", out.Library.NewShows)
	}
	for i := 1; i <= 2; i++ {
		m.clock.Advance(31 * time.Minute)
		m.run(KindPublish)
		shows, err := m.a.PresentationShows(m.ctx, m.pres)
		m.must(err)
		if len(shows) != i {
			t.Fatalf("%d shows after wait %d: %+v", len(shows), i, shows)
		}
	}
}
