package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/quality"
	relpkg "github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// seal encrypts a secret for storage. While the key file does not fit the
// database nothing can be sealed, and the request is refused instead of
// storing the secret in clear.
func (s *Server) seal(use, plain string) (string, error) {
	sealed, err := s.app.SealSecret(use, plain)
	if errors.Is(err, app.ErrSecretsLocked) {
		return "", errConflict("secrets_locked", err.Error())
	}
	return sealed, err
}

// settingsError maps the error of a configuration setter: only a value the
// setter refused is reported on the field.
func settingsError(field string, err error) error {
	var bad *app.ErrInvalidSetting
	switch {
	case errors.As(err, &bad):
		return errField(field, bad.Reason)
	case errors.Is(err, app.ErrSecretsLocked):
		return errConflict("secrets_locked", err.Error())
	}
	return err
}

// noDatasets turns "no dataset imported yet" into a 409 with msg; any other
// error stays what it is.
func noDatasets(err error, msg string) error {
	if errors.Is(err, datasets.ErrNoActive) {
		return errConflict("no_datasets", msg)
	}
	return err
}

func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// byID reads the row the path's "id" names; what names it in the 404.
func byID[T any](r *http.Request, what string, get func(context.Context, int64) (T, error)) (T, error) {
	id, err := pathID(r, "id")
	if err != nil {
		var none T
		return none, err
	}
	row, err := get(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return row, errNotFound(what)
	}
	return row, err
}

// --- Indexers ---

// indexerDTO never carries the API key: it is write-only.
func indexerDTO(r db.Indexer) M {
	return M{"id": r.ID, "name": r.Name, "kind": r.Kind, "base_url": r.BaseUrl, "api_key_set": r.ApiKey != "", "enabled": r.Enabled != 0, "rss": r.Rss != 0,
		"priority": r.Priority, "categories": rawJSON(r.Categories), "rate_per_minute": r.RatePerMinute, "rss_last_at": nullStr(r.RssLastAt),
		"rss_last_error": r.RssLastError, "rss_last_items": r.RssLastItems, "rss_last_matched": r.RssLastMatched, "rss_last_grabbed": r.RssLastGrabbed,
		"created_at": r.CreatedAt, "updated_at": r.UpdatedAt}
}

type indexerInput struct {
	Name    *string `json:"name"`
	Kind    *string `json:"kind"`
	BaseURL *string `json:"base_url"`
	// APIKey is write-only. Absent or empty keeps the stored key.
	APIKey        *string `json:"api_key"`
	Enabled       *bool   `json:"enabled"`
	RSS           *bool   `json:"rss"`
	Priority      *int64  `json:"priority"`
	Categories    *[]int  `json:"categories"`
	RatePerMinute *int64  `json:"rate_per_minute"`
}

func (in indexerInput) apply(r *db.Indexer) {
	if in.Name != nil {
		r.Name = strings.TrimSpace(*in.Name)
	}
	if in.Kind != nil {
		r.Kind = *in.Kind
	}
	if in.BaseURL != nil {
		r.BaseUrl = strings.TrimRight(strings.TrimSpace(*in.BaseURL), "/")
	}
	if in.APIKey != nil && *in.APIKey != "" {
		r.ApiKey = *in.APIKey
	}
	if in.Enabled != nil {
		r.Enabled = store.Bool(*in.Enabled)
	}
	if in.RSS != nil {
		r.Rss = store.Bool(*in.RSS)
	}
	if in.Priority != nil {
		r.Priority = *in.Priority
	}
	if in.Categories != nil {
		b, _ := json.Marshal(*in.Categories)
		r.Categories = string(b)
	}
	if in.RatePerMinute != nil {
		r.RatePerMinute = *in.RatePerMinute
	}
}

func validateIndexer(r db.Indexer) error {
	fields := map[string]string{}
	if !nameRe.MatchString(r.Name) {
		fields["name"] = "1 to 64 characters: letters, digits, space, . _ -; starting with a letter or digit"
	}
	if r.RatePerMinute < 1 || r.RatePerMinute > 600 {
		fields["rate_per_minute"] = "must be from 1 to 600"
	}
	if len(r.ApiKey) > 4096 || len(r.BaseUrl) > 2048 {
		fields["base_url"] = "a field is too long"
	}
	if err := app.IndexerConfig(r).Validate(); err != nil && len(fields) == 0 {
		fields["indexer"] = err.Error()
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	return nil
}

func (s *Server) indexerByID(r *http.Request) (db.Indexer, error) {
	return byID(r, "indexer", s.app.Store.Q().GetIndexer)
}

func (s *Server) handleListIndexers(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.R().ListIndexers(r.Context())
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, row := range rows {
		items = append(items, indexerDTO(row))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}

func (s *Server) handleCreateIndexer(w http.ResponseWriter, r *http.Request) error {
	var in indexerInput
	if err := decode(r, &in); err != nil {
		return err
	}
	row := db.Indexer{Enabled: 1, Rss: 1, Categories: "[]", RatePerMinute: 30}
	in.apply(&row)
	if err := validateIndexer(row); err != nil {
		return err
	}
	now := s.app.Store.Now()
	sealed, err := s.seal(app.UseIndexerKey, row.ApiKey)
	if err != nil {
		return err
	}
	id, err := s.app.Store.Q().InsertIndexer(r.Context(), db.InsertIndexerParams{Name: row.Name, Kind: row.Kind, BaseUrl: row.BaseUrl, ApiKey: sealed,
		Enabled: row.Enabled, Rss: row.Rss, Priority: row.Priority, Categories: row.Categories, RatePerMinute: row.RatePerMinute, CreatedAt: now, UpdatedAt: now})
	if isUniqueErr(err) {
		return errField("name", "another indexer has this name")
	}
	if err != nil {
		return err
	}
	row, err = s.app.Store.Q().GetIndexer(r.Context(), id)
	if err != nil {
		return err
	}
	// Names only: a key is never written to the event log.
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "indexer.changed", M{"indexer_id": id, "name": row.Name, "change": "created"}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, indexerDTO(row))
}

func (s *Server) handleGetIndexer(w http.ResponseWriter, r *http.Request) error {
	row, err := s.indexerByID(r)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, indexerDTO(row))
}

