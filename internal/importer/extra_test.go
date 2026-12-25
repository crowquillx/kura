package importer

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/store/db"
)

// TestScopedRerun: a scope selects assets by ID or by release folder, and a
// re-identification touches nothing outside it.
func TestScopedRerun(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	first := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	local := v.asset("-Local.mkv")
	// Something that changes every automatic result: a threshold no claim
	// reaches.
	v.must(v.st.SetSetting(v.ctx, SettingAutoThreshold, 0.99))

	st, err := v.e.ReidentifyScope(v.ctx, Scope{AssetIDs: []int64{first.ID}})
	v.must(err)
	if st.Considered != 1 || st.Created != 1 || st.ByStatus["review"] != 1 {
		t.Fatalf("scope by asset: %+v", st)
	}
	if a := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"); a.Ident.Status != "review" || a.Ident.Reason != "below_threshold" {
		t.Errorf("the selected asset: %+v", a.Ident)
	}
	if a := v.asset("-Local.mkv"); a.Ident.ID != local.Ident.ID {
		t.Errorf("an asset outside the scope was identified again: %+v", a.Ident)
	}
	// The three files of the release folder; the local file is in none.
	st, err = v.e.ReidentifyScope(v.ctx, Scope{ReleaseFolder: "Naruto.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE"})
	v.must(err)
	if st.Considered != 3 || st.Unchanged != 2 || st.Created != 1 {
		t.Fatalf("scope by release folder: %+v", st)
	}
	if st, err = v.e.ReidentifyScope(v.ctx, Scope{ReleaseFolder: "no such folder"}); err != nil || st.Considered != 0 {
		t.Errorf("an unknown folder selects nothing: %+v %v", st, err)
	}
	if a := v.asset("-Local.mkv"); a.Ident.ID != local.Ident.ID {
		t.Errorf("the local file was identified again by a folder scope: %+v", a.Ident)
	}
	// The whole library: the local file follows.
	if st, err = v.e.Reidentify(v.ctx); err != nil || st.Considered != 4 || st.Created != 1 {
		t.Fatalf("full rerun: %+v %v", st, err)
	}
}

// TestStaleSessionNeverReplacesAManualDecision: a run that loaded its view
// of the identifications before a person decided must not overwrite that
// decision when it gets to the asset.
func TestStaleSessionNeverReplacesAManualDecision(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	a := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	// The run starts: it believes the asset has an automatic claim.
	stale, err := v.e.newSession(v.ctx)
	v.must(err)
	v.must(stale.loadAll(v.ctx))
	stale.opt.AutoThreshold = 0.99 // its result will differ from the stored one
	// Meanwhile a person decides.
	v.must(v.e.Confirm(v.ctx, a.ID, []domain.EpisodeRef{{AID: 239, Kind: domain.KindRegular, Number: 2}}, "it is episode 2"))
	manual := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	// The run reaches the asset.
	srcs, _ := v.st.Q().ListAssetSourcesOfAsset(v.ctx, a.ID)
	v.must(v.st.Tx(v.ctx, func(q *db.Queries) error {
		return stale.decide(v.ctx, q, assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath, size: a.Size, state: a.State}, []string{srcs[0].LinkPath})
	}))
	after := v.asset("Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	if after.Ident.ID != manual.Ident.ID || after.Ident.Manual != 1 || after.Ident.Status != "confirmed" || strings.Join(after.Eps, ",") != "2" {
		t.Fatalf("the manual decision was replaced: %+v eps %v", after.Ident, after.Eps)
	}
	if stale.stats.ManualKept != 1 || stale.stats.Created != 0 {
		t.Errorf("stats: %+v", stale.stats)
	}
}

