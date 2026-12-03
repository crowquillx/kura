package app

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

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
