package importer

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/store/db"
)

// perFile is the rule withFolder must keep: identify every other file of the
// recorded folder, put the asset's own first-pass result in its place (or at
// the end when the folder does not hold it) and evaluate the whole folder for
// this one asset. It shares no memo with the session.
func perFile(s *session, fa folderAsset, first identify.Result) identify.Result {
	if !s.folderCandidate(fa.row, first) {
		return first
	}
	var results []identify.Result
	at := -1
	for _, m := range s.folders[s.folderKey(fa.row)] {
		if m.row.id == fa.row.id {
			at = len(results)
			results = append(results, first)
			continue
		}
		results = append(results, identify.Identify(s.input(m.row, m.links), s.e.Data.Index, s.e.Titles, s.opt))
	}
	if at < 0 {
		at = len(results)
		results = append(results, first)
	}
	return identify.FolderConsensus(ReleaseFolder(s.roots[fa.row.rootID], fa.row.rel), results, s.folderOpt)[at]
}

const memoFolders = 4

// randomName returns the content path of number n in folder f: mostly a
// plain numbered name, sometimes one the consensus must leave alone.
func randomName(r *rand.Rand, f, n int) string {
	dir := fmt.Sprintf("%s/__all__/Naruto.v%d.480p.DVD.x264-JySzE", mountRoot, f+1)
	switch r.IntN(60) {
	case 0:
		return fmt.Sprintf("%s/Naruto.%03d-%03d.480p.DVD.x264-JySzE.mkv", dir, n, n+1)
	case 1:
		return fmt.Sprintf("%s/Naruto.NCOP%d.480p.DVD.x264-JySzE.mkv", dir, n)
	}
	return fmt.Sprintf("%s/Naruto.%03d.480p.DVD.x264-JySzE.mkv", dir, n)
}

func randomLink(tag string, n int) string {
	return fmt.Sprintf("%s/Season 01/Naruto (2002) - S01E%02d - %03d - %s [DVD]-JySzE.mkv", show, n, n, tag)
}

// randomLibrary fills the media tree. The folders differ in how many links
// are wrong, so that some reach the consensus, some miss it by a little and
// some are far from it.
func randomLibrary(v *env, r *rand.Rand) (links []string) {
	wrong := []int{4, 8, 25, 100}
	for f := range memoFolders {
		for n := 1; n <= 12+r.IntN(22); n++ {
			target := randomName(r, f, n)
			for l := range 1 + r.IntN(8)/7 {
				ep := n
				if r.IntN(100) < wrong[f] {
					ep = 1 + r.IntN(35)
				}
				link := randomLink(fmt.Sprintf("f%dn%dl%d", f, n, l), ep)
				v.link(link, target, int64(1000*f+n))
				links = append(links, link)
			}
		}
	}
	return links
}

// TestFolderMemoEqualsPerFile: one evaluation per folder gives every file the
// result an evaluation of its own gave, whatever the order the files are
// asked in, and also for a file whose names are not the ones on record, one
// the index does not hold, and rows that change after the index was read.
func TestFolderMemoEqualsPerFile(t *testing.T) {
	var settled, stayed, own int
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 1))
			v := newEnv(t)
			v.must(v.st.SetSetting(v.ctx, SettingFolderMinAgreement, []float64{0.95, 0.8, 0.6}[seed%3]))
			randomLibrary(v, r)
			v.run()
			s, err := v.e.newSession(v.ctx)
			v.must(err)
			v.must(s.loadAll(v.ctx))
			q := v.st.Q()
			v.must(s.loadFolders(v.ctx, q))
			var ids []int64
			for id := range s.byAsset {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			r.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
			for i, id := range ids {
				if i == len(ids)/2 {
					// The index is a snapshot: a later write must not mix
					// into the folders judged from now on.
					v.must(v.st.Tx(v.ctx, func(q *db.Queries) error {
						return q.UpdateAssetObserved(v.ctx, db.UpdateAssetObservedParams{Size: 1, State: StateRetired, LastSeenAt: v.st.Now(), ID: ids[0]})
					}))
				}
				fa := s.byAsset[id]
				fa.links = slices.Clone(fa.links)
				switch r.IntN(6) {
				case 0: // the link names another episode than on record
					fa.links = []string{randomLink("other", 1+r.IntN(35))}
				case 1: // one more link than on record
					fa.links = append(fa.links, randomLink("more", 1+r.IntN(35)))
				case 2: // not in the index
					fa.row.id += 1_000_000
				case 3: // no link at all
					fa.links = nil
				}
				first := s.firstPass(fa)
				want := perFile(s, fa, first)
				before := s.folderEvals
				got, err := s.withFolder(v.ctx, q, fa, first)
				v.must(err)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("asset %d (%s, links %v)\n got %s\nwant %s", id, fa.row.rel, fa.links, got.Summary, want.Summary)
				}
				switch {
				case got.Reason == identify.ReasonFolderConsensus:
					settled++
				case got.Reason == identify.ReasonPositionalConflict:
					stayed++
				}
				if s.folderEvals > before && !sameInput(fa, s.byAsset[id]) {
					own++
				}
			}
		})
	}
	// The cases must reach both outcomes and the evaluation of its own.
	if settled < 20 || stayed < 20 || own < 20 {
		t.Errorf("settled %d, stayed in review %d, evaluated alone %d: the random libraries test too little", settled, stayed, own)
	}
}

