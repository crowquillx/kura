package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"

	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/quality"
)

// animeQuality is how the library's files of an anime score under the
// profile that judges them: the monitor's when the anime is monitored (with
// the episodes the monitor wants upgraded), else the default profile. It
// is nil for a provisional anime, which no profile judges.
type animeQuality struct {
	byAsset map[int64]quality.Existing
	upgrade map[[2]any]bool
	info    M
}

func (s *Server) animeQuality(ctx context.Context, a animeAgg) (*animeQuality, error) {
	if !a.row.AnidbAid.Valid {
		return nil, nil
	}
	aid := int(a.row.AnidbAid.Int64)
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return nil, err
	}
	out := &animeQuality{upgrade: map[[2]any]bool{}}
	var profileID sql.NullInt64
	var p quality.Profile
	m, err := s.app.Store.R().GetMonitorByAID(ctx, int64(aid))
	switch {
	case err == nil:
		profileID = sql.NullInt64{Int64: m.ProfileID, Valid: true}
		wants, prof, lib, werr := e.WantedOf(ctx, m)
		if werr == nil {
			p, out.byAsset = prof, lib.ByAsset
			for _, w := range wants {
				if w.Reason == monitor.ReasonUpgrade {
					out.upgrade[[2]any{string(w.Ref.Kind), int64(w.Ref.Number)}] = true
				}
			}
			break
		}
		// Without datasets the monitor wants nothing; the scores still hold.
		fallthrough
	case errors.Is(err, sql.ErrNoRows):
		lib, prof, lerr := e.LibraryOf(ctx, aid, profileID, false)
		if lerr != nil {
			return nil, lerr
		}
		p, out.byAsset = prof, lib.ByAsset
	default:
		return nil, err
	}
	name := "Default"
	if profileID.Valid {
		if row, err := s.app.Store.R().GetQualityProfile(ctx, profileID.Int64); err == nil {
			name = row.Name
		}
	}
	out.info = M{"profile_id": nullInt(profileID), "profile_name": name, "monitored": profileID.Valid,
		"cutoff": M{"source": p.Cutoff.Source, "resolution": p.Cutoff.Resolution}, "arr_scored": p.Arr != nil,
		"upgrades_allowed": p.Upgrades.Allowed}
	return out, nil
}

// addAssetQuality puts an asset's group, source, score and cutoff into its
// row in the episode list; null where no profile judged it.
func (q *animeQuality) addAssetQuality(asset M, id int64) {
	asset["release_group"], asset["source"], asset["quality_score"], asset["meets_cutoff"] = nil, nil, nil, nil
	if q == nil {
		return
	}
	if ex, ok := q.byAsset[id]; ok {
		asset["release_group"], asset["source"] = nilIfEmpty(ex.Group), nilIfEmpty(ex.SourceTier)
		asset["quality_score"], asset["meets_cutoff"] = ex.Score, ex.MeetsCutoff
	}
}

func (q *animeQuality) upgradeWanted(kind string, number int64) bool {
	return q != nil && q.upgrade[[2]any{kind, number}]
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// historyCap bounds each source of GET /anime/{id}/history: the newest
// rows of the acquisition history and of the event log.
const historyCap = 2000

// handleAnimeHistory is GET /anime/{id}/history: what happened to an
// anime, newest first. Two sources are merged: the acquisition history of
// its acquisitions (kept for as long as the acquisition), and the events
// whose payload names the anime (`aid` or `anime_id`) or one of its
// acquisitions (kept as long as event retention allows). An event of kind
// acquisition.transition repeats a history row and is left out.
func (s *Server) handleAnimeHistory(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	a, err := s.animeByID(ctx, id)
	if err != nil {
		return err
	}
	aid := int64(-1)
	if a.row.AnidbAid.Valid {
		aid = a.row.AnidbAid.Int64
	}
	rd := s.app.Store.ReadDB()
	type entry struct {
		ts  string
		key int64
		m   M
	}
	var all []entry
	hr, err := rd.QueryContext(ctx, `SELECT h.id, h.acquisition_id, h.ts, h.from_state, h.to_state, h.cause, h.detail, a.title
		FROM acquisition_history h JOIN acquisitions a ON a.id = h.acquisition_id
		WHERE a.anidb_aid = ? ORDER BY h.id DESC LIMIT ?`, aid, historyCap)
	if err != nil {
		return err
	}
	defer hr.Close()
	for hr.Next() {
		var hid, acq int64
		var ts, from, to, cause, detail, title string
		if err := hr.Scan(&hid, &acq, &ts, &from, &to, &cause, &detail, &title); err != nil {
			return err
		}
		all = append(all, entry{ts, hid, M{"source": "acquisition", "id": hid, "ts": ts, "kind": "acquisition.transition", "acquisition_id": acq,
			"acquisition_title": title, "from": from, "to": to, "cause": cause, "detail": rawJSON(detail), "payload": nil}})
	}
	if err := hr.Err(); err != nil {
		return err
	}
	er, err := rd.QueryContext(ctx, `SELECT id, ts, kind, payload FROM events
		WHERE kind <> 'acquisition.transition' AND (json_extract(payload, '$.aid') = ?1 OR json_extract(payload, '$.anime_id') = ?2
			OR json_extract(payload, '$.acquisition_id') IN (SELECT id FROM acquisitions WHERE anidb_aid = ?1))
		ORDER BY id DESC LIMIT ?3`, aid, id, historyCap)
	if err != nil {
		return err
	}
	defer er.Close()
	for er.Next() {
		var eid int64
		var ts, kind, payload string
		if err := er.Scan(&eid, &ts, &kind, &payload); err != nil {
			return err
		}
		all = append(all, entry{ts, eid, M{"source": "event", "id": eid, "ts": ts, "kind": kind, "acquisition_id": nil,
			"acquisition_title": nil, "from": nil, "to": nil, "cause": nil, "detail": nil, "payload": rawJSON(payload)}})
	}
	if err := er.Err(); err != nil {
		return err
	}
	// Times are RFC 3339 in UTC, so text order is time order.
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].ts != all[j].ts {
			return all[i].ts > all[j].ts
		}
		return all[i].key > all[j].key
	})
	items := make([]M, len(all))
	for i, e := range all {
		items[i] = e.m
	}
	return writeJSON(w, http.StatusOK, p.envelope(slicePage(items, p), len(items)))
}
