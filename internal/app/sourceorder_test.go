package app

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestSourceOrderSetting: the default, the forms the setting accepts, and
// what it refuses.
func TestSourceOrderSetting(t *testing.T) {
	r := newAniDBRig(t)
	if got := r.a.sourceOrder(r.ctx); !reflect.DeepEqual(got, []string{"anizip", "anilist", "anidb"}) {
		t.Fatalf("default order %v", got)
	}
	all, err := r.a.Settings(r.ctx)
	r.must(err)
	if !reflect.DeepEqual(all[SettingSourceOrder], DefaultSourceOrder) {
		t.Errorf("the settings list shows %v", all[SettingSourceOrder])
	}
	for _, c := range []struct {
		text string
		want []string
	}{
		{`["anidb","anizip","anilist"]`, []string{"anidb", "anizip", "anilist"}},
		{"anilist, AniZip", []string{"anilist", "anizip", "anidb"}}, // a source left out is read last
		{"ani.zip,anidb", []string{"anizip", "anidb", "anilist"}},
	} {
		r.must(r.a.SetSettingText(r.ctx, SettingSourceOrder, c.text))
		if got := r.a.sourceOrder(r.ctx); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: order %v, want %v", c.text, got, c.want)
		}
	}
	for _, bad := range []string{"tvdb", "anizip,anizip", `[]`, `""`} {
		if err := r.a.SetSettingText(r.ctx, SettingSourceOrder, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if !sourceAhead([]string{"anizip", "anilist", "anidb"}, MetaSourceAniZip, MetaSourceAniDB) || sourceAhead([]string{"anidb", "anizip"}, MetaSourceAniZip, MetaSourceAniDB) {
		t.Error("sourceAhead")
	}
}

// TestMetadataFollowsSourceOrder: with all three sources stored, the merged
// metadata follows the default order (ani.zip, AniList, AniDB) and a custom
// one, per field, and AniDB fills what the others leave empty.
func TestMetadataFollowsSourceOrder(t *testing.T) {
	m := newMetaRig(t, library.ModeAniDB)
	m.must(m.a.SetSettingText(m.ctx, SettingSourceOrder, `["anizip","anilist","anidb"]`)) // the default; the rig pins another
	m.configure(nil)
	m.acquire(shiro1, shiroSize, "")
	m.refreshAll()
	// AniDB's own metadata of the same anime, through the HTTP fake.
	m.http.Set(shiroDoc())
	if _, err := m.a.RefreshAnimeMetadata(m.ctx, testfakes.AIDShiro, false); err != nil {
		t.Fatal(err)
	}
	meta := func() *library.Meta {
		t.Helper()
		all, err := m.a.MergedMeta(m.ctx)
		m.must(err)
		if all[testfakes.AIDShiro] == nil {
			t.Fatal("no merged metadata")
		}
		return all[testfakes.AIDShiro]
	}
	ep := func(x *library.Meta, n int) library.EpisodeMeta {
		return x.Episodes[library.EpisodeKey{Kind: "R", Number: n}]
	}

	def := meta()
	if def.Title != "Zip Shiro" || def.Sources["title"] != SourceAniZip {
		t.Errorf("default order, title %q from %q", def.Title, def.Sources["title"])
	}
	// ani.zip states no plot and no status: AniList, next in the order, does.
	if def.Sources["plot"] != SourceAniList || def.Sources["status"] != SourceAniList || def.Plot == "" {
		t.Errorf("default order, plot from %q, status from %q", def.Sources["plot"], def.Sources["status"])
	}
	if def.Sources["poster"] != SourceAniZip || def.Sources["banner"] != SourceAniList {
		t.Errorf("default order, images from %v", def.Sources)
	}
	if e := ep(def, 1); e.Title != "The Gate" || e.Sources["title"] != SourceAniZip || e.Sources["air_date"] != SourceAniZip {
		t.Errorf("default order, episode 1: %+v", e)
	}
	if len(def.Tags) == 0 {
		t.Error("AniDB's tags are missing: AniDB is the only source of them")
	}
	// Whatever AniDB alone has for an episode still arrives.
	anidbOnly := false
	for _, e := range def.Episodes {
		for _, src := range e.Sources {
			anidbOnly = anidbOnly || src == SourceAniDB
		}
	}
	if !anidbOnly {
		t.Error("no episode field came from AniDB, although ani.zip leaves gaps (runtime of the special, summaries)")
	}

	m.must(m.a.SetSettingText(m.ctx, SettingSourceOrder, "anidb,anilist,anizip"))
	old := meta()
	if old.Sources["title"] != SourceAniDB || old.Title == "Zip Shiro" || old.Sources["plot"] != SourceAniDB {
		t.Errorf("AniDB first: title %q from %q, plot from %q", old.Title, old.Sources["title"], old.Sources["plot"])
	}
	if e := ep(old, 1); e.Sources["title"] != SourceAniDB {
		t.Errorf("AniDB first, episode 1: %+v", e)
	}

	m.must(m.a.SetSettingText(m.ctx, SettingSourceOrder, "anilist,anizip,anidb"))
	if x := meta(); x.Title != "Castle of the Storehouse" || x.Sources["title"] != SourceAniList || x.Sources["poster"] != SourceAniList {
		t.Errorf("AniList first: title %q from %q, poster from %q", x.Title, x.Sources["title"], x.Sources["poster"])
	}
	st, err := m.a.MetadataStatus(m.ctx)
	m.must(err)
	if !reflect.DeepEqual(st.SourceOrder, []string{"anilist", "anizip", "anidb"}) {
		t.Errorf("status order %v", st.SourceOrder)
	}
}

// TestBackfillTakesAniZipGapsFirst: while ani.zip is read ahead of AniDB,
// the AniDB metadata backfill takes the anime ani.zip does not cover first
// and the covered ones last; with AniDB ahead the order is the old one. A
// refresh of one named anime still asks AniDB.
func TestBackfillTakesAniZipGapsFirst(t *testing.T) {
	m := newMetaRig(t, library.ModeAniDB)
	m.must(m.a.SetSettingText(m.ctx, SettingSourceOrder, "anizip,anilist,anidb"))
	m.configure(nil)
	// ani.zip knows Shiro (titles for every aired episode) and not Nagai.
	delete(m.az.Replies, testfakes.AIDNagai)
	m.acquire(shiro1, shiroSize, "")
	m.acquire(nagai1, shiroSize+1, "")
	m.refreshAll()
	cands := func() ([]int, []bool) {
		c, err := m.a.metadataCandidates(m.ctx, m.a.anidbClients(m.ctx))
		m.must(err)
		var aids []int
		var covered []bool
		for _, x := range c {
			aids, covered = append(aids, x.AID), append(covered, x.Covered)
		}
		return aids, covered
	}
	aids, covered := cands()
	if !reflect.DeepEqual(aids, []int{testfakes.AIDNagai, testfakes.AIDShiro}) || !reflect.DeepEqual(covered, []bool{false, true}) {
		t.Fatalf("ani.zip first: %v covered %v", aids, covered)
	}
	st, err := m.a.AniDBStatus(m.ctx)
	m.must(err)
	if st.Metadata.Due != 2 || st.Metadata.DueCovered != 1 {
		t.Errorf("status %+v", st.Metadata)
	}
	m.must(m.a.SetSettingText(m.ctx, SettingSourceOrder, "anidb,anizip,anilist"))
	if aids, covered := cands(); !reflect.DeepEqual(aids, []int{testfakes.AIDShiro, testfakes.AIDNagai}) || covered[0] || covered[1] {
		t.Fatalf("AniDB first: %v covered %v", aids, covered)
	}
	m.must(m.a.SetSettingText(m.ctx, SettingSourceOrder, "anizip,anilist,anidb"))
	// With ani.zip switched off nothing counts as covered.
	m.must(m.a.SetSettingText(m.ctx, SettingAniZipEnabled, "false"))
	if aids, _ := cands(); !reflect.DeepEqual(aids, []int{testfakes.AIDShiro, testfakes.AIDNagai}) {
		t.Fatalf("ani.zip off: %v", aids)
	}
	m.must(m.a.SetSettingText(m.ctx, SettingAniZipEnabled, "true"))
	// The backfill job follows that order.
	for _, aid := range []int{testfakes.AIDShiro, testfakes.AIDNagai} {
		doc := shiroDoc()
		doc.AID, doc.Related = aid, nil
		m.http.Set(doc)
	}
	m.must(m.a.SetAniDBSettings(m.ctx, func() AniDBSettings {
		cfg, err := m.a.AniDBSettings(m.ctx)
		m.must(err)
		cfg.HTTPDailyBudget = 1
		return cfg
	}(), false))
	_, _, err = m.a.enqueue(m.ctx, KindAniDBMetadata, KindAniDBMetadata, anidbMetadataPayload{}, schedOptions(m.a.anidbSchedules(m.ctx)[0]))
	m.must(err)
	var job AniDBMetadataJobResult
	m.must(json.Unmarshal(m.run(KindAniDBMetadata), &job))
	if len(job.Refreshed) != 1 || job.Refreshed[0].AID != testfakes.AIDNagai || job.Stopped != "daily_budget_used" {
		t.Fatalf("the one request of the day went to %+v", job)
	}
	// A person's refresh of the covered anime is not held back by the order.
	m.clock.Advance(25 * time.Hour)
	if res, err := m.a.RefreshAnimeMetadata(m.ctx, testfakes.AIDShiro, false); err != nil || res.FromCache {
		t.Fatalf("manual refresh of a covered anime: %+v, %v", res, err)
	}
}

func TestAniZipCovers(t *testing.T) {
	today := "2026-12-01"
	parse := func(body string) bool {
		t.Helper()
		z, err := parseZip(body)
		if err != nil {
			t.Fatal(err)
		}
		return anizipCovers(z, today)
	}
	ep := func(label, title, air string) testfakes.AniZipEpisode {
		return testfakes.AniZipEpisode{Label: label, Title: title, AirDate: air}
	}
	if !parse(testfakes.AniZipReply(1, 0, "T", nil, ep("1", "One", "2020-01-01"), ep("2", "Two", ""))) {
		t.Error("a full episode list is not covered")
	}
	if parse(testfakes.AniZipReply(1, 0, "T", nil, ep("S1", "Special", "2020-01-01"))) {
		t.Error("a reply without a regular episode counts as covered")
	}
	if parse(`{"titles":{"en":"T"},"episodes":{"1":{"title":{"en":null},"airDate":"2020-01-01"}}}`) {
		t.Error("an aired episode without a title counts as covered")
	}
	if !parse(`{"titles":{"en":"T"},"episodes":{"1":{"title":{"en":"One"},"airDate":"2020-01-01"},"2":{"title":{},"airDate":"2027-01-01"}}}`) {
		t.Error("an episode that has not aired needs no title")
	}
	if parse(`{"titles":{},"episodes":{"1":{"title":{"en":"One"}}}}`) || anizipCovers(nil, today) {
		t.Error("no show title, or no reply, counts as covered")
	}
}

func parseZip(body string) (*anizip.Mapping, error) { return anizip.Parse([]byte(body)) }