func (s *Server) handleUpdateIndexer(w http.ResponseWriter, r *http.Request) error {
	row, err := s.indexerByID(r)
	if err != nil {
		return err
	}
	var in indexerInput
	if err := decode(r, &in); err != nil {
		return err
	}
	// The stored key is sealed: it is opened for validation, and written
	// back untouched unless the request brought a new one.
	stored := row.ApiKey
	row.ApiKey = s.app.OpenSecret(app.UseIndexerKey, stored)
	before := row.ApiKey
	in.apply(&row)
	if err := validateIndexer(row); err != nil {
		return err
	}
	if row.ApiKey != before {
		if stored, err = s.seal(app.UseIndexerKey, row.ApiKey); err != nil {
			return err
		}
	}
	_, err = s.app.Store.Q().UpdateIndexer(r.Context(), db.UpdateIndexerParams{Name: row.Name, Kind: row.Kind, BaseUrl: row.BaseUrl, ApiKey: stored, Enabled: row.Enabled,
		Rss: row.Rss, Priority: row.Priority, Categories: row.Categories, RatePerMinute: row.RatePerMinute, UpdatedAt: s.app.Store.Now(), ID: row.ID})
	if isUniqueErr(err) {
		return errField("name", "another indexer has this name")
	}
	if err != nil {
		return err
	}
	if row, err = s.app.Store.Q().GetIndexer(r.Context(), row.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "indexer.changed", M{"indexer_id": row.ID, "name": row.Name, "change": "updated"}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, indexerDTO(row))
}

func (s *Server) handleDeleteIndexer(w http.ResponseWriter, r *http.Request) error {
	row, err := s.indexerByID(r)
	if err != nil {
		return err
	}
	if _, err := s.app.Store.Q().DeleteIndexer(r.Context(), row.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "indexer.changed", M{"indexer_id": row.ID, "name": row.Name, "change": "deleted"}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleTestIndexer(w http.ResponseWriter, r *http.Request) error {
	row, err := s.indexerByID(r)
	if err != nil {
		return err
	}
	res := s.app.IndexerClient(r.Context(), row).Test(r.Context())
	outcome := "error"
	if res.OK {
		outcome = "ok"
	}
	s.app.CountOutbound("indexer", outcome)
	return writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleIndexerCaps(w http.ResponseWriter, r *http.Request) error {
	row, err := s.indexerByID(r)
	if err != nil {
		return err
	}
	caps, err := s.app.IndexerClient(r.Context(), row).Caps(r.Context())
	var ie *indexer.Error
	if errors.As(err, &ie) {
		return &Error{Status: http.StatusBadGateway, Code: "indexer_" + ie.Code, Message: ie.Detail}
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, caps)
}

// --- Backends ---

// backendDTO never carries the secret: it is write-only.
func (s *Server) backendDTO(ctx context.Context, r db.Backend) M {
	out := M{"id": r.ID, "name": r.Name, "kind": r.Kind, "base_url": r.BaseUrl, "username": r.Username, "secret_set": r.Secret != "", "category": r.Category,
		"download_dir": r.DownloadDir, "enabled": r.Enabled != 0, "uncached": r.Uncached != 0, "priority": r.Priority, "created_at": r.CreatedAt, "updated_at": r.UpdatedAt}
	if b, _, err := s.app.BackendAdapter(ctx, r); err == nil {
		out["capabilities"] = b.Capabilities()
	}
	return out
}

type backendInput struct {
	Name     *string `json:"name"`
	Kind     *string `json:"kind"`
	BaseURL  *string `json:"base_url"`
	Username *string `json:"username"`
	// Secret is write-only: the API token, API key or password. Absent or
	// empty keeps the stored one.
	Secret      *string `json:"secret"`
	Category    *string `json:"category"`
	DownloadDir *string `json:"download_dir"`
	Enabled     *bool   `json:"enabled"`
	Uncached    *bool   `json:"uncached"`
	Priority    *int64  `json:"priority"`
}

func (in backendInput) apply(r *db.Backend) {
	if in.Name != nil {
		r.Name = strings.TrimSpace(*in.Name)
	}
	if in.Kind != nil {
		r.Kind = *in.Kind
	}
	if in.BaseURL != nil {
		r.BaseUrl = strings.TrimRight(strings.TrimSpace(*in.BaseURL), "/")
	}
	if in.Username != nil {
		r.Username = *in.Username
	}
	if in.Secret != nil && *in.Secret != "" {
		r.Secret = *in.Secret
	}
	if in.Category != nil {
		r.Category = strings.TrimSpace(*in.Category)
	}
	if in.DownloadDir != nil {
		r.DownloadDir = strings.TrimRight(strings.TrimSpace(*in.DownloadDir), "/")
	}
	if in.Enabled != nil {
		r.Enabled = store.Bool(*in.Enabled)
	}
	if in.Uncached != nil {
		r.Uncached = store.Bool(*in.Uncached)
	}
	if in.Priority != nil {
		r.Priority = *in.Priority
	}
}

func validateBackend(r db.Backend) error {
	fields := map[string]string{}
	if !nameRe.MatchString(r.Name) {
		fields["name"] = "1 to 64 characters: letters, digits, space, . _ -; starting with a letter or digit"
	}
	if len(r.Secret) > 4096 || len(r.BaseUrl) > 2048 || len(r.DownloadDir) > 4096 || len(r.Username) > 256 {
		fields["base_url"] = "a field is too long"
	}
	if r.Uncached != 0 && r.Kind == acquire.KindManual {
		fields["uncached"] = "a manual directory downloads nothing"
	}
	if err := app.BackendConfig(r).Validate(); err != nil && len(fields) == 0 {
		fields["backend"] = err.Error()
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	return nil
}

func (s *Server) backendByID(r *http.Request) (db.Backend, error) {
	return byID(r, "backend", s.app.Store.Q().GetBackend)
}

func (s *Server) handleListBackends(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.R().ListBackends(r.Context())
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.backendDTO(r.Context(), row))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items), "kinds": acquire.Kinds})
}

func (s *Server) handleCreateBackend(w http.ResponseWriter, r *http.Request) error {
	var in backendInput
	if err := decode(r, &in); err != nil {
		return err
	}
	row := db.Backend{Enabled: 1, Category: "kura"}
	in.apply(&row)
	if err := validateBackend(row); err != nil {
		return err
	}
	now := s.app.Store.Now()
	sealed, err := s.seal(app.UseBackendSecret, row.Secret)
	if err != nil {
		return err
	}
	id, err := s.app.Store.Q().InsertBackend(r.Context(), db.InsertBackendParams{Name: row.Name, Kind: row.Kind, BaseUrl: row.BaseUrl, Username: row.Username, Secret: sealed,
		Category: row.Category, DownloadDir: row.DownloadDir, Enabled: row.Enabled, Uncached: row.Uncached, Priority: row.Priority, CreatedAt: now, UpdatedAt: now})
	if isUniqueErr(err) {
		return errField("name", "another backend has this name")
	}
	if err != nil {
		return err
	}
	if row, err = s.app.Store.Q().GetBackend(r.Context(), id); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "backend.changed", M{"backend_id": id, "name": row.Name, "change": "created"}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, s.backendDTO(r.Context(), row))
}

func (s *Server) handleGetBackend(w http.ResponseWriter, r *http.Request) error {
	row, err := s.backendByID(r)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.backendDTO(r.Context(), row))
}

