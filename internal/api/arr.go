package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/arr"
	"github.com/crowquillx/kura/internal/store/db"
)

// --- Arr sources (ADR 0024) ---

// arrSourceDTO never carries the API key: it is write-only.
func (s *Server) arrSourceDTO(ctx context.Context, r db.ArrSource) M {
	n, _ := s.app.Store.R().CountArrLinksOfSource(ctx, r.ID)
	return M{"id": r.ID, "name": r.Name, "kind": r.Kind, "base_url": r.BaseUrl, "api_key_set": r.ApiKey != "", "profile": r.Profile,
		"linked_profiles": n, "created_at": r.CreatedAt, "updated_at": r.UpdatedAt}
}

type arrSourceInput struct {
	Name    *string `json:"name"`
	Kind    *string `json:"kind"`
	BaseURL *string `json:"base_url"`
	// APIKey is write-only. Absent or empty keeps the stored key.
	APIKey *string `json:"api_key"`
	// Profile is the quality profile of the instance to take when a sync
	// names none: its name or its ID.
	Profile *string `json:"profile"`
}

func (in arrSourceInput) apply(r *db.ArrSource) {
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
	if in.Profile != nil {
		r.Profile = strings.TrimSpace(*in.Profile)
	}
}

func validateArrSource(r db.ArrSource) error {
	fields := map[string]string{}
	if !nameRe.MatchString(r.Name) {
		fields["name"] = "1 to 64 characters: letters, digits, space, . _ -; starting with a letter or digit"
	}
	if r.Kind != arr.KindSonarr {
		fields["kind"] = "must be sonarr; Radarr profiles have another shape and are not supported"
	}
	if len(r.ApiKey) > 4096 || len(r.BaseUrl) > 2048 || len(r.Profile) > 256 {
		fields["base_url"] = "a field is too long"
	}
	if err := app.ArrConfig(r).Validate(); err != nil && len(fields) == 0 {
		fields["arr_source"] = err.Error()
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	return nil
}

func (s *Server) arrSourceByID(r *http.Request) (db.ArrSource, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return db.ArrSource{}, err
	}
	row, err := s.app.Store.Q().GetArrSource(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return row, errNotFound("Arr source")
	}
	return row, err
}

func (s *Server) handleListArrSources(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.R().ListArrSources(r.Context())
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.arrSourceDTO(r.Context(), row))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}

func (s *Server) handleCreateArrSource(w http.ResponseWriter, r *http.Request) error {
	var in arrSourceInput
	if err := decode(r, &in); err != nil {
		return err
	}
	row := db.ArrSource{Kind: arr.KindSonarr}
	in.apply(&row)
	if err := validateArrSource(row); err != nil {
		return err
	}
	sealed, err := s.seal(app.UseArrKey, row.ApiKey)
	if err != nil {
		return err
	}
	now := s.app.Store.Now()
	id, err := s.app.Store.Q().InsertArrSource(r.Context(), db.InsertArrSourceParams{Name: row.Name, Kind: row.Kind, BaseUrl: row.BaseUrl, ApiKey: sealed,
		Profile: row.Profile, CreatedAt: now, UpdatedAt: now})
	if isUniqueErr(err) {
		return errField("name", "another Arr source has this name")
	}
	if err != nil {
		return err
	}
	if row, err = s.app.Store.Q().GetArrSource(r.Context(), id); err != nil {
		return err
	}
	// Names only: a key is never written to the event log.
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "arr_source.changed", M{"arr_source_id": id, "name": row.Name, "change": "created"}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, s.arrSourceDTO(r.Context(), row))
}

func (s *Server) handleGetArrSource(w http.ResponseWriter, r *http.Request) error {
	row, err := s.arrSourceByID(r)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.arrSourceDTO(r.Context(), row))
}

func (s *Server) handleUpdateArrSource(w http.ResponseWriter, r *http.Request) error {
	row, err := s.arrSourceByID(r)
	if err != nil {
		return err
	}
	var in arrSourceInput
	if err := decode(r, &in); err != nil {
		return err
	}
	// The stored key is sealed: it is opened for validation, and written
	// back untouched unless the request brought a new one.
	stored := row.ApiKey
	row.ApiKey = s.app.OpenSecret(app.UseArrKey, stored)
	before := row.ApiKey
	in.apply(&row)
	if err := validateArrSource(row); err != nil {
		return err
	}
	if row.ApiKey != before {
		if stored, err = s.seal(app.UseArrKey, row.ApiKey); err != nil {
			return err
		}
	}
	_, err = s.app.Store.Q().UpdateArrSource(r.Context(), db.UpdateArrSourceParams{Name: row.Name, Kind: row.Kind, BaseUrl: row.BaseUrl, ApiKey: stored,
		Profile: row.Profile, UpdatedAt: s.app.Store.Now(), ID: row.ID})
	if isUniqueErr(err) {
		return errField("name", "another Arr source has this name")
	}
	if err != nil {
		return err
	}
	if row, err = s.app.Store.Q().GetArrSource(r.Context(), row.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "arr_source.changed", M{"arr_source_id": row.ID, "name": row.Name, "change": "updated"}); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.arrSourceDTO(r.Context(), row))
}

