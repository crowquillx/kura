package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// handleHealth is the liveness check. It needs no credential and so says
// little: whether the database answers and whether mapping data is loaded.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	dbState, status, code := "ok", "ok", http.StatusOK
	var one int
	if err := s.app.Store.ReadDB().QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil {
		dbState, status, code = "error", "unavailable", http.StatusServiceUnavailable
	}
	ds := s.app.DataStatus()
	sources := ds.Sources
	if sources == nil {
		sources = []string{}
	}
	// AniDB being in back-off, a ban included, does not make Kura
	// unhealthy: everything else works. It is reported, not signalled.
	return writeJSON(w, code, M{"status": status, "db": dbState, "datasets": M{"loaded": ds.Loaded, "sources": sources}, "version": s.cfg.Version,
		"commit": s.cfg.Commit, "build_date": s.cfg.BuildDate,
		"anidb": s.app.AniDBHealth(ctx), "arr": s.app.ArrHealth(ctx)})
}

func datasetImportDTO(d db.DatasetImport) M {
	return M{"id": d.ID, "source": d.Source, "upstream_ref": d.UpstreamRef, "sha256": d.Sha256, "size": d.Size, "fetched_at": d.FetchedAt,
		"row_counts": rawJSON(d.RowCounts), "status": d.Status, "reject_reason": d.RejectReason, "activated_at": nullStr(d.ActivatedAt)}
}

