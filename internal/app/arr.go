package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/arr"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// Arr instances and the sync of quality profiles from them (ADR 0024).

const (
	// UseArrKey is the use a stored Arr API key is sealed for.
	UseArrKey = "arr.api_key"
	// KindArrSync is the job that syncs every profile linked to an Arr
	// instance again.
	KindArrSync = "arr_sync"
	// SettingArrSyncHours is the interval of that job.
	SettingArrSyncHours = "arr.sync_interval_hours"
)

func init() {
	JobKinds = append(JobKinds, KindArrSync)
	SettingDefs = append(SettingDefs, SettingDef{Key: SettingArrSyncHours, Type: "int", Default: 24, Min: 0, Max: 8760,
		Description: "Hours between syncs of the quality profiles that take their scoring from a Sonarr instance. 0 disables the scheduled sync; a sync can still be started by hand."})
}

// ErrArrProfileName reports a Sonarr profile name that cannot be the name
// of a Kura profile.
var ErrArrProfileName = errors.New("the Sonarr profile's name cannot be used as a profile name here; give one")

// ErrArrNoSource reports a sync of a profile that names no instance while
// none, or more than one, is registered.
var ErrArrNoSource = errors.New("name the Arr source to sync from")

// ErrArrLinkChanged reports that a profile was unlinked, or linked to
// something else, while its sync waited for the instance.
var ErrArrLinkChanged = errors.New("the profile's Arr link changed during the sync; nothing was stored")

// ArrConfig turns a stored row into a client configuration. The key is
// still sealed.
func ArrConfig(r db.ArrSource) arr.Config {
	return arr.Config{Name: r.Name, Kind: r.Kind, BaseURL: r.BaseUrl, APIKey: r.ApiKey}
}

// ArrClient builds the client of an instance.
func (a *App) ArrClient(ctx context.Context, r db.ArrSource) *arr.Client {
	cfg := ArrConfig(r)
	cfg.APIKey = a.OpenSecret(UseArrKey, cfg.APIKey)
	c := arr.New(cfg, a.SettingBool(ctx, SettingAllowPrivate))
	c.HTTP().OnAttempt = func(status int, err error) {
		outcome := "ok"
		if err != nil || status >= 400 {
			outcome = "error"
		}
		a.CountOutbound("arr", outcome)
	}
	if a.opts.TuneArr != nil {
		a.opts.TuneArr(c)
	}
	return c
}

// ArrSyncOptions select what a sync reads.
type ArrSyncOptions struct {
	// Source is the name of the instance; empty means the one the profile
	// is linked to, or the only one there is.
	Source string
	// ArrProfile is the quality profile of the instance, by name or ID;
	// empty means the one the profile is linked to, or the source's own.
	ArrProfile string
	// DryRun fetches and compares, and stores nothing.
	DryRun bool
}

// ArrSyncResult is the outcome of one sync.
type ArrSyncResult struct {
	ProfileID    int64  `json:"profile_id"`
	Profile      string `json:"profile"`
	Source       string `json:"source"`
	ArrProfile   string `json:"arr_profile"`
	ArrProfileID int    `json:"arr_profile_id"`
	DryRun       bool   `json:"dry_run"`
	// Stored is true when the profile document was rewritten.
	Stored  bool     `json:"stored"`
	Created bool     `json:"created"`
	Diff    arr.Diff `json:"diff"`
	Summary []string `json:"summary"`
	// SeaDexFormats are the formats Kura's SeaDex marks resolve to; an
	// empty name means the profile has none of the configured ones.
	SeaDexFormats map[string]string `json:"seadex_formats"`
}

func (a *App) arrSourceFor(ctx context.Context, q *db.Queries, name string, link *db.QualityProfileArr) (db.ArrSource, error) {
	switch {
	case name != "":
		row, err := q.GetArrSourceByName(ctx, name)
		if errors.Is(err, sql.ErrNoRows) {
			return row, fmt.Errorf("no Arr source named %q", name)
		}
		return row, err
	case link != nil:
		return q.GetArrSource(ctx, link.SourceID)
	}
	rows, err := q.ListArrSources(ctx)
	if err != nil {
		return db.ArrSource{}, err
	}
	if len(rows) != 1 {
		return db.ArrSource{}, fmt.Errorf("%w: %d are registered", ErrArrNoSource, len(rows))
	}
	return rows[0], nil
}

