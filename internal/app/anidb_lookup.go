package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/anidb"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// lookupKey is an (ED2K, exact size) pair an index supplied for a file.
type lookupKey struct {
	ED2K string
	Size int64
}

// lookupTargets lists, per (ED2K, size) pair, the assets it belongs to: an
// asset counts when a catalogue's file list gave an ED2K for a file of
// exactly the asset's size. manualOnly is true for a pair every asset of
// which a person has decided; AniDB is not asked about those, because the
// answer could change nothing.
func (a *App) lookupTargets(ctx context.Context) (map[lookupKey][]int64, map[lookupKey]bool, error) {
	rows, err := a.Store.Q().ListAssetsWithHints(ctx)
	if err != nil {
		return nil, nil, err
	}
	assets := map[lookupKey][]int64{}
	manualOnly := map[lookupKey]bool{}
	for _, r := range rows {
		if r.Size <= 0 {
			continue
		}
		for _, m := range importer.DecodeHints(r.IdentHints).Manifest {
			ed2k := strings.ToUpper(strings.TrimSpace(m.ED2K))
			if len(ed2k) != 32 || strings.Trim(ed2k, "0123456789ABCDEF") != "" || m.Size != r.Size {
				continue
			}
			k := lookupKey{ed2k, r.Size}
			if _, seen := assets[k]; !seen {
				manualOnly[k] = true
			}
			assets[k] = append(assets[k], r.ID)
			if r.Manual == 0 {
				manualOnly[k] = false
			}
		}
	}
	return assets, manualOnly, nil
}

// eidResolver turns AniDB episode IDs into coordinates without a request
// where it can: stored metadata, the library's episode rows, the datasets.
type eidResolver struct {
	a       *App
	dataset map[int]domain.EpisodeRef
}

func (a *App) newEIDResolver(ctx context.Context) *eidResolver {
	r := &eidResolver{a: a, dataset: map[int]domain.EpisodeRef{}}
	if data, _, err := a.Data(ctx); err == nil {
		for ref, eid := range data.EIDs {
			if eid > 0 {
				r.dataset[eid] = ref
			}
		}
	}
	return r
}

func (r *eidResolver) local(ctx context.Context, eid int) (domain.EpisodeRef, bool) {
	q := r.a.Store.Q()
	if e, err := q.GetAniDBEpisode(ctx, int64(eid)); err == nil {
		return domain.EpisodeRef{AID: int(e.Aid), Kind: domain.EpKind(e.Kind), Number: int(e.Number)}, true
	}
	if e, err := q.GetEpisodeByEID(ctx, sql.NullInt64{Int64: int64(eid), Valid: true}); err == nil && e.AnidbAid.Valid {
		return domain.EpisodeRef{AID: int(e.AnidbAid.Int64), Kind: domain.EpKind(e.Kind), Number: int(e.Number)}, true
	}
	ref, ok := r.dataset[eid]
	return ref, ok
}

// matchOf turns a file record into the match the identifier reads: the
// primary episode and the "other episodes", as coordinates with AniDB's
// percentages. An episode ID nothing local knows is asked for with one
// EPISODE command each.
func (r *eidResolver) matchOf(ctx context.Context, udp *anidb.UDP, rec *anidb.FileRecord) (*identify.ExternalMatch, error) {
	m := &identify.ExternalMatch{Provider: ProviderAniDBUDP, FID: rec.FID, ED2K: rec.ED2K, Size: rec.Size, Deprecated: rec.Deprecated,
		Version: rec.Version, Group: rec.GroupShort}
	type want struct {
		eid, percent int
	}
	wants := []want{{rec.EID, 100}}
	for _, o := range rec.OtherEpisodes {
		if o.EID == rec.EID {
			wants[0].percent = o.Percent
			continue
		}
		wants = append(wants, want{o.EID, o.Percent})
	}
	seen := map[domain.EpisodeRef]bool{}
	for i, w := range wants {
		if w.eid <= 0 {
			continue
		}
		ref, ok := r.local(ctx, w.eid)
		if !ok && i == 0 && rec.AID > 0 {
			// The record states the primary episode's number itself.
			if kind, n, err := anidb.ParseEpNo(rec.EpNo, ""); err == nil {
				ref, ok = domain.EpisodeRef{AID: rec.AID, Kind: kind, Number: n}, true
			}
		}
		if !ok {
			ep, err := udp.Episode(ctx, w.eid)
			if err != nil {
				return nil, fmt.Errorf("episode %d of file record %d: %w", w.eid, rec.FID, err)
			}
			ref = domain.EpisodeRef{AID: ep.AID, Kind: ep.Kind, Number: ep.Number}
		}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		m.Refs = append(m.Refs, ref)
		m.Episodes = append(m.Episodes, identify.ExternalEpisode{Ref: ref, EID: w.eid, Percent: w.percent})
	}
	if len(m.Refs) == 0 {
		return nil, fmt.Errorf("%w: file record %d names no episode", anidb.ErrProtocol, rec.FID)
	}
	return m, nil
}