// TestFolderMemoAcrossRuns: links move between scans, and after every scan
// each recorded conflict is what an evaluation of its own over the present
// rows gives. A result kept from before the change would show here.
func TestFolderMemoAcrossRuns(t *testing.T) {
	changed := 0
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 2))
			v := newEnv(t)
			v.must(v.st.SetSetting(v.ctx, SettingFolderMinAgreement, []float64{0.8, 0.6}[seed%2]))
			links := randomLibrary(v, r)
			last := map[int64]string{}
			for run := range 4 {
				rep := v.run()
				if run > 0 && rep.Identify.Superseded > 0 {
					changed++
				}
				s, err := v.e.newSession(v.ctx)
				v.must(err)
				v.must(s.loadAll(v.ctx))
				v.must(s.loadFolders(v.ctx, v.st.Q()))
				for id, fa := range s.byAsset {
					first := s.firstPass(fa)
					if len(fa.links) == 0 || !s.folderCandidate(fa.row, first) {
						continue
					}
					want := perFile(s, fa, first)
					if got := s.idents[id]; got.status != want.Status || got.reason != want.Reason || (len(fa.links) == 1 && got.hash != want.Hash()) {
						t.Fatalf("run %d, asset %d (%s): stored %+v (before: %s), want %s/%s %s", run, id, fa.row.rel, got, last[id], want.Status, want.Reason, want.Summary)
					}
					last[id] = want.Reason
				}
				// Point some links at another file: both files change.
				for range 1 + r.IntN(6) {
					i := r.IntN(len(links))
					abs := libRoot + "/" + links[i]
					target, err := v.mem.Readlink(v.ctx, libRoot+"/"+links[r.IntN(len(links))])
					v.must(err)
					v.must(v.mem.Remove(abs))
					v.must(v.mem.AddSymlink(abs, target))
				}
				v.now = v.now.Add(time.Hour)
			}
		})
	}
	if changed == 0 {
		t.Error("no later run changed an identification: the test tests nothing")
	}
}

// TestFolderEvaluatedOnce counts: a re-identification and the look at the
// conflicts on record evaluate each folder once, however many of its files
// conflict.
func TestFolderEvaluatedOnce(t *testing.T) {
	const files = 60
	v := newEnv(t)
	for f := range 2 {
		for n := 1; n <= files; n++ {
			ep := n%35 + 1 // every link names another episode than its file
			v.link(randomLink(fmt.Sprintf("f%dn%d", f, n), ep), fmt.Sprintf("%s/__all__/Naruto.v%d.480p.DVD.x264-JySzE/Naruto.%03d.480p.DVD.x264-JySzE.mkv", mountRoot, f, n), int64(n))
		}
	}
	if rep := v.run(); rep.Identify.ByStatus["review"] < files {
		t.Fatalf("the folders must conflict: %+v", rep.Identify)
	}
	s, err := v.e.newSession(v.ctx)
	v.must(err)
	v.must(s.loadAll(v.ctx))
	v.must(s.consensusPass(v.ctx)) // as a scan with nothing new
	if s.folderEvals != 2 {
		t.Errorf("conflicts on record: %d evaluations for 2 folders", s.folderEvals)
	}

	s, err = v.e.newSession(v.ctx)
	v.must(err)
	v.must(s.loadAll(v.ctx))
	s.deferFolder = true
	v.must(s.loadFolders(v.ctx, v.st.Q()))
	assets := s.byAsset
	v.must(v.st.Tx(v.ctx, func(q *db.Queries) error {
		for _, fa := range assets {
			row := fa.row
			row.hints = "" // as a scan has it for a file it just inserted
			if err := s.decide(v.ctx, q, row, fa.links); err != nil {
				return err
			}
		}
		return nil
	}))
	if len(s.deferred) < files {
		t.Fatalf("%d files deferred", len(s.deferred))
	}
	v.must(s.consensusPass(v.ctx))
	if s.folderEvals != 2 {
		t.Errorf("deferred conflicts: %d evaluations for 2 folders", s.folderEvals)
	}
}

