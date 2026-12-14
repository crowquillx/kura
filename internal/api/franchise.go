package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
)

// layoutError maps the errors of the layout actions to API errors.
func layoutError(err error) error {
	switch {
	case errors.Is(err, app.ErrNotFranchise):
		return errConflict("not_franchise", "the presentation is not in mode franchise; it has no stored shows")
	case errors.Is(err, app.ErrNoSuchShow):
		return errNotFound("show")
	case errors.Is(err, app.ErrNoSuchSeason):
		return errConflict("not_placed", "the anime has no season in this presentation yet; give show_id or own_show")
	case errors.Is(err, app.ErrNothingToPlace):
		return errNotFound("anime")
	case errors.Is(err, app.ErrSeasonTaken):
		return errConflict("season_taken", err.Error())
	case errors.Is(err, app.ErrFolderTaken):
		return errConflict("folder_taken", err.Error())
	case errors.Is(err, app.ErrInvalidLayout):
		return errField("layout", err.Error())
	case errors.Is(err, app.ErrInvalidShowIDMode):
		return errField("mode", "one of none, synthetic_imdb, tmdb, inherit")
	case errors.Is(err, app.ErrInvalidSeasonOrder):
		return errField("season_order", "one of release, frozen")
	}
	var refused *app.ShowIDRefused
	if errors.As(err, &refused) {
		return errConflict("show_id_refused", refused.Error())
	}
	return err
}

