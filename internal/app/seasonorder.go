package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store/db"
)

// ErrInvalidSeasonOrder reports an unknown season order mode.
var ErrInvalidSeasonOrder = errors.New("unknown season order mode")

// lazyTargetHealth returns the planner's TargetHealthy: whether a link
// target lies on a storage root whose probe is healthy. The roots are
// probed at the first call only, so a plan that renumbers nothing probes
// nothing beyond what the publisher does anyway. A target under no
// storage root is not healthy.
func (a *App) lazyTargetHealth(ctx context.Context, pres db.Presentation) func(string) bool {
	var once sync.Once
	health := map[string]bool{} // by media path
	return func(target string) bool {
		once.Do(func() {
			roots, err := a.Store.Q().ListStorageRoots(ctx)
			if err != nil {
				a.Log.Error("list storage roots for the season order", "error", err)
				return
			}
			for _, r := range roots {
				if strings.HasPrefix(pres.RootPath+"/", r.MediaPath+"/") || strings.HasPrefix(r.MediaPath+"/", pres.RootPath+"/") {
					continue
				}
				ok := true
				if r.Kind == "mount" {
					ok = a.ProbeRoot(ctx, r).Health == fsmeta.HealthHealthy
				}
				health[r.MediaPath] = ok
			}
		})
		best, ok := "", false
		for mp, h := range health {
			if strings.HasPrefix(target, mp+"/") && len(mp) > len(best) {
				best, ok = mp, h
			}
		}
		return ok
	}
}

// reorderEvents writes an event for every show a publish put into the
// order of release. It runs after the layout was stored.
func (a *App) reorderEvents(ctx context.Context, pres db.Presentation, shows []library.ShowReorder) error {
	for _, ro := range shows {
		moves := make([]map[string]any, 0, len(ro.Moves))
		for _, m := range ro.Moves {
			moves = append(moves, map[string]any{"anime_id": m.AnimeID, "aid": m.AID, "from": m.From, "to": m.To})
		}
		if err := a.Store.Emit(ctx, a.Store.Q(), "presentation.seasons_reordered", map[string]any{"presentation": pres.Name,
			"show_id": ro.ShowID, "show": ro.Show, "moves": moves}); err != nil {
			return err
		}
	}
	return nil
}

// notifyReordered reports the folders of the reordered shows to the media
// server, after the moves were applied.
func (a *App) notifyReordered(ctx context.Context, pres db.Presentation, shows []library.ShowReorder) {
	if len(shows) == 0 {
		return
	}
	dirs := make([]string, 0, len(shows))
	for _, ro := range shows {
		dirs = append(dirs, filepath.Join(pres.RootPath, ro.Show))
	}
	a.NotifyChanged(ctx, pres.ID, dirs)
}

// SetSeasonOrder sets a presentation's season order mode: release (a plan
// puts every show not in manual order into the order of release) or frozen
// (only the explicit renumber does, as ADR 0015 decided).
func (a *App) SetSeasonOrder(ctx context.Context, pres db.Presentation, mode string) (db.Presentation, error) {
	if !library.ValidPresentationSeasonOrder(mode) {
		return pres, ErrInvalidSeasonOrder
	}
	if mode == pres.SeasonOrder {
		return pres, nil
	}
	old := pres.SeasonOrder
	err := a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetPresentationSeasonOrder(ctx, db.SetPresentationSeasonOrderParams{SeasonOrder: mode, ID: pres.ID}); err != nil {
			return err
		}
		return a.Store.Emit(ctx, q, "presentation.season_order_changed", map[string]any{"presentation": pres.Name, "from": old, "to": mode})
	})
	if err != nil {
		return pres, err
	}
	pres.SeasonOrder = mode
	return pres, nil
}