func (s *Server) handleDeleteArrSource(w http.ResponseWriter, r *http.Request) error {
	row, err := s.arrSourceByID(r)
	if err != nil {
		return err
	}
	if n, err := s.app.Store.Q().CountArrLinksOfSource(r.Context(), row.ID); err != nil {
		return err
	} else if n > 0 {
		return errConflict("arr_source_in_use", "quality profiles are synced from this source; unlink them first")
	}
	if _, err := s.app.Store.Q().DeleteArrSource(r.Context(), row.ID); err != nil {
		return err
	}
	if err := s.app.Store.Emit(r.Context(), s.app.Store.Q(), "arr_source.changed", M{"arr_source_id": row.ID, "name": row.Name, "change": "deleted"}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// arrError turns a failure of the instance into a 502 with its code. The
// text never holds the key.
func arrError(err error) error {
	var ae *arr.Error
	if errors.As(err, &ae) {
		return &Error{Status: http.StatusBadGateway, Code: "arr_" + ae.Code, Message: ae.Detail}
	}
	if errors.Is(err, app.ErrArrLinkChanged) {
		return errConflict("arr_link_changed", err.Error())
	}
	if errors.Is(err, app.ErrArrNoSource) || (err != nil && strings.HasPrefix(err.Error(), "no Arr source named")) {
		return errField("source", err.Error())
	}
	return err
}

// handleTestArrSource asks the instance who it is and lists its quality
// profiles. A failure is an answer, not an error of this API.
func (s *Server) handleTestArrSource(w http.ResponseWriter, r *http.Request) error {
	row, err := s.arrSourceByID(r)
	if err != nil {
		return err
	}
	st, err := s.app.ArrClient(r.Context(), row).Test(r.Context())
	out := M{"ok": err == nil, "app_name": st.AppName, "version": st.Version, "profiles": orEmpty(st.Profiles), "code": "", "detail": ""}
	var ae *arr.Error
	switch {
	case errors.As(err, &ae):
		out["code"], out["detail"] = ae.Code, ae.Detail
	case err != nil:
		return err
	}
	return writeJSON(w, http.StatusOK, out)
}

// --- Sync of a quality profile ---

type arrSyncInput struct {
	// Source is the name of the Arr source; empty means the one the
	// profile is linked to, or the only one registered.
	Source string `json:"source"`
	// ArrProfile is the instance's quality profile, by name or ID; empty
	// means the linked one, or the source's own.
	ArrProfile string `json:"arr_profile"`
	DryRun     bool   `json:"dry_run"`
}

func (s *Server) handleSyncArrProfile(w http.ResponseWriter, r *http.Request) error {
	row, err := s.profileByID(r)
	if err != nil {
		return err
	}
	var in arrSyncInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	res, err := s.app.SyncArrProfile(r.Context(), row.ID, app.ArrSyncOptions{Source: strings.TrimSpace(in.Source), ArrProfile: strings.TrimSpace(in.ArrProfile), DryRun: in.DryRun})
	if err != nil {
		return arrError(err)
	}
	if row, err = s.app.Store.Q().GetQualityProfile(r.Context(), row.ID); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"result": res, "profile": s.profileDTO(r.Context(), row)})
}

type arrCreateInput struct {
	// Name of the new Kura profile; empty means the name of the Sonarr
	// profile.
	Name       string `json:"name"`
	Source     string `json:"source"`
	ArrProfile string `json:"arr_profile"`
	DryRun     bool   `json:"dry_run"`
}

