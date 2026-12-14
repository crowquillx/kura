package importer

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
)

const otherRelease = mountRoot + "/__all__/Naruto.480p.DVD.x264-Other"

func oldFile(n int) string {
	return fmt.Sprintf("%s/Naruto.%03d.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", release, n)
}

// newFile is a replacement release that loses to oldFile on every release
// criterion (no version, smaller), so only the state of the old asset or
// its lack of a library link can make the planner prefer it.
func newFile(n int) string {
	return fmt.Sprintf("%s/Naruto.%03d.480p.DVD.x264-Other.mkv", otherRelease, n)
}

func sonarrLink(n int) string {
	return fmt.Sprintf("%s/Season 01/Naruto (2002) - S01E%02d - %03d - Title [DVD]-Grp.mkv", show, n, n)
}

// published is Kura's own tree in a test: a real directory, the publisher
// and the manifest of what it owns.
type published struct {
	v     *env
	pub   *publish.Publisher
	owned publish.Owned
}

func (v *env) publisher() *published {
	v.t.Helper()
	pub, err := publish.New(publish.Config{Root: v.t.TempDir(), AllowedTargets: []string{"/media/remote"}})
	v.must(err)
	return &published{v: v, pub: pub, owned: publish.NewOwned()}
}

// plan loads the library state and plans the tree against what is on disk.
func (p *published) plan() (publish.Plan, library.Report) {
	p.v.t.Helper()
	in, err := library.Load(p.v.ctx, p.v.st, nil)
	p.v.must(err)
	des, lrep := library.Plan(in)
	plan, err := p.pub.Plan(p.v.ctx, des, p.owned)
	p.v.must(err)
	return plan, lrep
}

func (p *published) apply(plan publish.Plan) {
	p.v.t.Helper()
	j := publish.NewMemJournal(p.owned)
	res, err := p.pub.Apply(p.v.ctx, plan, j, publish.Options{})
	if err != nil || res.Counts.Failed != 0 {
		p.v.t.Fatalf("apply: %v %+v", err, res.Counts)
	}
	p.owned = j.Owned()
}

// linkOps lists the link operations of a plan as "kind rel => target".
func linkOps(plan publish.Plan) []string {
	var out []string
	for _, op := range plan.Ops {
		switch op.Kind {
		case publish.OpCreateLink, publish.OpRetargetLink, publish.OpRemoveLink, publish.OpMoveLink:
			out = append(out, op.String())
		}
	}
	sort.Strings(out)
	return out
}

// importAndPublish imports episodes 1 to n of the old release and publishes
// them.
func (v *env) importAndPublish(n int) *published {
	v.t.Helper()
	for i := 1; i <= n; i++ {
		v.link(sonarrLink(i), oldFile(i), int64(1000+i))
	}
	if rep := v.run(); rep.Identify.ByStatus["auto"] != n {
		v.t.Fatalf("first import: %+v", rep.Identify)
	}
	p := v.publisher()
	plan, _ := p.plan()
	p.apply(plan)
	if plan, _ := p.plan(); !plan.Empty() {
		v.t.Fatalf("the published tree is not settled: %v", plan.Ops)
	}
	return p
}

// replace points the external manager's link for an episode at the new
// release, as it does after it replaced the episode.
func (v *env) replace(n int) {
	v.t.Helper()
	link := filepath.Join(libRoot, sonarrLink(n))
	v.must(v.mem.Remove(link))
	v.must(v.mem.AddFile(newFile(n), int64(900+n)))
	v.must(v.mem.AddSymlink(link, newFile(n)))
}

