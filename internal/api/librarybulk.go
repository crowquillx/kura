package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store/db"
)

// libraryExtras is what a library list says about each anime beyond its
// row: its monitor, whether it airs, and when its next episode does. All
// of it is stored; nothing asks a service.
type libraryExtras struct {
	monitors map[int64]db.Monitor
	// merged is the metadata the answers are read from. Loading fills it
	// only for a filter that asks every anime whether it airs, and then
	// without episodes; the caller sets it for the page it shows.
	merged map[int]*library.Meta
	today  string
}

func (s *Server) loadLibraryExtras(ctx context.Context, lf libraryFilter) (libraryExtras, error) {
	x := libraryExtras{monitors: map[int64]db.Monitor{}, today: s.today().Format(dateLayout)}
	ms, err := s.app.Store.R().ListMonitors(ctx)
	if err != nil {
		return x, err
	}
	for _, m := range ms {
		x.monitors[m.AnidbAid] = m
	}
	if lf.airing != "" {
		x.merged, err = s.app.MergedShows(ctx)
	}
	return x, err
}

// airing is "airing", "finished", "upcoming" or "unknown": a source's own
// status when one states it, else what the start and end dates say.
func (x libraryExtras) airing(aid int64) string {
	m := x.merged[int(aid)]
	if m == nil {
		return "unknown"
	}
	switch m.Status {
	case "Ended":
		return "finished"
	case "Continuing":
		return "airing"
	case "Upcoming":
		return "upcoming"
	}
	switch {
	case m.StartDate != "" && m.StartDate > x.today:
		return "upcoming"
	case m.EndDate != "" && m.EndDate <= x.today:
		return "finished"
	case m.StartDate != "":
		return "airing"
	}
	return "unknown"
}

// nextAirDate is the earliest stored episode air date from today on.
func (x libraryExtras) nextAirDate(aid int64) any {
	m := x.merged[int(aid)]
	if m == nil {
		return nil
	}
	next := ""
	for _, e := range m.Episodes {
		if d := e.AirDate; len(d) == len(dateLayout) && d >= x.today && (next == "" || d < next) {
			next = d
		}
	}
	if next == "" {
		return nil
	}
	return next
}

func (x libraryExtras) monitorDTO(aid int64, has bool) any {
	m, ok := x.monitors[aid]
	if !has || !ok {
		return nil
	}
	return M{"id": m.ID, "enabled": m.Enabled != 0, "mode": m.Mode, "profile_id": m.ProfileID}
}

// add puts the extras into a list item.
func (x libraryExtras) add(item M, a animeAgg) {
	aid, has := a.row.AnidbAid.Int64, a.row.AnidbAid.Valid
	item["monitor"], item["airing"], item["next_air_date"] = x.monitorDTO(aid, has), "unknown", nil
	if has {
		item["airing"], item["next_air_date"] = x.airing(aid), x.nextAirDate(aid)
	}
}

// libraryFilter is the part of GET /anime's query that the extras answer.
type libraryFilter struct {
	monitored, filterMonitored bool
	profileID                  int64
	hasProfile                 bool
	typ                        string
	airing                     string
}

var airingValues = map[string]bool{"airing": true, "finished": true, "upcoming": true, "unknown": true}

func readLibraryFilter(r *http.Request) (libraryFilter, error) {
	var f libraryFilter
	var err error
	if f.monitored, f.filterMonitored, err = queryBool(r, "monitored"); err != nil {
		return f, err
	}
	n, ok, err := queryInt(r, "profile_id", 1, 1<<31-1)
	if err != nil {
		return f, err
	}
	f.profileID, f.hasProfile = int64(n), ok
	f.typ = strings.TrimSpace(r.URL.Query().Get("type"))
	if len(f.typ) > 100 {
		return f, errField("type", "at most 100 characters")
	}
	f.airing = r.URL.Query().Get("airing")
	if f.airing != "" && !airingValues[f.airing] {
		return f, errField("airing", "one of airing, finished, upcoming, unknown")
	}
	return f, nil
}

func (f libraryFilter) active() bool {
	return f.filterMonitored || f.hasProfile || f.typ != "" || f.airing != ""
}

// keeps reports whether an anime passes the filter. Monitored means an
// enabled monitor.
func (f libraryFilter) keeps(x libraryExtras, a animeAgg) bool {
	m, monitored := x.monitors[a.row.AnidbAid.Int64]
	monitored = monitored && a.row.AnidbAid.Valid
	if f.filterMonitored && (monitored && m.Enabled != 0) != f.monitored {
		return false
	}
	if f.hasProfile && (!monitored || m.ProfileID != f.profileID) {
		return false
	}
	if f.typ != "" && !strings.EqualFold(a.row.Type, f.typ) {
		return false
	}
	if f.airing != "" {
		got := "unknown"
		if a.row.AnidbAid.Valid {
			got = x.airing(a.row.AnidbAid.Int64)
		}
		if got != f.airing {
			return false
		}
	}
	return true
}

// bulkMonitorInput is the body of POST /monitors/bulk.
type bulkMonitorInput struct {
	AIDs      []int64 `json:"aids"`
	Action    string  `json:"action"`
	ProfileID *int64  `json:"profile_id"`
	Mode      *string `json:"mode"`
}

