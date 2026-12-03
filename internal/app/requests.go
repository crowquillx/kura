package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Requests by TVDB series: the Sonarr-compatible API (ADR 0029) and the
// import from Sonarr both name a show the way Sonarr does, as a TVDB series
// with seasons in TVDB's numbering, and both end in Kura monitors, one per
// AniDB anime. What lies between is here: which AniDB anime the datasets
// place in which TVDB season, and the creation of monitors with their
// origin and the ownership guard.

// Origins of a monitor (monitors.origin).
const (
	OriginPerson       = ""
	OriginSonarrCompat = "sonarr_compat"
	OriginSonarrImport = "sonarr_import"
)

// TVDBSeason is one aired season of a TVDB series: the AniDB anime whose
// regular episodes the datasets place there.
type TVDBSeason struct {
	Number int   `json:"season"`
	AIDs   []int `json:"aids"`
	// Episodes counts the AniDB episodes placed there; OpenEnded means at least.
	Episodes  int  `json:"episodes"`
	OpenEnded bool `json:"open_ended"`
	// Conflict is true when the datasets disagree about part of it; the
	// answer is the winning dataset's (ADR 0003).
	Conflict bool `json:"conflict"`
}

// TVDBSeries is what the datasets say about one TVDB series.
type TVDBSeries struct {
	TVDBID  int          `json:"tvdb_id"`
	Seasons []TVDBSeason `json:"seasons"`
	// Absolute are anime placed in the series only by its absolute order,
	// with no aired season; Linked are anime tied to the series with no
	// placement at all.
	Absolute []int `json:"absolute"`
	Linked   []int `json:"linked"`
	// AIDs is every anime of the series, sorted.
	AIDs []int `json:"aids"`
}

// Known reports whether the datasets tie any AniDB anime to the series.
func (s TVDBSeries) Known() bool { return len(s.AIDs) > 0 }

// SeasonNumbers lists the aired seasons.
func (s TVDBSeries) SeasonNumbers() []int {
	out := make([]int, 0, len(s.Seasons))
	for _, se := range s.Seasons {
		out = append(out, se.Number)
	}
	return out
}

// SeriesOfTVDB reads a TVDB series out of the mapping index. It is pure.
func SeriesOfTVDB(ix *mapping.Index, tvdbID int) TVDBSeries {
	out := TVDBSeries{TVDBID: tvdbID, Seasons: []TVDBSeason{}, Absolute: []int{}, Linked: []int{}, AIDs: []int{}}
	id := strconv.Itoa(tvdbID)
	seasons := map[int]*TVDBSeason{}
	aired, absolute, all := map[int]bool{}, map[int]bool{}, map[int]bool{}
	for _, p := range ix.SeriesPlacements("tvdb", id) {
		all[p.AID] = true
		if p.Ordering == mapping.OrderingAbsolute {
			absolute[p.AID] = true
			continue
		}
		if p.Kind != domain.KindRegular {
			// A special sits in a season, but the anime is monitored as
			// a whole: its own regular placement, or its absolute one,
			// decides where it belongs.
			continue
		}
		aired[p.AID] = true
		se := seasons[p.Season]
		if se == nil {
			se = &TVDBSeason{Number: p.Season}
			seasons[p.Season] = se
		}
		se.AIDs = append(se.AIDs, p.AID)
		se.Episodes += p.Episodes
		se.OpenEnded = se.OpenEnded || p.OpenEnded
		se.Conflict = se.Conflict || p.Confidence == mapping.ConfConflict
	}
	for _, aid := range ix.AnimeByExternalKind("tvdb", mapping.ObjSeries, id) {
		all[aid] = true
	}
	for aid := range all {
		out.AIDs = append(out.AIDs, aid)
		switch {
		case aired[aid]:
		case absolute[aid]:
			out.Absolute = append(out.Absolute, aid)
		default:
			out.Linked = append(out.Linked, aid)
		}
	}
	for _, se := range seasons {
		sort.Ints(se.AIDs)
		out.Seasons = append(out.Seasons, *se)
	}
	sort.Slice(out.Seasons, func(i, j int) bool { return out.Seasons[i].Number < out.Seasons[j].Number })
	sort.Ints(out.AIDs)
	sort.Ints(out.Absolute)
	sort.Ints(out.Linked)
	return out
}

