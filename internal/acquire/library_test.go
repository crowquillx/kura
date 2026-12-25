package acquire

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/store/storetest"
)

const (
	libAID   = 101
	otherAID = 102
	libNow   = "2026-11-01T12:00:00.000Z"
)

// libRig is a store whose asset rows are written with plain SQL, so that a
// test can store what the importer never would.
type libRig struct {
	t  *testing.T
	st *store.Store
	w  *sql.DB
	n  int64
}

func newLibRig(t *testing.T) *libRig {
	t.Helper()
	path := storetest.Path(t)
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// Hints that are not JSON at all need the column's CHECK out of the way.
	w, err := sql.Open("sqlite", "file:"+path+"?_pragma=ignore_check_constraints(1)&_pragma=busy_timeout(10000)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	r := &libRig{t: t, st: st, w: w}
	r.exec(`INSERT INTO storage_roots (id, name, kind, path, media_path, created_at) VALUES (1, 'lib', 'library', '/lib', '/lib', ?)`, libNow)
	for i, aid := range []int{libAID, otherAID} {
		r.exec(`INSERT INTO anime (id, anidb_aid, main_title, created_at, updated_at) VALUES (?, ?, 'x', ?, ?)`, i+1, aid, libNow, libNow)
		for n := 1; n <= 12; n++ {
			r.exec(`INSERT INTO episodes (id, anime_id, kind, number) VALUES (?, ?, 'R', ?)`, (i+1)*100+n, i+1, n)
		}
	}
	return r
}

func (r *libRig) exec(q string, args ...any) {
	r.t.Helper()
	if _, err := r.w.Exec(q, args...); err != nil {
		r.t.Fatalf("%s: %v", q, err)
	}
}

// libAsset is an asset with one identification. The zero values of state,
// status and hints mean available, auto and the column's default.
type libAsset struct {
	name, state, status, hints string
	superseded, manual         bool
	acquisition                int64
	episodes                   []int // rows of episodes: 1xx is libAID, 2xx otherAID
}

func (r *libRig) add(a libAsset) int64 {
	r.t.Helper()
	r.n++
	if a.name == "" {
		a.name = "[Judas] Show - 01 [WEB 480p].mkv"
	}
	if a.state == "" {
		a.state = "available"
	}
	if a.status == "" {
		a.status = "auto"
	}
	var missing, acq any
	if a.state == "missing" {
		missing = libNow
	}
	if a.acquisition != 0 {
		acq = a.acquisition
	}
	r.exec(`INSERT INTO media_assets (id, storage_root_id, rel_path, size, state, first_seen_at, last_seen_at, missing_since, release, info_hash, acquisition_id)
		VALUES (?, 1, ?, 1000, ?, ?, ?, ?, ?, ?, ?)`, r.n, fmt.Sprintf("d%d/%s", r.n, a.name), a.state, libNow, libNow, missing, parse.Parse(a.name).Compact(""),
		fmt.Sprintf("%040d", r.n), acq)
	if a.hints != "default" {
		r.exec(`UPDATE media_assets SET ident_hints = ? WHERE id = ?`, a.hints, r.n)
	}
	r.exec(`INSERT INTO identifications (id, asset_id, status, tier, confidence, manual, current, created_at) VALUES (?, ?, ?, 'matched', 0.9, ?, ?, ?)`,
		r.n, r.n, a.status, a.manual, !a.superseded, libNow)
	for _, ep := range a.episodes {
		r.exec(`INSERT INTO asset_episodes (asset_id, episode_id, identification_id) VALUES (?, ?, ?)`, r.n, ep, r.n)
	}
	return r.n
}

func (r *libRig) library(aid int, p quality.Profile, l seadex.Listing) Library {
	r.t.Helper()
	lib, err := (&Engine{Store: r.st}).library(context.Background(), aid, p, l)
	if err != nil {
		r.t.Fatal(err)
	}
	return lib
}

// scanRule judges the assets of an anime by the rule library had when it
// read the hints on their own: every asset of the whole library whose hints
// are not '{}' is read into a map, and an asset absent from it has "".
func (r *libRig) scanRule(aid int, p quality.Profile, listing seadex.Listing) (byAsset map[int64]quality.Existing, have map[domain.EpisodeRef]quality.Existing) {
	r.t.Helper()
	hintOf := map[int64]string{}
	rows, err := r.w.Query(`SELECT id, ident_hints FROM media_assets WHERE ident_hints <> '{}'`)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var hints string
		if err := rows.Scan(&id, &hints); err != nil {
			r.t.Fatal(err)
		}
		hintOf[id] = hints
	}
	if err := rows.Err(); err != nil {
		r.t.Fatal(err)
	}
	assets, err := r.st.R().ListEpisodeAssets(context.Background(), sql.NullInt64{Int64: int64(aid), Valid: true})
	if err != nil {
		r.t.Fatal(err)
	}
	byAsset, have = map[int64]quality.Existing{}, map[domain.EpisodeRef]quality.Existing{}
	for _, a := range assets {
		if a.State == importer.StateMissing {
			continue
		}
		attrs, mark := attrsOfAsset(a.Release, hintOf[a.AssetID])
		if mark == "" && listing.Listed() {
			mark = listing.Mark(a.InfoHash, []seadex.File{{Name: a.RelPath[strings.LastIndex(a.RelPath, "/")+1:], Length: a.Size}})
		}
		ex := quality.EvaluateExisting(p, a.AssetID, attrs, assetNames(a.RelPath), mark, listing.Listed(), a.Manual != 0)
		byAsset[a.AssetID] = ex
		ref := domain.EpisodeRef{AID: aid, Kind: domain.EpKind(a.Kind), Number: int(a.Number)}
		if cur, ok := have[ref]; !ok || (ex.Manual && !cur.Manual) || (ex.Manual == cur.Manual && ex.Score > cur.Score) {
			have[ref] = ex
		}
	}
	return byAsset, have
}

