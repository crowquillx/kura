package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// Settings of ani.zip's file-record channel (ADR 0023).
const (
	SettingAniZipFileLookups = "metadata.anizip.file_lookups"
	SettingAniZipFilesURL    = "metadata.anizip.files_url"
	SettingAniZipFilesBudget = "metadata.anizip.files_daily_budget"
)

const (
	// ProviderAniZipFiles is the provenance of an anidb_file evidence row
	// whose record ani.zip's file API returned.
	ProviderAniZipFiles = "anizip-files"
	// MaxAniZipFilesBudget bounds the daily budget an operator may set.
	MaxAniZipFilesBudget = 5000
	// anizipLookupBatch bounds the requests of one job run: at one request
	// a second it holds a worker slot for about twenty seconds.
	anizipLookupBatch = 20
	// anizipUnresolvedRetry is the wait before a kept record's episode IDs
	// are translated again. Nothing is sent to the file API for it.
	anizipUnresolvedRetry = time.Hour
	// anizipFilesChannel is the row of anidb_state that holds the limiter
	// state of the file API.
	anizipFilesChannel = "anizip_files"
)

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: SettingAniZipFileLookups, Type: "bool", Default: true,
			Description: "Ask ani.zip's file-record API for the AniDB file record of a file whose ED2K hash an index supplied, before AniDB's UDP API is asked; AniDB is then asked only about hashes ani.zip does not know. Needs metadata.anizip.enabled. The API is unofficial; the author of the one program known to use it calls it semi-private. Off, file lookups go to AniDB alone."},
		SettingDef{Key: SettingAniZipFilesURL, Type: "url", Default: anizip.DefaultFilesURL,
			Description: "Base URL of ani.zip's file-record API."},
		SettingDef{Key: SettingAniZipFilesBudget, Type: "int", Default: anizip.DefaultFilesDailyBudget, Min: 1, Max: MaxAniZipFilesBudget,
			Description: "Most requests to ani.zip's file-record API per UTC day. A request is one hash; requests are at least one second apart."},
	)
}

// anizipFilesState holds the client of the file API between jobs.
type anizipFilesState struct {
	mu     sync.Mutex
	stamp  string
	client *anizip.Files
}

func (s anidbStore) LoadFilesState(ctx context.Context) ([]byte, error) {
	return s.LoadState(ctx, anizipFilesChannel)
}

// PeekFilesState is LoadFilesState for a status report (anizip.FilesPeeker).
func (s anidbStore) PeekFilesState(ctx context.Context) ([]byte, error) {
	return s.PeekState(ctx, anizipFilesChannel)
}

func (s anidbStore) SaveFilesState(ctx context.Context, value []byte) error {
	return s.SaveState(ctx, anizipFilesChannel, value)
}

// aniZipFilesOn reports whether the file channel may send anything: the
// binary names a host for it (tests name none unless they bring a fake),
// ani.zip is enabled, and the channel's own switch is on.
func (a *App) aniZipFilesOn(ctx context.Context) bool {
	return a.opts.Metadata.AniZipFilesURL != "" && a.SettingBool(ctx, SettingAniZipEnabled) && a.SettingBool(ctx, SettingAniZipFileLookups)
}

// anizipFiles returns the client of the file API for the current settings.
// It is built even while the channel is off, so that the status can be
// read; callers that send check aniZipFilesOn first.
func (a *App) anizipFiles(ctx context.Context) *anizip.Files {
	base := a.opts.Metadata.AniZipFilesURL
	if v, _ := a.settingValue(ctx, SettingAniZipFilesURL).(string); base != "" && v != "" && v != anizip.DefaultFilesURL {
		base = v
	}
	allow := a.SettingBool(ctx, SettingAllowPrivate)
	budget := int(a.SettingInt(ctx, SettingAniZipFilesBudget))
	stamp := fmt.Sprintf("%s|%v|%d", base, allow, budget)
	st := &a.azFiles
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.client == nil || st.stamp != stamp {
		c := anizip.NewFiles(anizip.FilesConfig{BaseURL: base, AllowPrivate: allow, Version: Version, DailyBudget: budget,
			OnRequest: func(status int, err error) {
				outcome := "ok"
				// A 404 is the API's ordinary "no record".
				if err != nil || status == 0 || (status >= 400 && status != 404) {
					outcome = "error"
				}
				a.CountOutbound("anizip_files", outcome)
			}}, anidbStore{a.Store})
		c.HTTP.Now = func() time.Time { return a.Store.Clock() }
		if a.opts.TuneAniZipFiles != nil {
			a.opts.TuneAniZipFiles(c)
		}
		st.client, st.stamp = c, stamp
	}
	return st.client
}

