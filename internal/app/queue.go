package app

import (
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
)

// Progress is what the last status call to a backend said about an
// acquisition's job. It is kept in memory from the polls the acquisition
// engine makes anyway: nothing asks a backend for it, and a restart forgets
// it until the next poll.
type Progress struct {
	// BackendState is the backend's word for the job: queued, downloading,
	// processing, complete, failed, gone.
	BackendState string `json:"backend_state"`
	// Fraction is from 0 to 1.
	Fraction float64 `json:"fraction"`
	// Size is the job's whole size in bytes as the backend states it; 0
	// when it does not.
	Size int64 `json:"size"`
	// Downloaded is Fraction of Size, 0 without a size.
	Downloaded int64     `json:"downloaded"`
	At         time.Time `json:"at"`
	// ETASeconds is derived from the progress made since the first poll of
	// this backend job, at the average rate since then; nil while the rate
	// is not known (one poll, or no progress since the first).
	ETASeconds *int64 `json:"eta_seconds"`
}

type progressSample struct {
	job      acquire.JobID
	first    float64
	firstAt  time.Time
	last     acquire.Status
	lastAt   time.Time
	finished bool
}

// progressBook holds the latest sample per acquisition.
type progressBook struct {
	mu   sync.Mutex
	byID map[int64]*progressSample
}

func (a *App) progress() *progressBook {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.progressBook == nil {
		a.progressBook = &progressBook{byID: map[int64]*progressSample{}}
	}
	return a.progressBook
}

// observeProgress is the engine's Observed callback.
func (a *App) observeProgress(id int64, st acquire.Status) {
	now := a.Store.Clock()
	b := a.progress()
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.byID[id]
	if s == nil || s.job != st.ID {
		s = &progressSample{job: st.ID, first: st.Progress, firstAt: now}
		b.byID[id] = s
	}
	s.last, s.lastAt = st, now
	// The book holds at most the acquisitions polled since start-up; a
	// generous bound keeps a long-running process from growing it forever.
	if len(b.byID) > 10_000 {
		for k, v := range b.byID {
			if v.lastAt.Before(now.Add(-24 * time.Hour)) {
				delete(b.byID, k)
			}
		}
	}
}

// AcquisitionProgress returns what the last poll said about an
// acquisition's backend job, if it was polled since start-up.
func (a *App) AcquisitionProgress(id int64) (Progress, bool) {
	b := a.progress()
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.byID[id]
	if s == nil {
		return Progress{}, false
	}
	p := Progress{BackendState: string(s.last.State), Fraction: clamp01(s.last.Progress), Size: s.last.Size, At: s.lastAt}
	if p.Size > 0 {
		p.Downloaded = int64(float64(p.Size) * p.Fraction)
	}
	if gained, took := p.Fraction-s.first, s.lastAt.Sub(s.firstAt); gained > 0 && took > 0 && p.Fraction < 1 {
		eta := int64(took.Seconds() * (1 - p.Fraction) / gained)
		p.ETASeconds = &eta
	}
	return p, true
}

func clamp01(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	}
	return v
}