func arrResult(res *ArrSyncResult, old *quality.Arr, section quality.Arr) {
	res.Source, res.ArrProfile, res.ArrProfileID = section.Source.Instance, section.Source.ProfileName, section.Source.ProfileID
	res.Diff = arr.Compare(old, section)
	res.Summary = res.Diff.Lines()
	best, alt, remux := section.SeaDexFormats()
	res.SeaDexFormats = map[string]string{"best": best, "alt": alt, "remux": remux}
}

// SyncArrProfile reads the Sonarr profile a Kura profile is linked to and
// replaces the profile's arr section with it. Every other field of the
// profile keeps its value. A failure changes nothing but the sync status:
// the last good section stays in use.
func (a *App) SyncArrProfile(ctx context.Context, profileID int64, opt ArrSyncOptions) (ArrSyncResult, error) {
	q := a.Store.Q()
	res := ArrSyncResult{ProfileID: profileID, DryRun: opt.DryRun}
	row, err := q.GetQualityProfile(ctx, profileID)
	if err != nil {
		return res, err
	}
	res.Profile = row.Name
	p, err := quality.ParseProfile([]byte(row.Document))
	if err != nil {
		return res, fmt.Errorf("the stored profile is not valid: %w", err)
	}
	var link *db.QualityProfileArr
	if l, err := q.GetArrLink(ctx, profileID); err == nil {
		link = &l
	} else if !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}
	src, err := a.arrSourceFor(ctx, q, opt.Source, link)
	if err != nil {
		return res, err
	}
	ref := opt.ArrProfile
	if ref == "" && link != nil && link.SourceID == src.ID {
		ref = link.ArrProfile
	}
	stored := ref
	if ref == "" {
		ref = src.Profile
	}
	res.Source = src.Name
	now := a.Store.Clock()
	section, err := a.ArrClient(ctx, src).Fetch(ctx, ref, p.Arr, now)
	if err != nil {
		if link != nil && !opt.DryRun && ctx.Err() == nil {
			if serr := q.SetArrLinkResult(ctx, db.SetArrLinkResultParams{LastAttemptAt: sql.NullString{String: a.Store.Now(), Valid: true},
				LastError: err.Error(), ProfileID: profileID}); serr != nil {
				return res, serr
			}
		}
		return res, err
	}
	arrResult(&res, p.Arr, section)
	if opt.DryRun {
		return res, nil
	}
	stamp := sql.NullString{String: a.Store.Now(), Valid: true}
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		// Read again: the fetch may have taken a while, and the profile may
		// have been unlinked or edited under it. The SeaDex mapping is
		// Kura's own.
		if link != nil && opt.Source == "" && opt.ArrProfile == "" {
			l, err := q.GetArrLink(ctx, profileID)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && (l.SourceID != link.SourceID || l.ArrProfile != link.ArrProfile)) {
				return ErrArrLinkChanged
			}
			if err != nil {
				return err
			}
		}
		row, err := q.GetQualityProfile(ctx, profileID)
		if err != nil {
			return err
		}
		p, err := quality.ParseProfile([]byte(row.Document))
		if err != nil {
			return fmt.Errorf("the stored profile is not valid: %w", err)
		}
		if p.Arr != nil {
			section.SeaDex = p.Arr.SeaDex
		}
		res.Profile = row.Name
		arrResult(&res, p.Arr, section)
		if err := q.UpsertArrLink(ctx, db.UpsertArrLinkParams{ProfileID: profileID, SourceID: src.ID, ArrProfile: stored}); err != nil {
			return err
		}
		result := db.SetArrLinkResultParams{LastAttemptAt: stamp, LastSuccessAt: stamp, ProfileID: profileID}
		if res.Diff.Changed {
			p.Arr = &section
			doc, err := json.Marshal(p)
			if err != nil {
				return err
			}
			if _, err := q.UpdateQualityProfile(ctx, db.UpdateQualityProfileParams{Name: row.Name, SchemaVersion: int64(p.SchemaVersion), Document: string(doc),
				UpdatedAt: stamp.String, ID: profileID}); err != nil {
				return err
			}
			result.LastChangedAt = stamp
			if err := a.Store.Emit(ctx, q, "quality_profile.arr_synced", arrEvent(res)); err != nil {
				return err
			}
		}
		return q.SetArrLinkResult(ctx, result)
	})
	res.Stored = err == nil && res.Diff.Changed
	return res, err
}