func hintsFor(t *testing.T, name, seaDex string) string {
	t.Helper()
	attrs, err := json.Marshal(release.FromParse(parse.Parse(name)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(importer.Hints{Attrs: attrs, SeaDex: seaDex, GrabFiles: 1})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// listedSomewhere is a SeaDex listing that holds none of the rig's files, so
// a mark can only come from an asset's hints.
func listedSomewhere() seadex.Listing {
	return seadex.Listing{AID: libAID, Entries: []seadex.Entry{{Found: true, Torrents: []seadex.Torrent{
		{InfoHash: strings.Repeat("f", 40), Group: "x", IsBest: true, Files: []seadex.File{{Name: "elsewhere.mkv", Length: 1}}}}}}}
}

// TestLibraryHints: the hints stored with an asset, and no other asset's,
// decide how it is judged, for every episode it holds.
func TestLibraryHints(t *testing.T) {
	r := newLibRig(t)
	good := hintsFor(t, "[Kulot] Show (01-12) [BD 1080p HEVC FLAC]", "best")
	plain := r.add(libAsset{hints: "default", episodes: []int{101}})
	hinted := r.add(libAsset{hints: good, episodes: []int{102, 103, 104}})
	unmarked := r.add(libAsset{hints: hintsFor(t, "[Kulot] Show (01-12) [BD 1080p HEVC FLAC]", ""), episodes: []int{107}})
	malformed := map[string]int64{}
	for _, h := range []string{"", "{", "null", "[]", `"x"`, "7", `{ }`, `{"attrs":5}`, `{"attrs":{"group":7}}`} {
		malformed[h] = r.add(libAsset{hints: h, episodes: []int{105}})
	}
	// Assets the anime's list leaves out, or that hold no episode: their
	// hints reach nothing.
	gone := []int64{
		r.add(libAsset{hints: good, state: "missing", episodes: []int{106}}),
		r.add(libAsset{hints: good, state: "retired", episodes: []int{106}}),
		r.add(libAsset{hints: good, status: "review", episodes: []int{106}}),
		r.add(libAsset{hints: good, status: "rejected", episodes: []int{106}}),
		r.add(libAsset{hints: good, superseded: true, episodes: []int{106}}),
		r.add(libAsset{hints: good}),
		r.add(libAsset{hints: good, episodes: []int{206}}),
	}
	r.exec(`INSERT INTO acquisitions (id, anidb_aid, ownership, state, protocol, title, broken_step, created_at, updated_at)
		VALUES (1, ?, 'managed', 'temporarily_unavailable', 'torrent', 'x', 'replace', ?, ?)`, libAID, libNow, libNow)
	gone = append(gone, r.add(libAsset{hints: good, acquisition: 1, episodes: []int{106}}))

	p := quality.Default()
	lib := r.library(libAID, p, listedSomewhere())
	low, high := lib.ByAsset[plain], lib.ByAsset[hinted]
	if low.Group != "Judas" || high.Group != "Kulot" || high.Score <= low.Score {
		t.Fatalf("without hints %+v, with hints %+v", low, high)
	}
	if got := lib.ByAsset[unmarked]; got.Group != "Kulot" || got.Score >= high.Score {
		t.Errorf("the SeaDex mark in the hints does not count: %d with it, %d without", high.Score, got.Score)
	}
	for n := 2; n <= 4; n++ {
		if got := lib.Have[domain.EpisodeRef{AID: libAID, Kind: domain.KindRegular, Number: n}]; !reflect.DeepEqual(got, high) {
			t.Errorf("episode %d: %+v, want %+v", n, got, high)
		}
	}
	for h, id := range malformed {
		want := low
		want.AssetID = id
		if got := lib.ByAsset[id]; !reflect.DeepEqual(got, want) {
			t.Errorf("hints %q: %+v, want the judgement of the name %+v", h, got, want)
		}
	}
	for _, id := range gone {
		if got, ok := lib.ByAsset[id]; ok {
			t.Errorf("asset %d is judged: %+v", id, got)
		}
	}
	if got, ok := lib.Have[domain.EpisodeRef{AID: libAID, Kind: domain.KindRegular, Number: 6}]; ok {
		t.Errorf("episode 6 is held by %+v", got)
	}
	if want := 3 + len(malformed); len(lib.ByAsset) != want {
		t.Errorf("%d assets, want %d", len(lib.ByAsset), want)
	}
}

// TestLibraryMatchesScanRule compares random libraries with the rule that
// read the hints of every asset.
func TestLibraryMatchesScanRule(t *testing.T) {
	names := []string{"[Judas] Show - 01 [WEB 480p].mkv", "[Kulot] Show - 02 [BD 1080p HEVC FLAC].mkv", "[SubsPlease] Show - 03 (1080p) [ABCD1234].mkv", "x.mkv"}
	hints := []string{"default", "default", "{}", "", "{", "null", "[]", `{"attrs":5}`, `{"attrs":null}`, `{"attrs":{"group":7},"seadex":"best"}`, `{"seadex":"alt"}`, `{"grab_files":3}`}
	for _, n := range names {
		for _, mark := range []string{"", "best", "alt"} {
			hints = append(hints, hintsFor(t, n, mark))
		}
	}
	states := []string{"available", "available", "available", "mount_unavailable", "missing", "retired"}
	statuses := []string{"auto", "auto", "auto", "confirmed", "review", "ignored"}
	for seed := int64(1); seed <= 8; seed++ {
		rnd := rand.New(rand.NewSource(seed))
		pick := func(from []string) string { return from[rnd.Intn(len(from))] }
		r := newLibRig(t)
		for range 80 {
			var eps []int
			first := 100*(1+rnd.Intn(2)) + 1 + rnd.Intn(10)
			for i := range rnd.Intn(4) {
				eps = append(eps, first+i)
			}
			for i, ep := range eps {
				if ep%100 > 12 {
					eps = eps[:i]
					break
				}
			}
			r.add(libAsset{name: pick(names), state: pick(states), status: pick(statuses), hints: pick(hints), superseded: rnd.Intn(8) == 0, manual: rnd.Intn(8) == 0, episodes: eps})
		}
		for _, aid := range []int{libAID, otherAID} {
			for _, l := range []seadex.Listing{{AID: aid}, listedSomewhere()} {
				got := r.library(aid, quality.Default(), l)
				byAsset, have := r.scanRule(aid, quality.Default(), l)
				if len(byAsset) == 0 {
					t.Fatalf("seed %d: nothing to compare", seed)
				}
				if !reflect.DeepEqual(got.ByAsset, byAsset) {
					t.Errorf("seed %d aid %d: assets\n%+v\nwant\n%+v", seed, aid, got.ByAsset, byAsset)
				}
				if !reflect.DeepEqual(got.Have, have) {
					t.Errorf("seed %d aid %d: episodes\n%+v\nwant\n%+v", seed, aid, got.Have, have)
				}
			}
		}
	}
}

// recorder keeps every query sent through it with its arguments.
type recorder struct {
	*sql.DB
	queries []string
	args    [][]any
}

func (r *recorder) note(q string, args []any) {
	r.queries, r.args = append(r.queries, q), append(r.args, args)
}

func (r *recorder) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	r.note(q, args)
	return r.DB.QueryContext(ctx, q, args...)
}

func (r *recorder) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	r.note(q, args)
	return r.DB.QueryRowContext(ctx, q, args...)
}

// TestLibraryScansNoAssets: what a monitor costs must not grow with the rest
// of the library. The only table read from end to end is storage_roots, and
// assets that belong to other anime add no query.
func TestLibraryScansNoAssets(t *testing.T) {
	ctx := context.Background()
	r := newLibRig(t)
	r.add(libAsset{hints: hintsFor(t, "[Kulot] Show - 01 [BD 1080p]", ""), episodes: []int{101}})
	run := func() *recorder {
		rec := &recorder{DB: r.st.ReadDB()}
		if _, err := readLibrary(ctx, db.New(rec), libAID, quality.Default(), seadex.Listing{AID: libAID}); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	rec := run()
	if len(rec.queries) == 0 {
		t.Fatal("no query was recorded")
	}
	for i, q := range rec.queries {
		rows, err := rec.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, rec.args[i]...)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(detail, "SCAN ") && detail != "SCAN storage_roots" {
				t.Errorf("%s in\n%s", detail, q)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	for range 30 {
		r.add(libAsset{hints: `{"seadex":"best"}`, episodes: []int{201}})
	}
	if more := run(); len(more.queries) != len(rec.queries) {
		t.Errorf("%d queries with a larger library, %d before", len(more.queries), len(rec.queries))
	}
}
