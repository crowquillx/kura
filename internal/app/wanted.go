package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// The wanted sweep: air-time searches, and a bounded, rate-limited pass over
// the monitors with missing episodes and upgrades.
const (
	KindWantedSweep = "wanted_sweep"

	SettingSweepInterval    = "search.sweep_interval_minutes"
	SettingSweepBatch       = "search.sweep_batch"
	SettingSweepCooldown    = "search.sweep_cooldown_hours"
	SettingIndexerHourlyCap = "search.indexer_hourly_cap"
	SettingAirSearch        = "search.air_search"
)

const (
	// sweepBudget bounds one run of the sweep; a manual sweep that is not
	// done goes on in a new job.
	sweepBudget = 10 * time.Minute
	// airLookback is how far back the air-time steps of an episode are
	// looked at: a day of steps and some slack. An older step belongs to
	// the sweep, not to an air-time search.
	airLookback = 26 * time.Hour
)

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: SettingSweepInterval, Type: "int", Default: 15, Min: 0, Max: 1440,
			Description: "Minutes between runs of the wanted sweep. Each run queues the air-time searches that are due and searches a few monitored anime that still want episodes or upgrades, oldest-searched first. 0 disables both; a person can still start a sweep (POST /wanted/search)."},
		SettingDef{Key: SettingSweepBatch, Type: "int", Default: 5, Min: 0, Max: 500,
			Description: "Most monitored anime one scheduled sweep searches. A monitor with nothing to search for does not count; ten times this many are looked at in all. 0 leaves only the air-time searches."},
		SettingDef{Key: SettingSweepCooldown, Type: "int", Default: 24, Min: 1, Max: 8760,
			Description: "Hours after any search of a monitored anime before a scheduled sweep searches it again. A sweep a person starts ignores it; the floor between two searches (search.floor_minutes) always applies."},
		SettingDef{Key: SettingIndexerHourlyCap, Type: "int", Default: 60, Min: 0, Max: 100000,
			Description: "Most requests Kura sends one indexer in any hour before the wanted sweep stops asking it. Every request counts (searches, RSS, a person's searches, the NZB Kura fetches for a usenet grab); only the sweep holds back, and it leaves an indexer out when a search of search.max_queries more would pass the cap. The count is kept in memory. 0: no cap."},
		SettingDef{Key: SettingAirSearch, Type: "bool", Default: true,
			Description: "Search a monitored anime when one of its episodes becomes wanted by its air date (air time plus monitor.air_delay_hours), and again 1, 3, 8 and 24 hours later. The wanted sweep queues these searches, so they run at most search.sweep_interval_minutes late."},
	)
	JobKinds = append(JobKinds, KindWantedSweep)
	sort.Strings(JobKinds)
}

type wantedSweepPayload struct {
	Kind string `json:"kind"`
	// Manual: a person started the sweep. It goes through every monitor,
	// past the cooldown and the batch size, and still within the caps.
	Manual bool `json:"manual,omitempty"`
	// Monitors are the monitors a manual sweep has still to visit, in
	// order; set on a job that goes on with one that stopped.
	Monitors []int64 `json:"monitors,omitempty"`
}

// WantedSweepResult is the stored result of a wanted_sweep job.
type WantedSweepResult struct {
	Kind   string `json:"kind"`
	Manual bool   `json:"manual"`
	// AirSearches are the monitors an air-time search was queued for.
	AirSearches []int64 `json:"air_searches_queued"`
	// Visited monitors were searched or found to have nothing to search
	// for; Searched ones sent queries.
	Visited  int `json:"visited"`
	Searched int `json:"searched"`
	Grabbed  int `json:"grabbed"`
	Errors   int `json:"errors"`
	// Remaining are the monitors this run did not reach.
	Remaining int `json:"remaining"`
	// Continued is the job that goes on with them (a manual sweep).
	Continued int64  `json:"continued_job_id,omitempty"`
	Stopped   string `json:"stopped,omitempty"`
}

// ErrBadWantKind reports a sweep kind other than missing, upgrades or all.
var ErrBadWantKind = errors.New(`kind must be "missing", "upgrades" or "all"`)