func arrEvent(res ArrSyncResult) map[string]any {
	d := res.Diff
	return map[string]any{"profile_id": res.ProfileID, "name": res.Profile, "source": res.Source, "arr_profile": res.ArrProfile, "first": d.First,
		"formats": d.Formats, "formats_added": len(d.FormatsAdded), "formats_removed": len(d.FormatsRemoved), "formats_changed": len(d.FormatsChanged),
		"score_changes": d.ScoreChanges, "settings": d.Settings, "qualities_changed": d.QualitiesChanged, "skipped": len(d.Skipped)}
}

// CreateProfileFromArr makes a new Kura profile whose scoring is a Sonarr
// profile: Kura's default for every typed field, and the arr section.
func (a *App) CreateProfileFromArr(ctx context.Context, name string, opt ArrSyncOptions) (ArrSyncResult, error) {
	q := a.Store.Q()
	res := ArrSyncResult{Profile: name, DryRun: opt.DryRun, Created: !opt.DryRun}
	src, err := a.arrSourceFor(ctx, q, opt.Source, nil)
	if err != nil {
		return res, err
	}
	ref := opt.ArrProfile
	if ref == "" {
		ref = src.Profile
	}
	section, err := a.ArrClient(ctx, src).Fetch(ctx, ref, nil, a.Store.Clock())
	if err != nil {
		return res, err
	}
	p := quality.Default()
	arrResult(&res, nil, section)
	if name == "" {
		name = strings.TrimSpace(section.Source.ProfileName)
		if n := len(name); n == 0 || n > 64 {
			return res, ErrArrProfileName
		}
	}
	res.Profile = name
	if opt.DryRun {
		return res, nil
	}
	p.Arr = &section
	doc, err := json.Marshal(p)
	if err != nil {
		return res, err
	}
	now := a.Store.Now()
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		id, err := q.InsertQualityProfile(ctx, db.InsertQualityProfileParams{Name: name, SchemaVersion: int64(p.SchemaVersion), Document: string(doc), CreatedAt: now, UpdatedAt: now})
		if err != nil {
			return err
		}
		res.ProfileID = id
		if err := q.UpsertArrLink(ctx, db.UpsertArrLinkParams{ProfileID: id, SourceID: src.ID, ArrProfile: opt.ArrProfile}); err != nil {
			return err
		}
		stamp := sql.NullString{String: now, Valid: true}
		if err := q.SetArrLinkResult(ctx, db.SetArrLinkResultParams{LastAttemptAt: stamp, LastSuccessAt: stamp, LastChangedAt: stamp, ProfileID: id}); err != nil {
			return err
		}
		if err := a.Store.Emit(ctx, q, "quality_profile.changed", map[string]any{"profile_id": id, "name": name, "change": "created"}); err != nil {
			return err
		}
		return a.Store.Emit(ctx, q, "quality_profile.arr_synced", arrEvent(res))
	})
	res.Stored = err == nil
	return res, err
}

// ArrLinkStatus is the sync state of one profile, for the API and the
// command line.
type ArrLinkStatus struct {
	ProfileID     int64  `json:"profile_id"`
	Profile       string `json:"profile"`
	SourceID      int64  `json:"source_id"`
	Source        string `json:"source"`
	ArrProfile    string `json:"arr_profile"`
	LastAttemptAt string `json:"last_attempt_at,omitempty"`
	LastSuccessAt string `json:"last_success_at,omitempty"`
	LastChangedAt string `json:"last_changed_at,omitempty"`
	LastError     string `json:"last_error"`
	// State is "ok", "failing" (the last attempt failed; the last good
	// copy is in use) or "never" (no sync has worked yet).
	State string `json:"state"`
}

