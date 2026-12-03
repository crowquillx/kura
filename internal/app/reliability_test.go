package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// TestPublishGateHoldsRemovalsOnly: a scheduled publish whose plan removes
// more than the gate allows applies the rest, reports the refused removals
// in its result and in an event, and keeps the links.
func TestPublishGateHoldsRemovalsOnly(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())
	before := r.links()
	if len(before) != 1 {
		t.Fatalf("links %v", before)
	}
	// The only asset leaves the library behind Kura's back: the plan would
	// remove every published link.
	assets, err := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: rep.Grabbed[0], Valid: true})
	r.must(err)
	r.must(r.a.Store.Q().SetAssetState(ctx, db.SetAssetStateParams{State: "retired", LastSeenAt: r.a.Store.Now(), ID: assets[0].ID}))
	pres, err := r.a.Store.Q().ListPresentations(ctx)
	r.must(err)
	payload, _ := json.Marshal(publishPayload{PresentationID: pres[0].ID})
	out, err := r.a.runPublish(ctx, worker.Job{Kind: KindPublish, Payload: payload})
	r.must(err)
	res := out.(PublishJobResult)
	if res.RemovalsRefused != 1 || len(res.Warnings) == 0 || !strings.Contains(res.Warnings[len(res.Warnings)-1], "held back") {
		t.Fatalf("result %+v", res)
	}
	if got := r.links(); len(got) != 1 {
		t.Fatalf("a link was removed past the gate: %v", got)
	}
	if n := eventKinds(t, r.a, "publish.removals_refused"); n != 1 {
		t.Fatalf("%d publish.removals_refused events", n)
	}
	// A conversion is all or nothing: it refuses with the gate's error.
	if _, err := r.a.ConvertPresentation(ctx, pres[0], "franchise", PublishOptions{}); err == nil || !strings.Contains(err.Error(), "too large a share") {
		t.Fatalf("conversion over the gate: %v", err)
	}
	r.assertMountUntouched()
}

// TestPublishRefusesOverlap: a storage root that overlaps the presentation
// root is refused with a clear error, never skipped, and the comparison
// stays in one namespace.
func TestPublishRefusesOverlap(t *testing.T) {
	cases := []struct {
		name, path, media, want string
	}{
		// Kura sees the root inside the published tree; the media server
		// sees it elsewhere. Comparing the media path alone missed it.
		{"path inside", "/inside", "/media/elsewhere", "write inside a storage root"},
		{"path above", "/..", "/media/other", "write inside a storage root"},
		{"media path inside", "/srv/other", "/inside", "point into the published tree"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			resolve := func(p string) string {
				if strings.HasPrefix(p, "/srv") || strings.HasPrefix(p, "/media") {
					return p
				}
				return filepath.Clean(r.pub + p)
			}
			r.must(r.a.UpsertRoot(ctx, "overlap", "library", resolve(c.path), resolve(c.media), "", false))
			pres, err := r.a.Store.Q().ListPresentations(ctx)
			r.must(err)
			_, err = r.a.Publish(ctx, pres[0], PublishOptions{DryRun: true})
			if !errors.Is(err, publish.ErrConfig) || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), `"overlap"`) {
				t.Fatalf("publish = %v", err)
			}
		})
	}
}