// SeasonOrderInput is a show's season order: AnimeIDs, every anime placed
// in the show in the order wanted, makes it manual; Release returns it to
// the order of release.
type SeasonOrderInput struct {
	AnimeIDs []int64 `json:"anime_ids"`
	Release  bool    `json:"-"`
}

// SetShowSeasonOrder sets the season order of one show and renumbers it:
// in the order given (mode manual, which no plan changes), or in the order
// of release (mode release). It changes the stored layout only; the next
// publish moves the links, one rename each, Season 00 numbers included.
func (a *App) SetShowSeasonOrder(ctx context.Context, pres db.Presentation, showID int64, in SeasonOrderInput) (ShowView, error) {
	ed, err := a.seasonOrderEdit(ctx, pres, showID, in)
	if err != nil {
		return ShowView{}, err
	}
	return a.applyLayoutEdit(ctx, pres, ed)
}

// PreviewShowSeasonOrder works out what SetShowSeasonOrder would store and
// what the next publish would then do. It writes nothing.
func (a *App) PreviewShowSeasonOrder(ctx context.Context, pres db.Presentation, showID int64, in SeasonOrderInput) (LayoutPreview, error) {
	ed, err := a.seasonOrderEdit(ctx, pres, showID, in)
	if err != nil {
		return LayoutPreview{}, err
	}
	return a.previewLayoutEdit(ctx, pres, ed)
}

func (a *App) seasonOrderEdit(ctx context.Context, pres db.Presentation, showID int64, in SeasonOrderInput) (*layoutEdit, error) {
	if in.Release {
		return a.renumberEdit(ctx, pres, showID)
	}
	st, err := a.loadLayout(ctx, pres)
	if err != nil {
		return nil, err
	}
	sh, ok := st.show(showID)
	if !ok {
		return nil, ErrNoSuchShow
	}
	_, rows := st.members(showID)
	have := map[int64]int{}
	for i, r := range rows {
		have[r.AnimeID] = i
	}
	if len(in.AnimeIDs) != len(rows) {
		return nil, fmt.Errorf("%w: anime_ids must list each of the show's %d seasons once", ErrInvalidLayout, len(rows))
	}
	seen := map[int64]bool{}
	now := a.Store.Now()
	for n, id := range in.AnimeIDs {
		i, ok := have[id]
		if !ok || seen[id] {
			return nil, fmt.Errorf("%w: anime_ids must list each of the show's %d seasons once", ErrInvalidLayout, len(rows))
		}
		seen[id] = true
		rows[i].Season, rows[i].UpdatedAt = int64(n+1), now
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Season < rows[j].Season })
	after := st.clone()
	after.seasons = after.seasons[:0]
	for _, s := range st.seasons {
		if s.ShowID != showID {
			after.seasons = append(after.seasons, s)
		}
	}
	after.seasons = append(after.seasons, rows...)
	for i := range after.shows {
		if after.shows[i].ID == showID {
			after.shows[i].SeasonOrder = library.SeasonOrderManual
		}
	}
	order := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		order = append(order, map[string]any{"anime_id": r.AnimeID, "season": r.Season})
	}
	return &layoutEdit{before: st, after: after, showID: showID, apply: func(q *db.Queries) (int64, error) {
		if err := q.DeletePresentationSeasonsOfShow(ctx, showID); err != nil {
			return 0, err
		}
		for _, r := range rows {
			if err := q.InsertPresentationSeason(ctx, db.InsertPresentationSeasonParams(r)); err != nil {
				return 0, err
			}
		}
		if err := q.SetShowSeasonOrder(ctx, db.SetShowSeasonOrderParams{SeasonOrder: library.SeasonOrderManual, UpdatedAt: now, ID: showID}); err != nil {
			return 0, err
		}
		return showID, a.Store.Emit(ctx, q, "presentation.season_order_changed", map[string]any{"presentation": pres.Name, "show_id": showID,
			"show": sh.FolderName, "to": library.SeasonOrderManual, "seasons": order})
	}}, nil
}