// TestReplacedEpisodes covers the sequence observed on a live library on
// 2026-12-01: two content files disappeared from the mount, the external
// manager replaced the two episodes with other releases, and Kura kept both
// old assets as available and its links on the vanished files, because it
// only ever looked at files a library link led to.
func TestReplacedEpisodes(t *testing.T) {
	retargets := func(eps ...int) []string {
		var out []string
		for _, n := range eps {
			out = append(out, fmt.Sprintf("retarget_link Naruto [anidb-239]/Season 01/Naruto - S01E%02d.mkv => /media/remote/__all__/Naruto.480p.DVD.x264-Other/Naruto.%03d.480p.DVD.x264-Other.mkv", n, n))
		}
		return out
	}
	cases := []struct {
		name string
		// vanish: the old files are gone from the mount. down: the mount is
		// down during the scan.
		vanish, down bool
		// what the scan must report and record for the two old assets
		checked, missing int
		oldState         string
		oldUnreferenced  int64
		// the statx calls on the mount: the probe's three, one per link
		// target, one per unreferenced asset
		stats uint64
		ops   []string
	}{
		{name: "old files vanished", vanish: true, checked: 2, missing: 2, oldState: StateMissing, oldUnreferenced: 1, stats: 3 + 4 + 2, ops: retargets(2, 3)},
		{name: "old files still there", checked: 2, oldState: StateAvailable, oldUnreferenced: 1, stats: 3 + 4 + 2, ops: retargets(2, 3)},
		{name: "mount down during the scan", vanish: true, down: true, oldState: StateAvailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := newEnv(t)
			p := v.importAndPublish(4)
			for _, n := range []int{2, 3} {
				if c.vanish {
					v.must(v.mem.Remove(oldFile(n)))
				}
				v.replace(n)
			}
			if c.down {
				v.mem.SetDown(mountRoot, fsmeta.DownVanish)
			}
			v.now = v.now.Add(15 * time.Minute)
			rep := v.run()
			if rep.AssetsNew != 2 || rep.SourcesChanged != 2 || rep.SourcesGone != 0 || rep.Unreferenced != c.checked || rep.UnreferencedMissing != c.missing {
				t.Fatalf("scan after the replacement: %+v", rep)
			}
			if !c.down && rep.IO["debrid"].Stat.Calls != c.stats {
				t.Errorf("stat calls on the mount: %d, want %d", rep.IO["debrid"].Stat.Calls, c.stats)
			}
			for _, n := range []int{2, 3} {
				old := v.asset(filepath.Base(oldFile(n)))
				if old.State != c.oldState || old.Unreferenced != c.oldUnreferenced || old.MissingSince.Valid != (c.oldState == StateMissing) ||
					old.Ident.Status != "auto" || strings.Join(old.Eps, ",") != fmt.Sprint(n) {
					t.Errorf("old asset of episode %d: state %s, unreferenced %d, missing_since %v, identification %s %v",
						n, old.State, old.Unreferenced, old.MissingSince, old.Ident.Status, old.Eps)
				}
				if srcs, _ := v.st.Q().ListAssetSourcesOfAsset(v.ctx, old.ID); len(srcs) != 0 {
					t.Errorf("old asset of episode %d still has source rows: %+v", n, srcs)
				}
				repl := v.asset(filepath.Base(newFile(n)))
				wantState := StateAvailable
				if c.down {
					wantState = StateMountUnavailable
				}
				if repl.State != wantState || repl.Unreferenced != 0 || strings.Join(repl.Eps, ",") != fmt.Sprint(n) {
					t.Errorf("replacement of episode %d: state %s, unreferenced %d, eps %v", n, repl.State, repl.Unreferenced, repl.Eps)
				}
			}
			// Episodes 1 and 4 were not touched.
			if a := v.asset(filepath.Base(oldFile(1))); a.State != wantLinked(c.down) || a.Unreferenced != 0 {
				t.Errorf("untouched asset: state %s, unreferenced %d", a.State, a.Unreferenced)
			}
			plan, lrep := p.plan()
			if got := linkOps(plan); strings.Join(got, "\n") != strings.Join(c.ops, "\n") || plan.Removals() != 0 {
				t.Fatalf("plan: %d removals, link operations:\n%s\nwant:\n%s", plan.Removals(), strings.Join(got, "\n"), strings.Join(c.ops, "\n"))
			}
			if c.vanish && !c.down && (lrep.MissingReplaced != 2 || lrep.MissingKept != 0 || len(lrep.Alternates) != 0) {
				t.Errorf("library report: %+v", lrep)
			}
			if !c.vanish && len(lrep.Alternates) != 2 {
				t.Errorf("the old files are alternates now: %+v", lrep.Alternates)
			}
			p.apply(plan)

			// Nothing changed since: the next scan writes no state row and
			// no event, although it makes the same calls, and the next plan
			// has no operation.
			before := v.dump()
			v.now = v.now.Add(15 * time.Minute)
			rep = v.run()
			if rep.Changed() || rep.AssetsChanged != 0 || rep.Events != 0 || v.dump() != before {
				t.Errorf("second scan is not a no-op: %+v", rep)
			}
			if rep.Unreferenced != c.checked || (!c.down && rep.IO["debrid"].Stat.Calls != c.stats) {
				t.Errorf("second scan: %d unreferenced assets checked, %d stat calls", rep.Unreferenced, rep.IO["debrid"].Stat.Calls)
			}
			if plan, _ := p.plan(); !plan.Empty() {
				t.Errorf("second plan: %v", plan.Ops)
			}
			if !c.down {
				return
			}
			// The mount comes back: now the vanished files are noticed.
			v.mem.SetUp(mountRoot)
			rep = v.run()
			if rep.Unreferenced != 2 || rep.UnreferencedMissing != 2 || v.asset(filepath.Base(oldFile(2))).State != StateMissing {
				t.Errorf("after the outage: %+v", rep)
			}
			plan, _ = p.plan()
			if got, want := linkOps(plan), retargets(2, 3); strings.Join(got, "\n") != strings.Join(want, "\n") || plan.Removals() != 0 {
				t.Errorf("plan after the outage: %v", got)
			}
		})
	}
}