// AniDBFile returns the AniDB file record for an ED2K hash and an exact
// size as the match the identifier reads, or nil when AniDB has none. It
// is the lookup behind identify.ExternalIndex.AniDBFile. ani.zip's file API
// is asked first when that channel is on; what it has no usable record for
// goes through the UDP client's limiter like every other packet.
func (a *App) AniDBFile(ctx context.Context, ed2k string, size int64) (*identify.ExternalMatch, error) {
	if a.aniZipFilesOn(ctx) {
		// ani.zip first, as in the scheduled job: a record of this size
		// and hash is the answer, and AniDB is not asked about the file.
		ed2k = strings.ToUpper(strings.TrimSpace(ed2k))
		if rec, err := a.anizipFiles(ctx).ByED2K(ctx, ed2k); err == nil && rec.FileSize == size && rec.ED2K == ed2k {
			return a.newEIDResolver(ctx).anizipMatch(ctx, rec)
		}
	}
	c := a.anidbClients(ctx)
	rec, err := c.udp.File(ctx, size, ed2k)
	if errors.Is(err, anidb.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return a.newEIDResolver(ctx).matchOf(ctx, c.udp, rec)
}

// AniDBLookupJobResult is the stored result of an anidb_file_lookups job.
type AniDBLookupJobResult struct {
	Queued   int `json:"queued"`
	Asked    int `json:"asked"`
	Found    int `json:"found"`
	NotFound int `json:"not_found"`
	NoRecord int `json:"no_record"`
	// Unresolved counts file records whose episodes could not be
	// determined; they are kept and tried again on a schedule.
	Unresolved int `json:"unresolved"`
	// Stopped names why the batch ended early; "" when it ran to its end.
	Stopped   string  `json:"stopped,omitempty"`
	Remaining int64   `json:"remaining"`
	Assets    []int64 `json:"reidentified_assets"`
	RerunJob  int64   `json:"rerun_job,omitempty"`
	// AniZip is what ani.zip's file API was asked first; the counters
	// above are AniDB's UDP API, which is asked only about what ani.zip
	// holds no record for. Remaining counts both.
	AniZip AniZipLookupResult `json:"anizip"`
}

// syncFileLookups creates a pending lookup for every (ED2K, size) pair that
// has none yet.
func (a *App) syncFileLookups(ctx context.Context, targets map[lookupKey][]int64, manualOnly map[lookupKey]bool) (int, error) {
	keys := make([]lookupKey, 0, len(targets))
	for k := range targets {
		if !manualOnly[k] {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].ED2K != keys[j].ED2K {
			return keys[i].ED2K < keys[j].ED2K
		}
		return keys[i].Size < keys[j].Size
	})
	n := 0
	now := a.Store.Now()
	for _, k := range keys {
		rows, err := a.Store.Q().InsertAniDBFileLookup(ctx, db.InsertAniDBFileLookupParams{Ed2k: k.ED2K, Size: k.Size, CreatedAt: now, UpdatedAt: now})
		if err != nil {
			return n, err
		}
		n += int(rows)
	}
	return n, nil
}