func (s *Server) handleDatasets(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Datasets().Status(r.Context())
	if err != nil {
		return err
	}
	// Load on demand, so the state shown is the state a scan would get.
	_, _, _ = s.app.Data(r.Context())
	imports := make([]M, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		imports = append(imports, datasetImportDTO(rows[i]))
	}
	sources := []string{}
	for _, src := range datasets.Sources {
		sources = append(sources, src.Name)
	}
	out := M{"state": s.app.DataStatus(), "known_sources": sources, "imports": imports, "total": len(imports)}
	if data, _, err := s.app.Data(r.Context()); err == nil {
		out["stats"] = M{"anime": len(data.Effective.Anime), "segments": len(data.Effective.Segments), "conflicts": len(data.Effective.Conflicts),
			"warnings": len(data.Effective.Warnings)}
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDatasetsUpdate(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Sources []string `json:"sources"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	known := map[string]bool{}
	for _, src := range datasets.Sources {
		known[src.Name] = true
	}
	for _, n := range in.Sources {
		if !known[n] {
			return errField("sources", "unknown source "+n)
		}
	}
	id, created, err := s.app.EnqueueDatasetsUpdate(r.Context(), in.Sources)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
}

func jobDTO(j db.Job) M {
	return M{"id": j.ID, "kind": j.Kind, "dedupe_key": j.DedupeKey, "payload": rawJSON(j.Payload), "state": j.State, "attempts": j.Attempts,
		"max_attempts": j.MaxAttempts, "run_after": j.RunAfter, "lease_until": nullStr(j.LeaseUntil), "last_error": j.LastError,
		"result": rawJSON(j.Result), "created_at": j.CreatedAt, "updated_at": j.UpdatedAt, "finished_at": nullStr(j.FinishedAt)}
}

var jobStates = map[string]bool{"queued": true, "running": true, "succeeded": true, "failed": true, "cancelled": true}

// listJobs returns one page of jobs, newest first. cond is trusted SQL built
// by the caller from fixed fragments; values go in args.
func (s *Server) listJobs(ctx context.Context, cond string, args []any, p page) ([]M, int, error) {
	rd := s.app.Store.ReadDB()
	var total int
	if err := rd.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := rd.QueryContext(ctx, `SELECT id, kind, dedupe_key, payload, state, attempts, max_attempts, run_after, lease_owner, lease_until, lease_epoch,
		last_error, result, created_at, updated_at, finished_at FROM jobs WHERE `+cond+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(append([]any{}, args...), p.Limit, p.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []M{}
	for rows.Next() {
		var j db.Job
		if err := rows.Scan(&j.ID, &j.Kind, &j.DedupeKey, &j.Payload, &j.State, &j.Attempts, &j.MaxAttempts, &j.RunAfter, &j.LeaseOwner, &j.LeaseUntil,
			&j.LeaseEpoch, &j.LastError, &j.Result, &j.CreatedAt, &j.UpdatedAt, &j.FinishedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, jobDTO(j))
	}
	return items, total, rows.Err()
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	where, args := []string{"1=1"}, []any{}
	if v := q.Get("state"); v != "" {
		if !jobStates[v] {
			return errField("state", "one of queued, running, succeeded, failed, cancelled")
		}
		where, args = append(where, "state = ?"), append(args, v)
	}
	if v := q.Get("kind"); v != "" {
		if len(v) > 64 {
			return errField("kind", "too long")
		}
		where, args = append(where, "kind = ?"), append(args, v)
	}
	items, total, err := s.listJobs(r.Context(), strings.Join(where, " AND "), args, p)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, p.envelope(items, total))
}

func (s *Server) jobByID(r *http.Request) (db.Job, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return db.Job{}, err
	}
	j, err := s.app.Store.Q().GetJob(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return j, errNotFound("job")
	}
	return j, err
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) error {
	j, err := s.jobByID(r)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, jobDTO(j))
}

func (s *Server) jobAction(w http.ResponseWriter, r *http.Request, act func(context.Context, int64) error, conflict string) error {
	j, err := s.jobByID(r)
	if err != nil {
		return err
	}
	if err := act(r.Context(), j.ID); err != nil {
		if errors.Is(err, store.ErrJobState) {
			e := errConflict("job_state", conflict)
			e.Details = M{"state": j.State}
			return e
		}
		return err
	}
	if j, err = s.app.Store.Q().GetJob(r.Context(), j.ID); err != nil {
		return err
	}
	s.app.Wake()
	return writeJSON(w, http.StatusOK, jobDTO(j))
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request) error {
	return s.jobAction(w, r, s.app.Store.RetryJob, "only a failed or cancelled job can be retried, and only while no other job does the same work")
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) error {
	return s.jobAction(w, r, s.app.Store.CancelJob, "only a queued or running job can be cancelled")
}

func (s *Server) settingsBody(ctx context.Context) (M, error) {
	values, err := s.app.Settings(ctx)
	if err != nil {
		return nil, err
	}
	items := M{}
	for _, d := range app.SettingDefs {
		items[d.Key] = M{"value": values[d.Key], "default": d.Default, "type": d.Type, "description": d.Description}
		if len(d.Options) > 0 {
			items[d.Key].(M)["options"] = d.Options
		}
	}
	return M{"settings": items}, nil
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) error {
	body, err := s.settingsBody(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, body)
}

// handlePatchSettings takes {"key": value, ...}. Every key must be a known
// setting and every value valid, or nothing is stored.
func (s *Server) handlePatchSettings(w http.ResponseWriter, r *http.Request) error {
	var in map[string]json.RawMessage
	if err := decode(r, &in); err != nil {
		return err
	}
	if len(in) == 0 {
		return errBadRequest("send at least one setting")
	}
	invalid, err := s.app.SetSettings(r.Context(), in)
	if err != nil {
		return err
	}
	if len(invalid) > 0 {
		return errInvalid(invalid)
	}
	body, err := s.settingsBody(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, body)
}

// mediaServerDTO never includes the API key: api_key_set says whether one
// is stored.
func mediaServerDTO(c mediaserver.Config) M {
	return M{"enabled": c.Enabled, "kind": c.Kind, "base_url": c.BaseURL, "api_key_set": c.APIKey != "", "library_id": c.LibraryID, "path_map": c.PathMap}
}

func (s *Server) handleGetMediaServer(w http.ResponseWriter, r *http.Request) error {
	cfg, err := s.app.MediaServer(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, mediaServerDTO(cfg))
}

type mediaServerInput struct {
	Enabled bool   `json:"enabled"`
	Kind    string `json:"kind"`
	BaseURL string `json:"base_url"`
	// APIKey is write-only. Absent or empty keeps the stored key.
	APIKey    string                    `json:"api_key"`
	LibraryID string                    `json:"library_id"`
	PathMap   []mediaserver.PathMapping `json:"path_map"`
	// ClearAPIKey removes the stored key. The media server must be
	// disabled in the same request: an enabled one needs a key.
	ClearAPIKey bool `json:"clear_api_key"`
}

func (in mediaServerInput) config() mediaserver.Config {
	return mediaserver.Config{Enabled: in.Enabled, Kind: in.Kind, BaseURL: strings.TrimRight(in.BaseURL, "/"), APIKey: in.APIKey,
		LibraryID: in.LibraryID, PathMap: in.PathMap}
}

func (s *Server) handlePutMediaServer(w http.ResponseWriter, r *http.Request) error {
	var in mediaServerInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if len(in.APIKey) > 4096 || len(in.BaseURL) > 2048 || len(in.PathMap) > 50 {
		return errBadRequest("a field is too long")
	}
	if in.ClearAPIKey {
		switch {
		case in.APIKey != "":
			return errField("clear_api_key", "cannot be combined with a new key")
		case in.Enabled:
			return errField("clear_api_key", "an enabled media server needs a key; disable it in the same request")
		}
		// A refused request must leave the stored key alone.
		cfg := in.config()
		if cfg.Kind == "" {
			cfg.Kind = "silo"
		}
		if err := cfg.Validate(); err != nil {
			return errInvalid(map[string]string{"media_server": err.Error()})
		}
		// The key first, then the other fields: with no key stored, the
		// empty key of the request has nothing to keep.
		if err := s.app.ClearMediaServerKey(r.Context()); err != nil {
			return err
		}
	}
	if err := s.app.SetMediaServer(r.Context(), in.config()); err != nil {
		return settingsError("media_server", err)
	}
	cfg, err := s.app.MediaServer(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, mediaServerDTO(cfg))
}

// handleTestMediaServer checks the stored configuration, or the one in the
// body when one is sent, without storing anything.
func (s *Server) handleTestMediaServer(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	cfg, err := s.app.MediaServer(ctx)
	if err != nil {
		return err
	}
	var in *mediaServerInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if in != nil {
		stored := cfg.APIKey
		cfg = in.config()
		if cfg.Kind == "" {
			cfg.Kind = "silo"
		}
		if cfg.APIKey == "" {
			cfg.APIKey = stored
		}
	}
	probe := cfg
	probe.Enabled = true
	if err := probe.Validate(); err != nil {
		return errInvalid(map[string]string{"media_server": err.Error()})
	}
	res, err := s.app.CheckMediaServer(ctx, probe)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"ok": res.OK, "status": res.Status, "state": res.State, "detail": res.Detail,
		// Nothing here was checked beyond "the server answered this request".
		"note": "a passing test shows that the server accepted the credential for its scan capability endpoint; it does not show that scans work"})
}

// --- System tasks ---

func systemTaskDTO(t app.SystemTask) M {
	out := M{"key": t.Key, "kind": t.Kind, "name": t.Name, "description": t.Description, "scheduled": t.Scheduled,
		"every_seconds": int64(t.Every / time.Second), "off_reason": t.OffReason, "runnable": t.Runnable, "last_job": nil, "next_run_at": nil}
	if t.Last != nil {
		out["last_job"] = jobDTO(*t.Last)
	}
	if !t.NextAt.IsZero() {
		out["next_run_at"] = store.FormatTime(t.NextAt)
	}
	return out
}

// handleSystemTasks lists the recurring work: what the scheduler's plan
// holds now, with the newest run of each, and the known tasks it does not
// hold, with what would schedule them.
func (s *Server) handleSystemTasks(w http.ResponseWriter, r *http.Request) error {
	tasks, err := s.app.SystemTasks(r.Context())
	if err != nil {
		return err
	}
	items := make([]M, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, systemTaskDTO(t))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}

// handleRunSystemTask queues a task now under its own key: a run already
// queued or running is answered instead of a second one (created false).
func (s *Server) handleRunSystemTask(w http.ResponseWriter, r *http.Request) error {
	key := r.PathValue("key")
	if key == "" || len(key) > 128 {
		return errBadRequest("key must be 1 to 128 characters")
	}
	id, created, err := s.app.RunSystemTask(r.Context(), key)
	switch {
	case errors.Is(err, app.ErrNoSuchTask):
		return errNotFound("task")
	case errors.Is(err, app.ErrTaskNotRunnable):
		return errConflict("task_off", "this task does not apply now; its setting is off or nothing needs it")
	case err != nil:
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
}
