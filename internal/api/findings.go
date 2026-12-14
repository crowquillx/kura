package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store/db"
)

var findingKinds = map[string]bool{identify.FindingWrongLink: true}

// findingRefs reads a stored list of episode references.
func findingRefs(text string) []domain.EpisodeRef {
	refs := []domain.EpisodeRef{}
	_ = json.Unmarshal([]byte(text), &refs)
	if refs == nil {
		refs = []domain.EpisodeRef{}
	}
	return refs
}

// sourceFindings lists source findings. cond is trusted SQL built by the
// caller from fixed fragments; values go in args. A zero page limit means
// no limit.
func (s *Server) sourceFindings(ctx context.Context, cond string, args []any, p page) ([]M, int, error) {
	const from = ` FROM asset_source_findings f
		JOIN asset_sources src ON src.id = f.asset_source_id
		JOIN storage_roots lr ON lr.id = src.storage_root_id
		JOIN media_assets a ON a.id = f.asset_id
		JOIN storage_roots ar ON ar.id = a.storage_root_id WHERE `
	rd := s.app.Store.ReadDB()
	var total int
	if err := rd.QueryRowContext(ctx, `SELECT COUNT(*)`+from+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	query := `SELECT f.id, f.kind, f.asset_id, f.asset_source_id, f.claimed, f.actual, f.detected_at, f.resolved_at,
		src.storage_root_id, lr.name, src.link_path, src.link_target, src.present, a.rel_path, a.state, a.storage_root_id, ar.name` + from + cond +
		` ORDER BY (f.resolved_at IS NOT NULL), f.id`
	qargs := append([]any{}, args...)
	if p.Limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		qargs = append(qargs, p.Limit, p.Offset)
	}
	rows, err := rd.QueryContext(ctx, query, qargs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []M{}
	for rows.Next() {
		var (
			id, assetID, sourceID, linkRootID, present, assetRootID         int64
			kind, claimed, actual, detected, linkRoot, linkPath, linkTarget string
			assetRel, assetState, assetRoot                                 string
			resolved                                                        sql.NullString
		)
		if err := rows.Scan(&id, &kind, &assetID, &sourceID, &claimed, &actual, &detected, &resolved,
			&linkRootID, &linkRoot, &linkPath, &linkTarget, &present, &assetRel, &assetState, &assetRootID, &assetRoot); err != nil {
			return nil, 0, err
		}
		claims, is := findingRefs(claimed), findingRefs(actual)
		items = append(items, M{"id": id, "kind": kind, "asset_id": assetID, "source_id": sourceID,
			"storage_root_id": linkRootID, "storage_root": linkRoot, "link_path": linkPath, "link_target": linkTarget, "link_present": present != 0,
			"claims": claims, "claims_label": identify.RefsLabel(claims), "is": is, "is_label": identify.RefsLabel(is),
			"asset":       M{"id": assetID, "storage_root_id": assetRootID, "storage_root": assetRoot, "rel_path": assetRel, "state": assetState},
			"detected_at": detected, "resolved_at": nullStr(resolved), "resolved": resolved.Valid})
	}
	return items, total, rows.Err()
}

// handleListSourceFindings lists findings about library links: today, links
// that point at a file under the wrong episode.
func (s *Server) handleListSourceFindings(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	where, args := []string{"1=1"}, []any{}
	if n, ok, err := queryInt(r, "root_id", 1, 1<<31-1); err != nil {
		return err
	} else if ok {
		where, args = append(where, "src.storage_root_id = ?"), append(args, n)
	}
	if n, ok, err := queryInt(r, "asset_id", 1, 1<<31-1); err != nil {
		return err
	} else if ok {
		where, args = append(where, "f.asset_id = ?"), append(args, n)
	}
	if v := r.URL.Query().Get("kind"); v != "" {
		if !findingKinds[v] {
			return errField("kind", "one of wrong_link")
		}
		where, args = append(where, "f.kind = ?"), append(args, v)
	}
	if resolved, ok, err := queryBool(r, "resolved"); err != nil {
		return err
	} else if ok && resolved {
		where = append(where, "f.resolved_at IS NOT NULL")
	} else if ok {
		where = append(where, "f.resolved_at IS NULL")
	}
	items, total, err := s.sourceFindings(r.Context(), strings.Join(where, " AND "), args, p)
	if err != nil {
		return err
	}
	out := p.envelope(items, total)
	open, err := s.openFindingCounts(r.Context())
	if err != nil {
		return err
	}
	out["open"] = open["open"]
	return writeJSON(w, http.StatusOK, out)
}

// openFindingCounts is the dashboard's view of the findings: how many are
// open, in total and per kind.
func (s *Server) openFindingCounts(ctx context.Context) (M, error) {
	rows, err := s.app.Store.R().CountOpenSourceFindings(ctx)
	if err != nil {
		return nil, err
	}
	var open int64
	byKind := []M{}
	for _, r := range rows {
		open += r.N
		byKind = append(byKind, M{"kind": r.Kind, "count": r.N})
	}
	return M{"open": open, "by_kind": byKind}, nil
}

func matchRuleDTO(m db.MatchRule) M {
	return M{"id": m.ID, "scope_kind": m.ScopeKind, "scope_value": m.ScopeValue, "action": m.Action, "aid": nullInt(m.AnidbAid),
		"episode_offset": m.EpisodeOffset, "note": m.Note, "enabled": m.Enabled != 0, "created_at": m.CreatedAt, "season": seasonOrNil(m.Season)}
}

// seasonOrNil is a rule's season for the API: null for a rule that covers
// every file of its scope.
func seasonOrNil(season int64) any {
	if season < 0 {
		return nil
	}
	return season
}

func (s *Server) handleListMatchRules(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	rows, err := s.app.Store.R().ListAllMatchRules(r.Context())
	if err != nil {
		return err
	}
	items := []M{}
	for _, m := range slicePage(rows, p) {
		items = append(items, matchRuleDTO(m))
	}
	return writeJSON(w, http.StatusOK, p.envelope(items, len(rows)))
}

// handleDeleteMatchRule removes a remembered correction and queues a
// re-identification of the assets it applied to, so that automatic claims
// made through the rule are recomputed. Manual decisions stay.
func (s *Server) handleDeleteMatchRule(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	ctx, st := r.Context(), s.app.Store
	var rule db.MatchRule
	err = st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if rule, err = q.GetMatchRule(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return errNotFound("match rule")
		} else if err != nil {
			return err
		}
		if _, err := q.DeleteMatchRule(ctx, id); err != nil {
			return err
		}
		return st.Emit(ctx, q, "match_rule.deleted", M{"id": id, "scope_kind": rule.ScopeKind, "scope_value": rule.ScopeValue, "action": rule.Action})
	})
	if err != nil {
		return err
	}
	scope := importer.Scope{}
	if rule.ScopeKind == "release_folder" {
		scope.ReleaseFolder = rule.ScopeValue
	}
	if _, _, err := s.app.EnqueueIdentifyRerunScope(ctx, scope); err != nil {
		// The rule is gone; the next scan or rerun recomputes the claims.
		s.log.Warn("queue re-identification after a rule was deleted", "error", err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleRerun queues a re-identification: of the named assets, of one
// release folder, or of everything. Manual decisions are never replaced.
func (s *Server) handleRerun(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		AssetIDs      []int64 `json:"asset_ids"`
		ReleaseFolder string  `json:"release_folder"`
		All           bool    `json:"all"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	chosen := 0
	for _, set := range []bool{len(in.AssetIDs) > 0, in.ReleaseFolder != "", in.All} {
		if set {
			chosen++
		}
	}
	if chosen != 1 {
		return errBadRequest("send exactly one of asset_ids, release_folder or all: true")
	}
	fields := map[string]string{}
	if len(in.AssetIDs) > 1000 {
		fields["asset_ids"] = "at most 1000 assets; use release_folder or all for more"
	}
	for _, id := range in.AssetIDs {
		if id <= 0 {
			fields["asset_ids"] = "every ID must be a positive whole number"
		}
	}
	if len(in.ReleaseFolder) > 1024 || strings.ContainsAny(in.ReleaseFolder, "/\x00") {
		fields["release_folder"] = "the name of one folder, without a slash"
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	ctx := r.Context()
	if _, _, err := s.engine(ctx); err != nil {
		return err
	}
	scope := importer.Scope{AssetIDs: in.AssetIDs, ReleaseFolder: in.ReleaseFolder}
	name := "all"
	switch {
	case in.ReleaseFolder != "":
		name = "release_folder"
	case len(in.AssetIDs) > 0:
		name = "assets"
	}
	id, created, err := s.app.EnqueueIdentifyRerunScope(ctx, scope)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created, "scope": name})
}

// handlePromoteAnime binds a provisional anime to an AniDB anime.
func (s *Server) handlePromoteAnime(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		AID int `json:"aid"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.AID <= 0 {
		return errField("aid", "must be a positive AniDB anime ID")
	}
	ctx := r.Context()
	e, _, err := s.engine(ctx)
	if err != nil {
		return err
	}
	switch err := e.PromoteAnime(ctx, id, in.AID); {
	case errors.Is(err, importer.ErrNoAnime):
		return errNotFound("anime")
	case errors.Is(err, importer.ErrUnknownAID):
		return errField("aid", "this AniDB anime is not in the loaded datasets")
	case errors.Is(err, importer.ErrNotProvisional):
		return errConflict("not_provisional", "this anime is already bound to an AniDB anime")
	case errors.Is(err, importer.ErrAIDInUse):
		return errConflict("aid_in_use", "another anime in the library already has this AniDB ID; merging two anime is not implemented")
	case errors.Is(err, importer.ErrEpisodeRange):
		e := errConflict("episode_out_of_range", "an episode of the provisional anime does not exist in this AniDB anime")
		e.Details = M{"cause": err.Error()}
		return e
	case err != nil:
		return err
	}
	// The show's NFO now states the AniDB ID; with publish.auto that is
	// published at once.
	if err := s.app.AutoPublish(ctx); err != nil {
		s.log.Warn("queue a publish after a promotion", "error", err)
	}
	a, err := s.animeByID(ctx, id)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, a.dto())
}