func (a *App) runAniDBFileLookups(ctx context.Context, j worker.Job) (any, error) {
	c := a.anidbClients(ctx)
	res := AniDBLookupJobResult{Assets: []int64{}}
	udpOn, zipOn := c.cfg.UDPConfigured() && c.cfg.FileLookups, a.aniZipFilesOn(ctx)
	if !udpOn && !zipOn {
		res.Stopped = "not_configured"
		return res, nil
	}
	targets, manualOnly, err := a.lookupTargets(ctx)
	if err != nil {
		return nil, err
	}
	if res.Queued, err = a.syncFileLookups(ctx, targets, manualOnly); err != nil {
		return nil, err
	}
	q := a.Store.Q()
	resolver := a.newEIDResolver(ctx)
	reident := map[int64]bool{}
	// ani.zip first. What it has a record for never reaches AniDB.
	if zipOn {
		if res.AniZip, err = a.runAniZipFileLookups(ctx, j, targets, manualOnly, resolver, reident); err != nil {
			return nil, err
		}
	}
	var due []db.AnidbFileLookup
	if udpOn {
		if due, err = q.ListDueAniDBFileLookups(ctx, db.ListDueAniDBFileLookupsParams{Now: store.NullString(a.Store.Now()), AnizipFirst: store.Bool(zipOn)}); err != nil {
			return nil, err
		}
		due = usefulLookups(due, targets, manualOnly)
		due = due[:min(len(due), anidbLookupBatch)]
	} else {
		res.Stopped = "udp_not_configured"
	}
	for _, row := range due {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		k := lookupKey{row.Ed2k, row.Size}
		now := store.NullString(a.Store.Now())
		// A record fetched earlier whose episodes could not be resolved
		// then is not asked for a second time.
		var rec *anidb.FileRecord
		if row.Record != "" && row.Record != "{}" {
			var stored anidb.FileRecord
			if json.Unmarshal([]byte(row.Record), &stored) == nil && stored.FID > 0 {
				rec = &stored
			}
		}
		var err error
		if rec == nil {
			rec, err = c.udp.File(ctx, row.Size, row.Ed2k)
			if why, stop := anidbStop(err); stop {
				res.Stopped = why
				break
			}
			res.Asked++
		}
		var multiple *anidb.MultipleFilesError
		switch {
		case errors.Is(err, anidb.ErrNotFound), errors.As(err, &multiple), errors.Is(err, anidb.ErrProtocol):
			// Asked again on a schedule that ends.
			state, next := "not_found", sql.NullString{}
			if int(row.Attempts) < len(FileLookupSchedule) {
				next = store.NullString(store.FormatTime(a.Store.Clock().Add(FileLookupSchedule[row.Attempts])))
				res.NotFound++
			} else {
				state = "no_record"
				res.NoRecord++
			}
			if err := q.SetAniDBFileLookupMissed(ctx, db.SetAniDBFileLookupMissedParams{State: state, Now: now, NextAttemptAt: next, Ed2k: row.Ed2k, Size: row.Size}); err != nil {
				return nil, err
			}
			if !errors.Is(err, anidb.ErrNotFound) {
				a.Log.Warn("AniDB file lookup gave an answer Kura cannot use", "error", err)
			}
		case err != nil:
			return nil, err
		default:
			recJSON, _ := json.Marshal(rec)
			match, merr := resolver.matchOf(ctx, c.udp, rec)
			if merr != nil {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				// Keep the record so FILE is not sent again for it.
				why, stop := anidbStop(merr)
				if !stop && !errors.Is(merr, anidb.ErrNotFound) && !errors.Is(merr, anidb.ErrProtocol) && !errors.Is(merr, anidb.ErrIllegalInput) {
					// EPISODE was not answered, for example because the
					// network is down: that says nothing about this record.
					a.Log.Warn("AniDB episode lookup failed", "fid", rec.FID, "error", merr)
					why, stop = "error", true
				}
				if stop {
					if err := a.keepLookupRecord(ctx, row.Ed2k, row.Size, string(recJSON)); err != nil {
						return nil, err
					}
					res.Stopped = why
				} else {
					a.Log.Warn("AniDB file record could not be mapped to episodes", "fid", rec.FID, "error", merr)
					// The schedule's last wait repeats: local metadata may
					// learn the episode at any time.
					wait := FileLookupSchedule[min(int(row.Attempts), len(FileLookupSchedule)-1)]
					if err := q.SetAniDBFileLookupUnresolved(ctx, db.SetAniDBFileLookupUnresolvedParams{Now: now,
						NextAttemptAt: store.NullString(store.FormatTime(a.Store.Clock().Add(wait))), Record: string(recJSON), Ed2k: row.Ed2k, Size: row.Size}); err != nil {
						return nil, err
					}
					res.Unresolved++
				}
			} else {
				matchJSON, _ := json.Marshal(match)
				if err := a.Store.Tx(ctx, func(tq *db.Queries) error {
					if err := tq.SetAniDBFileLookupFound(ctx, db.SetAniDBFileLookupFoundParams{Now: now, Fid: sql.NullInt64{Int64: int64(rec.FID), Valid: true},
						Deprecated: store.Bool(rec.Deprecated), Record: string(recJSON), Match: string(matchJSON), Ed2k: row.Ed2k, Size: row.Size}); err != nil {
						return err
					}
					return a.Store.Emit(ctx, tq, "anidb.file_found", map[string]any{"fid": rec.FID, "aid": rec.AID, "eid": rec.EID, "size": rec.Size,
						"deprecated": rec.Deprecated, "assets": targets[k], "label": identify.LabelHashFromIndex})
				}); err != nil {
					return nil, err
				}
				res.Found++
				for _, id := range targets[k] {
					reident[id] = true
				}
			}
		}
		if res.Stopped != "" {
			break
		}
		_ = j.Beat(ctx)
	}
	if res.Remaining, err = a.dueFileLookups(ctx, udpOn, zipOn, targets, manualOnly); err != nil {
		return nil, err
	}
	for id := range reident {
		res.Assets = append(res.Assets, id)
	}
	sort.Slice(res.Assets, func(i, j int) bool { return res.Assets[i] < res.Assets[j] })
	if len(res.Assets) > 0 {
		// The identifier reads the found records itself; a manual decision
		// is never replaced by it.
		id, _, err := a.EnqueueIdentifyRerunScope(ctx, importer.Scope{AssetIDs: res.Assets})
		if err != nil {
			return nil, err
		}
		res.RerunJob = id
	}
	return res, nil
}