// ArrLinks lists the profiles that are synced from an instance.
func (a *App) ArrLinks(ctx context.Context) ([]ArrLinkStatus, error) {
	q := a.Store.R()
	links, err := q.ListArrLinks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ArrLinkStatus, 0, len(links))
	for _, l := range links {
		st := ArrLinkStatus{ProfileID: l.ProfileID, SourceID: l.SourceID, ArrProfile: l.ArrProfile, LastAttemptAt: l.LastAttemptAt.String,
			LastSuccessAt: l.LastSuccessAt.String, LastChangedAt: l.LastChangedAt.String, LastError: l.LastError, State: "ok"}
		switch {
		case l.LastError != "":
			st.State = "failing"
		case !l.LastSuccessAt.Valid:
			st.State = "never"
		}
		if p, err := q.GetQualityProfile(ctx, l.ProfileID); err == nil {
			st.Profile = p.Name
		}
		if s, err := q.GetArrSource(ctx, l.SourceID); err == nil {
			st.Source = s.Name
		}
		out = append(out, st)
	}
	return out, nil
}

// ArrHealth is the short form of the sync state for the health document. A
// failing sync does not make Kura unhealthy: the last good copy is in use.
type ArrHealth struct {
	Profiles int `json:"synced_profiles"`
	Failing  int `json:"failing"`
}

// ArrHealth counts the linked profiles and the ones whose last sync failed.
func (a *App) ArrHealth(ctx context.Context) ArrHealth {
	var h ArrHealth
	links, err := a.ArrLinks(ctx)
	if err != nil {
		return h
	}
	for _, l := range links {
		h.Profiles++
		if l.State == "failing" {
			h.Failing++
		}
	}
	return h
}

// UnlinkArrProfile ends the sync of a profile. With removeSection the
// profile goes back to Kura's own model; without, it keeps the last copy
// and is simply not refreshed.
func (a *App) UnlinkArrProfile(ctx context.Context, profileID int64, removeSection bool) error {
	return a.Store.Tx(ctx, func(q *db.Queries) error {
		row, err := q.GetQualityProfile(ctx, profileID)
		if err != nil {
			return err
		}
		if _, err := q.DeleteArrLink(ctx, profileID); err != nil {
			return err
		}
		if !removeSection {
			return nil
		}
		p, err := quality.ParseProfile([]byte(row.Document))
		if err != nil {
			return err
		}
		p.Arr = nil
		doc, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := q.UpdateQualityProfile(ctx, db.UpdateQualityProfileParams{Name: row.Name, SchemaVersion: int64(p.SchemaVersion), Document: string(doc),
			UpdatedAt: a.Store.Now(), ID: profileID}); err != nil {
			return err
		}
		return a.Store.Emit(ctx, q, "quality_profile.changed", map[string]any{"profile_id": profileID, "name": row.Name, "change": "updated"})
	})
}

// ArrSyncReport is the stored result of the scheduled job.
type ArrSyncReport struct {
	Profiles int      `json:"profiles"`
	Changed  int      `json:"changed"`
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors"`
}

// EnqueueArrSync queues a sync of every linked profile.
func (a *App) EnqueueArrSync(ctx context.Context) (int64, bool, error) {
	return a.enqueue(ctx, KindArrSync, KindArrSync, struct{}{}, store.EnqueueOptions{MaxAttempts: 1})
}

// runArrSync syncs every linked profile. A profile that fails is reported
// in the result and in its sync status, and an event says so; the job
// itself succeeds, because the last good copy is still in use and the next
// run tries again.
func (a *App) runArrSync(ctx context.Context, _ worker.Job) (any, error) {
	links, err := a.Store.Q().ListArrLinks(ctx)
	if err != nil {
		return nil, err
	}
	rep := ArrSyncReport{Errors: []string{}}
	for _, l := range links {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		rep.Profiles++
		wasFailing := l.LastError != ""
		res, err := a.SyncArrProfile(ctx, l.ProfileID, ArrSyncOptions{})
		switch {
		case errors.Is(err, ErrArrLinkChanged):
			// A person unlinked it meanwhile: not a failure.
		case err != nil:
			rep.Failed++
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %v", strings.TrimSpace(res.Profile+" (profile "+fmt.Sprint(l.ProfileID)+")"), err))
			a.Log.Warn("arr sync failed; the last good copy stays in use", "profile_id", l.ProfileID, "profile", res.Profile, "error", err)
			if !wasFailing {
				if eerr := a.Store.Emit(ctx, a.Store.Q(), "quality_profile.arr_sync_failed", map[string]any{"profile_id": l.ProfileID, "name": res.Profile,
					"source": res.Source, "error": err.Error()}); eerr != nil {
					return rep, eerr
				}
			}
		case res.Stored:
			rep.Changed++
		}
	}
	return rep, nil
}