// AniZipFilesStatus is the state of ani.zip's file-record channel.
type AniZipFilesStatus struct {
	// Enabled is true when the channel may send requests.
	Enabled bool `json:"enabled"`
	// State is "disabled", "ok" or "backoff".
	State string `json:"state"`
	anizip.FilesStatus
	// Lookups counts the lookups by what ani.zip said about them
	// (`pending`, `found`, `not_found`, `no_record`, `mismatch`,
	// `unresolved`), plus `due`.
	Lookups map[string]int64 `json:"lookups"`
}

// AniZipFilesStatus reports the limiter and the queue of the file channel.
// It sends nothing.
func (a *App) AniZipFilesStatus(ctx context.Context) (AniZipFilesStatus, error) {
	out := AniZipFilesStatus{Enabled: a.aniZipFilesOn(ctx), State: "disabled", Lookups: map[string]int64{}}
	var err error
	if out.FilesStatus, err = a.anizipFiles(ctx).Status(ctx); err != nil {
		return out, err
	}
	switch {
	case !out.Enabled:
	case out.BackoffUntil != nil:
		out.State = "backoff"
	default:
		out.State = "ok"
	}
	q := a.Store.R()
	rows, err := q.CountAniZipFileLookupsByState(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Lookups[r.AnizipState] = r.N
	}
	if out.Enabled {
		if out.Lookups["due"], err = q.CountDueAniZipFileLookups(ctx, store.NullString(a.Store.Now())); err != nil {
			return out, err
		}
	} else {
		out.Lookups["due"] = 0
	}
	return out, nil
}

// AniZipLookupResult is the ani.zip part of an anidb_file_lookups job.
type AniZipLookupResult struct {
	Asked    int `json:"asked"`
	Found    int `json:"found"`
	NotFound int `json:"not_found"`
	NoRecord int `json:"no_record"`
	// Mismatch counts records ani.zip returned that are not the file's:
	// another size, another hash, or not readable.
	Mismatch int `json:"mismatch"`
	// Unresolved counts matching records whose episode IDs could not be
	// translated yet; they are kept and tried again.
	Unresolved int `json:"unresolved"`
	// Stopped names why the batch ended early; "" when it ran to its end.
	Stopped string `json:"stopped,omitempty"`
}

// errEIDUnknown reports an AniDB episode ID nothing Kura holds, and no
// ani.zip mapping, can turn into a coordinate.
var errEIDUnknown = errors.New("episode ID not known")

// anizipEID translates an episode ID with ani.zip's mapping of the anime
// the file record names: the stored reply first, and a fresh one when the
// stored reply does not hold the ID (the anime client never asks about the
// same anime twice within twelve hours, whoever calls).
func (a *App) anizipEID(ctx context.Context, aid, eid int) (domain.EpisodeRef, bool) {
	if aid <= 0 || eid <= 0 {
		return domain.EpisodeRef{}, false
	}
	c := a.metaClients(ctx).anizip
	find := func(force bool) (domain.EpisodeRef, bool, bool) {
		r, _ := c.Get(ctx, aid, force)
		if r.Mapping == nil {
			// A cached "no such anime" is worth one more look as well.
			return domain.EpisodeRef{}, false, r.Cached
		}
		for _, e := range r.Mapping.Episodes {
			if e.AniDBEID == eid {
				return domain.EpisodeRef{AID: aid, Kind: domain.EpKind(e.Kind), Number: e.Number}, true, false
			}
		}
		return domain.EpisodeRef{}, false, r.Cached
	}
	ref, ok, stale := find(false)
	if !ok && stale {
		ref, ok, _ = find(true)
	}
	return ref, ok
}