// TestEachRootHasItsOwnFS: the real filesystem is routed per storage root,
// so a hung mount fills only its own in-flight slots.
func TestEachRootHasItsOwnFS(t *testing.T) {
	ctx := context.Background()
	a, err := Open(ctx, Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	one, two := t.TempDir(), t.TempDir()
	if err := a.UpsertRoot(ctx, "one", "library", one, "", "", false); err != nil {
		t.Fatal(err)
	}
	if err := a.UpsertRoot(ctx, "two", "mount", two, "/media/two", "", false); err != nil {
		t.Fatal(err)
	}
	fsys, err := a.FS()
	if err != nil {
		t.Fatal(err)
	}
	r := a.RootsFS()
	if fsys != fsmeta.FS(r) {
		t.Fatal("FS is not the router")
	}
	f1, f2, other := r.For(one+"/x.mkv"), r.For(two+"/y.mkv"), r.For("/srv/elsewhere")
	if f1 == f2 || f1 == other || f2 == other || fsmeta.FS(a.LocalFS()) == f1 || a.LocalFS() == other {
		t.Fatalf("roots share a filesystem: %p %p %p local %p", f1, f2, other, a.LocalFS())
	}
	// A restart registers the stored roots again.
	a.Close()
	a, err = Open(ctx, Options{DataDir: a.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if got := a.RootsFS().Prefixes(); len(got) != 2 {
		t.Fatalf("after a restart: %q", got)
	}
}

// TestAcquisitionAcrossNamespaces: Decypharr sees the mount at another path
// than Kura. With import.path_map the job resolves and imports; without it
// the job does not resolve.
func TestAcquisitionAcrossNamespaces(t *testing.T) {
	for _, mapped := range []bool{true, false} {
		t.Run(fmt.Sprintf("mapped=%v", mapped), func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			r.dec.LinkMountDir = "/decypharr/mnt"
			if mapped {
				raw, _ := json.Marshal([]fsmeta.Mapping{{From: "/decypharr/mnt", To: "/mnt/debrid"}})
				if invalid, err := r.a.SetSettings(ctx, map[string]json.RawMessage{"import.path_map": raw}); err != nil || len(invalid) != 0 {
					t.Fatal(invalid, err)
				}
			}
			rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			r.must(r.drive())
			a, err := r.a.Store.Q().GetAcquisition(ctx, rep.Grabbed[0])
			r.must(err)
			if !mapped {
				if a.State == "available" {
					t.Fatalf("resolved without a path map: %s", a.State)
				}
				return
			}
			if a.State != "available" || a.ImportStep != "settled" {
				t.Fatalf("acquisition %s %q", a.State, a.ImportStep)
			}
			assets, err := r.a.Store.Q().ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
			r.must(err)
			if len(assets) != 1 || assets[0].Size != 700<<20 || !strings.HasPrefix(assets[0].RelPath, "__all__/") {
				t.Fatalf("assets %+v", assets)
			}
			if links := r.links(); len(links) != 1 {
				t.Fatalf("links %v", links)
			}
			r.assertMountUntouched()
		})
	}
}

// TestResolveDeadline: a job the backend reports complete whose files never
// resolve is given up after acquire.resolve_timeout_hours with the cause
// unresolvable and a detail that says what was missing; nothing is asked of
// the backend.
func TestResolveDeadline(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *acqRig)
		why   string
	}{
		{"folder never appears", func(r *acqRig) { r.dec.HoldLinks = true }, "no folder"},
		{"links point at nothing", func(r *acqRig) { r.dec.LinkMountDir = "/decypharr/mnt" }, "import.path_map"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newAcqRig(t)
			ctx := r.ctx
			q := r.a.Store.Q()
			if got := r.a.SettingInt(ctx, SettingResolveTimeout); got != 6 {
				t.Fatalf("default resolve timeout %d", got)
			}
			c.setup(r)
			start := time.Now()
			r.a.Store.Clock = func() time.Time { return start }
			rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
			r.must(err)
			r.must(r.drive())
			id := rep.Grabbed[0]
			a, _ := q.GetAcquisition(ctx, id)
			if a.State != acquire.StSubmitted && a.State != acquire.StProcessing || a.CompleteAt == "" {
				t.Fatalf("state %s, complete at %q", a.State, a.CompleteAt)
			}
			r.a.Store.Clock = func() time.Time { return start.Add(5 * time.Hour) }
			r.must(r.drive())
			if a, _ = q.GetAcquisition(ctx, id); a.InfoHash != h40('a') {
				t.Fatalf("gave up before the deadline: %s %s", a.State, a.InfoHash)
			}
			r.a.Store.Clock = func() time.Time { return start.Add(6*time.Hour + time.Minute) }
			r.must(r.drive())
			hist, _ := q.ListAcquisitionHistory(ctx, id)
			found := false
			for _, h := range hist {
				if h.Cause == acquire.CauseUnresolvable {
					found = true
					if !strings.Contains(h.Detail, c.why) {
						t.Errorf("detail %s", h.Detail)
					}
				}
			}
			if !found {
				t.Fatalf("history %q", r.history(id))
			}
			if got := r.auditOf(id); len(got) != 0 {
				t.Fatalf("the backend was asked to change something: %v", got)
			}
			r.assertMountUntouched()
		})
	}
}
