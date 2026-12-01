package app

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// tieRow records an asset whose current identification is a review with
// reason ambiguous_anime between the given anime, as the importer writes it.
func tieRow(m *metaRig, rel string, aids ...int) int64 {
	m.t.Helper()
	q := m.a.Store.Q()
	root, err := q.GetStorageRootByName(m.ctx, "debrid")
	m.must(err)
	now := m.a.Store.Now()
	asset, err := q.InsertAsset(m.ctx, db.InsertAssetParams{StorageRootID: root.ID, RelPath: rel, Size: 1 << 30, State: importer.StateAvailable,
		FirstSeenAt: now, LastSeenAt: now, Release: "{}"})
	m.must(err)
	id, err := q.InsertIdentification(m.ctx, db.InsertIdentificationParams{Origins: "[]", AssetID: asset, Status: identify.StatusReview, Tier: "weak", Reason: identify.ReasonAmbiguousAnime,
		Summary: "candidates span anime", ResultHash: "x", CreatedAt: now})
	m.must(err)
	var readings []map[string]any
	for _, aid := range aids {
		readings = append(readings, map[string]any{"via": "provider_season_episode", "refs": []map[string]any{{"aid": aid, "kind": "R", "number": 1}}})
	}
	cands, _ := json.Marshal(readings)
	m.must(q.InsertEvidence(m.ctx, db.InsertEvidenceParams{IdentificationID: id, Kind: identify.KindLibraryNumbering, Provenance: "link:x", Verdict: "neutral",
		Detail: "{}", Candidates: string(cands)}))
	return asset
}

// TestTitleIndexUsesEveryStoredTitle: after a metadata refresh the identify
// title index knows the English, romanised and native titles and the
// synonyms AniList and ani.zip supplied, and the year, for every anime
// Kura holds metadata for.
func TestTitleIndexUsesEveryStoredTitle(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	_, titles, err := m.a.Data(m.ctx)
	m.must(err)
	if got := titles.Lookup("Castle of the Storehouse"); len(got.AIDs) != 0 {
		t.Fatalf("the English title is known before any metadata was fetched: %+v", got)
	}
	m.al.Media[alShiro]["synonyms"] = []string{"Storehouse Castle", "KnS"}
	for _, aid := range []int{testfakes.AIDShiro, testfakes.AIDShiroZoku} {
		_, _, err := m.a.EnqueueMetadata(m.ctx, aid, false)
		m.must(err)
		m.run(KindMetadataRefresh)
	}
	_, titles, err = m.a.Data(m.ctx)
	m.must(err)
	for title, want := range map[string][]int{
		// AniList, English; the sequel's title matches too once its season
		// wording is removed, as with dataset titles.
		"Castle of the Storehouse":         {testfakes.AIDShiro, testfakes.AIDShiroZoku},
		"Kura no Shiro":                    {testfakes.AIDShiro},     // dataset and AniList, romanised
		"Castle of the Storehouse: Part 2": {testfakes.AIDShiroZoku}, // AniList, English, of the other anime
		"Zip Shiro":                        {testfakes.AIDShiro},     // ani.zip
		"Storehouse Castle":                {testfakes.AIDShiro},     // AniList synonym
		"KnS":                              nil,                      // a synonym too short to name an anime
	} {
		if got := titles.Lookup(title).AIDs; !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
			t.Errorf("Lookup(%q) = %v, want %v", title, got, want)
		}
	}
	if y := titles.Year(testfakes.AIDShiro); y != 2020 {
		t.Errorf("year of Shiro: %d", y)
	}
	if n := len(titles.ExtraTitles(testfakes.AIDShiro)); n < 3 {
		t.Errorf("extra titles of Shiro: %v", titles.ExtraTitles(testfakes.AIDShiro))
	}
	if n := len(titles.ExtraTitles(testfakes.AIDNagai)); n != 0 {
		t.Errorf("an anime without metadata has extra titles: %v", titles.ExtraTitles(testfakes.AIDNagai))
	}
}