func (s *Server) handleUpdateBackend(w http.ResponseWriter, r *http.Request) error {
	row, err := s.backendByID(r)
	if err != nil {
		return err
	}
	var in backendInput
	if err := decode(r, &in); err != nil {
		return err
	}
	stored := row.Secret
	row.Secret = s.app.OpenSecret(app.UseBackendSecret, stored)
	before := row.Secret
	in.apply(&row)
	if err := validateBackend(row); err != nil {
		return err
	}
	if row.Secret != before {
		if stored, err = s.seal(app.UseBackendSecret, row.Secret); err != nil {
			return err
		}
	}
	_, err = s.app.Store.Q().UpdateBackend(r.Context(), db.UpdateBackendParams{Name: row.Name, Kind: row.Kind, BaseUrl: row.BaseUrl, Username: row.Username, Secret: stored,
		Category: row.Category, DownloadDir: row.DownloadDir, Enabled: row.Enabled, Uncached: row.Uncached, Priority: row.Priority, UpdatedAt: s.app.Store.Now(), ID: row.ID})
	if isUniqueErr(err) {
		return errField("name", "another backend has this name")
	}
	if err != nil {
		return err
	}
	if row, err = s.app.Store.Q().GetBackend(r.Context(), row.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "backend.changed", M{"backend_id": row.ID, "name": row.Name, "change": "updated"}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.backendDTO(r.Context(), row))
}

func (s *Server) handleDeleteBackend(w http.ResponseWriter, r *http.Request) error {
	row, err := s.backendByID(r)
	if err != nil {
		return err
	}
	if n, err := s.app.Store.Q().CountAcquisitionsOfBackend(r.Context(), sql.NullInt64{Int64: row.ID, Valid: true}); err != nil {
		return err
	} else if n > 0 {
		return errConflict("backend_in_use", "acquisitions refer to this backend; disable it instead")
	}
	if _, err := s.app.Store.Q().DeleteBackend(r.Context(), row.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "backend.changed", M{"backend_id": row.ID, "name": row.Name, "change": "deleted"}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func backendErrorCode(err error) string {
	switch {
	case errors.Is(err, acquire.ErrAuth):
		return "auth"
	case errors.Is(err, acquire.ErrBusy):
		return "busy"
	case errors.Is(err, acquire.ErrUnsupported):
		return "unsupported"
	}
	return "unavailable"
}

func (s *Server) handleTestBackend(w http.ResponseWriter, r *http.Request) error {
	row, err := s.backendByID(r)
	if err != nil {
		return err
	}
	b, _, err := s.app.BackendAdapter(r.Context(), row)
	if err != nil {
		return err
	}
	version, err := b.Ping(r.Context())
	if err != nil {
		s.app.CountOutbound("backend", "error")
		return writeJSON(w, http.StatusOK, M{"ok": false, "code": backendErrorCode(err), "detail": err.Error(), "version": version})
	}
	s.app.CountOutbound("backend", "ok")
	return writeJSON(w, http.StatusOK, M{"ok": true, "version": version, "capabilities": b.Capabilities()})
}

func (s *Server) handleBackendCaps(w http.ResponseWriter, r *http.Request) error {
	row, err := s.backendByID(r)
	if err != nil {
		return err
	}
	b, _, err := s.app.BackendAdapter(r.Context(), row)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, b.Capabilities())
}

// --- Quality profiles ---

// profileDTO carries the sync state of a profile that takes its scoring
// from an Arr instance as arr_sync; null for any other profile.
func (s *Server) profileDTO(ctx context.Context, r db.QualityProfile) M {
	out := M{"id": r.ID, "name": r.Name, "schema_version": r.SchemaVersion, "document": rawJSON(r.Document), "created_at": r.CreatedAt, "updated_at": r.UpdatedAt,
		"arr_sync": nil}
	if l, err := s.app.Store.R().GetArrLink(ctx, r.ID); err == nil {
		st := M{"source_id": l.SourceID, "source": "", "arr_profile": l.ArrProfile, "last_attempt_at": nullStr(l.LastAttemptAt), "last_success_at": nullStr(l.LastSuccessAt),
			"last_changed_at": nullStr(l.LastChangedAt), "last_error": l.LastError, "state": "ok"}
		switch {
		case l.LastError != "":
			st["state"] = "failing"
		case !l.LastSuccessAt.Valid:
			st["state"] = "never"
		}
		if src, err := s.app.Store.R().GetArrSource(ctx, l.SourceID); err == nil {
			st["source"] = src.Name
		}
		out["arr_sync"] = st
	}
	return out
}

type profileInput struct {
	Name     string          `json:"name"`
	Document json.RawMessage `json:"document"`
}

// parseProfileInput validates a profile document and returns it in its
// normalised form.
func parseProfileInput(in profileInput, needName bool) (quality.Profile, string, error) {
	fields := map[string]string{}
	if needName && !nameRe.MatchString(strings.TrimSpace(in.Name)) {
		fields["name"] = "1 to 64 characters: letters, digits, space, . _ -; starting with a letter or digit"
	}
	var p quality.Profile
	if len(in.Document) == 0 {
		fields["document"] = "required"
	} else {
		dec := json.NewDecoder(strings.NewReader(string(in.Document)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			fields["document"] = "not a profile document: " + err.Error()
		} else {
			p.Normalize()
			for k, v := range p.Validate() {
				fields["document."+k] = v
			}
		}
	}
	if len(fields) > 0 {
		return p, "", errInvalid(fields)
	}
	doc, err := json.Marshal(p)
	return p, string(doc), err
}

func (s *Server) profileByID(r *http.Request) (db.QualityProfile, error) {
	return byID(r, "quality profile", s.app.Store.Q().GetQualityProfile)
}

func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.R().ListQualityProfiles(r.Context())
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.profileDTO(r.Context(), row))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}

// handleDefaultProfile returns the document a new profile starts from.
func (s *Server) handleDefaultProfile(w http.ResponseWriter, r *http.Request) error {
	return writeJSON(w, http.StatusOK, M{"schema_version": quality.SchemaVersion, "document": quality.Default(), "source_tiers": quality.SourceTiers})
}

func (s *Server) handleCreateProfile(w http.ResponseWriter, r *http.Request) error {
	var in profileInput
	if err := decode(r, &in); err != nil {
		return err
	}
	p, doc, err := parseProfileInput(in, true)
	if err != nil {
		return err
	}
	now := s.app.Store.Now()
	id, err := s.app.Store.Q().InsertQualityProfile(r.Context(), db.InsertQualityProfileParams{Name: strings.TrimSpace(in.Name), SchemaVersion: int64(p.SchemaVersion), Document: doc, CreatedAt: now, UpdatedAt: now})
	if isUniqueErr(err) {
		return errField("name", "another profile has this name")
	}
	if err != nil {
		return err
	}
	row, err := s.app.Store.Q().GetQualityProfile(r.Context(), id)
	if err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "quality_profile.changed", M{"profile_id": id, "name": row.Name, "change": "created"}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, s.profileDTO(r.Context(), row))
}

