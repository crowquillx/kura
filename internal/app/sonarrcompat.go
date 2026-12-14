package app

import (
	"context"
	"fmt"
	"sort"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store/db"
)

// SettingSonarrCompatMode is the mode of a monitor the Sonarr-compatible
// API (ADR 0027) or the Radarr-compatible API (ADR 0034) creates.
const SettingSonarrCompatMode = "sonarr_compat.mode"

// SettingSonarrCompatShowIDMode is the show ID mode a publish gives a new
// show that holds an anime a request asked for (ADR 0031).
const SettingSonarrCompatShowIDMode = "sonarr_compat.show_id_mode"

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: SettingSonarrCompatMode, Type: "enum", Default: monitor.ModeAll, Options: []string{monitor.ModeAll, monitor.ModeMissing},
			Description: "The mode of a monitor a request through the Sonarr-compatible API (/api/v3) or the Radarr-compatible API (/radarr/api/v3), used by Seerr, creates. all: every regular and special episode, with upgrades. missing: the regular episodes the library lacks, no upgrades."},
		SettingDef{Key: SettingSonarrCompatShowIDMode, Type: "enum", Default: library.ShowIDTMDB, Options: []string{library.ShowIDTMDB, ShowIDInherit},
			Description: "The show ID mode a publish gives a new show that holds an anime a request through the Sonarr-compatible API asked for. tmdb: its tvshow.nfo carries the TMDB series, so a media server that checks requests by TMDB ID (Silo) sees the request fulfilled; refused, and left to follow the presentation, for a franchise a reference library holds or one the datasets tie to no TMDB series. Also left to follow the presentation when its seasons are not TMDB's (a split cour, one anime over several TMDB seasons, a season TMDB numbers otherwise), where a server numbering by TMDB would show files as the wrong episodes. inherit: the show follows the presentation. A show that exists already is never changed."},
	)
}

// SonarrCompatMode returns the sonarr_compat.mode setting.
func (a *App) SonarrCompatMode(ctx context.Context) string {
	if v, _ := a.settingValue(ctx, SettingSonarrCompatMode).(string); v == monitor.ModeMissing {
		return v
	}
	return monitor.ModeAll
}

// requestedShowIDModes gives each show a publish has just stored for the
// first time the mode of sonarr_compat.show_id_mode when one of its anime
// is monitored because of a request (monitor origin sonarr_compat), and
// returns how many it changed. It runs before the show's first tvshow.nfo
// is written: a media server that matched a show by one ID keeps it when
// the NFO later names another. A show whose mode a person set, or for which
// TMDBLayoutProblem finds a problem (no TMDB series, a reference library's
// franchise, or seasons TMDB numbers otherwise), keeps following the
// presentation: there a media server would put files on the wrong
// episodes.
func (a *App) requestedShowIDModes(ctx context.Context, pres db.Presentation, in library.Inputs, rep library.Report) (int, error) {
	if pres.Mode != library.ModeFranchise || len(rep.NewShows) == 0 {
		return 0, nil
	}
	if v, _ := a.settingValue(ctx, SettingSonarrCompatShowIDMode).(string); v != library.ShowIDTMDB {
		return 0, nil
	}
	monitors, err := a.Store.Q().ListMonitors(ctx)
	if err != nil {
		return 0, err
	}
	requested := map[int]bool{}
	for _, m := range monitors {
		if m.Origin == OriginSonarrCompat {
			requested[int(m.AnidbAid)] = true
		}
	}
	if len(requested) == 0 {
		return 0, nil
	}
	anime := map[int64]*library.Anime{}
	for i := range in.Anime {
		anime[in.Anime[i].ID] = &in.Anime[i]
	}
	seasons := map[int][]library.NewSeason{}
	for _, s := range rep.NewSeasons {
		if s.ShowID == 0 {
			seasons[s.ShowRef] = append(seasons[s.ShowRef], s)
		}
	}
	shows, err := a.Store.Q().ListPresentationShows(ctx, pres.ID)
	if err != nil {
		return 0, err
	}
	byFolder := map[string]db.PresentationShow{}
	for _, sh := range shows {
		byFolder[sh.FolderName] = sh
	}
	changed := 0
	for _, ns := range rep.NewShows {
		sh, ok := byFolder[ns.Folder]
		if !ok || sh.ShowIDMode != "" {
			continue
		}
		ss := seasons[ns.Ref]
		sort.Slice(ss, func(i, j int) bool { return ss[i].Season < ss[j].Season })
		var members []*library.Anime
		var numbers []int
		asked := false
		for _, s := range ss {
			if an := anime[s.AnimeID]; an != nil {
				members = append(members, an)
				numbers = append(numbers, s.Season)
				asked = asked || (an.AID != 0 && requested[an.AID])
			}
		}
		if !asked {
			continue
		}
		if problem := library.TMDBLayoutProblem(members, numbers); problem != "" {
			a.Log.Info("publish: a requested show keeps the presentation's show ID mode", "show", sh.FolderName, "reason", problem)
			continue
		}
		err := a.Store.Tx(ctx, func(q *db.Queries) error {
			if err := q.SetShowIDModeOfShow(ctx, db.SetShowIDModeOfShowParams{ShowIDMode: library.ShowIDTMDB, UpdatedAt: a.Store.Now(), ID: sh.ID}); err != nil {
				return err
			}
			return a.Store.Emit(ctx, q, "presentation.show_id_mode_changed", map[string]any{"presentation": pres.Name, "show_id": sh.ID,
				"show": sh.FolderName, "to": library.ShowIDTMDB, "reason": "request"})
		})
		if err != nil {
			return changed, fmt.Errorf("show ID mode of requested show %d: %w", sh.ID, err)
		}
		changed++
	}
	return changed, nil
}

