package importer

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"path"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// bounded puts a deadline on a test that opens a session inside a write
// transaction: one that asked for the writer connection there would wait for
// ever.
func bounded(v *env) {
	ctx, cancel := context.WithTimeout(v.ctx, time.Minute)
	v.t.Cleanup(cancel)
	v.ctx = ctx
}

// folderNames are release folders whose names are close to each other or
// mean something to SQL, GLOB or a byte-wise comparison.
var folderNames = []string{"A", "A B", "A0", "A.", "A-", "A!", "A/B", "A/B/C", "A%", "A_", "A*", "a", "%", "_", "AB",
	"é", "e\u0301", "日本語", "日本", "A\x01", "A\U0010ffff", "A\xff", "[Grp] X [1080p]", "'; --", "__all__", "__all__/A", "__all__/A B", "__all__x/A"}

// mixedLibrary fills the store with assets in those folders on two mounts
// and a library root, with links, identifications, findings and episodes in
// every state, and returns the assets.
func mixedLibrary(v *env, rng *rand.Rand) []assetRow {
	v.t.Helper()
	other, err := v.st.Q().InsertStorageRoot(v.ctx, db.InsertStorageRootParams{Name: "other", Kind: "mount", Path: "/mnt/other", MediaPath: "/mnt/other", CreatedAt: v.st.Now()})
	v.must(err)
	roots, err := v.st.Q().ListStorageRoots(v.ctx)
	v.must(err)
	var out []assetRow
	v.must(v.st.Tx(v.ctx, func(q *db.Queries) error {
		now := v.st.Now()
		for aid := 1; aid <= 12; aid++ {
			anime, err := q.InsertAnime(v.ctx, db.InsertAnimeParams{AnidbAid: sql.NullInt64{Int64: int64(aid), Valid: true}, MainTitle: "x", CreatedAt: now, UpdatedAt: now})
			if err != nil {
				return err
			}
			for _, kind := range []string{"R", "S"} {
				for n := range 4 {
					if rng.IntN(2) == 0 {
						continue
					}
					if _, err := q.InsertEpisode(v.ctx, db.InsertEpisodeParams{AnimeID: anime, Kind: kind, Number: int64(n + 1)}); err != nil {
						return err
					}
				}
			}
		}
		for i := range 400 {
			root := roots[rng.IntN(len(roots))]
			if rng.IntN(4) == 0 {
				root.ID, root.Kind = other, "mount"
			}
			rel := fmt.Sprintf("%s/%03d.mkv", folderNames[rng.IntN(len(folderNames))], i)
			if rng.IntN(30) == 0 {
				rel = path.Base(rel)
			}
			state := []string{StateAvailable, StateAvailable, StateMissing, StateMountUnavailable, StateRetired}[rng.IntN(5)]
			p := db.InsertAssetParams{StorageRootID: root.ID, RelPath: rel, Size: int64(i), State: state, FirstSeenAt: now, LastSeenAt: now, Release: "{}"}
			if state == StateMissing {
				p.MissingSince = store.NullString(now)
			}
			id, err := q.InsertAsset(v.ctx, p)
			if err != nil {
				return err
			}
			out = append(out, assetRow{id: id, rootID: root.ID, rel: rel, size: int64(i), state: state})
		}
		// The links come in another order than the assets.
		for i := range 700 {
			a := out[rng.IntN(len(out))]
			link := fmt.Sprintf("show/%d.mkv", i)
			src, err := q.InsertAssetSource(v.ctx, db.InsertAssetSourceParams{AssetID: a.id, StorageRootID: roots[0].ID, LinkPath: link, Parsed: "{}", FirstSeenAt: now, LastSeenAt: now})
			if err != nil {
				return err
			}
			if rng.IntN(4) == 0 {
				if err := q.UpdateAssetSource(v.ctx, db.UpdateAssetSourceParams{AssetID: a.id, Parsed: "{}", Present: 0, LastSeenAt: now, ID: src}); err != nil {
					return err
				}
			}
			if rng.IntN(3) == 0 {
				f, err := q.InsertSourceFinding(v.ctx, db.InsertSourceFindingParams{AssetSourceID: src, AssetID: a.id, Kind: "wrong_link", Claimed: "[]", Actual: "[]", DetectedAt: now})
				if err != nil {
					return err
				}
				if rng.IntN(2) == 0 {
					if err := q.ResolveSourceFinding(v.ctx, db.ResolveSourceFindingParams{ResolvedAt: store.NullString(now), ID: f}); err != nil {
						return err
					}
				}
			}
		}
		for _, a := range out {
			for range rng.IntN(3) { // 0: never identified; 2: one superseded
				if cur, err := q.GetCurrentIdentification(v.ctx, a.id); err == nil {
					if err := q.RetireIdentification(v.ctx, cur.ID); err != nil {
						return err
					}
				}
				if _, err := q.InsertIdentification(v.ctx, db.InsertIdentificationParams{AssetID: a.id, Status: "review", Tier: "weak", Manual: int64(rng.IntN(2)),
					Reason: fmt.Sprint("r", rng.IntN(3)), ResultHash: fmt.Sprint("h", rng.IntN(100)), CreatedAt: now, Origins: "[]"}); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	return out
}

// TestPointSessionSeesWhatARunSees compares a session that looks rows up
// with one that loaded the whole library, the rule every operation followed
// before, on random libraries: the current identification and the open
// findings of every asset, every episode and anime, and the release folders
// of the assets it judges, files and links in the same order.
func TestPointSessionSeesWhatARunSees(t *testing.T) {
	for seed := range uint64(4) {
		v := newEnv(t)
		bounded(v)
		rng := rand.New(rand.NewPCG(seed, 1))
		assets := mixedLibrary(v, rng)
		whole, err := v.e.newSession(v.ctx)
		v.must(err)
		v.must(whole.loadAll(v.ctx))
		compared := 0
		v.must(v.st.Tx(v.ctx, func(q *db.Queries) error {
			point, err := v.e.newSession(v.ctx)
			v.must(err)
			for _, a := range assets {
				c1, ok1, err := whole.ident(v.ctx, q, a.id)
				v.must(err)
				c2, ok2, err := point.ident(v.ctx, q, a.id)
				v.must(err)
				if c1 != c2 || ok1 != ok2 {
					t.Errorf("seed %d, asset %d: identification %+v %v, want %+v %v", seed, a.id, c2, ok2, c1, ok1)
				}
				f1, err := whole.openFindings(v.ctx, q, a.id)
				v.must(err)
				f2, err := point.openFindings(v.ctx, q, a.id)
				v.must(err)
				if !reflect.DeepEqual(f1, f2) {
					t.Errorf("seed %d, asset %d: findings %+v, want %+v", seed, a.id, f2, f1)
				}
			}
			for anime := int64(0); anime <= 13; anime++ {
				for _, kind := range []domain.EpKind{"R", "S", "C"} {
					for n := int64(0); n <= 5; n++ {
						id1, ok1, err := whole.episodeID(v.ctx, q, anime, kind, n)
						v.must(err)
						for range 2 { // the second answer is the remembered one
							if id2, ok2, err := point.episodeID(v.ctx, q, anime, kind, n); err != nil || id1 != id2 || ok1 != ok2 {
								t.Errorf("seed %d, episode %d %s %d: %d %v %v, want %d %v", seed, anime, kind, n, id2, ok2, err, id1, ok1)
							}
						}
					}
				}
			}
			for aid := range whole.anime {
				if id, err := point.ensureAnime(v.ctx, q, aid); err != nil || id != whole.anime[aid] {
					t.Errorf("seed %d, aid %d: %d %v, want %d", seed, aid, id, err, whole.anime[aid])
				}
			}

			v.must(whole.loadFolders(v.ctx, q))
			for at := 0; at < len(assets); at += 5 {
				point, err := v.e.newSession(v.ctx)
				v.must(err)
				point.judged = assets[at : at+5]
				v.must(point.loadFolders(v.ctx, q))
				for _, a := range point.judged {
					key := whole.folderKey(a)
					if len(whole.folders[key]) != len(point.folders[key]) || (len(whole.folders[key]) > 0 && !reflect.DeepEqual(whole.folders[key], point.folders[key])) {
						t.Errorf("seed %d, folder %q:\n got %+v\nwant %+v", seed, key, point.folders[key], whole.folders[key])
					}
					compared += len(whole.folders[key])
				}
			}
			return nil
		}))
		if compared < 500 {
			t.Fatalf("seed %d: only %d files compared", seed, compared)
		}
	}
}

// TestJudgedFoldersAreReadTogether: a session for several files sees all
// their folders as they were when the first was needed, as one that loaded
// the library does. A session that does not say what it judges is refused
// instead of judging a file by an empty folder.
func TestJudgedFoldersAreReadTogether(t *testing.T) {
	v := newEnv(t)
	bounded(v)
	folderLibrary(v)
	v.run()
	a := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	row := assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath}
	v.must(v.st.Tx(v.ctx, func(q *db.Queries) error {
		s, err := v.e.newSession(v.ctx)
		v.must(err)
		if err := s.loadFolders(v.ctx, q); err == nil {
			t.Error("a session that judges nothing loaded folders")
		}
		later := assetRow{rootID: a.StorageRootID, rel: "__all__/Later/1.mkv"}
		s.judged = []assetRow{row, later}
		v.must(s.loadFolders(v.ctx, q))
		_, err = q.InsertAsset(v.ctx, db.InsertAssetParams{StorageRootID: later.rootID, RelPath: later.rel, State: StateAvailable, FirstSeenAt: "x", LastSeenAt: "x", Release: "{}"})
		v.must(err)
		v.must(s.loadFolders(v.ctx, q))
		if got, ok := s.folders[s.folderKey(later)]; !ok || len(got) != 0 {
			t.Errorf("the second folder was read later than the first: %v %+v", ok, got)
		}
		if got := len(s.folders[s.folderKey(row)]); got != 21 {
			t.Errorf("%d files in the first folder, want 21", got)
		}
		return nil
	}))
}

// TestReopenJudgesTheFolder: a reopened positional conflict is judged by the
// recorded files of its release folder, and not by those of a folder whose
// name starts alike.
func TestReopenJudgesTheFolder(t *testing.T) {
	v := newEnv(t)
	folderLibrary(v)
	const lone = release + " B/Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv"
	v.link(show+"/Season 01/Naruto (2002) - S01E04 - 004 - Wrong [DVD v4]-JySzE.mkv", lone, 1104)
	v.run()
	for name, want := range map[string]struct {
		manual int64
		reason string
	}{
		path.Base(fmt.Sprintf(jyszeFile, 103)): {1, ReasonReopened}, // the folder settles it: held for the person
		path.Base(lone):                        {0, identify.ReasonPositionalConflict},
	} {
		a := v.asset(name)
		v.must(v.e.Confirm(v.ctx, a.ID, []domain.EpisodeRef{{AID: 239, Kind: "R", Number: 5}}, ""))
		v.must(v.e.Reopen(v.ctx, a.ID, ""))
		if got := v.asset(name); got.Ident.Status != "review" || got.Ident.Manual != want.manual || got.Ident.Reason != want.reason || len(got.Eps) != 0 {
			t.Errorf("%s: %+v eps %v, want %+v", name, got.Ident, got.Eps, want)
		}
	}
}

// recorder keeps the statements that go through it.
type recorder struct {
	db.DBTX
	seen map[string]int
}

func (r *recorder) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	r.seen[q]++
	return r.DBTX.QueryContext(ctx, q, args...)
}

func (r *recorder) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	r.seen[q]++
	return r.DBTX.QueryRowContext(ctx, q, args...)
}

// TestPointLookupsUseAnIndex: every read of a session that did not load the
// library is an index search. A scan of any table would make a click in
// Review cost as much as the library is large.
func TestPointLookupsUseAnIndex(t *testing.T) {
	v := newEnv(t)
	folderLibrary(v)
	v.run()
	a := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	row := assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath}
	rec := &recorder{DBTX: v.st.ReadDB(), seen: map[string]int{}}
	q := db.New(rec)
	s, err := v.e.newSession(v.ctx)
	v.must(err)
	s.judged = []assetRow{row}
	_, has, err := s.ident(v.ctx, q, a.ID)
	v.must(err)
	open, err := s.openFindings(v.ctx, q, a.ID)
	v.must(err)
	_, err = s.ensureEpisode(v.ctx, q, domain.EpisodeRef{AID: 239, Kind: "R", Number: 103})
	v.must(err)
	v.must(s.loadFolders(v.ctx, q))
	if !has || len(open) != 1 || len(s.folders[s.folderKey(row)]) != 21 {
		t.Fatalf("identified %v, %d findings, folder of %d", has, len(open), len(s.folders[s.folderKey(row)]))
	}
	if len(rec.seen) != 6 {
		t.Errorf("%d different statements, want 6", len(rec.seen))
	}
	for stmt, n := range rec.seen {
		if n != 1 {
			t.Errorf("run %d times: %s", n, stmt)
		}
		args := make([]any, len(regexp.MustCompile(`\?`).FindAllString(stmt, -1)))
		for i := range args {
			args[i] = "x"
		}
		rows, err := v.st.ReadDB().QueryContext(v.ctx, "EXPLAIN QUERY PLAN "+stmt, args...)
		v.must(err)
		for rows.Next() {
			var id, parent, unused int
			var detail string
			v.must(rows.Scan(&id, &parent, &unused, &detail))
			if strings.HasPrefix(detail, "SCAN") {
				t.Errorf("%s in: %s", detail, stmt)
			}
			if strings.Contains(stmt, "rel_path >") && strings.Contains(detail, " a ") && !strings.Contains(detail, "rel_path>? AND rel_path<?") {
				t.Errorf("the folder is not read as a path range: %s", detail)
			}
		}
		v.must(rows.Err())
		v.must(rows.Close())
	}
}

// grow adds n files, each with a link, an anime, an episode and an automatic
// claim, that have nothing to do with the ones a test looks at.
func grow(v *env, n int) {
	v.t.Helper()
	v.must(v.st.Tx(v.ctx, func(q *db.Queries) error {
		for i := range n {
			anime, err := q.InsertAnime(v.ctx, db.InsertAnimeParams{AnidbAid: sql.NullInt64{Int64: int64(500_000 + i), Valid: true}, MainTitle: "x", CreatedAt: "x", UpdatedAt: "x"})
			v.must(err)
			_, err = q.InsertEpisode(v.ctx, db.InsertEpisodeParams{AnimeID: anime, Kind: "R", Number: 1})
			v.must(err)
			asset, err := q.InsertAsset(v.ctx, db.InsertAssetParams{StorageRootID: 2, RelPath: fmt.Sprintf("__all__/Other %d/1.mkv", i), State: StateAvailable, FirstSeenAt: "x", LastSeenAt: "x", Release: "{}"})
			v.must(err)
			_, err = q.InsertAssetSource(v.ctx, db.InsertAssetSourceParams{AssetID: asset, StorageRootID: 1, LinkPath: fmt.Sprintf("other/%d.mkv", i), Parsed: "{}", FirstSeenAt: "x", LastSeenAt: "x"})
			v.must(err)
			_, err = q.InsertIdentification(v.ctx, db.InsertIdentificationParams{AssetID: asset, Status: "auto", Tier: "matched", CreatedAt: "x", Origins: "[]"})
			v.must(err)
		}
		return nil
	}))
}

// TestDecisionsDoNotReadTheLibrary: what a decision or an import of a few
// files allocates does not depend on the size of the library. Loading 3,000
// more files, anime and episodes would allocate tens of thousands of times.
func TestDecisionsDoNotReadTheLibrary(t *testing.T) {
	v := newEnv(t)
	folderLibrary(v)
	v.run()
	conflict := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv").ID
	refs := []domain.EpisodeRef{{AID: 239, Kind: "R", Number: 5}}
	n := 0
	file := func(dir string) string { n++; return fmt.Sprintf("%s/__all__/%s/Naruto - %03d.mkv", mountRoot, dir, n) }
	ops := []struct {
		name string
		run  func() error
	}{
		{"Confirm", func() error { return v.e.Confirm(v.ctx, conflict, refs, "") }},
		{"Reopen", func() error { return v.e.Reopen(v.ctx, conflict, "") }},
		{"ConfirmMany", func() error { return v.e.ConfirmMany(v.ctx, []Confirmation{{AssetID: conflict, Refs: refs}}) }},
		{"SetStatus", func() error { return v.e.SetStatus(v.ctx, conflict, identify.StatusIgnored, "") }},
		{"ConfirmProvisional", func() error {
			_, err := v.e.ConfirmProvisional(v.ctx, conflict, Provisional{Title: "New", Type: "TV"}, []ProvisionalEpisode{{"R", 1}}, "")
			return err
		}},
		{"ImportAcquired", func() error {
			_, err := v.e.ImportAcquired(v.ctx, AcquiredInput{Files: []AcquiredFile{{Path: file("acquired"), Size: 1}}})
			return err
		}},
		{"Preview", func() error {
			_, err := v.e.Preview(v.ctx, []AcquiredFile{{Path: file("preview"), Size: 1}})
			return err
		}},
		{"ImportManual", func() error {
			_, err := v.e.ImportManual(v.ctx, []ManualFile{{Path: file("manual"), Size: 1, Refs: refs}}, "")
			return err
		}},
	}
	measure := func() []uint64 {
		out := make([]uint64, len(ops))
		for i, op := range ops {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			if err := op.run(); err != nil {
				t.Fatalf("%s: %v", op.name, err)
			}
			runtime.ReadMemStats(&after)
			out[i] = after.Mallocs - before.Mallocs
		}
		return out
	}
	measure() // the read pool connects, the first anime is created
	small := measure()
	grow(v, 3000)
	large := measure()
	for i, op := range ops {
		if large[i] > small[i]+small[i]/2+2000 {
			t.Errorf("%s: %d allocations in a small library, %d with 3,000 more files", op.name, small[i], large[i])
		}
	}
}

// TestSessionDoesNotWaitForTheWriter: a scan holds the single writer
// connection for a batch at a time. A preview and the set-up of a decision
// only read, so they do not queue behind it.
func TestSessionDoesNotWaitForTheWriter(t *testing.T) {
	v := newEnv(t)
	v.seed()
	v.run()
	ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
	defer cancel()
	v.must(v.st.Tx(v.ctx, func(*db.Queries) error {
		if _, err := v.e.newSession(ctx); err != nil {
			return err
		}
		_, err := v.e.Preview(ctx, []AcquiredFile{{Path: fmt.Sprintf(jyszeFile, 1), Size: 1}})
		return err
	}))
}
