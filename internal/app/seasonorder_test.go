package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestReleaseOrderEndToEnd: in the default season order a member that aired
// earlier and arrived later takes its place at the next publish; a manual
// order holds against later publishes; "back to release order" undoes it.
func TestReleaseOrderEndToEnd(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	if m.pres.SeasonOrder != library.SeasonOrderRelease {
		t.Fatalf("a new presentation's season order: %q", m.pres.SeasonOrder)
	}
	m.acquire(zoku1, shiroSize+2, "")
	m.refreshAll()
	m.publishAll()
	m.acquire(shiro1, shiroSize+1, "")
	m.refreshAll()
	// The dry run shows the renumber and stores nothing.
	if dry := m.plan(); len(dry.Library.Reordered) != 1 || dry.OpCounts[string(publish.OpMoveLink)] != 1 {
		t.Fatalf("dry run: %+v %v", dry.Library.Reordered, dry.OpCounts)
	}
	out := m.publishAll()
	if len(out.Library.OutOfOrder) != 0 || len(out.Library.Reordered) != 1 || out.OpCounts[string(publish.OpMoveLink)] != 1 || out.Result.Counts.Failed != 0 {
		t.Fatalf("publish: out of order %+v, reordered %+v, ops %v", out.Library.OutOfOrder, out.Library.Reordered, out.OpCounts)
	}
	folder := "Castle of the Storehouse_ Part 2 (2021)"
	links, _ := m.tree()
	for _, p := range []string{
		folder + "/Season 01/Castle of the Storehouse - S01E01 [AniDB Anime=800001] [AniDB Episode=1].mkv",
		folder + "/Season 02/Castle of the Storehouse_ - S02E01 [AniDB Anime=800002] [AniDB Episode=1].mkv",
	} {
		if _, ok := links[p]; !ok {
			t.Errorf("missing %s in %v", p, keys(links))
		}
	}
	if n := m.countEvents("presentation.seasons_reordered"); n != 1 {
		t.Errorf("%d seasons_reordered events", n)
	}
	shows, err := m.a.PresentationShows(m.ctx, m.pres)
	m.must(err)
	if len(shows) != 1 || shows[0].OutOfOrder || !shows[0].AutomaticOrder || shows[0].SeasonOrder != library.SeasonOrderRelease || shows[0].ReorderedAt == "" {
		t.Fatalf("shows: %+v", shows)
	}
	show := shows[0]
	for _, s := range show.Seasons {
		if s.StartDate == "" || s.StartDateSource == "" {
			t.Errorf("season without a start date: %+v", s)
		}
	}
	// A second publish changes nothing.
	if again := m.publishAll(); again.Result.Counts.Changed != 0 || len(again.Library.Reordered) != 0 {
		t.Errorf("second publish: %v %+v", again.OpCounts, again.Library.Reordered)
	}

	zoku, err := m.a.Store.Q().GetAnimeByAID(m.ctx, nullAID(testfakes.AIDShiroZoku))
	m.must(err)
	shiro, err := m.a.Store.Q().GetAnimeByAID(m.ctx, nullAID(testfakes.AIDShiro))
	m.must(err)
	// A wrong list is refused.
	for _, ids := range [][]int64{{zoku.ID}, {zoku.ID, zoku.ID}, {zoku.ID, 999}} {
		if _, err := m.a.SetShowSeasonOrder(m.ctx, m.pres, show.ID, SeasonOrderInput{AnimeIDs: ids}); !errors.Is(err, ErrInvalidLayout) {
			t.Errorf("order %v: %v", ids, err)
		}
	}
	// Manual order: the preview moves both links and stores nothing.
	manual := SeasonOrderInput{AnimeIDs: []int64{zoku.ID, shiro.ID}}
	prev, err := m.a.PreviewShowSeasonOrder(m.ctx, m.pres, show.ID, manual)
	m.must(err)
	if !prev.DryRun || prev.Plan.MovesTotal != 2 || prev.Show.SeasonOrder != library.SeasonOrderManual || prev.Show.AutomaticOrder {
		t.Errorf("preview: %+v", prev)
	}
	if v, _ := m.a.showView(m.ctx, m.pres, show.ID); v.SeasonOrder != library.SeasonOrderRelease {
		t.Errorf("the preview stored something: %+v", v)
	}
	v, err := m.a.SetShowSeasonOrder(m.ctx, m.pres, show.ID, manual)
	m.must(err)
	if v.SeasonOrder != library.SeasonOrderManual || v.Seasons[0].AnimeID != zoku.ID || v.Seasons[0].Season != 1 {
		t.Errorf("manual: %+v", v)
	}
	out = m.publishAll()
	if out.OpCounts[string(publish.OpMoveLink)] != 2 || len(out.Library.Reordered) != 0 || len(out.Library.OutOfOrder) != 0 {
		t.Errorf("publish after the manual order: %v %+v %+v", out.OpCounts, out.Library.Reordered, out.Library.OutOfOrder)
	}
	if again := m.publishAll(); again.Result.Counts.Changed != 0 {
		t.Errorf("a plan undid the manual order: %v", again.OpCounts)
	}
	// Back to release order.
	prev, err = m.a.PreviewShowSeasonOrder(m.ctx, m.pres, show.ID, SeasonOrderInput{Release: true})
	m.must(err)
	if prev.Plan.MovesTotal != 2 || prev.Show.SeasonOrder != library.SeasonOrderRelease {
		t.Errorf("preview of release order: %+v", prev)
	}
	v, err = m.a.SetShowSeasonOrder(m.ctx, m.pres, show.ID, SeasonOrderInput{Release: true})
	m.must(err)
	if v.SeasonOrder != library.SeasonOrderRelease || !v.AutomaticOrder {
		t.Errorf("release: %+v", v)
	}
	if out := m.publishAll(); out.OpCounts[string(publish.OpMoveLink)] != 2 {
		t.Errorf("publish after release order: %v", out.OpCounts)
	}
	// A placement with a season number is a manual order too.
	three := 3
	v, err = m.a.PlaceSeason(m.ctx, m.pres, zoku.ID, PlaceInput{Season: &three})
	m.must(err)
	if v.SeasonOrder != library.SeasonOrderManual {
		t.Errorf("after a placement by number: %+v", v)
	}
	// The presentation's mode.
	if _, err := m.a.SetSeasonOrder(m.ctx, m.pres, "sometimes"); !errors.Is(err, ErrInvalidSeasonOrder) {
		t.Errorf("unknown mode: %v", err)
	}
	p, err := m.a.SetSeasonOrder(m.ctx, m.pres, library.SeasonOrderFrozen)
	m.must(err)
	if stored, _ := m.a.Store.Q().GetPresentation(m.ctx, p.ID); stored.SeasonOrder != library.SeasonOrderFrozen {
		t.Errorf("stored season order: %q", stored.SeasonOrder)
	}
}

