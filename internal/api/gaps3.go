package api

import (
	"errors"
	"net/http"
	"sort"
	"strconv"

	"github.com/crowquillx/kura/internal/app"
)

// handleEpisodeStill serves the still of an episode from the image cache.
// It never fetches anything: 404 until the image was downloaded.
func (s *Server) handleEpisodeStill(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	data, ext, ok, err := s.app.StillOf(r.Context(), id)
	if errors.Is(err, app.ErrNoSuchEpisode) {
		return errNotFound("episode")
	}
	if err != nil {
		return err
	}
	if !ok {
		return errNotFound("still")
	}
	return serveImage(w, r, data, ext, "still")
}

// handleSeasonPoster serves the poster of one season of a stored show:
// the poster of the anime placed there; for season 0, the poster of the
// show's first season. It never fetches anything.
func (s *Server) handleSeasonPoster(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	show, err := pathID(r, "show_id")
	if err != nil {
		return err
	}
	season, err := strconv.Atoi(r.PathValue("season"))
	if err != nil || season < 0 || season > 1000 {
		return errBadRequest("season must be a whole number from 0")
	}
	data, ext, ok, err := s.app.SeasonPosterOf(r.Context(), p, show, season)
	switch {
	case errors.Is(err, app.ErrNoSuchSeason):
		return errNotFound("season")
	case err != nil:
		return layoutError(err)
	case !ok:
		return errNotFound("poster")
	}
	return serveImage(w, r, data, ext, "poster")
}

// handleRefreshAllMetadata queues a metadata refresh of the whole library:
// one job per batch of anime, each within the refresh time budget and the
// sources' own rate limits.
func (s *Server) handleRefreshAllMetadata(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Force bool `json:"force"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	out, err := s.app.EnqueueMetadataAll(r.Context(), in.Force)
	if errors.Is(err, app.ErrNoMetadataSource) {
		return errConflict("anidb_not_configured", "no metadata source can be asked: the AniDB HTTP API is not enabled and configured, and AniList and ani.zip are switched off")
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, out)
}

// handleEventKinds lists every kind of event Kura writes, with how many
// rows of each the log holds now, and any kind the log holds that this
// build does not know (written by an older or newer one).
func (s *Server) handleEventKinds(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.ReadDB().QueryContext(r.Context(), `SELECT kind, COUNT(*), MAX(id) FROM events GROUP BY kind`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type seen struct{ count, last int64 }
	counts := map[string]seen{}
	for rows.Next() {
		var k string
		var c seen
		if err := rows.Scan(&k, &c.count, &c.last); err != nil {
			return err
		}
		counts[k] = c
	}
	if err := rows.Err(); err != nil {
		return err
	}
	items := []M{}
	for _, k := range app.EventKinds() {
		c := counts[k.Kind]
		delete(counts, k.Kind)
		items = append(items, M{"kind": k.Kind, "description": k.Description, "known": true, "count": c.count, "last_event_id": c.last})
	}
	unknown := make([]string, 0, len(counts))
	for k := range counts {
		unknown = append(unknown, k)
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		items = append(items, M{"kind": k, "description": "", "known": false, "count": counts[k].count, "last_event_id": counts[k].last})
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}