// SeasonProblem is a requested season that was not mapped, or was mapped
// with a warning.
type SeasonProblem struct {
	Season int `json:"season"`
	// Code is "unmapped" (no anime), "ambiguous" (several anime could hold
	// it and nothing says which; nothing was picked) or "conflict" (mapped,
	// but the datasets disagree about part of it).
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Resolve maps requested TVDB seasons to AniDB anime. A season placed in
// several anime maps to all of them: together they are the season. A
// season the datasets do not place maps to the one anime the series is
// otherwise made of (in absolute order, or linked without placement) when
// there is exactly one and the series has no aired season at all;
// otherwise it is reported and nothing is guessed. Seasons nil means every
// season of the series.
func (s TVDBSeries) Resolve(seasons []int) (aids []int, problems []SeasonProblem) {
	if seasons == nil {
		seasons = s.SeasonNumbers()
		if len(seasons) == 0 {
			seasons = []int{1}
		}
	}
	got := map[int]bool{}
	problems = []SeasonProblem{}
	whole := append(append([]int{}, s.Absolute...), s.Linked...)
	sort.Ints(whole)
	for _, n := range seasons {
		var found *TVDBSeason
		for i := range s.Seasons {
			if s.Seasons[i].Number == n {
				found = &s.Seasons[i]
			}
		}
		switch {
		case found != nil:
			for _, aid := range found.AIDs {
				got[aid] = true
			}
			if found.Conflict {
				problems = append(problems, SeasonProblem{Season: n, Code: "conflict",
					Message: fmt.Sprintf("the mapping datasets disagree about part of TVDB season %d; the anime of the winning dataset were taken (see the mapping conflicts)", n)})
			}
		case len(s.Seasons) == 0 && len(whole) == 1:
			got[whole[0]] = true
		case len(s.Seasons) == 0 && len(whole) > 1:
			problems = append(problems, SeasonProblem{Season: n, Code: "ambiguous",
				Message: fmt.Sprintf("TVDB season %d is not placed by the datasets, and %d AniDB anime of this series could hold it; none was picked", n, len(whole))})
		default:
			problems = append(problems, SeasonProblem{Season: n, Code: "unmapped",
				Message: fmt.Sprintf("the mapping datasets place no AniDB anime's regular episodes in TVDB season %d", n)})
		}
	}
	for aid := range got {
		aids = append(aids, aid)
	}
	sort.Ints(aids)
	return aids, problems
}

// TVDBSeriesOf lists the TVDB series an AniDB anime belongs to, by the
// datasets' links and placements.
func TVDBSeriesOf(ix *mapping.Index, aid int) []int {
	seen := map[int]bool{}
	for _, l := range ix.Links(aid) {
		if l.Provider == "tvdb" && l.ObjKind == mapping.ObjSeries {
			if n, err := strconv.Atoi(l.ExternalID); err == nil && n > 0 {
				seen[n] = true
			}
		}
	}
	for _, t := range ix.ToProvider(domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: 1}, "tvdb", "") {
		if t.Segment.ObjKind == mapping.ObjSeries {
			if n, err := strconv.Atoi(t.Segment.ExternalID); err == nil && n > 0 {
				seen[n] = true
			}
		}
	}
	out := make([]int, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// DatasetTitle is the main title the datasets give an anime, or its first.
func DatasetTitle(data *datasets.Loaded, aid int) string {
	if data == nil {
		return ""
	}
	rec, _ := data.Index.Anime(aid)
	title := ""
	for _, t := range rec.Titles {
		if t.Type == "main" {
			return t.Value
		}
		if title == "" {
			title = t.Value
		}
	}
	return title
}

// MonitorRequest asks for monitors of AniDB anime on behalf of a client
// that is not a person at Kura's own interface.
type MonitorRequest struct {
	AIDs      []int
	Mode      string
	ProfileID int64
	// Origin and OriginRef are stored on every monitor made
	// (monitors.origin, origin_ref).
	Origin    string
	OriginRef string
	// Search queues a search of every monitor made or switched on.
	Search bool
	// OverrideOwned monitors an anime a reference library holds even while
	// acquire.owned_elsewhere is "refuse"; it is a person's decision.
	OverrideOwned bool
}

// MonitorOutcome is what a request did for one anime.
type MonitorOutcome struct {
	AID   int    `json:"aid"`
	Title string `json:"title"`
	// Action is "created"; "enabled" (a monitor of the same origin was
	// off); "exists" (a monitor was there and was left as it is);
	// "owned_elsewhere" (refused by the ownership guard); "unknown" (the
	// datasets do not know the anime).
	Action    string `json:"action"`
	MonitorID int64  `json:"monitor_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// ErrInvalidRequest reports a mode or profile that does not exist.
var ErrInvalidRequest = errors.New("invalid monitor request")

// RequestMonitors creates a monitor for each anime of the request that has
// none. A monitor that exists is never changed, except that one of the
// same origin that was switched off is switched on again. An anime a
// reference library holds is refused while acquire.owned_elsewhere is
// "refuse" (ADR 0016).
func (a *App) RequestMonitors(ctx context.Context, req MonitorRequest) ([]MonitorOutcome, error) {
	if !monitor.ValidMode(req.Mode) || req.Mode == monitor.ModeSelected {
		return nil, fmt.Errorf("%w: mode %q", ErrInvalidRequest, req.Mode)
	}
	if _, err := a.Store.Q().GetQualityProfile(ctx, req.ProfileID); errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: no quality profile %d", ErrInvalidRequest, req.ProfileID)
	} else if err != nil {
		return nil, err
	}
	data, _, err := a.Data(ctx)
	if err != nil {
		return nil, err
	}
	owned, err := a.OwnershipIndex(ctx)
	if err != nil {
		return nil, err
	}
	refuse := a.OwnedPolicy(ctx) == OwnedRefuse && !req.OverrideOwned
	out := make([]MonitorOutcome, 0, len(req.AIDs))
	var touched []int64
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		out, touched = out[:0], touched[:0]
		for _, aid := range req.AIDs {
			o := MonitorOutcome{AID: aid, Title: DatasetTitle(data, aid)}
			_, known := data.Index.Anime(aid)
			m, merr := q.GetMonitorByAID(ctx, int64(aid))
			switch {
			case merr == nil && m.Enabled == 0 && m.Origin == req.Origin && req.Origin != OriginPerson:
				if err := q.SetMonitorEnabled(ctx, db.SetMonitorEnabledParams{Enabled: 1, UpdatedAt: a.Store.Now(), ID: m.ID}); err != nil {
					return err
				}
				if err := a.Store.Emit(ctx, q, "monitor.changed", map[string]any{"monitor_id": m.ID, "aid": aid, "change": "updated", "mode": m.Mode, "by": req.Origin}); err != nil {
					return err
				}
				o.Action, o.MonitorID = "enabled", m.ID
				touched = append(touched, m.ID)
			case merr == nil:
				o.Action, o.MonitorID = "exists", m.ID
				if m.Enabled == 0 {
					o.Reason = "a monitor exists and is switched off; it was left as it is"
				}
			case !errors.Is(merr, sql.ErrNoRows):
				return merr
			case !known:
				o.Action, o.Reason = "unknown", "the datasets do not know this AniDB anime"
			case refuse && owned.Of(aid) != nil:
				own := owned.Of(aid)
				o.Action, o.Reason = "owned_elsewhere", fmt.Sprintf("the reference library %q holds it (%s) as %q", own.Root, own.Relation, own.ShowFolder)
			default:
				id, err := a.createMonitorBy(ctx, q, data, aid, req.Mode, req.ProfileID, req.Origin)
				if err != nil {
					return err
				}
				if err := q.SetMonitorOrigin(ctx, db.SetMonitorOriginParams{Origin: req.Origin, OriginRef: req.OriginRef, ID: id}); err != nil {
					return err
				}
				o.Action, o.MonitorID = "created", id
				touched = append(touched, id)
			}
			out = append(out, o)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, o := range out {
		if o.Action != "created" {
			continue
		}
		// As for POST /monitors: a new anime has no metadata yet, and its
		// titles help the search.
		if al, az := a.MetadataSources(ctx); al || az {
			if _, _, err := a.EnqueueMetadata(ctx, o.AID, false); err != nil {
				a.Log.Warn("metadata refresh not queued for a requested monitor", "aid", o.AID, "error", err)
			}
		}
	}
	if req.Search {
		for _, id := range touched {
			if _, _, err := a.EnqueueMonitorSearch(ctx, id, true); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// MonitorsOfOrigin lists the monitors one origin made for one reference.
func (a *App) MonitorsOfOrigin(ctx context.Context, origin, ref string) ([]db.Monitor, error) {
	return a.Store.Q().ListMonitorsByOrigin(ctx, db.ListMonitorsByOriginParams{Origin: origin, OriginRef: ref})
}

// SetOriginMonitorsEnabled switches the monitors of one origin and
// reference for the given anime on or off (all of them when aids is nil).
// Monitors of another origin are not touched.
func (a *App) SetOriginMonitorsEnabled(ctx context.Context, origin, ref string, aids []int, enabled bool) (int, error) {
	want := map[int]bool{}
	for _, aid := range aids {
		want[aid] = true
	}
	n := 0
	err := a.Store.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListMonitorsByOrigin(ctx, db.ListMonitorsByOriginParams{Origin: origin, OriginRef: ref})
		if err != nil {
			return err
		}
		for _, m := range rows {
			if (aids != nil && !want[int(m.AnidbAid)]) || (m.Enabled != 0) == enabled {
				continue
			}
			if err := q.SetMonitorEnabled(ctx, db.SetMonitorEnabledParams{Enabled: store.Bool(enabled), UpdatedAt: a.Store.Now(), ID: m.ID}); err != nil {
				return err
			}
			if err := a.Store.Emit(ctx, q, "monitor.changed", map[string]any{"monitor_id": m.ID, "aid": m.AnidbAid, "change": "updated", "mode": m.Mode, "by": origin}); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// DeleteOriginMonitors deletes the monitors one origin made for one
// reference. Monitors of another origin are not touched, and no file is.
func (a *App) DeleteOriginMonitors(ctx context.Context, origin, ref string) (int, error) {
	n := 0
	err := a.Store.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListMonitorsByOrigin(ctx, db.ListMonitorsByOriginParams{Origin: origin, OriginRef: ref})
		if err != nil {
			return err
		}
		for _, m := range rows {
			if _, err := q.DeleteMonitor(ctx, m.ID); err != nil {
				return err
			}
			if err := a.Store.Emit(ctx, q, "monitor.changed", map[string]any{"monitor_id": m.ID, "aid": m.AnidbAid, "change": "deleted", "by": origin}); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}