// arrSchedules runs the sync every arr.sync_interval_hours while a profile
// is linked.
func (a *App) arrSchedules(ctx context.Context) []worker.Schedule {
	hours := a.SettingInt(ctx, SettingArrSyncHours)
	if hours <= 0 {
		return nil
	}
	links, err := a.Store.Q().ListArrLinks(ctx)
	if err != nil || len(links) == 0 {
		return nil
	}
	return []worker.Schedule{{Kind: KindArrSync, DedupeKey: KindArrSync, Payload: struct{}{}, Every: time.Duration(hours) * time.Hour, MaxAttempts: 1}}
}

// SaveArrSource registers an instance, or changes the one of that name. An
// empty apiKey keeps the stored key. It is what the command line uses; the
// API has its own handlers with the same rules.
func (a *App) SaveArrSource(ctx context.Context, name, kind, baseURL, apiKey, profile string) (db.ArrSource, bool, error) {
	q := a.Store.Q()
	name, baseURL = strings.TrimSpace(name), strings.TrimRight(strings.TrimSpace(baseURL), "/")
	row, err := q.GetArrSourceByName(ctx, name)
	created := errors.Is(err, sql.ErrNoRows)
	if err != nil && !created {
		return row, false, err
	}
	if created {
		row = db.ArrSource{Name: name}
	}
	if kind != "" {
		row.Kind = kind
	}
	if baseURL != "" {
		row.BaseUrl = baseURL
	}
	if profile != "" {
		row.Profile = strings.TrimSpace(profile)
	}
	check := ArrConfig(row)
	check.APIKey = apiKey
	if apiKey == "" {
		check.APIKey = a.OpenSecret(UseArrKey, row.ApiKey)
	}
	if err := check.Validate(); err != nil {
		return row, false, err
	}
	if apiKey != "" {
		if row.ApiKey, err = a.SealSecret(UseArrKey, apiKey); err != nil {
			return row, false, err
		}
	}
	now := a.Store.Now()
	change := "updated"
	if created {
		change = "created"
		if row.ID, err = q.InsertArrSource(ctx, db.InsertArrSourceParams{Name: row.Name, Kind: row.Kind, BaseUrl: row.BaseUrl, ApiKey: row.ApiKey,
			Profile: row.Profile, CreatedAt: now, UpdatedAt: now}); err != nil {
			return row, false, err
		}
	} else if _, err := q.UpdateArrSource(ctx, db.UpdateArrSourceParams{Name: row.Name, Kind: row.Kind, BaseUrl: row.BaseUrl, ApiKey: row.ApiKey,
		Profile: row.Profile, UpdatedAt: now, ID: row.ID}); err != nil {
		return row, false, err
	}
	if err := a.Store.Emit(ctx, q, "arr_source.changed", map[string]any{"arr_source_id": row.ID, "name": row.Name, "change": change}); err != nil {
		return row, created, err
	}
	row, err = q.GetArrSource(ctx, row.ID)
	return row, created, err
}

// RemoveArrSource deletes an instance no profile is synced from.
func (a *App) RemoveArrSource(ctx context.Context, name string) error {
	q := a.Store.Q()
	row, err := q.GetArrSourceByName(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no Arr source named %q", name)
	}
	if err != nil {
		return err
	}
	if n, err := q.CountArrLinksOfSource(ctx, row.ID); err != nil {
		return err
	} else if n > 0 {
		return fmt.Errorf("%d quality profile(s) are synced from %q; unlink them first (kura profile unlink-arr)", n, name)
	}
	if _, err := q.DeleteArrSource(ctx, row.ID); err != nil {
		return err
	}
	return a.Store.Emit(ctx, q, "arr_source.changed", map[string]any{"arr_source_id": row.ID, "name": row.Name, "change": "deleted"})
}