// TestProvisionalAnime: a show the datasets do not know is queued as
// unknown_anime, confirmed as a provisional anime, and later bound to an
// AniDB anime without its episode rows changing identity.
func TestProvisionalAnime(t *testing.T) {
	v := newEnv(t)
	const folder = mountRoot + "/__all__/[Grp] Brand New Show [1080p]"
	v.link("unsorted/[Grp] Brand New Show - 03 [1080p].mkv", folder+"/[Grp] Brand New Show - 03 [1080p].mkv", 300<<20)
	v.link("unsorted/[Grp] Brand New Show - 04 [1080p].mkv", folder+"/[Grp] Brand New Show - 04 [1080p].mkv", 300<<20)
	rep := v.run()
	if rep.Identify.ByStatus["review"] != 2 {
		t.Fatalf("identify: %+v", rep.Identify)
	}
	three := v.asset("Brand New Show - 03 [1080p].mkv")
	if three.Ident.Reason != "unknown_anime" || !strings.Contains(three.Ident.Summary, `"Brand New Show"`) {
		t.Fatalf("a title the datasets do not carry: %+v", three.Ident)
	}

	spec := Provisional{Title: "Brand New Show", Type: "ONA", EpisodeCount: 12}
	for name, bad := range map[string]func() (int64, error){
		"no title": func() (int64, error) {
			return v.e.ConfirmProvisional(v.ctx, three.ID, Provisional{Type: "TV"}, []ProvisionalEpisode{{"R", 3}}, "")
		},
		"unknown type": func() (int64, error) {
			return v.e.ConfirmProvisional(v.ctx, three.ID, Provisional{Title: "X", Type: "Series"}, []ProvisionalEpisode{{"R", 3}}, "")
		},
		"no episode": func() (int64, error) { return v.e.ConfirmProvisional(v.ctx, three.ID, spec, nil, "") },
		"above the count": func() (int64, error) {
			return v.e.ConfirmProvisional(v.ctx, three.ID, spec, []ProvisionalEpisode{{"R", 13}}, "")
		},
		"listed twice": func() (int64, error) {
			return v.e.ConfirmProvisional(v.ctx, three.ID, spec, []ProvisionalEpisode{{"R", 3}, {"R", 3}}, "")
		},
	} {
		if _, err := bad(); !errors.Is(err, ErrBadProvisional) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := v.e.ConfirmProvisional(v.ctx, 9999, spec, []ProvisionalEpisode{{"R", 3}}, ""); !errors.Is(err, ErrNoAsset) {
		t.Errorf("unknown asset: %v", err)
	}
	if anime, _ := v.st.Q().ListAnime(v.ctx); len(anime) != 0 {
		t.Fatalf("a refused request created an anime: %+v", anime)
	}

	animeID, err := v.e.ConfirmProvisional(v.ctx, three.ID, spec, []ProvisionalEpisode{{"R", 3}}, "newer than the datasets")
	v.must(err)
	// The second file names the same show in other letters: one anime row.
	four := v.asset("Brand New Show - 04 [1080p].mkv")
	again, err := v.e.ConfirmProvisional(v.ctx, four.ID, Provisional{Title: "brand new SHOW", Type: "ONA"}, []ProvisionalEpisode{{"R", 4}}, "")
	v.must(err)
	if again != animeID {
		t.Fatalf("the same title made a second anime: %d and %d", animeID, again)
	}
	row, err := v.st.Q().GetAnime(v.ctx, animeID)
	v.must(err)
	if row.AnidbAid.Valid || row.Provisional != 1 || row.MainTitle != "Brand New Show" || row.Type != "ONA" || row.EpisodeCount.Int64 != 12 || row.FolderName.Valid {
		t.Fatalf("provisional anime row: %+v", row)
	}
	eps, _ := v.st.Q().ListEpisodesOfAnime(v.ctx, animeID)
	if len(eps) != 2 || eps[0].Number != 3 || eps[1].Number != 4 || eps[0].AnidbEid.Valid {
		t.Fatalf("episodes of the provisional anime: %+v", eps)
	}
	epIDs := []int64{eps[0].ID, eps[1].ID}
	// A count stated later replaces the stored one.
	_, err = v.e.ConfirmProvisional(v.ctx, four.ID, Provisional{Title: "Brand New Show", Type: "ONA", EpisodeCount: 13}, []ProvisionalEpisode{{"R", 4}}, "")
	v.must(err)
	if row, err = v.st.Q().GetAnime(v.ctx, animeID); err != nil || row.EpisodeCount.Int64 != 13 {
		t.Fatalf("episode count after 13 was stated: %+v %v", row.EpisodeCount, err)
	}
	confirmed := v.asset("Brand New Show - 03 [1080p].mkv")
	if confirmed.Ident.Status != "confirmed" || confirmed.Ident.Manual != 1 || !strings.Contains(confirmed.Ident.Summary, "provisional anime") || len(confirmed.Eps) != 1 {
		t.Fatalf("confirmed as provisional: %+v eps %v", confirmed.Ident, confirmed.Eps)
	}
	// A later scan and a rerun leave the manual decision alone.
	if rep := v.run(); rep.Changed() {
		t.Errorf("a scan changed something after the confirm: %+v", rep)
	}
	if st, err := v.e.Reidentify(v.ctx); err != nil || st.ManualKept != 2 || st.Created != 0 {
		t.Errorf("rerun: %+v %v", st, err)
	}

	// Promotion.
	if err := v.e.PromoteAnime(v.ctx, animeID, 123456789); !errors.Is(err, ErrUnknownAID) {
		t.Errorf("an AniDB ID the datasets do not know: %v", err)
	}
	if err := v.e.PromoteAnime(v.ctx, 9999, 11827); !errors.Is(err, ErrNoAnime) {
		t.Errorf("unknown anime row: %v", err)
	}
	// aid 900011 has 10 regular episodes... both of ours fit, so use an
	// anime with fewer: aid 422 has three.
	if err := v.e.PromoteAnime(v.ctx, animeID, 422); !errors.Is(err, ErrEpisodeRange) {
		t.Errorf("episode 4 does not exist in a three-episode anime: %v", err)
	}
	if row, _ := v.st.Q().GetAnime(v.ctx, animeID); row.AnidbAid.Valid || row.Provisional != 1 {
		t.Fatalf("a refused promotion changed the anime: %+v", row)
	}
	// A published link of the provisional anime, as the publisher records it.
	pres, err := v.st.Q().InsertPresentation(v.ctx, db.InsertPresentationParams{Name: "anidb", RootPath: "/published", Mode: "anidb", NamingOptions: "{}", CreatedAt: v.st.Now()})
	v.must(err)
	v.must(v.st.Q().UpsertPublishedLink(v.ctx, db.UpsertPublishedLinkParams{PresentationID: pres, RelPath: "Brand New Show/Season 01/Brand New Show - S01E03.mkv",
		Key: domain.EpisodeKeyPrefix(0, animeID) + "3", Target: "/media/remote/x.mkv"}))
	v.must(v.st.Q().UpsertPublishedLink(v.ctx, db.UpsertPublishedLinkParams{PresentationID: pres, RelPath: "Other/Season 01/Other - S01E03.mkv",
		Key: "ep:p999:3", Target: "/media/remote/y.mkv"}))

	v.must(v.e.PromoteAnime(v.ctx, animeID, 11827))
	row, _ = v.st.Q().GetAnime(v.ctx, animeID)
	if row.AnidbAid.Int64 != 11827 || row.Provisional != 0 || row.MainTitle != "Koyomimonogatari" || row.Type != "ONA" {
		t.Fatalf("promoted anime row: %+v", row)
	}
	eps, _ = v.st.Q().ListEpisodesOfAnime(v.ctx, animeID)
	if len(eps) != 2 || eps[0].ID != epIDs[0] || eps[1].ID != epIDs[1] || eps[0].AnidbEid.Int64 != 174713 || eps[1].AnidbEid.Int64 != 174840 {
		t.Fatalf("episodes after the promotion keep their rows and gain their AniDB IDs: %+v", eps)
	}
	links, _ := v.st.Q().ListPublishedLinks(v.ctx, pres)
	keys := map[string]string{}
	for _, l := range links {
		keys[l.RelPath] = l.Key
	}
	if keys["Brand New Show/Season 01/Brand New Show - S01E03.mkv"] != "ep:11827:3" || keys["Other/Season 01/Other - S01E03.mkv"] != "ep:p999:3" {
		t.Errorf("published link keys after the promotion: %v", keys)
	}
	promoted := v.asset("Brand New Show - 03 [1080p].mkv")
	if promoted.Ident.ID != confirmed.Ident.ID || strings.Join(promoted.Eps, ",") != "3" {
		t.Errorf("the identification must not change: %+v eps %v", promoted.Ident, promoted.Eps)
	}
	titles, _ := v.st.Dump(v.ctx, "anime_titles")
	if !strings.Contains(titles, "provisional|Brand New Show") || !strings.Contains(titles, "main|Koyomimonogatari") {
		t.Errorf("titles after the promotion:\n%s", titles)
	}
	if err := v.e.PromoteAnime(v.ctx, animeID, 11827); !errors.Is(err, ErrNotProvisional) {
		t.Errorf("promoting twice: %v", err)
	}
	// Another provisional anime cannot take an AniDB ID that is in use.
	v.link("unsorted/[Grp] Second Thing - 01 [1080p].mkv", mountRoot+"/__all__/[Grp] Second Thing [1080p]/[Grp] Second Thing - 01 [1080p].mkv", 300<<20)
	v.run()
	second, err := v.e.ConfirmProvisional(v.ctx, v.asset("Second Thing - 01 [1080p].mkv").ID, Provisional{Title: "Second Thing", Type: "TV"}, []ProvisionalEpisode{{"R", 1}}, "")
	v.must(err)
	if err := v.e.PromoteAnime(v.ctx, second, 11827); !errors.Is(err, ErrAIDInUse) {
		t.Errorf("an AniDB ID in use: %v", err)
	}
	// A scan after the promotion finds the anime by its AniDB ID and does
	// not create a second row for it.
	if _, err := v.st.Q().GetAnimeByAID(v.ctx, sql.NullInt64{Int64: 11827, Valid: true}); err != nil {
		t.Fatal(err)
	}
	if ev, _ := v.st.Dump(v.ctx, "events"); strings.Count(ev, "anime.provisional_created") != 2 || strings.Count(ev, "anime.promoted") != 1 {
		t.Error("events: want two provisional_created and one promoted")
	}
}
