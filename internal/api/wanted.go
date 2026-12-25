package api

import (
	"context"
	"net/http"
	"strconv"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store/db"
)

// libraryAnimeByAID maps AniDB IDs to library anime row IDs.
func (s *Server) libraryAnimeByAID(ctx context.Context) (map[int64]int64, error) {
	rows, err := s.app.Store.R().ListAnime(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		if r.AnidbAid.Valid {
			out[r.AnidbAid.Int64] = r.ID
		}
	}
	return out, nil
}

// metaView is the stored metadata of some anime, with those of their
// posters that are in the cache: what a list across anime shows (title,
// poster, air dates) without asking anything.
type metaView struct {
	merged map[int]*library.Meta
	cached map[string]bool
	inLib  map[int64]int64
}

// loadMetaView loads the view of the anime given, and with library of every
// library anime besides.
func (s *Server) loadMetaView(ctx context.Context, aids []int, library bool) (metaView, error) {
	var v metaView
	var err error
	if v.inLib, err = s.libraryAnimeByAID(ctx); err != nil {
		return v, err
	}
	if library {
		aids = append([]int(nil), aids...)
		for aid := range v.inLib {
			aids = append(aids, int(aid))
		}
	}
	if v.merged, err = s.app.MergedMetaOf(ctx, aids); err != nil {
		return v, err
	}
	v.cached, err = s.app.CachedPosters(ctx, v.merged)
	return v, err
}

// title is the preferred title from the metadata, else the datasets' one.
func (v metaView) title(s *Server, ctx context.Context, aid int) string {
	if m := v.merged[aid]; m != nil && m.Title != "" {
		return m.Title
	}
	return s.animeTitle(ctx, aid)
}

// poster is the address of the anime's cached poster: the library route
// for an anime in the library, the catalogue route otherwise; nil when no
// poster is cached.
func (v metaView) poster(aid int) any {
	m := v.merged[aid]
	if m == nil || app.FirstCachedPoster(m, v.cached) == "" {
		return nil
	}
	if id, ok := v.inLib[int64(aid)]; ok {
		return Prefix + "/anime/" + strconv.FormatInt(id, 10) + "/poster"
	}
	return Prefix + "/catalog/" + strconv.Itoa(aid) + "/poster"
}

func monitoredAIDs(monitors []db.Monitor) []int {
	aids := make([]int, len(monitors))
	for i, m := range monitors {
		aids[i] = int(m.AnidbAid)
	}
	return aids
}

func (v metaView) animeID(aid int) any {
	if id, ok := v.inLib[int64(aid)]; ok {
		return id
	}
	return nil
}

// airDate is the stored air date of an episode, or nil.
func (v metaView) airDate(ref domain.EpisodeRef) any {
	m := v.merged[ref.AID]
	if m == nil {
		return nil
	}
	if e, ok := m.Episodes[library.EpisodeKey{Kind: ref.Kind, Number: ref.Number}]; ok && e.AirDate != "" {
		return e.AirDate
	}
	return nil
}

// wantedKinds are the filters of GET /wanted.
var wantedKinds = map[string]func(monitor.Want) bool{
	"":          func(monitor.Want) bool { return true },
	"all":       func(monitor.Want) bool { return true },
	"missing":   func(w monitor.Want) bool { return !w.InFlight && w.Reason == monitor.ReasonMissing },
	"upgrades":  func(w monitor.Want) bool { return !w.InFlight && w.Reason != monitor.ReasonMissing },
	"in_flight": func(w monitor.Want) bool { return w.InFlight },
}

// handleWanted is GET /wanted: what every monitor wants, as one flat list
// with each anime's title and poster, a page at a time, and a summary per
// monitor. It replaces one GET /monitors/{id}/wanted per monitor.
func (s *Server) handleWanted(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	kind := r.URL.Query().Get("kind")
	keep, ok := wantedKinds[kind]
	if !ok {
		return errField("kind", "one of missing, upgrades, in_flight, all")
	}
	pageNo, _, err := queryInt(r, "page", 1, 1_000_000)
	if err != nil {
		return err
	}
	if pageNo == 0 {
		pageNo = 1
	}
	size, hasSize, err := queryInt(r, "page_size", 1, 500)
	if err != nil {
		return err
	}
	if !hasSize {
		size = 100
	}
	monitors, err := s.app.Store.R().ListMonitors(ctx)
	if err != nil {
		return err
	}
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return err
	}
	view, err := s.loadMetaView(ctx, monitoredAIDs(monitors), false)
	if err != nil {
		return err
	}
	all := []M{}
	summaries := make([]M, 0, len(monitors))
	counts := M{"all": 0, "missing": 0, "upgrades": 0, "in_flight": 0}
	add := func(key string) { counts[key] = counts[key].(int) + 1 }
	for _, m := range monitors {
		wants, _, lib, err := e.WantedOf(ctx, m)
		if err != nil {
			return errConflict("no_datasets", "no mapping dataset is loaded")
		}
		aid := int(m.AnidbAid)
		title := view.title(s, ctx, aid)
		sum := M{"monitor_id": m.ID, "aid": m.AnidbAid, "anime_id": view.animeID(aid), "title": title, "poster_url": view.poster(aid), "mode": m.Mode,
			"profile_id": m.ProfileID, "enabled": m.Enabled != 0, "last_search_at": nullStr(m.LastSearchAt), "episodes_in_library": len(lib.Have),
			"total": len(wants), "missing": 0, "upgrades": 0, "in_flight": 0, "shown": 0}
		for _, wnt := range wants {
			add("all")
			switch {
			case wnt.InFlight:
				sum["in_flight"] = sum["in_flight"].(int) + 1
				add("in_flight")
			case wnt.Reason == monitor.ReasonMissing:
				sum["missing"] = sum["missing"].(int) + 1
				add("missing")
			default:
				sum["upgrades"] = sum["upgrades"].(int) + 1
				add("upgrades")
			}
			if !keep(wnt) {
				continue
			}
			sum["shown"] = sum["shown"].(int) + 1
			all = append(all, M{"monitor_id": m.ID, "aid": wnt.Ref.AID, "anime_id": sum["anime_id"], "title": title, "poster_url": sum["poster_url"],
				"kind": wnt.Ref.Kind, "number": wnt.Ref.Number, "label": wnt.Ref.Label(), "reason": wnt.Reason, "in_flight": wnt.InFlight,
				"air_date": view.airDate(wnt.Ref)})
		}
		summaries = append(summaries, sum)
	}
	p := page{Limit: size, Offset: (pageNo - 1) * size}
	return writeJSON(w, http.StatusOK, M{"items": slicePage(all, p), "total": len(all), "page": pageNo, "page_size": size, "kind": kindOrAll(kind),
		"counts": counts, "monitors": summaries})
}

func kindOrAll(k string) string {
	if k == "" {
		return "all"
	}
	return k
}
