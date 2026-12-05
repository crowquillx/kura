package api

import (
	"net/http"

	"github.com/crowquillx/kura/internal/app"
)

// tmdbDTO never includes the key: api_key_set says whether one is stored.
func tmdbDTO(c app.TMDBSettings) M {
	return M{"enabled": c.Enabled, "api_key_set": c.APIKey != ""}
}

func (s *Server) handleGetTMDB(w http.ResponseWriter, r *http.Request) error {
	cfg, err := s.app.TMDBSettings(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, tmdbDTO(cfg))
}

type tmdbInput struct {
	Enabled bool `json:"enabled"`
	// APIKey is write-only. Absent or empty keeps the stored key.
	APIKey string `json:"api_key"`
	// ClearAPIKey removes the stored key; it cannot come with a new one.
	ClearAPIKey bool `json:"clear_api_key"`
}

func (s *Server) handlePutTMDB(w http.ResponseWriter, r *http.Request) error {
	var in tmdbInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if len(in.APIKey) > 4096 {
		return errBadRequest("a field is too long")
	}
	if in.ClearAPIKey && in.APIKey != "" {
		return errField("clear_api_key", "cannot be combined with a new key")
	}
	if err := s.app.SetTMDBSettings(r.Context(), app.TMDBSettings{Enabled: in.Enabled, APIKey: in.APIKey}, in.ClearAPIKey); err != nil {
		return errField("api_key", err.Error())
	}
	cfg, err := s.app.TMDBSettings(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, tmdbDTO(cfg))
}