func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request) error {
	row, err := s.profileByID(r)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.profileDTO(r.Context(), row))
}

func (s *Server) handlePutProfile(w http.ResponseWriter, r *http.Request) error {
	row, err := s.profileByID(r)
	if err != nil {
		return err
	}
	var in profileInput
	if err := decode(r, &in); err != nil {
		return err
	}
	in.Document = keepArrSection(row.Document, in.Document)
	p, doc, err := parseProfileInput(in, true)
	if err != nil {
		return err
	}
	_, err = s.app.Store.Q().UpdateQualityProfile(r.Context(), db.UpdateQualityProfileParams{Name: strings.TrimSpace(in.Name), SchemaVersion: int64(p.SchemaVersion), Document: doc, UpdatedAt: s.app.Store.Now(), ID: row.ID})
	if isUniqueErr(err) {
		return errField("name", "another profile has this name")
	}
	if err != nil {
		return err
	}
	if row, err = s.app.Store.Q().GetQualityProfile(r.Context(), row.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "quality_profile.changed", M{"profile_id": row.ID, "name": row.Name, "change": "updated"}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.profileDTO(r.Context(), row))
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) error {
	row, err := s.profileByID(r)
	if err != nil {
		return err
	}
	if n, err := s.app.Store.Q().CountMonitorsOfProfile(r.Context(), row.ID); err != nil {
		return err
	} else if n > 0 {
		return errConflict("profile_in_use", "monitors use this profile")
	}
	if _, err := s.app.Store.Q().DeleteQualityProfile(r.Context(), row.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "quality_profile.changed", M{"profile_id": row.ID, "name": row.Name, "change": "deleted"}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleValidateProfile checks a document without storing it and returns
// its normalised form.
func (s *Server) handleValidateProfile(w http.ResponseWriter, r *http.Request) error {
	var in profileInput
	if err := decode(r, &in); err != nil {
		return err
	}
	p, _, err := parseProfileInput(in, false)
	var ae *Error
	if errors.As(err, &ae) && ae.Code == "validation_failed" {
		return writeJSON(w, http.StatusOK, M{"valid": false, "fields": ae.Details.(map[string]any)["fields"]})
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"valid": true, "fields": M{}, "document": p})
}

type explainInput struct {
	Title string `json:"title"`
	// Size is the release size in bytes; 0 skips the size rule.
	Size    int64  `json:"size"`
	Indexer string `json:"indexer"`
	// Episodes is how many episodes the release holds (default 1); the
	// size rule divides by it.
	Episodes int `json:"episodes"`
	// SeaDex is "", "best" or "alt"; SeaDexListed says SeaDex lists the
	// anime at all.
	SeaDex       string `json:"seadex"`
	SeaDexListed bool   `json:"seadex_listed"`
}

// handleExplainRelease is a dry run: it parses a release title, shows every
// attribute with its provenance and evaluates it against the profile. It
// searches nothing and resolves no episode.
func (s *Server) handleExplainRelease(w http.ResponseWriter, r *http.Request) error {
	row, err := s.profileByID(r)
	if err != nil {
		return err
	}
	var in explainInput
	if err := decode(r, &in); err != nil {
		return err
	}
	fields := map[string]string{}
	if strings.TrimSpace(in.Title) == "" || utf8.RuneCountInString(in.Title) > 1024 {
		fields["title"] = "1 to 1024 characters"
	}
	if in.Episodes < 0 || in.Episodes > 2000 || in.Size < 0 {
		fields["episodes"] = "must be from 1 to 2000, and size must not be negative"
	}
	if in.SeaDex != "" && in.SeaDex != quality.SeaDexBest && in.SeaDex != quality.SeaDexAlt {
		fields["seadex"] = "must be empty, best or alt"
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	p, err := quality.ParseProfile([]byte(row.Document))
	if err != nil {
		return errConflict("profile_invalid", "the stored profile is not valid: "+err.Error())
	}
	rel := relpkg.Release{Title: in.Title, Size: in.Size, Indexer: in.Indexer}
	rel.Normalize()
	n := max(in.Episodes, 1)
	coverage := make([]domain.EpisodeRef, n)
	for i := range coverage {
		coverage[i] = domain.EpisodeRef{AID: 1, Kind: domain.KindRegular, Number: i + 1}
	}
	d := quality.Evaluate(p, quality.Candidate{Key: rel.Key(), Title: rel.Title, Attrs: rel.Attrs, Size: rel.Size, Indexer: rel.Indexer, Coverage: coverage,
		SeaDex: in.SeaDex, SeaDexListed: in.SeaDexListed || in.SeaDex != ""})
	parsed := rel.Parsed
	parsed.Tokens = nil
	return writeJSON(w, http.StatusOK, M{"title": rel.Title, "attrs": rel.Attrs, "source_tier": rel.Attrs.SourceTier(), "source_class": rel.Attrs.SourceClass(),
		"parsed": parsed, "decision": d, "profile": M{"id": row.ID, "name": row.Name}})
}

// --- Monitors ---

func (s *Server) animeTitle(ctx context.Context, aid int) string {
	data, _, err := s.app.Data(ctx)
	if err != nil {
		return ""
	}
	rec, _ := data.Index.Anime(aid)
	return mainTitle(rec)
}

func (s *Server) monitorDTO(ctx context.Context, m db.Monitor) M {
	return M{"id": m.ID, "aid": m.AnidbAid, "title": s.animeTitle(ctx, int(m.AnidbAid)), "mode": m.Mode, "profile_id": m.ProfileID, "episodes": rawJSON(m.Episodes),
		"baseline": rawJSON(m.Baseline), "enabled": m.Enabled != 0, "last_search_at": nullStr(m.LastSearchAt), "last_search": rawJSON(m.LastSearch),
		"created_at": m.CreatedAt, "updated_at": m.UpdatedAt}
}

type monitorInput struct {
	AID       *int64               `json:"aid"`
	Mode      *string              `json:"mode"`
	ProfileID *int64               `json:"profile_id"`
	Episodes  *[]domain.EpisodeRef `json:"episodes"`
	Enabled   *bool                `json:"enabled"`
}

func (s *Server) applyMonitor(ctx context.Context, in monitorInput, m *db.Monitor) error {
	fields := map[string]string{}
	if in.Mode != nil {
		m.Mode = *in.Mode
	}
	if in.ProfileID != nil {
		m.ProfileID = *in.ProfileID
	}
	if in.Enabled != nil {
		m.Enabled = store.Bool(*in.Enabled)
	}
	if in.Episodes != nil {
		for _, ref := range *in.Episodes {
			if int64(ref.AID) != m.AnidbAid || !domain.ValidKind(ref.Kind) || ref.Number < 1 {
				fields["episodes"] = "each episode needs this anime's aid, a kind (R, S, C, T, P, O) and a number of 1 or more"
			}
		}
		if len(*in.Episodes) > 5000 {
			fields["episodes"] = "at most 5000 episodes"
		}
		b, _ := json.Marshal(*in.Episodes)
		m.Episodes = string(b)
	}
	if !monitor.ValidMode(m.Mode) {
		fields["mode"] = "one of " + strings.Join(monitor.Modes, ", ")
	}
	if _, err := s.app.Store.Q().GetQualityProfile(ctx, m.ProfileID); errors.Is(err, sql.ErrNoRows) {
		fields["profile_id"] = "no such quality profile"
	} else if err != nil {
		return err
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	return nil
}

func (s *Server) monitorByID(r *http.Request) (db.Monitor, error) {
	return byID(r, "monitor", s.app.Store.Q().GetMonitor)
}

func (s *Server) handleListMonitors(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.R().ListMonitors(r.Context())
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.monitorDTO(r.Context(), row))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items), "modes": monitor.Modes})
}