func (m *metaRig) countEvents(kind string) int {
	m.t.Helper()
	var n int
	m.must(m.a.Store.ReadDB().QueryRowContext(m.ctx, `SELECT COUNT(*) FROM events WHERE kind = ?`, kind).Scan(&n))
	return n
}

// TestDatesThatArriveLaterReorderAtThePublish: a show published before its
// metadata is in AniDB ID order. The metadata refresh writes the sidecars
// for the stored layout, moves nothing, and queues a publish; that publish
// puts the show into release order.
func TestDatesThatArriveLaterReorderAtThePublish(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	// In this test Shiro, the lower AniDB ID, aired after Zoku.
	m.al.Media[alShiro]["startDate"] = map[string]any{"year": 2022, "month": 1, "day": 5}
	// Published while no metadata source answers: in AniDB ID order.
	m.must(m.a.SetSettingText(m.ctx, SettingAniListEnabled, "false"))
	m.must(m.a.SetSettingText(m.ctx, SettingAniZipEnabled, "false"))
	m.acquire(shiro1, shiroSize+1, "")
	m.acquire(zoku1, shiroSize+2, "")
	m.publishAll()
	// Without relations each is a show of its own; a person joins them,
	// without a season number, so the show stays in release order.
	shows, err := m.a.PresentationShows(m.ctx, m.pres)
	m.must(err)
	zoku, err := m.a.Store.Q().GetAnimeByAID(m.ctx, nullAID(testfakes.AIDShiroZoku))
	m.must(err)
	v, err := m.a.PlaceSeason(m.ctx, m.pres, zoku.ID, PlaceInput{ShowID: &shows[0].ID})
	m.must(err)
	if v.SeasonOrder != library.SeasonOrderRelease || len(v.Seasons) != 2 {
		t.Fatalf("joined show: %+v", v)
	}
	m.publishAll()
	before, _ := m.tree()
	// The sources answer; the dates arrive with a refresh.
	m.must(m.a.SetSettingText(m.ctx, SettingAniListEnabled, "true"))
	m.must(m.a.SetSettingText(m.ctx, SettingAniZipEnabled, "true"))
	m.must(m.a.SetSettingText(m.ctx, SettingPublishAuto, "true"))
	m.refreshAll()
	after, files := m.tree()
	if len(after) != len(before) {
		t.Fatalf("links before %d, after the refresh %d", len(before), len(after))
	}
	for p, target := range before {
		if after[p] != target {
			t.Errorf("the metadata refresh moved a link: %s", p)
		}
	}
	// The sidecars describe the layout as stored: Shiro is still season 1.
	var nfo string
	for p, c := range files {
		if strings.HasSuffix(p, "/Season 01/season.nfo") {
			nfo = c
		}
	}
	if !strings.Contains(nfo, "<title>Castle of the Storehouse</title>") || !strings.Contains(nfo, "<premiered>2022-01-05</premiered>") || len(files) == 0 {
		t.Errorf("Season 01/season.nfo after the refresh:\n%s", nfo)
	}
	var queued int
	m.must(m.a.Store.ReadDB().QueryRowContext(m.ctx, `SELECT COUNT(*) FROM jobs WHERE kind = ? AND state = 'queued'`, KindPublish).Scan(&queued))
	if queued != 1 {
		t.Errorf("%d publish jobs queued after the refresh", queued)
	}
	out := m.publishAll()
	if len(out.Library.Reordered) != 1 || out.OpCounts[string(publish.OpMoveLink)] != 2 {
		t.Fatalf("publish: %+v %v", out.Library.Reordered, out.OpCounts)
	}
	links, _ := m.tree()
	found := false
	for p := range links {
		found = found || strings.Contains(p, "/Season 01/") && strings.Contains(p, "[AniDB Anime=800002]")
	}
	if !found {
		t.Errorf("Zoku is not season 1: %v", keys(links))
	}
}