// tmdbLayoutWarnings reports each stored show in mode tmdb that a publish
// has just given a new season that TMDB numbers otherwise: a media server
// that matched the show by TMDB would put that season's files on the wrong
// episodes. It changes nothing; a person decides (ADR 0031).
func (a *App) tmdbLayoutWarnings(ctx context.Context, pres db.Presentation, in library.Inputs, rep library.Report) error {
	if pres.Mode != library.ModeFranchise {
		return nil
	}
	joined := map[int64]bool{}
	for _, s := range rep.NewSeasons {
		if s.ShowID != 0 {
			joined[s.ShowID] = true
		}
	}
	if len(joined) == 0 {
		return nil
	}
	anime := map[int64]*library.Anime{}
	for i := range in.Anime {
		anime[in.Anime[i].ID] = &in.Anime[i]
	}
	q := a.Store.Q()
	ids := make([]int64, 0, len(joined))
	for id := range joined {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		sh, err := q.GetPresentationShow(ctx, db.GetPresentationShowParams{ID: id, PresentationID: pres.ID})
		if err != nil {
			return fmt.Errorf("show %d: %w", id, err)
		}
		mode := sh.ShowIDMode
		if mode == "" {
			mode = pres.ShowIDMode
		}
		if mode != library.ShowIDTMDB {
			continue
		}
		rows, err := q.ListSeasonsOfShow(ctx, id)
		if err != nil {
			return err
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Season < rows[j].Season })
		var members []*library.Anime
		var numbers []int
		for _, r := range rows {
			if an := anime[r.AnimeID]; an != nil {
				members = append(members, an)
				numbers = append(numbers, int(r.Season))
			}
		}
		problem := library.TMDBLayoutProblem(members, numbers)
		if problem == "" {
			continue
		}
		a.Log.Warn("publish: a show in show ID mode tmdb gained a season TMDB numbers otherwise", "show", sh.FolderName, "problem", problem)
		if err := a.Store.Emit(ctx, q, "presentation.show_tmdb_layout_mismatch", map[string]any{"presentation": pres.Name, "show_id": id,
			"show": sh.FolderName, "problem": problem}); err != nil {
			return err
		}
	}
	return nil
}