// handleSetShowID sets the show ID mode of one show: which provider ID its
// tvshow.nfo carries. "inherit" makes the show follow its presentation. It
// changes the stored option only; the next publish rewrites the show's
// tvshow.nfo and nothing else.
func (s *Server) handleSetShowID(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	show, err := pathID(r, "show_id")
	if err != nil {
		return err
	}
	var in struct {
		Mode string `json:"mode"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Mode == "" {
		return errField("mode", "one of none, synthetic_imdb, tmdb, inherit")
	}
	out, err := s.app.SetShowIDModeOfShow(r.Context(), p, show, in.Mode)
	if err != nil {
		return layoutError(err)
	}
	return writeJSON(w, http.StatusOK, out)
}

// handleResolvePublishedEpisode translates a show's synthetic IMDb ID and
// the season and episode number of a published file name to the AniDB
// episode. It is what a media-server plugin asks when all it has is the
// media server's own numbers.
func (s *Server) handleResolvePublishedEpisode(w http.ResponseWriter, r *http.Request) error {
	imdb := r.URL.Query().Get("show_imdb")
	if !library.IsSyntheticIMDb(imdb) {
		return errField("show_imdb", "a synthetic show ID: tt9 and nine digits")
	}
	season, ok, err := queryInt(r, "season", 0, 10_000)
	if err != nil {
		return err
	}
	if !ok {
		return errField("season", "required: the season number in the published file name")
	}
	episode, ok, err := queryInt(r, "episode", 1, 1_000_000)
	if err != nil {
		return err
	}
	if !ok {
		return errField("episode", "required: the episode number in the published file name")
	}
	ep, err := s.app.ResolvePublishedEpisode(r.Context(), imdb, season, episode)
	if errors.Is(err, app.ErrNoPublishedShow) {
		return errNotFound("a published episode with this show ID, season and episode")
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, ep)
}

// handleListShows lists the stored shows and seasons of a franchise
// presentation.
func (s *Server) handleListShows(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	shows, err := s.app.PresentationShows(r.Context(), p)
	if err != nil {
		return layoutError(err)
	}
	return writeJSON(w, http.StatusOK, M{"items": shows, "total": len(shows)})
}

// handleRenumberShow numbers the seasons of one show in the order of first
// airing. It changes the stored layout; the next publish moves the links.
func (s *Server) handleRenumberShow(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	show, err := pathID(r, "show_id")
	if err != nil {
		return err
	}
	var in struct {
		DryRun bool `json:"dry_run"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if in.DryRun {
		prev, err := s.app.PreviewRenumberShow(r.Context(), p, show)
		if err != nil {
			return layoutError(err)
		}
		return writeJSON(w, http.StatusOK, prev)
	}
	out, err := s.app.RenumberShow(r.Context(), p, show)
	if err != nil {
		return layoutError(err)
	}
	return writeJSON(w, http.StatusOK, out)
}

// handleSetSeasonOrder sets the season order of one show: anime_ids, every
// season of the show in the order wanted, makes it manual; mode "release"
// returns it to the order of release. Either renumbers the show in the
// stored layout; the next publish moves the links. dry_run previews.
func (s *Server) handleSetSeasonOrder(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	show, err := pathID(r, "show_id")
	if err != nil {
		return err
	}
	var in struct {
		AnimeIDs []int64 `json:"anime_ids"`
		Mode     string  `json:"mode"`
		DryRun   bool    `json:"dry_run"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	req := app.SeasonOrderInput{AnimeIDs: in.AnimeIDs}
	switch in.Mode {
	case "", library.SeasonOrderManual:
		if len(in.AnimeIDs) == 0 {
			return errField("anime_ids", "every season of the show, by anime row ID, in the order wanted; or mode release")
		}
	case library.SeasonOrderRelease:
		if len(in.AnimeIDs) > 0 {
			return errField("anime_ids", "mode release takes no anime_ids: the order of release decides")
		}
		req.Release = true
	default:
		return errField("mode", "manual (with anime_ids) or release")
	}
	return s.seasonOrder(w, r, p, show, req, in.DryRun)
}

// handleReleaseSeasonOrder returns a show to the order of release: the same
// as PUT with mode release. ?dry_run=true previews.
func (s *Server) handleReleaseSeasonOrder(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	show, err := pathID(r, "show_id")
	if err != nil {
		return err
	}
	dry := false
	if v := r.URL.Query().Get("dry_run"); v != "" {
		if dry, err = strconv.ParseBool(v); err != nil {
			return errField("dry_run", "true or false")
		}
	}
	return s.seasonOrder(w, r, p, show, app.SeasonOrderInput{Release: true}, dry)
}

func (s *Server) seasonOrder(w http.ResponseWriter, r *http.Request, p db.Presentation, show int64, in app.SeasonOrderInput, dryRun bool) error {
	if dryRun {
		prev, err := s.app.PreviewShowSeasonOrder(r.Context(), p, show, in)
		if err != nil {
			return layoutError(err)
		}
		return writeJSON(w, http.StatusOK, prev)
	}
	out, err := s.app.SetShowSeasonOrder(r.Context(), p, show, in)
	if err != nil {
		return layoutError(err)
	}
	return writeJSON(w, http.StatusOK, out)
}

// handleRenameShow names one show and its seasons again: from the metadata
// with an empty body, or as the body says.
func (s *Server) handleRenameShow(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	show, err := pathID(r, "show_id")
	if err != nil {
		return err
	}
	var in struct {
		Title        *string           `json:"title"`
		Year         *int              `json:"year"`
		SeasonTitles map[string]string `json:"season_titles"`
		DryRun       bool              `json:"dry_run"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	req := app.RenameInput{Title: in.Title, Year: in.Year}
	for k, v := range in.SeasonTitles {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil || id <= 0 {
			return errField("season_titles", "keys are anime row IDs")
		}
		if req.SeasonTitles == nil {
			req.SeasonTitles = map[int64]string{}
		}
		req.SeasonTitles[id] = v
	}
	if in.DryRun {
		prev, err := s.app.PreviewRenameShow(r.Context(), p, show, req)
		if err != nil {
			return layoutError(err)
		}
		return writeJSON(w, http.StatusOK, prev)
	}
	out, err := s.app.RenameShow(r.Context(), p, show, req)
	if err != nil {
		return layoutError(err)
	}
	return writeJSON(w, http.StatusOK, out)
}

// handlePlaceSeason is the manual override of one anime's place: another
// show, a show of its own, another season number, another title.
func (s *Server) handlePlaceSeason(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	anime, err := pathID(r, "anime_id")
	if err != nil {
		return err
	}
	var in struct {
		app.PlaceInput
		DryRun bool `json:"dry_run"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	return s.placeSeason(w, r, p, anime, in.PlaceInput, in.DryRun)
}

func (s *Server) placeSeason(w http.ResponseWriter, r *http.Request, p db.Presentation, anime int64, in app.PlaceInput, dryRun bool) error {
	if dryRun {
		prev, err := s.app.PreviewPlaceSeason(r.Context(), p, anime, in)
		if err != nil {
			return layoutError(err)
		}
		return writeJSON(w, http.StatusOK, prev)
	}
	out, err := s.app.PlaceSeason(r.Context(), p, anime, in)
	if err != nil {
		return layoutError(err)
	}
	return writeJSON(w, http.StatusOK, out)
}

// handlePlaceInShow places an anime in the show the path names: the same
// action as handlePlaceSeason, addressed by the show, so that the three
// layout actions of a show sit side by side and each takes dry_run.
func (s *Server) handlePlaceInShow(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	show, err := pathID(r, "show_id")
	if err != nil {
		return err
	}
	var in struct {
		AnimeID int64   `json:"anime_id"`
		Season  *int    `json:"season"`
		Title   *string `json:"title"`
		DryRun  bool    `json:"dry_run"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.AnimeID <= 0 {
		return errField("anime_id", "the row ID of the anime to place")
	}
	return s.placeSeason(w, r, p, in.AnimeID, app.PlaceInput{ShowID: &show, Season: in.Season, Title: in.Title}, in.DryRun)
}

// handleConvert changes the mode of a presentation and publishes it in the
// new mode, or plans that with dry_run. It runs in the request: a
// conversion moves links with one rename each and writes small files.
func (s *Server) handleConvert(w http.ResponseWriter, r *http.Request) error {
	p, err := s.presentationByID(r)
	if err != nil {
		return err
	}
	var in struct {
		Mode    string `json:"mode"`
		DryRun  bool   `json:"dry_run"`
		Force   bool   `json:"force"`
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if !library.ValidMode(in.Mode) {
		return errField("mode", "franchise or anidb")
	}
	if want := "force publish " + p.Name; in.Force && in.Confirm != want {
		return errField("confirm", fmt.Sprintf("force lifts the mass-removal gate; send confirm = %q to proceed", want))
	}
	out, err := s.app.ConvertPresentation(r.Context(), p, in.Mode, app.PublishOptions{DryRun: in.DryRun, Force: in.Force})
	if err != nil {
		switch {
		case errors.Is(err, app.ErrNoTargets):
			return errConflict("no_targets", err.Error())
		case errors.Is(err, publish.ErrTooManyRemovals):
			return errConflict("too_many_removals", err.Error())
		}
		return errConflict("convert_failed", err.Error())
	}
	if !in.DryRun && len(out.Result.ChangedDirs) > 0 {
		s.app.NotifyChanged(r.Context(), p.ID, s.app.ScanDirs(r.Context(), p.RootPath, out.Result))
	}
	p.Mode = in.Mode
	lib := out.Library
	return writeJSON(w, http.StatusOK, M{
		"presentation": presentationDTO(p), "dry_run": in.DryRun, "from_mode": out.FromMode, "to_mode": in.Mode,
		"desired":   M{"shows": lib.Shows, "links": lib.Links, "sidecars": lib.Sidecars},
		"op_counts": out.OpCounts, "ops_total": len(out.Plan.Ops),
		"removals": out.Plan.Removals(), "remove_fraction": out.Plan.RemoveFraction(), "owned_links": out.Plan.OwnedLinks,
		"conflicts_total": len(out.Plan.Conflicts), "drifted_total": len(out.Plan.Drifted), "held_total": len(out.Plan.Held),
		"foreign_total": len(out.Plan.Foreign), "result": out.Result.Counts,
		"new_shows": orEmpty(lib.NewShows), "new_seasons": orEmpty(lib.NewSeasons),
		"out_of_order_seasons": orEmpty(lib.OutOfOrder), "title_changes": orEmpty(lib.TitleChanges),
		"reordered_shows": orEmpty(lib.Reordered), "order_held": orEmpty(lib.OrderHeld),
	})
}

func orEmpty[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

var imageTypes = map[string]string{"jpg": "image/jpeg", "png": "image/png", "webp": "image/webp", "gif": "image/gif"}

// serveImage writes an image from Kura's image cache. The content type is
// the one of the stored file (the cache names a file by the format found
// in its bytes), never one a remote server claimed. The answer may be kept
// by the browser that asked and by nothing shared, and is revalidated by
// an entity tag over the bytes.
func serveImage(w http.ResponseWriter, r *http.Request, data []byte, ext, what string) error {
	ct := imageTypes[ext]
	if ct == "" {
		return errNotFound(what)
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	for _, m := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		if strings.TrimPrefix(strings.TrimSpace(m), "W/") == etag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(data)
	return err
}

// handleAnimePoster serves the anime's poster from Kura's image cache. It
// never fetches anything: 404 until the image was downloaded.
func (s *Server) handleAnimePoster(w http.ResponseWriter, r *http.Request) error {
	_, aid, err := s.animeAID(r)
	if err != nil {
		return err
	}
	data, ext, ok := s.app.PosterOf(r.Context(), aid)
	if !ok {
		return errNotFound("poster")
	}
	return serveImage(w, r, data, ext, "poster")
}

// handleMetadataStatus reports what AniList and ani.zip have supplied.
func (s *Server) handleMetadataStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := s.app.MetadataStatus(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, st)
}
