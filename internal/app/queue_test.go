package app

import (
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/store/storetest"
)

// TestAcquisitionProgress follows the samples the engine reports: the
// first poll of a job gives no rate, later ones an ETA at the average rate
// since the first, and a new backend job starts over.
func TestAcquisitionProgress(t *testing.T) {
	a, err := Open(t.Context(), Options{DataDir: storetest.Dir(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	a.Store.Clock = func() time.Time { return now }

	if _, ok := a.AcquisitionProgress(7); ok {
		t.Fatal("progress before any poll")
	}
	a.observeProgress(7, acquire.Status{ID: "h1", State: acquire.StateDownloading, Progress: 0.2, Size: 1000})
	p, ok := a.AcquisitionProgress(7)
	if !ok || p.Fraction != 0.2 || p.Downloaded != 200 || p.Size != 1000 || p.ETASeconds != nil || p.BackendState != "downloading" {
		t.Fatalf("first poll: %+v", p)
	}
	now = now.Add(60 * time.Second)
	a.observeProgress(7, acquire.Status{ID: "h1", State: acquire.StateDownloading, Progress: 0.5, Size: 1000})
	p, _ = a.AcquisitionProgress(7)
	// 0.3 in 60 s; 0.5 left takes 100 s.
	if p.ETASeconds == nil || *p.ETASeconds != 100 {
		t.Fatalf("eta: %+v", p)
	}
	// Another backend job of the same acquisition (the next candidate).
	a.observeProgress(7, acquire.Status{ID: "h2", State: acquire.StateQueued, Progress: 0})
	p, _ = a.AcquisitionProgress(7)
	if p.ETASeconds != nil || p.Fraction != 0 || p.Downloaded != 0 {
		t.Fatalf("new job: %+v", p)
	}
	// A value out of range is clamped.
	a.observeProgress(8, acquire.Status{ID: "x", State: acquire.StateComplete, Progress: 1.7, Size: 10})
	if p, _ := a.AcquisitionProgress(8); p.Fraction != 1 || p.Downloaded != 10 || p.ETASeconds != nil {
		t.Fatalf("clamp: %+v", p)
	}
}
