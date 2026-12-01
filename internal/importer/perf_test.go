package importer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

func perfTitle(i int) string {
	b := []byte("aaaa")
	for k := 3; k >= 0; k-- {
		b[k] = byte('a' + i%26)
		i /= 26
	}
	return "Kura Perf " + string(b)
}

// TestPerformanceSynthetic pushes 1,000 anime / 25,000 episodes / 50,000
// assets (two releases of every episode) through import, identification and
// planning on a MemFS and reports time, allocations and database size.
func TestPerformanceSynthetic(t *testing.T) {
	if testing.Short() {
		t.Skip("synthetic performance test; skipped under -short")
	}
	const animeCount, perAnime = 1000, 25
	if raceEnabled {
		t.Skip("synthetic performance test; the race detector makes it about fifteen times slower and its numbers meaningless")
	}
	ctx := context.Background()
	eff := &mapping.Effective{}
	mem := fsmeta.NewMemFS()
	if err := mem.AddDir("/library"); err != nil {
		t.Fatal(err)
	}
	if err := mem.Mount("/mnt/remote", 9); err != nil {
		t.Fatal(err)
	}
	links := 0
	for i := 1; i <= animeCount; i++ {
		aid, tvdb, title := 100000+i, fmt.Sprint(9000000+i), perfTitle(i)
		eff.Anime = append(eff.Anime, domain.AnimeRecord{AID: aid, Type: "TV", Titles: []domain.Title{{Type: "main", Value: title}},
			Last: map[domain.EpKind]int{domain.KindRegular: perAnime}, Links: []domain.AnimeLink{{Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: tvdb}}})
		eff.Segments = append(eff.Segments, mapping.EffectiveSegment{Confidence: mapping.ConfAgreed, Segment: domain.Segment{AID: aid, Kind: domain.KindRegular,
			SrcStart: 1, SrcEnd: perAnime, Provider: "tvdb", ObjKind: mapping.ObjSeries, ExternalID: tvdb, Ordering: mapping.OrderingAired, Season: 1, HasSeason: true,
			TgtStart: 1, TgtEnd: perAnime, SrcPerStep: 1, TgtPerStep: 1, State: mapping.StateMapped}})
		for ep := 1; ep <= perAnime; ep++ {
			for _, rel := range []struct{ group, res, quality string }{{"GrpA", "1080p", "WEBDL-1080p"}, {"GrpB", "720p", "HDTV-720p"}} {
				target := fmt.Sprintf("/mnt/remote/__all__/[%s] %s [%s]/[%s] %s - %02d [%s][%08X].mkv", rel.group, title, rel.res, rel.group, title, ep, rel.res, aid*100+ep)
				link := fmt.Sprintf("/library/%s (2020) [tvdbid-%s]/Season 01/%s (2020) - S01E%02d - %03d - Episode [%s]-%s.mkv", title, tvdb, title, ep, ep, rel.quality, rel.group)
				if err := mem.AddFile(target, int64(700_000_000+ep)); err != nil {
					t.Fatal(err)
				}
				if err := mem.AddSymlink(link, target); err != nil {
					t.Fatal(err)
				}
				links++
			}
		}
	}
	dbPath := filepath.Join(t.TempDir(), "kura.db")
	if keep := os.Getenv("KURA_PERF_DB"); keep != "" {
		// For looking at the result with the sqlite3 shell afterwards.
		dbPath = keep
	}
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, r := range []db.InsertStorageRootParams{
		{Name: "lib", Kind: "library", Path: "/library", MediaPath: "/library", CreatedAt: st.Now()},
		{Name: "mount", Kind: "mount", Path: "/mnt/remote", MediaPath: "/mnt/remote", Sentinel: "__all__", CreatedAt: st.Now()},
	} {
		if _, err := st.Q().InsertStorageRoot(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	e := New(mem, st, loaded(eff))

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	rep, err := e.Run(ctx, "lib", 0)
	if err != nil {
		t.Fatal(err)
	}
	importTime := time.Since(start)
	runtime.ReadMemStats(&after)
	if rep.Assets != links || rep.Identify.ByStatus["auto"] != links || rep.AssetsNew != links {
		t.Fatalf("import: %d assets, identify %+v", rep.Assets, rep.Identify)
	}
	if v := mem.Violations(); len(v) != 0 {
		t.Fatalf("content access: %v", v)
	}

	start = time.Now()
	in, err := library.Load(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	des, lrep := library.Plan(in)
	planTime := time.Since(start)
	if len(des.Links) != animeCount*perAnime || len(lrep.Alternates) != animeCount*perAnime || lrep.Shows != animeCount {
		t.Fatalf("plan: %d links, %d alternates, %d shows", len(des.Links), len(lrep.Alternates), lrep.Shows)
	}
	// The 1080p release wins every episode.
	for _, l := range des.Links[:50] {
		if filepath.Base(filepath.Dir(l.Target))[:6] != "[GrpA]" {
			t.Fatalf("published the lower resolution: %s", l.Target)
		}
	}

	start = time.Now()
	rep2, err := e.Run(ctx, "lib", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Changed() || rep2.Events != 0 {
		t.Fatalf("second run changed something: %+v", rep2)
	}
	secondTime := time.Since(start)

	episodes, _ := st.Q().CountEpisodes(ctx)
	if episodes != animeCount*perAnime {
		t.Fatalf("episodes: %d", episodes)
	}
	if err := st.Checkpoint(ctx); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("anime %d, episodes %d, assets %d", animeCount, episodes, links)
	t.Logf("import+identify: %s (%.0f assets/s), %d allocations, %.0f MB allocated in total",
		importTime.Round(time.Millisecond), float64(links)/importTime.Seconds(), after.Mallocs-before.Mallocs, float64(after.TotalAlloc-before.TotalAlloc)/(1<<20))
	t.Logf("load+plan: %s for %d links and %d alternates", planTime.Round(time.Millisecond), len(des.Links), len(lrep.Alternates))
	t.Logf("second import (no-op): %s", secondTime.Round(time.Millisecond))
	t.Logf("database size: %.1f MB; metadata calls: %d readdir, %d readlink, %d stat; content opens %d",
		float64(fi.Size())/(1<<20), rep.IO["lib"].ReadDir.Calls, rep.IO["lib"].Readlink.Calls, rep.IO["mount"].Stat.Calls, rep.IO["mount"].ContentOpens)
}