// TestMetadataForTieCandidates: the candidates of a tie between anime are
// sent through the ordinary metadata_refresh job once, their titles reach
// the title index, and the file of the tie is queued for re-identification.
func TestMetadataForTieCandidates(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	asset := tieRow(m, "__all__/Castle.of.the.Storehouse.2020.1080p-Grp/Castle.of.the.Storehouse.2020.1080p-Grp.mkv", testfakes.AIDShiro, testfakes.AIDShiroZoku)
	aids, assets, err := m.a.TieCandidates(m.ctx)
	m.must(err)
	if !reflect.DeepEqual(aids, []int{testfakes.AIDShiro, testfakes.AIDShiroZoku}) || !reflect.DeepEqual(assets, []int64{asset}) {
		t.Fatalf("tie candidates: %v %v", aids, assets)
	}
	before := m.al.Requests()
	m.a.metadataForTies(m.ctx)
	// Asking twice queues one job.
	m.a.metadataForTies(m.ctx)
	var res MetadataJobResult
	m.must(json.Unmarshal(m.run(KindMetadataRefresh), &res))
	if len(res.Refreshed) != 2 || m.al.Requests() == before {
		t.Fatalf("tie refresh: %+v", res)
	}
	_, titles, err := m.a.Data(m.ctx)
	m.must(err)
	if got := titles.Lookup("Zip Shiro").AIDs; !reflect.DeepEqual(got, []int{testfakes.AIDShiro}) {
		t.Errorf("the title index was not rebuilt: %v", got)
	}
	// The file of the tie is identified again.
	rows, err := m.a.Store.ReadDB().QueryContext(m.ctx, `SELECT payload FROM jobs WHERE kind = ? AND state = 'queued'`, KindIdentifyRerun)
	m.must(err)
	var payloads []string
	for rows.Next() {
		var p string
		m.must(rows.Scan(&p))
		payloads = append(payloads, p)
	}
	rows.Close()
	var sc importer.Scope
	if len(payloads) != 1 || json.Unmarshal([]byte(payloads[0]), &sc) != nil || !reflect.DeepEqual(sc.AssetIDs, []int64{asset}) {
		t.Fatalf("re-identification jobs: %v", payloads)
	}
	// Answered once: not asked again for the tie's sake.
	if aids, _, _ := m.a.TieCandidates(m.ctx); len(aids) != 0 {
		t.Errorf("candidates asked again: %v", aids)
	}
	asked := m.al.Requests()
	m.a.metadataForTies(m.ctx)
	var n int
	m.must(m.a.Store.ReadDB().QueryRowContext(m.ctx, `SELECT COUNT(*) FROM jobs WHERE kind = ? AND state = 'queued'`, KindMetadataRefresh).Scan(&n))
	if n != 0 || m.al.Requests() != asked {
		t.Errorf("a second tie refresh was queued (%d jobs)", n)
	}
}

// TestTieCandidatesAfterAFailure: a source that fails leaves a state row,
// so the candidates are not asked again until the failure is due.
func TestTieCandidatesAfterAFailure(t *testing.T) {
	m := newMetaRig(t, library.ModeFranchise)
	tieRow(m, "__all__/x/x.mkv", testfakes.AIDShiro)
	m.al.Broken = true
	delete(m.az.Replies, testfakes.AIDShiro)
	m.az.Broken = true
	m.a.metadataForTies(m.ctx)
	m.run(KindMetadataRefresh)
	if aids, _, _ := m.a.TieCandidates(m.ctx); len(aids) != 0 {
		t.Fatalf("asked again right after a failure: %v", aids)
	}
	m.clock.Advance(8 * 24 * time.Hour)
	if aids, _, _ := m.a.TieCandidates(m.ctx); len(aids) != 1 {
		t.Fatalf("not asked again once the failure is due: %v", aids)
	}
}
