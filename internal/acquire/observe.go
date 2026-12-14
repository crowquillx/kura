package acquire

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"

	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store/db"
)

// listing is what one backend said about its jobs in Kura's category, read
// once per reconciliation pass.
type listing struct {
	read bool
	jobs map[string]State // by lower-case job ID
}

// pollListings asks each backend that submits jobs for its list, once. A
// backend Kura only reads (a manual directory), or one that cannot be
// asked, gets no listing, and its acquisitions are observed with one Stat
// per file as before.
func (e *Engine) pollListings(ctx context.Context, backendIDs []int64, rep *ReconcileReport) map[int64]*listing {
	out := map[int64]*listing{}
	if e.Backend == nil {
		return out
	}
	for _, id := range backendIDs {
		b, cfg, err := e.Backend(ctx, id)
		if err != nil || !b.Capabilities().Submit {
			continue
		}
		jobs, err := b.List(ctx, cfg.Category)
		if err != nil {
			e.log().Warn("the backend's job list could not be read; its acquisitions are observed with a stat per file in this pass", "backend_id", id, "error", err)
			continue
		}
		rep.Listings++
		l := &listing{read: true, jobs: map[string]State{}}
		for _, j := range jobs {
			l.jobs[strings.ToLower(string(j.ID))] = j.State
		}
		out[id] = l
	}
	return out
}

// listedAs is the state of the acquisition's job in its backend's listing:
// "" when no listing was read, StateGone when the listing does not hold it.
func listedAs(listings map[int64]*listing, a db.Acquisition) State {
	if !a.BackendID.Valid {
		return ""
	}
	l := listings[a.BackendID.Int64]
	if l == nil || !l.read {
		return ""
	}
	if s, ok := l.jobs[strings.ToLower(a.JobID)]; ok && a.JobID != "" {
		return s
	}
	return StateGone
}

// dirObserve observes the files of an acquisition whose backend's listing
// was read with one ReadDir per folder, shared by every acquisition in the
// pass, instead of one Stat per file. A Stat on a debrid mount can make the
// mount ask its provider about that one file; a folder listing is one
// question, and it is what the mount itself last saw.
//
// The listing is recorded with the observation and never decides presence:
// Decypharr's queue and the debrid mount are separate records (a Forget
// drops the queue entry and keeps the content), so a job the backend no
// longer lists whose files are there is present, and a job it still lists
// whose files are gone is missing.
//
// Acquisitions without a read listing fall back to stat.
func (e *Engine) dirObserve(ctx context.Context, probe func(int64) bool, rootOf map[int64]db.StorageRoot, listings map[int64]*listing,
	stat func(db.Acquisition, []db.MediaAsset) observation, rep *ReconcileReport) func(db.Acquisition, []db.MediaAsset) observation {
	type dir struct {
		names map[string]bool
		err   error
	}
	dirs := map[string]*dir{}
	read := func(p string) *dir {
		if d, ok := dirs[p]; ok {
			return d
		}
		d := &dir{}
		entries, err := e.FS.ReadDir(ctx, p)
		rep.DirReads++
		if err != nil {
			d.err = err
		} else {
			d.names = make(map[string]bool, len(entries))
			for _, en := range entries {
				d.names[en.Name] = true
			}
		}
		dirs[p] = d
		return d
	}
	return func(a db.Acquisition, assets []db.MediaAsset) observation {
		job := listedAs(listings, a)
		if job == "" {
			return stat(a, assets)
		}
		o := observation{job: job}
		for _, as := range assets {
			if as.State == importer.StateRetired {
				continue
			}
			if !probe(as.StorageRootID) {
				return observation{mountDown: true, job: job}
			}
			full := path.Join(rootOf[as.StorageRootID].Path, as.RelPath)
			d := read(path.Dir(full))
			switch {
			case d.err == nil && d.names[path.Base(full)]:
				o.present = append(o.present, as)
			case d.err == nil, errors.Is(d.err, fs.ErrNotExist):
				o.missing = append(o.missing, as)
			default:
				return observation{mountDown: true, job: job} // a timeout or an I/O error is the mount, not the file
			}
		}
		return o
	}
}