// TestSameInput: every field the identifier reads makes two views differ,
// and the fields it does not read make no difference.
func TestSameInput(t *testing.T) {
	base := folderAsset{row: assetRow{id: 1, rootID: 2, rel: "a/b.mkv", size: 3, hints: "{}"}, links: []string{"x", "y"}}
	for _, c := range []struct {
		name string
		edit func(*folderAsset)
		same bool
	}{
		{"unchanged", func(*folderAsset) {}, true},
		{"observation fields", func(f *folderAsset) { f.row.state, f.row.mtime, f.row.missing, f.row.unref = "missing", "m", "n", true }, true},
		{"no hints yet", func(f *folderAsset) { f.row.hints = "" }, true},
		{"root", func(f *folderAsset) { f.row.rootID++ }, false},
		{"path", func(f *folderAsset) { f.row.rel = "a/c.mkv" }, false},
		{"size", func(f *folderAsset) { f.row.size++ }, false},
		{"hints", func(f *folderAsset) { f.row.hints = `{"grab_files":2}` }, false},
		{"link gone", func(f *folderAsset) { f.links = []string{"x"} }, false},
		{"link order", func(f *folderAsset) { f.links = []string{"y", "x"} }, false},
	} {
		other := base
		c.edit(&other)
		if sameInput(base, other) != c.same || sameInput(other, base) != c.same {
			t.Errorf("%s: same input = %v, want %v", c.name, !c.same, c.same)
		}
	}
}

// TestFolderMemoErrors: a failed read of the folder index is returned with
// the first-pass result and leaves nothing behind, so a retry succeeds.
func TestFolderMemoErrors(t *testing.T) {
	v := newEnv(t)
	folderLibrary(v)
	v.run()
	s, err := v.e.newSession(v.ctx)
	v.must(err)
	v.must(s.loadAll(v.ctx))
	a := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	srcs, err := v.st.Q().ListAssetSourcesOfAsset(v.ctx, a.ID)
	v.must(err)
	fa := folderAsset{row: assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath, size: a.Size, hints: a.IdentHints}, links: []string{srcs[0].LinkPath}}
	first := s.firstPass(fa)
	gone, cancel := context.WithCancel(v.ctx)
	cancel()
	if res, err := s.withFolder(gone, v.st.Q(), fa, first); err == nil || res.Hash() != first.Hash() || s.folders != nil {
		t.Errorf("cancelled: %v, %s", err, res.Summary)
	}
	if res, err := s.withFolder(v.ctx, v.st.Q(), fa, first); err != nil || res.Reason != identify.ReasonFolderConsensus {
		t.Errorf("retry: %v, %s", err, res.Summary)
	}
}

// TestConsensusPassReadsFoldersAgain: what the session worked out about a
// folder before the pass is dropped, because the rows may have changed.
func TestConsensusPassReadsFoldersAgain(t *testing.T) {
	v := newEnv(t)
	folderLibrary(v)
	v.run()
	a := v.asset("Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv")
	s, err := v.e.newSession(v.ctx)
	v.must(err)
	v.must(s.loadAll(v.ctx))
	v.must(s.loadFolders(v.ctx, v.st.Q()))
	fa := s.byAsset[a.ID]
	if res, err := s.withFolder(v.ctx, v.st.Q(), fa, s.firstPass(fa)); err != nil || res.Reason != identify.ReasonFolderConsensus {
		t.Fatalf("before: %v, %s", err, res.Summary)
	}
	v.must(v.st.Tx(v.ctx, func(q *db.Queries) error {
		for id, m := range s.byAsset {
			if id == a.ID {
				continue
			}
			if err := q.UpdateAssetObserved(v.ctx, db.UpdateAssetObservedParams{Size: m.row.size, State: StateRetired, LastSeenAt: v.st.Now(), ID: id}); err != nil {
				return err
			}
		}
		return nil
	}))
	v.must(s.consensusPass(v.ctx))
	if got := s.idents[a.ID]; got.status != identify.StatusReview || got.reason != identify.ReasonPositionalConflict {
		t.Errorf("the claim outlived the files it rested on: %+v", got)
	}
}
