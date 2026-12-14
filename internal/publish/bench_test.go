package publish

import (
	"fmt"
	"testing"
	"time"
)

const (
	benchShows    = 2000
	benchEpisodes = 25 // 50,000 links in 4,000 directories
)

func benchDesired(e *env) Desired {
	d := Desired{Links: make([]Link, 0, benchShows*benchEpisodes)}
	for s := 0; s < benchShows; s++ {
		for ep := 1; ep <= benchEpisodes; ep++ {
			d.Links = append(d.Links, Link{
				RelPath: fmt.Sprintf("Show %04d [AniDB Anime=%d]/Season 01/Show %04d - S01E%02d [AniDB Anime=%d].mkv", s, s, s, ep, s),
				Target:  fmt.Sprintf("%s/__all__/[Group] Show %04d (BD 1080p)/Show %04d - %02d.mkv", e.remote, s, s, ep),
				Key:     fmt.Sprintf("ep:%d", s*100+ep),
			})
		}
	}
	return d
}

// BenchmarkPublish50k publishes 50,000 links into an empty root: one Plan
// and one Apply, with the directory fsyncs on.
func BenchmarkPublish50k(b *testing.B) {
	var planTime, applyTime time.Duration
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		e := newEnv(b)
		d := benchDesired(e)
		b.StartTimer()

		start := time.Now()
		pl, err := e.pub.Plan(bg, d, e.j.Owned())
		must(b, err)
		planTime += time.Since(start)
		start = time.Now()
		res, err := e.pub.Apply(bg, pl, e.j, Options{})
		must(b, err)
		applyTime += time.Since(start)
		if res.Counts.Changed != len(d.Links)+2*benchShows || res.Counts.Failed != 0 {
			b.Fatalf("counts = %+v", res.Counts)
		}
	}
	links := float64(b.N * benchShows * benchEpisodes)
	b.ReportMetric(float64(planTime+applyTime)/links, "ns/link")
	b.ReportMetric(planTime.Seconds()/float64(b.N), "plan-s")
	b.ReportMetric(applyTime.Seconds()/float64(b.N), "apply-s")
}

// BenchmarkReplanNoop50k plans against a tree that already matches: the cost
// of finding out that 50,000 links need nothing.
func BenchmarkReplanNoop50k(b *testing.B) {
	e := newEnv(b)
	d := benchDesired(e)
	e.sync(d, Options{NoDirSync: true})
	owned := e.j.Owned()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pl, err := e.pub.Plan(bg, d, owned)
		must(b, err)
		if !pl.Empty() || len(pl.Foreign)+len(pl.Drifted)+len(pl.Conflicts) != 0 {
			b.Fatalf("plan is not empty: %d ops", len(pl.Ops))
		}
	}
	b.ReportMetric(float64(b.Elapsed())/float64(b.N*benchShows*benchEpisodes), "ns/link")
}