func (s *Server) handleCreateMonitor(w http.ResponseWriter, r *http.Request) error {
	var in monitorInput
	if err := decode(r, &in); err != nil {
		return err
	}
	m, err := s.createMonitor(r.Context(), in)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, s.monitorDTO(r.Context(), m))
}

// createMonitor makes the monitor of an anime the datasets know, and
// queues its metadata. POST /monitors and POST /monitors/bulk share it.
func (s *Server) createMonitor(ctx context.Context, in monitorInput) (db.Monitor, error) {
	if in.AID == nil || *in.AID <= 0 {
		return db.Monitor{}, errField("aid", "the AniDB anime ID is required")
	}
	data, _, err := s.app.Data(ctx)
	if err != nil {
		return db.Monitor{}, noDatasets(err, "no mapping dataset is loaded; a monitor needs the anime's titles and episode counts")
	}
	rec, known := data.Index.Anime(int(*in.AID))
	if !known {
		return db.Monitor{}, errField("aid", "the datasets do not know this AniDB anime")
	}
	m := db.Monitor{AnidbAid: *in.AID, Mode: monitor.ModeAll, Enabled: 1, Episodes: "[]"}
	if err := s.applyMonitor(ctx, in, &m); err != nil {
		return m, err
	}
	baseline, _ := json.Marshal(rec.Last)
	if rec.Last == nil {
		baseline = []byte("{}")
	}
	now := s.app.Store.Now()
	id, err := s.app.Store.Q().InsertMonitor(ctx, db.InsertMonitorParams{AnidbAid: m.AnidbAid, Mode: m.Mode, ProfileID: m.ProfileID, Episodes: m.Episodes,
		Baseline: string(baseline), Enabled: m.Enabled, CreatedAt: now, UpdatedAt: now})
	if isUniqueErr(err) {
		return m, errConflict("already_monitored", "this anime has a monitor already")
	}
	if err != nil {
		return m, err
	}
	if m, err = s.app.Store.Q().GetMonitor(ctx, id); err != nil {
		return m, err
	}
	if err := s.app.Store.Emit(ctx, s.app.Store.Q(), "monitor.changed", M{"monitor_id": id, "aid": m.AnidbAid, "change": "created", "mode": m.Mode}); err != nil {
		return m, err
	}
	// An anime added from the catalogue has no metadata yet: its titles
	// help the search, and its poster shows while it waits for files.
	if al, az := s.app.MetadataSources(ctx); al || az {
		if _, _, err := s.app.EnqueueMetadata(ctx, int(m.AnidbAid), false); err != nil {
			s.app.Log.Warn("metadata refresh not queued for a new monitor", "aid", m.AnidbAid, "error", err)
		}
	}
	return m, nil
}

func (s *Server) handleGetMonitor(w http.ResponseWriter, r *http.Request) error {
	m, err := s.monitorByID(r)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.monitorDTO(r.Context(), m))
}