func wantLinked(down bool) string {
	if down {
		return StateMountUnavailable
	}
	return StateAvailable
}

// TestUnreferencedAssetComesBack: a link to an unreferenced asset clears
// the mark, and an asset that only lost its link is not touched while
// another library link still points at it.
func TestUnreferencedAssetComesBack(t *testing.T) {
	v := newEnv(t)
	v.link(sonarrLink(1), oldFile(1), 1001)
	v.link(sonarrLink(2), oldFile(2), 1002)
	// A second link to file 2, so removing one leaves it referenced.
	second := filepath.Join(libRoot, show, "Season 01", "Naruto (2002) - S01E02 - 002 - Copy [DVD]-Grp.mkv")
	v.must(v.mem.AddSymlink(second, oldFile(2)))
	v.run()
	v.must(v.mem.Remove(filepath.Join(libRoot, sonarrLink(1))))
	v.must(v.mem.Remove(second))
	rep := v.run()
	if rep.SourcesGone != 2 || rep.Unreferenced != 1 || rep.UnreferencedMissing != 0 {
		t.Fatalf("links removed: %+v", rep)
	}
	if a := v.asset(filepath.Base(oldFile(1))); a.State != StateAvailable || a.Unreferenced != 1 {
		t.Errorf("asset without a link: state %s, unreferenced %d", a.State, a.Unreferenced)
	}
	if a := v.asset(filepath.Base(oldFile(2))); a.Unreferenced != 0 {
		t.Errorf("asset with a link left is marked unreferenced")
	}
	// The file goes while nothing links it, then comes back with its link.
	v.must(v.mem.Remove(oldFile(1)))
	if rep := v.run(); rep.UnreferencedMissing != 1 || v.asset(filepath.Base(oldFile(1))).State != StateMissing {
		t.Fatalf("unreferenced file gone: %+v", rep)
	}
	v.link(sonarrLink(1), oldFile(1), 1001)
	rep = v.run()
	if a := v.asset(filepath.Base(oldFile(1))); a.State != StateAvailable || a.Unreferenced != 0 || a.MissingSince.Valid || rep.Unreferenced != 0 {
		t.Errorf("linked again: state %s, unreferenced %d (report %+v)", a.State, a.Unreferenced, rep)
	}
	if rep := v.run(); rep.Changed() || rep.Events != 0 {
		t.Errorf("unchanged tree: %+v", rep)
	}
}