// anizipMatch turns a file record of ani.zip into the match the identifier
// reads. Every episode ID must translate: a record one of whose episodes is
// unknown gives errEIDUnknown and no match, never a guess.
func (r *eidResolver) anizipMatch(ctx context.Context, rec *anizip.FileRecord) (*identify.ExternalMatch, error) {
	m := &identify.ExternalMatch{Provider: ProviderAniZipFiles, FID: rec.ID, ED2K: rec.ED2K, Size: rec.FileSize, Version: rec.Version, Group: rec.GroupTag,
		Label: identify.LabelRecordFromAniZip}
	if m.Group == "" {
		m.Group = rec.GroupName
	}
	type want struct {
		aid, eid, percent int
	}
	wants := []want{{rec.AnimeID, rec.EpisodeID, 100}}
	for _, o := range rec.Relations {
		aid := o.AnimeID
		if aid == 0 {
			aid = rec.AnimeID
		}
		pct := o.EndPercent - o.StartPercent
		if o.EpisodeID == rec.EpisodeID {
			wants[0].percent = pct
			continue
		}
		wants = append(wants, want{aid, o.EpisodeID, pct})
	}
	seen := map[domain.EpisodeRef]bool{}
	for _, w := range wants {
		if w.eid <= 0 {
			return nil, fmt.Errorf("%w: file record %d names no episode", errEIDUnknown, rec.ID)
		}
		ref, ok := r.local(ctx, w.eid)
		if ok && w.aid > 0 && ref.AID != w.aid {
			// What Kura holds puts the episode under another anime than the
			// record does. Neither is taken on trust.
			return nil, fmt.Errorf("%w: episode %d of file record %d belongs to anime %d here and to anime %d in the record", errEIDUnknown, w.eid, rec.ID, ref.AID, w.aid)
		}
		if !ok {
			if ref, ok = r.a.anizipEID(ctx, w.aid, w.eid); !ok {
				return nil, fmt.Errorf("%w: episode %d of anime %d (file record %d)", errEIDUnknown, w.eid, w.aid, rec.ID)
			}
		}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		m.Refs = append(m.Refs, ref)
		m.Episodes = append(m.Episodes, identify.ExternalEpisode{Ref: ref, EID: w.eid, Percent: w.percent})
	}
	return m, nil
}