// usefulLookups leaves out the lookups whose answer could change nothing:
// every file of the pair is gone or was decided by a person.
func usefulLookups(rows []db.AnidbFileLookup, targets map[lookupKey][]int64, manualOnly map[lookupKey]bool) []db.AnidbFileLookup {
	return slices.DeleteFunc(rows, func(r db.AnidbFileLookup) bool {
		k := lookupKey{r.Ed2k, r.Size}
		return manualOnly[k] || len(targets[k]) == 0
	})
}

// dueFileLookups counts the lookups a channel that is on may ask about now.
func (a *App) dueFileLookups(ctx context.Context, udpOn, zipOn bool, targets map[lookupKey][]int64, manualOnly map[lookupKey]bool) (int64, error) {
	q, now := a.Store.Q(), store.NullString(a.Store.Now())
	var n int64
	if udpOn {
		due, err := q.ListDueAniDBFileLookups(ctx, db.ListDueAniDBFileLookupsParams{Now: now, AnizipFirst: store.Bool(zipOn)})
		if err != nil {
			return 0, err
		}
		n += int64(len(usefulLookups(due, targets, manualOnly)))
	}
	if zipOn {
		due, err := q.ListDueAniZipFileLookups(ctx, now)
		if err != nil {
			return 0, err
		}
		n += int64(len(usefulLookups(due, targets, manualOnly)))
	}
	return n, nil
}

// keepLookupRecord stores a fetched file record on a lookup that stays
// pending.
func (a *App) keepLookupRecord(ctx context.Context, ed2k string, size int64, record string) error {
	return a.Store.Q().SetAniDBFileLookupRecord(ctx, db.SetAniDBFileLookupRecordParams{Record: record, UpdatedAt: a.Store.Now(), Ed2k: ed2k, Size: size})
}

func (a *App) runAniDBKeepAlive(ctx context.Context, _ worker.Job) (any, error) {
	sent, err := a.anidbClients(ctx).udp.KeepAlive(ctx)
	if _, stop := anidbStop(err); err != nil && !stop {
		return nil, err
	}
	return map[string]any{"sent": sent}, nil
}

// anidbHandlers are the job handlers of the AniDB integration.
func (a *App) anidbHandlers() map[string]worker.Handler {
	return map[string]worker.Handler{
		KindAniDBMetadata:    a.runAniDBMetadata,
		KindAniDBFileLookups: a.runAniDBFileLookups,
		KindAniDBKeepAlive:   a.runAniDBKeepAlive,
	}
}

// anidbSchedules are the recurring AniDB jobs that apply now. Nothing is
// scheduled while the integration is off or unconfigured, except the file
// lookups, which also run for ani.zip's file channel alone.
func (a *App) anidbSchedules(ctx context.Context) []worker.Schedule {
	cfg, err := a.AniDBSettings(ctx)
	if err != nil {
		return nil
	}
	var out []worker.Schedule
	if a.aniZipFilesOn(ctx) && !(cfg.UDPConfigured() && cfg.FileLookups) {
		out = append(out, worker.Schedule{Kind: KindAniDBFileLookups, DedupeKey: KindAniDBFileLookups, Payload: struct{}{}, Every: AniDBLookupInterval, MaxAttempts: 1})
	}
	if cfg.HTTPConfigured() && cfg.MetadataBackfill {
		out = append(out, worker.Schedule{Kind: KindAniDBMetadata, DedupeKey: KindAniDBMetadata, Payload: anidbMetadataPayload{}, Every: AniDBMetadataInterval, MaxAttempts: 1})
	}
	if cfg.UDPConfigured() && cfg.FileLookups {
		out = append(out, worker.Schedule{Kind: KindAniDBFileLookups, DedupeKey: KindAniDBFileLookups, Payload: struct{}{}, Every: AniDBLookupInterval, MaxAttempts: 1})
	}
	if cfg.UDPConfigured() && cfg.UDPKeepAlive {
		out = append(out, worker.Schedule{Kind: KindAniDBKeepAlive, DedupeKey: KindAniDBKeepAlive, Payload: struct{}{}, Every: AniDBKeepAliveEvery, MaxAttempts: 1})
	}
	return out
}

// EnqueueFileLookups queues the file-lookup job now.
func (a *App) EnqueueFileLookups(ctx context.Context) (int64, bool, error) {
	return a.enqueue(ctx, KindAniDBFileLookups, KindAniDBFileLookups, struct{}{}, store.EnqueueOptions{MaxAttempts: 1})
}