var bulkMonitorActions = map[string]bool{"monitor": true, "unmonitor": true, "set_profile": true, "set_mode": true, "search": true}

// handleBulkMonitors is POST /monitors/bulk: one action on many anime,
// each handled on its own and reported on its own. `monitor` creates a
// monitor (profile_id required, mode default all) or enables a disabled
// one; `unmonitor` disables, keeping the settings; `set_profile` and
// `set_mode` change a monitor; `search` queues a search now. An anime
// without a monitor is refused with `not_monitored` by all but `monitor`.
func (s *Server) handleBulkMonitors(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in bulkMonitorInput
	if err := decode(r, &in); err != nil {
		return err
	}
	fields := map[string]string{}
	if !bulkMonitorActions[in.Action] {
		fields["action"] = "one of monitor, unmonitor, set_profile, set_mode, search"
	}
	if len(in.AIDs) == 0 || len(in.AIDs) > 500 {
		fields["aids"] = "1 to 500 AniDB IDs"
	}
	seen := map[int64]bool{}
	for _, aid := range in.AIDs {
		if aid <= 0 || seen[aid] {
			fields["aids"] = "positive and each once"
		}
		seen[aid] = true
	}
	if (in.Action == "monitor" || in.Action == "set_profile") && in.ProfileID == nil {
		fields["profile_id"] = "required for " + in.Action
	}
	if in.ProfileID != nil {
		if _, err := s.app.Store.Q().GetQualityProfile(ctx, *in.ProfileID); errors.Is(err, sql.ErrNoRows) {
			fields["profile_id"] = "no such quality profile"
		} else if err != nil {
			return err
		}
	}
	if in.Action == "set_mode" && in.Mode == nil {
		fields["mode"] = "required for set_mode"
	}
	if in.Mode != nil && !monitor.ValidMode(*in.Mode) {
		fields["mode"] = "one of " + strings.Join(monitor.Modes, ", ")
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	results := make([]M, 0, len(in.AIDs))
	ok := 0
	for _, aid := range in.AIDs {
		res := M{"aid": aid, "ok": true, "code": "", "message": "", "monitor_id": nil}
		id, code, err := s.bulkMonitorOne(ctx, in, aid)
		if id > 0 {
			res["monitor_id"] = id
		}
		res["code"] = code
		var apiErr *Error
		switch {
		case errors.As(err, &apiErr):
			res["ok"], res["code"], res["message"] = false, apiErr.Code, apiErr.Message
			if f, isMap := apiErr.Details.(map[string]any); isMap {
				if b, jerr := json.Marshal(f["fields"]); jerr == nil && f["fields"] != nil {
					res["message"] = apiErr.Message + ": " + string(b)
				}
			}
		case err != nil:
			return err
		default:
			ok++
		}
		results = append(results, res)
	}
	return writeJSON(w, http.StatusOK, M{"action": in.Action, "results": results, "succeeded": ok, "failed": len(results) - ok})
}

// bulkMonitorOne applies the action to one anime. It returns the monitor's
// ID, a code saying what happened, and an *Error for a refusal.
func (s *Server) bulkMonitorOne(ctx context.Context, in bulkMonitorInput, aid int64) (int64, string, error) {
	q := s.app.Store.Q()
	m, err := q.GetMonitorByAID(ctx, aid)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, "", err
	}
	if !exists && in.Action != "monitor" {
		return 0, "", errConflict("not_monitored", "this anime has no monitor")
	}
	update := func(change monitorInput, code string) (int64, string, error) {
		if err := s.applyMonitor(ctx, change, &m); err != nil {
			return m.ID, "", err
		}
		if _, err := q.UpdateMonitor(ctx, db.UpdateMonitorParams{Mode: m.Mode, ProfileID: m.ProfileID, Episodes: m.Episodes, Enabled: m.Enabled, UpdatedAt: s.app.Store.Now(), ID: m.ID}); err != nil {
			return m.ID, "", err
		}
		return m.ID, code, s.app.Store.Emit(ctx, q, "monitor.changed", M{"monitor_id": m.ID, "aid": m.AnidbAid, "change": "updated", "mode": m.Mode, "by": "bulk"})
	}
	yes, no := true, false
	switch in.Action {
	case "monitor":
		if !exists {
			mode := monitor.ModeAll
			if in.Mode != nil {
				mode = *in.Mode
			}
			created, err := s.createMonitor(ctx, monitorInput{AID: &aid, Mode: &mode, ProfileID: in.ProfileID})
			return created.ID, "created", err
		}
		if m.Enabled != 0 {
			return m.ID, "unchanged", nil
		}
		return update(monitorInput{Enabled: &yes}, "enabled")
	case "unmonitor":
		if m.Enabled == 0 {
			return m.ID, "unchanged", nil
		}
		return update(monitorInput{Enabled: &no}, "disabled")
	case "set_profile":
		return update(monitorInput{ProfileID: in.ProfileID}, "updated")
	case "set_mode":
		return update(monitorInput{Mode: in.Mode}, "updated")
	case "search":
		if m.Enabled == 0 {
			return m.ID, "", errConflict("monitor_disabled", "the monitor is switched off")
		}
		if _, _, err := s.app.EnqueueMonitorSearch(ctx, m.ID, true); err != nil {
			return m.ID, "", err
		}
		return m.ID, "queued", nil
	}
	return 0, "", nil
}