// runAniZipFileLookups is the first half of the file-lookup job: it asks
// ani.zip's file API about the hashes it has not answered for yet, and
// tries again to translate the records it kept. A found record ends the
// lookup: AniDB is never asked about that file.
func (a *App) runAniZipFileLookups(ctx context.Context, j worker.Job, targets map[lookupKey][]int64, manualOnly map[lookupKey]bool,
	resolver *eidResolver, reident map[int64]bool) (AniZipLookupResult, error) {
	var res AniZipLookupResult
	files := a.anizipFiles(ctx)
	q := a.Store.Q()
	due, err := q.ListDueAniZipFileLookups(ctx, db.ListDueAniZipFileLookupsParams{Now: store.NullString(a.Store.Now()), Max: anizipLookupBatch})
	if err != nil {
		return res, err
	}
	for _, row := range due {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		k := lookupKey{row.Ed2k, row.Size}
		if manualOnly[k] || len(targets[k]) == 0 {
			continue // nothing left that the answer could change
		}
		now := store.NullString(a.Store.Now())
		set := db.SetAniZipFileLookupOutcomeParams{Now: now, Record: "{}", Ed2k: row.Ed2k, Size: row.Size}
		// A record kept earlier is not asked for a second time.
		var rec *anizip.FileRecord
		if row.AnizipState == "unresolved" {
			var kept anizip.FileRecord
			if json.Unmarshal([]byte(row.AnizipRecord), &kept) == nil && kept.ID > 0 {
				rec = &kept
			}
		}
		if rec == nil {
			var be *anizip.FilesBackoffError
			rec, err = files.ByED2K(ctx, row.Ed2k)
			switch {
			case errors.Is(err, anizip.ErrDisabled):
				res.Stopped = "disabled"
			case errors.Is(err, anizip.ErrFilesBudget):
				res.Stopped = "daily_budget_used"
			case errors.As(err, &be):
				res.Stopped = "backoff"
			case err != nil && ctx.Err() != nil:
				return res, ctx.Err()
			case errors.Is(err, anizip.ErrFileNotFound):
				// Asked again on the schedule the UDP side uses, which ends.
				set.Asked, set.State = 1, "not_found"
				if int(row.AnizipAttempts) < len(FileLookupSchedule) {
					set.NextAttemptAt = store.NullString(store.FormatTime(a.Store.Clock().Add(FileLookupSchedule[row.AnizipAttempts])))
					res.NotFound++
				} else {
					set.State = "no_record"
					res.NoRecord++
				}
			case errors.Is(err, anizip.ErrFileReply):
				set.Asked, set.State, set.Note = 1, "mismatch", "ani.zip's answer is not a file record Kura can read"
				res.Mismatch++
			case err != nil:
				a.Log.Warn("ani.zip file lookup failed", "error", err)
				res.Stopped = "error"
			default:
				set.Asked = 1
			}
			if res.Stopped != "" {
				break
			}
			res.Asked++
		}
		if rec != nil {
			recJSON, _ := json.Marshal(rec)
			set.Record = string(recJSON)
			switch {
			case rec.FileSize != row.Size:
				// Not this file, whatever the hash says.
				set.State, set.Note = "mismatch", fmt.Sprintf("ani.zip's file record %d has size %d; the file has %d", rec.ID, rec.FileSize, row.Size)
				res.Mismatch++
			case rec.ED2K != row.Ed2k:
				set.State, set.Note = "mismatch", fmt.Sprintf("ani.zip's file record %d carries another ED2K than the one asked for", rec.ID)
				res.Mismatch++
			default:
				match, merr := resolver.anizipMatch(ctx, rec)
				if merr != nil {
					if ctx.Err() != nil {
						return res, ctx.Err()
					}
					// Kept, and tried again later: AniDB is not asked about a
					// file ani.zip has a record for.
					set.State, set.Note = "unresolved", merr.Error()
					set.NextAttemptAt = store.NullString(store.FormatTime(a.Store.Clock().Add(anizipUnresolvedRetry)))
					res.Unresolved++
					break
				}
				matchJSON, _ := json.Marshal(match)
				if err := a.Store.Tx(ctx, func(tq *db.Queries) error {
					if err := tq.SetAniZipFileLookupFound(ctx, db.SetAniZipFileLookupFoundParams{Now: now, Fid: sql.NullInt64{Int64: int64(rec.ID), Valid: true},
						Asked: set.Asked, Record: string(recJSON), Match: string(matchJSON), Ed2k: row.Ed2k, Size: row.Size}); err != nil {
						return err
					}
					return a.Store.Emit(ctx, tq, "anidb.file_found", map[string]any{"fid": rec.ID, "aid": rec.AnimeID, "eid": rec.EpisodeID, "size": rec.FileSize,
						"deprecated": false, "assets": targets[k], "label": identify.LabelRecordFromAniZip, "source": ProviderAniZipFiles})
				}); err != nil {
					return res, err
				}
				res.Found++
				for _, id := range targets[k] {
					reident[id] = true
				}
				_ = j.Beat(ctx)
				continue
			}
		}
		if len(set.Note) > 300 {
			set.Note = set.Note[:300]
		}
		if err := q.SetAniZipFileLookupOutcome(ctx, set); err != nil {
			return res, err
		}
		_ = j.Beat(ctx)
	}
	return res, nil
}
