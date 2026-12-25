package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
)

// handleCatalogSearch finds AniDB anime to add, by title, by AniDB ID or
// address, and optionally through AniList's search. Each result says
// whether the library holds it, whether a monitor watches it and whether a
// reference library holds its franchise.
func (s *Server) handleCatalogSearch(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) > 200 {
		return errField("q", "at most 200 characters")
	}
	online, _, err := queryBool(r, "online")
	if err != nil {
		return err
	}
	limit, _, err := queryInt(r, "limit", 1, 100)
	if err != nil {
		return err
	}
	res, err := s.app.SearchCatalog(ctx, q, online, limit)
	if errors.Is(err, datasets.ErrNoActive) {
		return errConflict("no_datasets", "no mapping dataset is loaded; the search reads the anime and titles it holds")
	}
	if err != nil {
		return err
	}
	data, titles, err := s.app.Data(ctx)
	if err != nil {
		return err
	}
	aids := make([]int, len(res.Hits))
	for i, h := range res.Hits {
		aids[i] = h.AID
	}
	merged, err := s.app.MergedMetaOf(ctx, aids)
	if err != nil {
		return err
	}
	meta, err := s.animeMetaOf(ctx, aids, merged)
	if err != nil {
		return err
	}
	owned, err := s.app.OwnershipIndex(ctx)
	if err != nil {
		return err
	}
	inLibrary := map[int64]int64{}
	rows, err := s.app.Store.R().ListAnime(ctx)
	if err != nil {
		return err
	}
	for _, a := range rows {
		if a.AnidbAid.Valid {
			inLibrary[a.AnidbAid.Int64] = a.ID
		}
	}
	monitored := map[int64]int64{}
	mons, err := s.app.Store.Q().ListMonitors(ctx)
	if err != nil {
		return err
	}
	for _, m := range mons {
		monitored[m.AnidbAid] = m.ID
	}
	items := make([]M, 0, len(res.Hits))
	for _, h := range res.Hits {
		aid := int64(h.AID)
		rec, _ := data.Index.Anime(h.AID)
		title := h.Title
		if len(rec.Titles) > 0 {
			title = rec.Titles[0].Value
		}
		if m, ok := meta[aid]; ok && m.title != "" {
			title = m.title
		}
		year := rec.Year
		if year == 0 {
			year = titles.Year(h.AID)
		}
		item := M{"aid": aid, "title": title, "matched_title": h.Title, "via": h.Via, "rank": h.Rank,
			"type": optStr(rec.Type), "year": nil, "episodes": nil, "anilist_id": nil, "anime_id": nil, "monitor_id": nil, "poster_url": nil,
			"owned_elsewhere": ownedDTO(owned.Of(h.AID))}
		if year > 0 {
			item["year"] = year
		}
		if n := rec.Last[domain.KindRegular]; n > 0 {
			item["episodes"] = n
		}
		if h.AniListID > 0 {
			item["anilist_id"] = h.AniListID
		}
		if id, ok := inLibrary[aid]; ok {
			item["anime_id"] = id
		}
		if id, ok := monitored[aid]; ok {
			item["monitor_id"] = id
		}
		if m, ok := meta[aid]; ok && m.poster {
			item["poster_url"] = catalogPosterURL(aid)
		}
		items = append(items, item)
	}
	return writeJSON(w, http.StatusOK, M{"query": q, "items": items, "anilist": res})
}

func catalogPosterURL(aid int64) string {
	return Prefix + "/catalog/" + strconv.FormatInt(aid, 10) + "/poster"
}

// handleCatalogPoster serves the cached poster of any AniDB anime, in the
// library or not: an anime gets one once its metadata was fetched, which
// starting a monitor does.
func (s *Server) handleCatalogPoster(w http.ResponseWriter, r *http.Request) error {
	aid, err := pathID(r, "aid")
	if err != nil {
		return err
	}
	data, ext, ok := s.app.PosterOf(r.Context(), int(aid))
	if !ok {
		return errNotFound("poster")
	}
	return serveImage(w, r, data, ext, "poster")
}