// SearchWanted queues a sweep of every monitored anime for the episodes
// wanted as missing, as upgrades, or both ("all"): a person asked for it,
// so the cooldown and the batch size do not apply. The floor between two
// searches of one monitor and the hourly cap per indexer still do; a sweep
// that reaches a cap goes on in a later job. created is false when such a
// sweep is already queued or running.
func (a *App) SearchWanted(ctx context.Context, kind string) (int64, bool, error) {
	if !acquire.ValidWant(kind) {
		return 0, false, ErrBadWantKind
	}
	return a.enqueue(ctx, KindWantedSweep, manualSweepKey(kind), wantedSweepPayload{Kind: kind, Manual: true}, store.EnqueueOptions{MaxAttempts: 1})
}

func manualSweepKey(kind string) string { return KindWantedSweep + ":manual:" + kind }

// noteIndexerRequest records a request sent to an indexer.
func (a *App) noteIndexerRequest(id int64) {
	st := a.acq()
	now := a.Store.Clock()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sent[id] = append(pruneHour(st.sent[id], now), now)
}

// pruneHour drops the times more than an hour before now.
func pruneHour(list []time.Time, now time.Time) []time.Time {
	i := 0
	for i < len(list) && now.Sub(list[i]) >= time.Hour {
		i++
	}
	return list[i:]
}

// IndexerRequests returns how many requests were sent to an indexer in the
// last hour.
func (a *App) IndexerRequests(id int64) int {
	st := a.acq()
	now := a.Store.Clock()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sent[id] = pruneHour(st.sent[id], now)
	return len(st.sent[id])
}

// indexerRoom returns the indexers that can take need more requests under
// the hourly cap, and, when none can, how long until the first one can.
func (a *App) indexerRoom(ctx context.Context, clients []*indexer.Client, need int) (map[*indexer.Client]bool, time.Duration) {
	limit := int(a.SettingInt(ctx, SettingIndexerHourlyCap))
	ok := map[*indexer.Client]bool{}
	if limit <= 0 {
		for _, c := range clients {
			ok[c] = true
		}
		return ok, 0
	}
	st := a.acq()
	now := a.Store.Clock()
	st.mu.Lock()
	defer st.mu.Unlock()
	wait := time.Duration(0)
	for _, c := range clients {
		id := c.Config().ID
		list := pruneHour(st.sent[id], now)
		st.sent[id] = list
		if len(list)+need <= limit {
			ok[c] = true
			continue
		}
		// The request that has to leave the window for need more to fit.
		k := len(list) + need - limit - 1
		w := time.Hour
		if k < len(list) {
			w = list[k].Add(time.Hour).Sub(now)
		}
		if wait == 0 || w < wait {
			wait = w
		}
	}
	return ok, max(wait, time.Minute)
}