// handleCreateProfileFromArr makes a Kura profile from a Sonarr profile in
// one step: Kura's default for the typed fields, and the arr section.
func (s *Server) handleCreateProfileFromArr(w http.ResponseWriter, r *http.Request) error {
	var in arrCreateInput
	if err := decode(r, &in); err != nil {
		return err
	}
	name := strings.TrimSpace(in.Name)
	if name != "" && !nameRe.MatchString(name) {
		return errField("name", "1 to 64 characters: letters, digits, space, . _ -; starting with a letter or digit")
	}
	res, err := s.app.CreateProfileFromArr(r.Context(), name, app.ArrSyncOptions{Source: strings.TrimSpace(in.Source), ArrProfile: strings.TrimSpace(in.ArrProfile), DryRun: in.DryRun})
	if isUniqueErr(err) {
		return errField("name", "another profile has this name")
	}
	if errors.Is(err, app.ErrArrProfileName) {
		return errField("name", err.Error())
	}
	if err != nil {
		return arrError(err)
	}
	if in.DryRun {
		return writeJSON(w, http.StatusOK, M{"result": res, "profile": nil})
	}
	row, err := s.app.Store.Q().GetQualityProfile(r.Context(), res.ProfileID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, M{"result": res, "profile": s.profileDTO(r.Context(), row)})
}

// handleUnlinkArrProfile ends the sync of a profile. With ?remove=true the
// arr section goes too and the profile is scored by Kura's own model again.
func (s *Server) handleUnlinkArrProfile(w http.ResponseWriter, r *http.Request) error {
	row, err := s.profileByID(r)
	if err != nil {
		return err
	}
	if err := s.app.UnlinkArrProfile(r.Context(), row.ID, r.URL.Query().Get("remove") == "true"); err != nil {
		return err
	}
	if row, err = s.app.Store.Q().GetQualityProfile(r.Context(), row.ID); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.profileDTO(r.Context(), row))
}

// keepArrSection puts the stored arr section into a profile document that
// was sent without one. The section is owned by the sync: a client that
// edits the typed fields, and one that does not know the section at all,
// must not lose it by saving. It is removed by unlinking.
func keepArrSection(stored string, doc json.RawMessage) json.RawMessage {
	var have, sent map[string]json.RawMessage
	if json.Unmarshal([]byte(stored), &have) != nil || json.Unmarshal(doc, &sent) != nil {
		return doc
	}
	section, ok := have["arr"]
	if _, given := sent["arr"]; given || !ok || bytes.Equal(bytes.TrimSpace(section), []byte("null")) {
		return doc
	}
	sent["arr"] = section
	out, err := json.Marshal(sent)
	if err != nil {
		return doc
	}
	return out
}

// --- Import from Sonarr ---

type sonarrImportInput struct {
	Filter    string `json:"filter"`
	Tag       string `json:"tag"`
	ProfileID int64  `json:"profile_id"`
	Mode      string `json:"mode"`
	// Keys and Search are read by an apply only.
	Keys   []string `json:"keys"`
	Search bool     `json:"search"`
}

func (s *Server) sonarrImportOptions(r *http.Request) (app.SonarrImportOptions, sonarrImportInput, error) {
	row, err := s.arrSourceByID(r)
	if err != nil {
		return app.SonarrImportOptions{}, sonarrImportInput{}, err
	}
	var in sonarrImportInput
	if err := decodeOptional(r, &in); err != nil {
		return app.SonarrImportOptions{}, in, err
	}
	if len(in.Tag) > 256 || len(in.Keys) > 10000 {
		return app.SonarrImportOptions{}, in, errField("keys", "too many keys, or a tag that is too long")
	}
	return app.SonarrImportOptions{Source: row.Name, Filter: in.Filter, Tag: in.Tag, ProfileID: in.ProfileID, Mode: in.Mode}, in, nil
}

func sonarrImportError(err error) error {
	if errors.Is(err, app.ErrSonarrImport) {
		return errField("import", strings.TrimPrefix(err.Error(), app.ErrSonarrImport.Error()+": "))
	}
	return arrError(err)
}

// handlePreviewSonarrImport is the dry run: Sonarr is read, nothing is
// written.
func (s *Server) handlePreviewSonarrImport(w http.ResponseWriter, r *http.Request) error {
	opt, _, err := s.sonarrImportOptions(r)
	if err != nil {
		return err
	}
	prev, err := s.app.PreviewSonarrImport(r.Context(), opt)
	if err != nil {
		return sonarrImportError(err)
	}
	return writeJSON(w, http.StatusOK, prev)
}

// handleApplySonarrImport creates the monitors of the selected rows.
func (s *Server) handleApplySonarrImport(w http.ResponseWriter, r *http.Request) error {
	opt, in, err := s.sonarrImportOptions(r)
	if err != nil {
		return err
	}
	if len(in.Keys) == 0 {
		return errField("keys", "select at least one row")
	}
	res, err := s.app.ApplySonarrImport(r.Context(), opt, in.Keys, in.Search)
	if err != nil {
		return sonarrImportError(err)
	}
	return writeJSON(w, http.StatusOK, res)
}