func (s *Server) handleUpdateMonitor(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	m, err := s.monitorByID(r)
	if err != nil {
		return err
	}
	var in monitorInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.AID != nil && *in.AID != m.AnidbAid {
		return errField("aid", "the anime of a monitor cannot be changed; delete it and create another")
	}
	if err := s.applyMonitor(ctx, in, &m); err != nil {
		return err
	}
	if _, err := s.app.Store.Q().UpdateMonitor(ctx, db.UpdateMonitorParams{Mode: m.Mode, ProfileID: m.ProfileID, Episodes: m.Episodes, Enabled: m.Enabled, UpdatedAt: s.app.Store.Now(), ID: m.ID}); err != nil {
		return err
	}
	if m, err = s.app.Store.Q().GetMonitor(ctx, m.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(ctx, s.app.Store.Q(), "monitor.changed", M{"monitor_id": m.ID, "aid": m.AnidbAid, "change": "updated", "mode": m.Mode}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.monitorDTO(ctx, m))
}

func (s *Server) handleDeleteMonitor(w http.ResponseWriter, r *http.Request) error {
	m, err := s.monitorByID(r)
	if err != nil {
		return err
	}
	if _, err := s.app.Store.Q().DeleteMonitor(r.Context(), m.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "monitor.changed", M{"monitor_id": m.ID, "aid": m.AnidbAid, "change": "deleted"}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleMonitorWanted(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	m, err := s.monitorByID(r)
	if err != nil {
		return err
	}
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return err
	}
	wants, _, lib, err := e.WantedOf(ctx, m)
	if err != nil {
		return noDatasets(err, "no mapping dataset is loaded")
	}
	items := make([]M, 0, len(wants))
	missing, upgrades, flying := 0, 0, 0
	for _, wnt := range wants {
		items = append(items, M{"aid": wnt.Ref.AID, "kind": wnt.Ref.Kind, "number": wnt.Ref.Number, "label": wnt.Ref.Label(), "reason": wnt.Reason, "in_flight": wnt.InFlight})
		if wnt.Reason == monitor.ReasonMissing {
			missing++
		} else {
			upgrades++
		}
		if wnt.InFlight {
			flying++
		}
	}
	return writeJSON(w, http.StatusOK, M{"monitor_id": m.ID, "aid": m.AnidbAid, "mode": m.Mode, "items": items, "total": len(items),
		"missing": missing, "upgrades": upgrades, "in_flight": flying, "episodes_in_library": len(lib.Have)})
}

func (s *Server) handleMonitorSearch(w http.ResponseWriter, r *http.Request) error {
	m, err := s.monitorByID(r)
	if err != nil {
		return err
	}
	id, created, err := s.app.EnqueueMonitorSearch(r.Context(), m.ID, true)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
}

func (s *Server) handleWantedSearch(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Kind string `json:"kind"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	id, created, err := s.app.SearchWanted(r.Context(), in.Kind)
	if errors.Is(err, app.ErrBadWantKind) {
		return errBadRequest(err.Error())
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
}

// --- Interactive search ---

type searchInput struct {
	AID       int64               `json:"aid"`
	Episodes  []domain.EpisodeRef `json:"episodes"`
	ProfileID int64               `json:"profile_id"`
	// Only limits the queries: "batch" asks only the batch forms of the
	// titles, "episodes" only the per-episode ones; empty asks both.
	Only string `json:"only"`
}

func foundDTO(f acquire.Found) M {
	rel := f.Release
	// The release struct hides its payload from JSON; the magnet and the
	// download URL never leave the server.
	return M{"key": f.Key, "title": rel.Title, "display_title": rel.DisplayTitle, "protocol": rel.Protocol, "indexer": rel.Indexer, "indexer_id": rel.IndexerID, "info_hash": rel.InfoHash,
		"info_url": rel.InfoURL, "size": rel.Size, "files": rel.Files, "seeders": rel.Seeders, "leechers": rel.Leechers, "published_at": rel.PublishedAt,
		"source_ids": rel.SourceIDs, "attrs": rel.Attrs, "coverage": f.Resolution.Coverage, "confidence": f.Resolution.Confidence,
		"resolution": f.Resolution, "queries": f.Queries, "flags": f.Flags, "decision": f.Decision, "verdict": f.Verdict, "chosen": f.Chosen,
		// True when a reference library holds the anime this release
		// resolves to, or its franchise: a grab then needs an override
		// while acquire.owned_elsewhere is "refuse".
		"owned_elsewhere": slices.Contains(f.Flags, "owned_elsewhere")}
}

func searchDTO(id string, res acquire.SearchResult) M {
	cands := make([]M, 0, len(res.Candidates))
	for _, f := range res.Candidates {
		cands = append(cands, foundDTO(f))
	}
	return M{"search_id": id, "aid": res.AID, "wanted": res.Wanted, "queries": res.Queries, "candidates": cands, "plan": res.Plan,
		"failures": res.Failures, "seadex": res.SeaDex, "expires_in_seconds": int(app.SearchTTL.Seconds()),
		"owned_elsewhere": ownedDTO(res.OwnedElsewhere), "owned_elsewhere_policy": res.OwnedPolicy}
}

// handleSearch runs an interactive search for one anime and returns every
// candidate with its decision. Nothing is grabbed.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in searchInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.AID <= 0 {
		return errField("aid", "the AniDB anime ID is required")
	}
	if in.Only != "" && in.Only != indexer.OnlyBatch && in.Only != indexer.OnlyEpisodes {
		return errField("only", "one of batch, episodes, or empty for both")
	}
	data, _, err := s.app.Data(ctx)
	if err != nil {
		return noDatasets(err, "no mapping dataset is loaded")
	}
	if _, known := data.Index.Anime(int(in.AID)); !known {
		return errField("aid", "the datasets do not know this AniDB anime")
	}
	for _, ref := range in.Episodes {
		if int64(ref.AID) != in.AID || !domain.ValidKind(ref.Kind) || ref.Number < 1 {
			return errField("episodes", "each episode needs this anime's aid, a kind and a number of 1 or more")
		}
	}
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return err
	}
	// The monitor's wanted set and profile are the defaults.
	m, err := s.app.Store.Q().GetMonitorByAID(ctx, in.AID)
	hasMonitor := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !hasMonitor {
		m = db.Monitor{AnidbAid: in.AID, Mode: monitor.ModeAll, Episodes: "[]", Baseline: "{}"}
	}
	if in.ProfileID != 0 {
		m.ProfileID = in.ProfileID
	}
	if m.ProfileID == 0 {
		profiles, err := s.app.Store.Q().ListQualityProfiles(ctx)
		if err != nil {
			return err
		}
		if len(profiles) == 0 {
			return errConflict("no_profile", "create a quality profile first")
		}
		m.ProfileID = profiles[0].ID
	}
	if _, err := s.app.Store.Q().GetQualityProfile(ctx, m.ProfileID); errors.Is(err, sql.ErrNoRows) {
		return errField("profile_id", "no such quality profile")
	} else if err != nil {
		return err
	}
	wants, p, lib, err := e.WantedOf(ctx, m)
	if err != nil {
		return err
	}
	wanted := in.Episodes
	if len(wanted) == 0 {
		wanted = monitor.Grabbable(wants)
	}
	res, err := e.SearchOnly(ctx, int(in.AID), wanted, p, lib, in.Only)
	if err != nil {
		return err
	}
	id := s.app.KeepSearch(m.ProfileID, res, lib)
	return writeJSON(w, http.StatusOK, searchDTO(id, res))
}

type grabInput struct {
	SearchID string `json:"search_id"`
	Key      string `json:"key"`
	// OverrideOwnedElsewhere is a person's explicit decision to grab an
	// anime that a reference library already holds.
	OverrideOwnedElsewhere bool `json:"override_owned_elsewhere"`
}

// handleGrab grabs one candidate of an interactive search. The profile is
// advisory for a person: a rejected candidate can be grabbed, as long as it
// can be downloaded and resolves to episodes.
func (s *Server) handleGrab(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in grabInput
	if err := decode(r, &in); err != nil {
		return err
	}
	kept, err := s.app.KeptSearch(in.SearchID)
	if err != nil {
		return &Error{Status: http.StatusGone, Code: "search_expired", Message: err.Error()}
	}
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return err
	}
	id, err := e.GrabFound(ctx, kept.Result, in.Key, kept.ProfileID, kept.Library, in.OverrideOwnedElsewhere)
	switch {
	case errors.Is(err, acquire.ErrOwnedElsewhere):
		return &Error{Status: http.StatusConflict, Code: "owned_elsewhere",
			Message: "a reference library already holds this anime or its franchise; send override_owned_elsewhere: true to grab it anyway",
			Details: M{"reason": err.Error(), "policy": s.app.OwnedPolicy(ctx), "override": "override_owned_elsewhere"}}
	case errors.Is(err, acquire.ErrDuplicate):
		return errConflict("already_in_flight", "an acquisition for one of these episodes is already under way")
	case errors.Is(err, acquire.ErrNotAllowed):
		return errConflict("not_grabbable", err.Error())
	case err != nil:
		return err
	}
	return writeJSON(w, http.StatusCreated, M{"acquisition_id": id})
}

// --- Acquisitions ---

func (s *Server) acquisitionDTO(ctx context.Context, a db.Acquisition, detail bool) (M, error) {
	q := s.app.Store.Q()
	eps, err := q.ListAcquisitionEpisodes(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	episodes := make([]M, 0, len(eps))
	for _, e := range eps {
		episodes = append(episodes, M{"aid": e.AnidbAid, "kind": e.Kind, "number": e.Number, "in_flight": e.InFlight != 0})
	}
	var cands []acquire.Candidate
	_ = json.Unmarshal([]byte(a.Candidates), &cands)
	out := M{"id": a.ID, "aid": a.AnidbAid, "title": a.Title, "anime_title": s.animeTitle(ctx, int(a.AnidbAid)), "monitor_id": nullInt(a.MonitorID), "profile_id": nullInt(a.ProfileID),
		"backend_id": nullInt(a.BackendID), "ownership": a.Ownership, "state": a.State, "resume_state": a.ResumeState, "import_step": a.ImportStep,
		"protocol": a.Protocol, "info_hash": a.InfoHash, "job_id": a.JobID, "score": a.Score, "action": a.Action, "content_path": a.ContentPath,
		"candidate_index": a.CandidateIndex, "candidates_total": len(cands), "missing_checks": a.MissingChecks, "last_error": a.LastError,
		"in_flight": acquire.InFlight(a.State), "episodes": episodes, "created_at": a.CreatedAt, "updated_at": a.UpdatedAt}
	if !detail {
		return out, nil
	}
	hist, err := q.ListAcquisitionHistory(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	history := make([]M, 0, len(hist))
	for _, h := range hist {
		history = append(history, M{"id": h.ID, "ts": h.Ts, "from": h.FromState, "to": h.ToState, "cause": h.Cause, "detail": rawJSON(h.Detail)})
	}
	// Candidates without their payload: a download URL can hold a key.
	list := make([]M, 0, len(cands))
	for i, c := range cands {
		list = append(list, M{"index": i, "current": int64(i) == a.CandidateIndex, "title": c.Title, "display_title": c.DisplayTitle, "indexer": c.Indexer, "protocol": c.Protocol, "info_hash": c.InfoHash,
			"info_url": c.InfoURL, "size": c.Size, "seadex": c.SeaDex, "score": c.Score, "coverage": c.Coverage, "confidence": c.Confidence, "attrs": c.Attrs, "decision": c.Decision,
			// What became of the candidate: {state, reason, at}, or null
			// while the acquisition has not reached it.
			"outcome": c.Outcome, "indexer_id": c.IndexerID})
	}
	assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
	if err != nil {
		return nil, err
	}
	files := make([]M, 0, len(assets))
	for _, as := range assets {
		files = append(files, M{"asset_id": as.ID, "rel_path": as.RelPath, "size": as.Size, "state": as.State, "quality_score": nullInt(as.QualityScore)})
	}
	// The NZB's files in the NZB's order: a later review dialog suggests an
	// episode order from it. The NZB's link is not stored.
	nzbFiles := []acquire.NZBFile{}
	_ = json.Unmarshal([]byte(a.NzbFiles), &nzbFiles)
	out["history"], out["candidates"], out["assets"] = history, list, files
	out["nzb_files"], out["nzb_obfuscated"], out["last_resort"] = nzbFiles, a.NzbObfuscated != 0, a.LastResort != 0
	return out, nil
}

func (s *Server) acquisitionByID(r *http.Request) (db.Acquisition, error) {
	return byID(r, "acquisition", s.app.Store.Q().GetAcquisition)
}

func (s *Server) handleListAcquisitions(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	state := r.URL.Query().Get("state")
	if state != "" && !slices.Contains(acquire.States, state) {
		return errField("state", "one of "+strings.Join(acquire.States, ", "))
	}
	aid, hasAID, err := queryInt(r, "aid", 1, 1<<30)
	if err != nil {
		return err
	}
	queue, _, err := queryBool(r, "queue")
	if err != nil {
		return err
	}
	rows, err := s.app.Store.R().ListAcquisitions(ctx)
	if err != nil {
		return err
	}
	kept := rows[:0]
	counts := map[string]int{}
	for _, a := range rows {
		counts[a.State]++
		if (state == "" || a.State == state) && (!hasAID || a.AnidbAid == int64(aid)) && (!queue || inQueue(a.State)) {
			kept = append(kept, a)
		}
	}
	items := make([]M, 0, p.Limit)
	pageRows := slicePage(kept, p)
	ids := make([]int64, 0, len(pageRows))
	for _, a := range pageRows {
		ids = append(ids, a.ID)
	}
	since, err := s.stateSince(ctx, ids)
	if err != nil {
		return err
	}
	for _, a := range pageRows {
		dto, err := s.acquisitionDTO(ctx, a, false)
		if err != nil {
			return err
		}
		s.addQueueFields(dto, a, since[a.ID])
		items = append(items, dto)
	}
	env := p.envelope(items, len(kept))
	env["by_state"], env["states"] = counts, acquire.States
	return writeJSON(w, http.StatusOK, env)
}

func (s *Server) handleGetAcquisition(w http.ResponseWriter, r *http.Request) error {
	a, err := s.acquisitionByID(r)
	if err != nil {
		return err
	}
	dto, err := s.acquisitionDTO(r.Context(), a, true)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, dto)
}

type manualInput struct {
	BackendID int64  `json:"backend_id"`
	Directory string `json:"directory"`
	AID       int64  `json:"aid"`
}

// handleCreateAcquisition records a directory of a manual backend as an
// external acquisition. Kura reads it and never removes it.
func (s *Server) handleCreateAcquisition(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in manualInput
	if err := decode(r, &in); err != nil {
		return err
	}
	fields := map[string]string{}
	if in.AID <= 0 {
		fields["aid"] = "the AniDB anime ID is required"
	}
	if in.Directory == "" || len(in.Directory) > 1024 || slices.Contains(strings.Split(in.Directory, "/"), "..") {
		fields["directory"] = "a directory inside the manual backend's folder, without a .. element"
	}
	if _, err := s.app.Store.Q().GetBackend(ctx, in.BackendID); errors.Is(err, sql.ErrNoRows) {
		fields["backend_id"] = "no such backend"
	} else if err != nil {
		return err
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return err
	}
	id, err := e.AddManual(ctx, in.BackendID, in.Directory, int(in.AID))
	if errors.Is(err, acquire.ErrNotAllowed) {
		return errConflict("not_importable", err.Error())
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, M{"acquisition_id": id})
}

type reasonInput struct {
	Reason string `json:"reason"`
}

func (s *Server) acquisitionAction(w http.ResponseWriter, r *http.Request, status int, act func(e *acquire.Engine, id int64, reason string) error) error {
	ctx := r.Context()
	a, err := s.acquisitionByID(r)
	if err != nil {
		return err
	}
	var in reasonInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if utf8.RuneCountInString(in.Reason) > 500 {
		return errField("reason", "at most 500 characters")
	}
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return err
	}
	err = act(e, a.ID, in.Reason)
	switch {
	case errors.Is(err, acquire.ErrNotAllowed):
		return errConflict("state_conflict", err.Error())
	case errors.Is(err, acquire.ErrDuplicate):
		return errConflict("already_in_flight", "an acquisition for one of these episodes is already under way")
	case err != nil:
		return err
	}
	if a, err = s.app.Store.Q().GetAcquisition(ctx, a.ID); err != nil {
		return err
	}
	dto, err := s.acquisitionDTO(ctx, a, true)
	if err != nil {
		return err
	}
	return writeJSON(w, status, dto)
}

func (s *Server) handleCancelAcquisition(w http.ResponseWriter, r *http.Request) error {
	return s.acquisitionAction(w, r, http.StatusOK, func(e *acquire.Engine, id int64, reason string) error {
		if reason == "" {
			reason = "cancelled by a person"
		}
		return e.Cancel(r.Context(), id, reason)
	})
}

func (s *Server) handleRetryAcquisition(w http.ResponseWriter, r *http.Request) error {
	return s.acquisitionAction(w, r, http.StatusAccepted, func(e *acquire.Engine, id int64, _ string) error { return e.Retry(r.Context(), id) })
}

func (s *Server) handleBlocklistAcquisition(w http.ResponseWriter, r *http.Request) error {
	return s.acquisitionAction(w, r, http.StatusOK, func(e *acquire.Engine, id int64, reason string) error { return e.Blocklist(r.Context(), id, reason) })
}

type removeInput struct {
	Blocklist bool   `json:"blocklist"`
	Reason    string `json:"reason"`
}

// handleRemoveAcquisition ends an acquisition for good, from any state:
// its imported files leave the library, an unfinished job is cancelled and
// the backend is asked to delete what nothing else uses.
func (s *Server) handleRemoveAcquisition(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	a, err := s.acquisitionByID(r)
	if err != nil {
		return err
	}
	var in removeInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if utf8.RuneCountInString(in.Reason) > 500 {
		return errField("reason", "at most 500 characters")
	}
	res, err := s.app.RemoveAcquisition(ctx, a.ID, acquire.RemoveOptions{Blocklist: in.Blocklist, Reason: in.Reason})
	switch {
	case errors.Is(err, acquire.ErrNotAllowed):
		return errConflict("state_conflict", err.Error())
	case err != nil:
		return err
	}
	if a, err = s.app.Store.Q().GetAcquisition(ctx, a.ID); err != nil {
		return err
	}
	dto, err := s.acquisitionDTO(ctx, a, true)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"acquisition": dto, "removal": res})
}

// --- Blocklist and audit ---

func (s *Server) handleListBlocklist(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	rows, err := s.app.Store.R().ListBlocklist(r.Context())
	if err != nil {
		return err
	}
	now := s.app.Store.Now()
	items := make([]M, 0, p.Limit)
	for _, b := range slicePage(rows, p) {
		items = append(items, M{"id": b.ID, "key": b.Key, "title": b.Title, "reason": b.Reason, "detail": b.Detail, "acquisition_id": nullInt(b.AcquisitionID),
			"created_at": b.CreatedAt, "expires_at": nullStr(b.ExpiresAt), "active": !b.ExpiresAt.Valid || b.ExpiresAt.String > now})
	}
	return writeJSON(w, http.StatusOK, p.envelope(items, len(rows)))
}

func (s *Server) handleDeleteBlock(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	n, err := s.app.Store.Q().DeleteBlock(r.Context(), id)
	if err != nil {
		return err
	}
	if n == 0 {
		return errNotFound("blocklist entry")
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "blocklist.removed", M{"id": id}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleBackendAudit(w http.ResponseWriter, r *http.Request) error {
	limit, present, err := queryInt(r, "limit", 1, 1000)
	if err != nil {
		return err
	}
	if !present {
		limit = 200
	}
	rows, err := s.app.Store.R().ListBackendAudit(r.Context(), int64(limit))
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, a := range rows {
		items = append(items, M{"id": a.ID, "ts": a.Ts, "backend_id": nullInt(a.BackendID), "backend": a.Backend, "acquisition_id": nullInt(a.AcquisitionID),
			"action": a.Action, "job_id": a.JobID, "info_hash": a.InfoHash, "reason": a.Reason, "outcome": a.Outcome, "error": a.Error})
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}

// --- SeaDex and RSS ---

func (s *Server) handleGetSeaDex(w http.ResponseWriter, r *http.Request) error {
	cfg, err := s.app.SeaDexConfig(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutSeaDex(w http.ResponseWriter, r *http.Request) error {
	var cfg seadex.Config
	if err := decode(r, &cfg); err != nil {
		return err
	}
	if len(cfg.BaseURL) > 2048 {
		return errBadRequest("a field is too long")
	}
	if err := s.app.SetSeaDexConfig(r.Context(), cfg); err != nil {
		return settingsError("seadex", err)
	}
	cfg, err := s.app.SeaDexConfig(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, cfg)
}

type seadexTestInput struct {
	// AniListID is the entry to ask for (default 1).
	AniListID int `json:"anilist_id"`
}

// handleTestSeaDex asks SeaDex for one entry with the stored configuration,
// whether or not SeaDex is enabled.
func (s *Server) handleTestSeaDex(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in seadexTestInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if in.AniListID == 0 {
		in.AniListID = 1
	}
	if in.AniListID < 0 {
		return errField("anilist_id", "must be positive")
	}
	cfg, err := s.app.SeaDexConfig(ctx)
	if err != nil {
		return err
	}
	entry, err := s.app.SeaDexClient(ctx, cfg).Entry(ctx, in.AniListID)
	if err != nil {
		s.app.CountOutbound("seadex", "error")
		return writeJSON(w, http.StatusOK, M{"ok": false, "detail": err.Error(), "base_url": cfg.BaseURL})
	}
	s.app.CountOutbound("seadex", "ok")
	return writeJSON(w, http.StatusOK, M{"ok": true, "base_url": cfg.BaseURL, "anilist_id": in.AniListID, "found": entry.Found, "torrents": len(entry.Torrents)})
}

func (s *Server) handleRSSStatus(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	rows, err := s.app.Store.R().ListIndexers(ctx)
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, i := range rows {
		items = append(items, M{"indexer_id": i.ID, "name": i.Name, "enabled": i.Enabled != 0, "rss": i.Rss != 0, "last_at": nullStr(i.RssLastAt), "last_error": i.RssLastError,
			"last_items": i.RssLastItems, "last_matched": i.RssLastMatched, "last_grabbed": i.RssLastGrabbed})
	}
	out := M{"interval_minutes": s.app.SettingInt(ctx, app.SettingRSSInterval), "indexers": items, "last_job": nil}
	if j, err := s.app.Store.Q().LatestJobByDedupeKey(ctx, app.KindRSSSync); err == nil {
		out["last_job"] = M{"id": j.ID, "state": j.State, "created_at": j.CreatedAt, "finished_at": nullStr(j.FinishedAt), "last_error": j.LastError, "result": rawJSON(j.Result)}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRSSSync(w http.ResponseWriter, r *http.Request) error {
	id, created, err := s.app.EnqueueRSSSync(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
}