func (a *App) runWantedSweep(ctx context.Context, j worker.Job) (any, error) {
	var p wantedSweepPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	if p.Kind == "" {
		p.Kind = acquire.WantAll
	}
	if !acquire.ValidWant(p.Kind) {
		return nil, worker.Permanent(ErrBadWantKind)
	}
	res := WantedSweepResult{Kind: p.Kind, Manual: p.Manual, AirSearches: []int64{}}
	e, err := a.AcquireEngine(ctx)
	if err != nil {
		return nil, err
	}
	if ok, err := e.CanSubmit(ctx); err != nil {
		return nil, err
	} else if !ok {
		res.Stopped = "no enabled backend takes submissions"
		return res, nil
	}
	clients, _, err := a.indexerClients(ctx)
	if err != nil {
		return nil, err
	}
	if len(clients) == 0 {
		res.Stopped = "no enabled indexer"
		return res, nil
	}
	if _, _, err := a.Data(ctx); err != nil {
		return nil, noData(err)
	}
	monitors, err := a.Store.Q().ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	now := a.Store.Clock()
	byID := map[int64]db.Monitor{}
	var active []db.Monitor
	for _, m := range monitors {
		if m.Enabled != 0 && m.Mode != monitor.ModeNone {
			byID[m.ID] = m
			active = append(active, m)
		}
	}
	lastOf := func(m db.Monitor) time.Time {
		if m.LastSearchAt.Valid {
			if t, err := store.ParseTime(m.LastSearchAt.String); err == nil {
				return t
			}
		}
		return time.Time{}
	}

	// Air-time searches: a scheduled run queues the ones that are due.
	queued := map[int64]bool{}
	if !p.Manual && a.SettingBool(ctx, SettingAirSearch) {
		for _, m := range active {
			in, err := e.Input(ctx, m)
			if err != nil {
				return nil, noData(err)
			}
			last := lastOf(m)
			if floor := now.Add(-airLookback); last.Before(floor) {
				last = floor
			}
			if _, due := monitor.AirSearchAt(in, last, 0); !due {
				continue
			}
			if _, created, err := a.EnqueueAirSearch(ctx, m.ID); err != nil {
				return nil, err
			} else if created {
				res.AirSearches = append(res.AirSearches, m.ID)
			}
			queued[m.ID] = true
		}
	}

	// The monitors to visit, oldest-searched first.
	var order []int64
	if len(p.Monitors) > 0 {
		for _, id := range p.Monitors {
			if _, ok := byID[id]; ok {
				order = append(order, id)
			}
		}
	} else {
		sort.SliceStable(active, func(i, j int) bool {
			x, y := lastOf(active[i]), lastOf(active[j])
			if !x.Equal(y) {
				return x.Before(y)
			}
			return active[i].ID < active[j].ID
		})
		cooldown := time.Duration(a.SettingInt(ctx, SettingSweepCooldown)) * time.Hour
		for _, m := range active {
			if queued[m.ID] {
				continue
			}
			if last := lastOf(m); !p.Manual && !last.IsZero() && now.Sub(last) < cooldown {
				continue
			}
			order = append(order, m.ID)
		}
	}
	batch, visits := len(order), len(order)
	if !p.Manual {
		batch = int(a.SettingInt(ctx, SettingSweepBatch))
		visits = batch * 10
	}
	need := e.Settings.MaxQueries
	if need <= 0 {
		need = 8
	}
	deadline := now.Add(sweepBudget)
	for i, id := range order {
		rest := order[i:]
		if res.Searched >= batch || res.Visited >= visits {
			res.Remaining = len(rest)
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		room, wait := a.indexerRoom(ctx, clients, need)
		stop := ""
		switch {
		case len(room) == 0:
			stop = "indexer caps reached"
		case a.Store.Clock().After(deadline):
			stop, wait = "time budget used", 0
		}
		if stop != "" {
			res.Stopped, res.Remaining = stop, len(rest)
			if p.Manual {
				// A continuation that stops before its first monitor asks
				// for its own key again.
				next := wantedSweepPayload{Kind: p.Kind, Manual: true, Monitors: append([]int64(nil), rest...)}
				id, _, err := a.enqueue(ctx, KindWantedSweep, fmt.Sprintf("%s:rest:%d", manualSweepKey(p.Kind), rest[0]), next,
					store.EnqueueOptions{MaxAttempts: 1, Delay: wait, FollowRunning: true})
				if err != nil {
					return nil, err
				}
				res.Continued = id
			}
			break
		}
		rep, err := e.RunMonitorSearchWith(ctx, id, acquire.SearchOptions{Want: p.Kind, Cause: "wanted sweep",
			Indexers: func(c *indexer.Client) bool { return room[c] }})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			res.Errors++
			a.Log.Warn("wanted sweep: a monitor search failed", "monitor_id", id, "error", err)
			continue
		}
		if rep.Skipped == "" {
			res.Visited++
		}
		if rep.Queries > 0 {
			res.Searched++
		}
		res.Grabbed += len(rep.Grabbed)
		if j.Beat != nil {
			_ = j.Beat(ctx)
		}
	}
	return res, nil
}

// EnqueueAirSearch queues a search of a monitor because an episode of it
// aired. It shares the monitor's search dedupe key and its floor.
func (a *App) EnqueueAirSearch(ctx context.Context, monitorID int64) (int64, bool, error) {
	return a.enqueue(ctx, KindMonitorSearch, monitor.SearchDedupeKey(monitorID), monitorSearchPayload{MonitorID: monitorID, Cause: "air"}, store.EnqueueOptions{})
}
