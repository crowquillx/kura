package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store/db"
)

// candidate is one episode set that some evidence of an identification
// reads the file as.
type candidate struct {
	Refs  []domain.EpisodeRef `json:"refs"`
	Label string              `json:"label"`
	Via   []string            `json:"via"`
}

// candidatesOf gathers the distinct readings of the evidence rows.
func candidatesOf(evidence []db.IdentificationEvidence) []candidate {
	out := []candidate{}
	index := map[string]int{}
	for _, ev := range evidence {
		var readings []identify.Reading
		if json.Unmarshal([]byte(ev.Candidates), &readings) != nil {
			continue
		}
		for _, rd := range readings {
			if len(rd.Refs) == 0 {
				continue
			}
			key := fmt.Sprint(rd.Refs)
			i, ok := index[key]
			if !ok {
				i = len(out)
				index[key] = i
				out = append(out, candidate{Refs: rd.Refs, Label: identify.RefsLabel(rd.Refs), Via: []string{}})
			}
			if via := ev.Kind + ":" + rd.Via; !slices.Contains(out[i].Via, via) {
				out[i].Via = append(out[i].Via, via)
			}
		}
	}
	return out
}

func identDTO(i db.Identification) M {
	return M{"id": i.ID, "asset_id": i.AssetID, "status": i.Status, "tier": i.Tier, "tier_label": tierLabel(i.Tier), "confidence": i.Confidence, "manual": i.Manual != 0,
		"content_verified": i.ContentVerified != 0, "reason": i.Reason, "summary": i.Summary, "current": i.Current != 0,
		"created_at": i.CreatedAt, "decided_at": nullStr(i.DecidedAt), "superseded_by": nullInt(i.SupersededBy)}
}

// identificationDetail renders an identification with all its evidence, the
// candidate readings and the episodes it links.
func (s *Server) identificationDetail(ctx context.Context, i db.Identification) (M, error) {
	q := s.app.Store.R()
	evidence, err := q.ListEvidence(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	out := identDTO(i)
	evItems := []M{}
	for _, ev := range evidence {
		evItems = append(evItems, M{"id": ev.ID, "kind": ev.Kind, "provenance": importer.ExpandProvenance(ev.Provenance, i.Origins), "verdict": ev.Verdict, "weight": ev.Weight,
			"detail": rawJSON(ev.Detail), "readings": rawJSON(ev.Candidates)})
	}
	out["evidence"] = evItems
	out["candidates"] = candidatesOf(evidence)
	rows, err := s.app.Store.ReadDB().QueryContext(ctx, `SELECT an.id, an.anidb_aid, an.main_title, e.kind, e.number, ae.percent_start, ae.percent_end
		FROM asset_episodes ae JOIN episodes e ON e.id = ae.episode_id JOIN anime an ON an.id = e.anime_id
		WHERE ae.identification_id = ? ORDER BY an.id, e.kind, e.number`, i.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	eps := []M{}
	for rows.Next() {
		var animeID, number, ps, pe int64
		var aid sql.NullInt64
		var title, kind string
		if err := rows.Scan(&animeID, &aid, &title, &kind, &number, &ps, &pe); err != nil {
			return nil, err
		}
		eps = append(eps, M{"anime_id": animeID, "aid": nullInt(aid), "title": title, "kind": kind, "number": number, "percent_start": ps, "percent_end": pe})
	}
	out["episodes"] = eps
	return out, rows.Err()
}

func (s *Server) handleListIdentifications(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	where, args := []string{"i.current = 1"}, []any{}
	// Set by the filters the pager does not serve.
	filesFiltered := false
	if v := q.Get("status"); v != "" {
		if !identStatuses[v] {
			return errField("status", "one of auto, review, confirmed, rejected, ignored")
		}
		where, args = append(where, "i.status = ?"), append(args, v)
	}
	if v := q.Get("reason"); v != "" {
		if utf8.RuneCountInString(v) > 100 {
			return errField("reason", "at most 100 characters")
		}
		where, args = append(where, "i.reason = ?"), append(args, v)
	}
	if v := q.Get("tier"); v != "" {
		where, args = append(where, "i.tier = ?"), append(args, v)
	}
	if n, ok, err := queryInt(r, "asset_id", 1, 1<<31-1); err != nil {
		return err
	} else if ok {
		where, args, filesFiltered = append(where, "i.asset_id = ?"), append(args, n), true
	}
	if n, ok, err := queryInt(r, "root_id", 1, 1<<31-1); err != nil {
		return err
	} else if ok {
		where, args, filesFiltered = append(where, "a.storage_root_id = ?"), append(args, n), true
	}
	if v := q.Get("release_folder"); v != "" {
		if len(v) > 1024 || strings.ContainsAny(v, "/\x00") {
			return errField("release_folder", "the name of one folder, without a slash")
		}
		// The release folder is the directory that holds the file inside
		// its mount (importer.ReleaseFolder). relDir is the file's path up
		// to its last slash; a file directly in the mount's sentinel
		// directory has no release folder.
		const relDir = `rtrim(a.rel_path, replace(a.rel_path, '/', ''))`
		where = append(where, `r.kind = 'mount' AND (`+relDir+` = ? OR `+relDir+` LIKE ? ESCAPE '\') AND NOT (r.sentinel <> '' AND `+relDir+` = r.sentinel || '/')`)
		args, filesFiltered = append(args, v+"/", "%/"+likeEscape(v)+"/"), true
	}
	const from = ` FROM identifications i JOIN media_assets a ON a.id = i.asset_id JOIN storage_roots r ON r.id = a.storage_root_id WHERE `
	cond := strings.Join(where, " AND ")
	// Paging by cursor: the position after the last item of the page
	// before, in the list's own order. Unlike an offset it does not skip
	// items when the ones before it leave the list, which is what happens
	// to a review queue while it is being worked through.
	var after *identCursor
	if c := q.Get("cursor"); c != "" {
		var pos identCursor
		raw, err := base64.RawURLEncoding.DecodeString(c)
		if err != nil || json.Unmarshal(raw, &pos) != nil || pos.ID <= 0 {
			return errField("cursor", "not a cursor this list gave out")
		}
		after = &pos
	}
	rd, ctx := s.app.Store.ReadDB(), r.Context()
	// One read transaction: the total and the page are about the same state.
	tx, err := rd.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var total int
	pageCond, pageArgs, tail, tailArgs := cond, args, ` LIMIT ? OFFSET ?`, []any{p.Limit + 1, p.Offset}
	if filesFiltered {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*)`+from+cond, args...).Scan(&total); err != nil {
			return err
		}
		if after != nil {
			pageCond += ` AND (i.reason, a.rel_path, i.id) > (?, ?, ?)`
			pageArgs = append(append([]any(nil), args...), after.Reason, after.RelPath, after.ID)
			tail, tailArgs = ` LIMIT ?`, []any{p.Limit + 1}
		}
	} else {
		pager := identPager{tx: tx, cond: cond, args: args}
		groups, n, err := pager.groups(ctx)
		if err != nil {
			return err
		}
		total = n
		skip := p.Offset
		if after != nil {
			skip = 0
		}
		pageIDs, err := pager.page(ctx, groups, after, skip, p.Limit+1)
		if err != nil {
			return err
		}
		list, err := json.Marshal(pageIDs)
		if err != nil {
			return err
		}
		pageCond, pageArgs, tail, tailArgs = `i.id IN (SELECT value FROM json_each(?))`, []any{string(list)}, "", nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.id, i.asset_id, i.status, i.tier, i.confidence, i.manual, i.reason, i.summary, i.created_at, i.decided_at,
		a.rel_path, a.state, a.size, a.acquisition_id, r.id, r.name, r.kind, r.sentinel`+from+pageCond+` ORDER BY i.reason, a.rel_path, i.id`+tail, append(pageArgs, tailArgs...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []M{}
	var ids []int64
	// The items of the page by the acquisition their file came from.
	acqs := map[int64][]int{}
	var last identCursor
	more := false
	for rows.Next() {
		var (
			id, assetID, manual, size, rootID               int64
			status, tier, reason, summary, created, rel, st string
			rootName, rootKind, sentinel                    string
			decided                                         sql.NullString
			acqID                                           sql.NullInt64
			conf                                            float64
		)
		if err := rows.Scan(&id, &assetID, &status, &tier, &conf, &manual, &reason, &summary, &created, &decided, &rel, &st, &size, &acqID,
			&rootID, &rootName, &rootKind, &sentinel); err != nil {
			return err
		}
		if len(items) == p.Limit {
			more = true // one row beyond the page: there is a next page
			break
		}
		last = identCursor{Reason: reason, RelPath: rel, ID: id}
		root := db.StorageRoot{ID: rootID, Name: rootName, Kind: rootKind, Sentinel: sentinel}
		items = append(items, M{"id": id, "asset_id": assetID, "status": status, "tier": tier, "tier_label": tierLabel(tier), "content_verified": false,
			"confidence": conf, "manual": manual != 0, "reason": reason,
			"summary": summary, "created_at": created, "decided_at": nullStr(decided),
			"asset": M{"id": assetID, "storage_root_id": rootID, "storage_root": rootName, "rel_path": rel, "state": st, "size": size,
				"release_folder": importer.ReleaseFolder(root, rel), "acquisition_id": nullInt(acqID), "acquisition_review_files": 0},
			"candidates": []candidate{}})
		ids = append(ids, id)
		if acqID.Valid {
			acqs[acqID.Int64] = append(acqs[acqID.Int64], len(items)-1)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// What follows reads on other connections of the pool: give this one back.
	_ = rows.Close()
	if err := tx.Rollback(); err != nil {
		return err
	}
	// How many files of each acquisition are in review: with two or more,
	// the interface offers to assign them together.
	for acqID, at := range acqs {
		var n int
		if err := rd.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_assets b JOIN identifications j ON j.asset_id = b.id AND j.current = 1
			WHERE b.acquisition_id = ? AND b.state <> 'retired' AND j.status = 'review'`, acqID).Scan(&n); err != nil {
			return err
		}
		for _, i := range at {
			items[i]["asset"].(M)["acquisition_review_files"] = n
		}
	}
	for n, id := range ids {
		evidence, err := s.app.Store.R().ListEvidence(ctx, id)
		if err != nil {
			return err
		}
		items[n]["candidates"] = candidatesOf(evidence)
	}
	reasons, err := s.app.Store.R().CountReviewReasons(ctx)
	if err != nil {
		return err
	}
	rc := []M{}
	for _, re := range reasons {
		rc = append(rc, M{"reason": re.Reason, "count": re.N})
	}
	out := p.envelope(items, total)
	out["review_reasons"] = rc
	// next_cursor is null on the last page.
	out["next_cursor"] = nil
	if more {
		b, _ := json.Marshal(last)
		out["next_cursor"] = base64.RawURLEncoding.EncodeToString(b)
	}
	return writeJSON(w, http.StatusOK, out)
}

// identCursor is the position of one item in the identification list.
type identCursor struct {
	Reason  string `json:"r"`
	RelPath string `json:"p"`
	ID      int64  `json:"i"`
}

// currentIdentification loads the identification named in the path and
// refuses one that has been superseded.
func (s *Server) currentIdentification(r *http.Request, mustBeCurrent bool) (db.Identification, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return db.Identification{}, err
	}
	i, err := s.app.Store.Q().GetIdentification(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return i, errNotFound("identification")
	}
	if err != nil {
		return i, err
	}
	if mustBeCurrent && i.Current == 0 {
		e := errConflict("superseded", "this identification has been replaced by a newer one")
		e.Details = M{"superseded_by": nullInt(i.SupersededBy)}
		return i, e
	}
	return i, nil
}

func (s *Server) handleGetIdentification(w http.ResponseWriter, r *http.Request) error {
	i, err := s.currentIdentification(r, false)
	if err != nil {
		return err
	}
	ctx, q := r.Context(), s.app.Store.R()
	out, err := s.identificationDetail(ctx, i)
	if err != nil {
		return err
	}
	a, err := q.GetAsset(ctx, i.AssetID)
	if err != nil {
		return err
	}
	root, err := q.GetStorageRoot(ctx, a.StorageRootID)
	if err != nil {
		return err
	}
	srcs, err := q.ListAssetSourcesFull(ctx, a.ID)
	if err != nil {
		return err
	}
	links := []M{}
	for _, src := range srcs {
		links = append(links, M{"link_path": src.LinkPath, "link_target": src.LinkTarget, "present": src.Present != 0})
	}
	out["asset"] = M{"id": a.ID, "storage_root_id": a.StorageRootID, "storage_root": root.Name, "rel_path": a.RelPath, "state": a.State, "size": a.Size,
		"release_folder": importer.ReleaseFolder(root, a.RelPath), "sources": links}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) engine(ctx context.Context) (*importer.Engine, *datasets.Loaded, error) {
	e, err := s.app.Engine(ctx)
	if err != nil {
		if errors.Is(err, datasets.ErrNoActive) {
			return nil, nil, errConflict("datasets_not_loaded", "no mapping dataset is loaded; update the datasets first")
		}
		return nil, nil, err
	}
	return e, e.Data, nil
}

// provisionalInput describes an anime the datasets do not know.
type provisionalInput struct {
	Title        string `json:"title"`
	Type         string `json:"type"`
	EpisodeCount *int   `json:"episode_count"`
}

type episodeInput struct {
	AID          int    `json:"aid"`
	Kind         string `json:"kind"`
	Number       int    `json:"number"`
	PercentStart *int   `json:"percent_start"`
	PercentEnd   *int   `json:"percent_end"`
}

// validateEpisodes checks a confirm request against the loaded datasets: the
// anime must exist and the number must not exceed its known count.
func validateEpisodes(eps []episodeInput, data *datasets.Loaded) ([]domain.EpisodeRef, error) {
	fields := map[string]string{}
	refs := episodeFields(eps, data, "episodes", fields)
	if len(fields) > 0 {
		return nil, errInvalid(fields)
	}
	return refs, nil
}

// episodeFields validates the episodes of one confirm, named at in the
// request, and adds what is wrong with them to fields.
func episodeFields(eps []episodeInput, data *datasets.Loaded, at string, fields map[string]string) []domain.EpisodeRef {
	list := at
	if len(eps) == 0 {
		fields[list] = "at least one episode is required"
	}
	if len(eps) > 200 {
		fields[list] = "at most 200 episodes"
	}
	seen := map[domain.EpisodeRef]bool{}
	var refs []domain.EpisodeRef
	for n, e := range eps {
		at := fmt.Sprintf("%s[%d]", list, n)
		if e.Kind == "" {
			e.Kind = "R"
		}
		ref := domain.EpisodeRef{AID: e.AID, Kind: domain.EpKind(e.Kind), Number: e.Number}
		switch {
		case e.AID <= 0:
			fields[at+".aid"] = "must be a positive AniDB anime ID"
		case !domain.ValidKind(ref.Kind):
			fields[at+".kind"] = "one of R, S, C, T, P, O"
		case e.Number < 1 || e.Number > 1_000_000:
			fields[at+".number"] = "must be 1 or more"
		case seen[ref]:
			fields[at] = "listed twice"
		default:
			rec, ok := data.Index.Anime(e.AID)
			if !ok {
				fields[at+".aid"] = "this AniDB anime is not in the loaded datasets"
			} else if last := rec.Last[ref.Kind]; last > 0 && e.Number > last {
				fields[at+".number"] = fmt.Sprintf("the datasets know %d episodes of this kind", last)
			}
		}
		if (e.PercentStart == nil) != (e.PercentEnd == nil) {
			fields[at+".percent_start"] = "percent_start and percent_end go together"
		} else if e.PercentStart != nil && (*e.PercentStart < 0 || *e.PercentEnd > 100 || *e.PercentStart >= *e.PercentEnd) {
			fields[at+".percent_start"] = "need 0 <= percent_start < percent_end <= 100"
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	return refs
}

// rememberRule stores a match rule scoped to the asset's release folder,
// and to the files of one stated season when season is not -1.
func (s *Server) rememberRule(ctx context.Context, q *db.Queries, folder, action string, aid, offset, season int, note string) error {
	p := db.UpsertMatchRuleParams{ScopeKind: "release_folder", ScopeValue: folder, Action: action, EpisodeOffset: int64(offset), Note: note, CreatedAt: s.app.Store.Now(),
		Season: int64(season)}
	if aid > 0 {
		p.AnidbAid = sql.NullInt64{Int64: int64(aid), Valid: true}
	}
	if err := q.UpsertMatchRule(ctx, p); err != nil {
		return err
	}
	ev := M{"scope_kind": "release_folder", "scope_value": folder, "action": action, "aid": aid, "offset": offset}
	if season >= 0 {
		ev["season"] = season
	}
	return s.app.Store.Emit(ctx, q, "match_rule.saved", ev)
}

// statedSeason is the one season an asset's release name states, or -1. A
// rule remembered from that file covers the files of that season: a pack
// folder may hold "S1 - 01" and "S2 - 01" side by side.
func statedSeason(root db.StorageRoot, asset db.MediaAsset) int {
	p := parse.ParsePath(importer.ReleaseName(root, asset.RelPath))
	if !p.HasSeason || (p.SeasonEnd != 0 && p.SeasonEnd != p.Season) {
		return -1
	}
	return p.Season
}

func (s *Server) releaseFolderOf(ctx context.Context, assetID int64) (string, db.MediaAsset, db.StorageRoot, error) {
	q := s.app.Store.Q()
	a, err := q.GetAsset(ctx, assetID)
	if err != nil {
		return "", a, db.StorageRoot{}, err
	}
	root, err := q.GetStorageRoot(ctx, a.StorageRootID)
	if err != nil {
		return "", a, root, err
	}
	return importer.ReleaseFolder(root, a.RelPath), a, root, nil
}

// provisionalEpisodes validates the episodes of a confirm request that
// names a provisional anime. Without an explicit list the numbers come from
// the release's own name.
func provisionalEpisodes(p provisionalInput, eps []episodeInput, release parse.Result) (importer.Provisional, []importer.ProvisionalEpisode, error) {
	fields := map[string]string{}
	spec := importer.Provisional{Title: strings.TrimSpace(p.Title), Type: p.Type}
	if spec.Title == "" || utf8.RuneCountInString(spec.Title) > 300 || parse.NormalizeTitle(spec.Title) == "" {
		fields["provisional.title"] = "required, at most 300 characters"
	}
	if !slices.Contains(importer.AnimeTypes, p.Type) {
		fields["provisional.type"] = "one of " + strings.Join(importer.AnimeTypes, ", ")
	}
	if p.EpisodeCount != nil {
		if *p.EpisodeCount < 1 || *p.EpisodeCount > 100_000 {
			fields["provisional.episode_count"] = "must be 1 or more when given"
		} else {
			spec.EpisodeCount = *p.EpisodeCount
		}
	}
	if len(eps) > 200 {
		fields["episodes"] = "at most 200 episodes"
	}
	var out []importer.ProvisionalEpisode
	seen := map[importer.ProvisionalEpisode]bool{}
	for n, e := range eps {
		at := fmt.Sprintf("episodes[%d]", n)
		if e.Kind == "" {
			e.Kind = "R"
		}
		ep := importer.ProvisionalEpisode{Kind: domain.EpKind(e.Kind), Number: e.Number}
		switch {
		case e.AID != 0:
			fields[at+".aid"] = "a provisional anime has no AniDB ID; leave aid out"
		case !domain.ValidKind(ep.Kind):
			fields[at+".kind"] = "one of R, S, C, T, P, O"
		case e.Number < 1 || e.Number > 1_000_000:
			fields[at+".number"] = "must be 1 or more"
		case seen[ep]:
			fields[at] = "listed twice"
		case ep.Kind == domain.KindRegular && spec.EpisodeCount > 0 && e.Number > spec.EpisodeCount:
			fields[at+".number"] = fmt.Sprintf("above the stated episode count %d", spec.EpisodeCount)
		}
		if (e.PercentStart == nil) != (e.PercentEnd == nil) {
			fields[at+".percent_start"] = "percent_start and percent_end go together"
		} else if e.PercentStart != nil && (*e.PercentStart < 0 || *e.PercentEnd > 100 || *e.PercentStart >= *e.PercentEnd) {
			fields[at+".percent_start"] = "need 0 <= percent_start < percent_end <= 100"
		}
		seen[ep] = true
		out = append(out, ep)
	}
	if len(eps) == 0 && len(fields) == 0 {
		// The file's own number, read as a regular episode of the new anime.
		refs, why := bulkRefs(release, 0, domain.KindRegular, 0, spec.EpisodeCount)
		if why != "" {
			fields["episodes"] = "list the episodes: " + why
		}
		for _, ref := range refs {
			out = append(out, importer.ProvisionalEpisode{Kind: ref.Kind, Number: ref.Number})
		}
	}
	if len(fields) > 0 {
		return spec, nil, errInvalid(fields)
	}
	return spec, out, nil
}

// queueFolderRerun queues a re-identification of one release folder after a
// rule for it was stored, so the rule takes effect without another step. It
// returns the job ID, or nil when the job could not be queued; the rule is
// stored either way and applies at the next scan.
func (s *Server) queueFolderRerun(ctx context.Context, folder string) any {
	id, _, err := s.app.EnqueueIdentifyRerunScope(ctx, importer.Scope{ReleaseFolder: folder})
	if err != nil {
		s.log.Warn("queue re-identification after a rule was saved", "error", err)
		return nil
	}
	return id
}

// handleConfirm records a person's decision. With remember, an
// "assign_anime" rule for the asset's release folder is stored and a
// re-identification of that folder is queued, so the identifier pins that
// anime for every other file of the folder at once.
//
// With provisional instead of AniDB references, the asset is confirmed as
// episodes of an anime the datasets do not know; the anime row is created
// (or reused, by title) with no AniDB ID.
func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Episodes    []episodeInput    `json:"episodes"`
		Note        string            `json:"note"`
		Remember    bool              `json:"remember"`
		Provisional *provisionalInput `json:"provisional"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if utf8.RuneCountInString(in.Note) > 2000 {
		return errField("note", "at most 2000 characters")
	}
	ident, err := s.currentIdentification(r, true)
	if err != nil {
		return err
	}
	ctx := r.Context()
	e, data, err := s.engine(ctx)
	if err != nil {
		return err
	}
	folder, asset, root, err := s.releaseFolderOf(ctx, ident.AssetID)
	if err != nil {
		return err
	}
	if in.Provisional != nil {
		if in.Remember {
			return errField("remember", "a match rule names an AniDB anime; a provisional anime has none yet")
		}
		spec, eps, err := provisionalEpisodes(*in.Provisional, in.Episodes, parse.ParsePath(importer.ReleaseName(root, asset.RelPath)))
		if err != nil {
			return err
		}
		animeID, err := e.ConfirmProvisional(ctx, ident.AssetID, spec, eps, in.Note)
		if errors.Is(err, importer.ErrBadProvisional) {
			return errInvalid(map[string]string{"provisional": err.Error()})
		}
		if err != nil {
			return err
		}
		err = s.app.Store.Tx(ctx, func(q *db.Queries) error {
			return s.setPercents(ctx, q, ident.AssetID, in.Episodes, func(row db.ListAssetEpisodesRow, _ episodeInput) bool { return row.AnimeID == animeID })
		})
		if err != nil {
			return err
		}
		s.autoPublish(ctx, "a confirm")
		return s.writeCurrent(w, r, ident.AssetID, M{"remembered": false, "provisional_anime_id": animeID})
	}
	refs, err := validateEpisodes(in.Episodes, data)
	if err != nil {
		return err
	}
	if in.Remember {
		if folder == "" {
			return errField("remember", "this asset has no release folder to scope a rule to")
		}
		for _, ref := range refs {
			if ref.AID != refs[0].AID {
				return errField("remember", "a rule names one anime; the confirmed episodes span several")
			}
		}
	}
	// The decision, the percent ranges and the remembered rule are one
	// write: a failure of any of them leaves the file as it was, in review.
	err = e.ConfirmWith(ctx, ident.AssetID, refs, in.Note, func(q *db.Queries) error {
		if err := s.setPercents(ctx, q, ident.AssetID, in.Episodes, func(row db.ListAssetEpisodesRow, in episodeInput) bool {
			return s.aidOf(ctx, q, row.AnimeID) == int64(in.AID)
		}); err != nil {
			return err
		}
		if in.Remember {
			return s.rememberRule(ctx, q, folder, "assign_anime", refs[0].AID, 0, statedSeason(root, asset), in.Note)
		}
		return nil
	})
	if err != nil {
		return err
	}
	extra := M{"remembered": in.Remember}
	if in.Remember {
		// The rule takes effect now, for the other files of the folder.
		extra["rerun_job_id"] = s.queueFolderRerun(ctx, folder)
	}
	// The asset's links follow the decision: publish when asked to, as a
	// reopen does. A re-identification from an anime's page relies on it.
	s.autoPublish(ctx, "a confirm")
	return s.writeCurrent(w, r, ident.AssetID, extra)
}

// autoPublish queues the publish that follows a decision when publish.auto is
// on. The decision is already stored and sending it again would publish
// nothing, so a client that left does not cancel this, and a failure is
// logged instead of returned.
func (s *Server) autoPublish(ctx context.Context, after string) {
	if err := s.app.AutoPublish(context.WithoutCancel(ctx)); err != nil {
		s.log.Warn("queue a publish after "+after, "error", err)
	}
}

// setPercents replaces the even split a confirm wrote with the explicit
// ranges of the request. same says whether a stored episode row belongs to
// the anime an input names.
func (s *Server) setPercents(ctx context.Context, q *db.Queries, assetID int64, inputs []episodeInput, same func(db.ListAssetEpisodesRow, episodeInput) bool) error {
	explicit := false
	for _, in := range inputs {
		explicit = explicit || in.PercentStart != nil
	}
	if !explicit {
		return nil
	}
	eps, err := q.ListAssetEpisodes(ctx)
	if err != nil {
		return err
	}
	for _, in := range inputs {
		if in.PercentStart == nil {
			continue
		}
		kind := in.Kind
		if kind == "" {
			kind = "R"
		}
		for _, row := range eps {
			if row.AssetID == assetID && row.Kind == kind && row.Number == int64(in.Number) && same(row, in) {
				if err := q.SetAssetEpisodePercent(ctx, db.SetAssetEpisodePercentParams{PercentStart: int64(*in.PercentStart), PercentEnd: int64(*in.PercentEnd),
					AssetID: assetID, EpisodeID: row.EpisodeID}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *Server) aidOf(ctx context.Context, q *db.Queries, animeID int64) int64 {
	a, err := q.GetAnime(ctx, animeID)
	if err != nil {
		return 0
	}
	return a.AnidbAid.Int64
}

func (s *Server) writeCurrent(w http.ResponseWriter, r *http.Request, assetID int64, extra M) error {
	cur, err := s.app.Store.Q().GetCurrentIdentification(r.Context(), assetID)
	if err != nil {
		return err
	}
	out, err := s.identificationDetail(r.Context(), cur)
	if err != nil {
		return err
	}
	for k, v := range extra {
		out[k] = v
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) setStatus(w http.ResponseWriter, r *http.Request, status string) error {
	var in struct {
		Note string `json:"note"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if utf8.RuneCountInString(in.Note) > 2000 {
		return errField("note", "at most 2000 characters")
	}
	ident, err := s.currentIdentification(r, true)
	if err != nil {
		return err
	}
	e, _, err := s.engine(r.Context())
	if err != nil {
		return err
	}
	if err := e.SetStatus(r.Context(), ident.AssetID, status, in.Note); err != nil {
		return err
	}
	// The links of the asset are gone from the plan: publish when asked to.
	if err := s.app.AutoPublish(r.Context()); err != nil {
		return err
	}
	return s.writeCurrent(w, r, ident.AssetID, nil)
}

// handleReopen undoes a person's decision: the asset goes back to review,
// its episode links are removed, and the decision stays in the history.
func (s *Server) handleReopen(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Note string `json:"note"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if utf8.RuneCountInString(in.Note) > 2000 {
		return errField("note", "at most 2000 characters")
	}
	ident, err := s.currentIdentification(r, true)
	if err != nil {
		return err
	}
	if ident.Manual == 0 || ident.Status == identify.StatusReview {
		return errConflict("not_a_decision", "only a decision by a person (confirmed, rejected or ignored) can be reopened")
	}
	e, _, err := s.engine(r.Context())
	if err != nil {
		return err
	}
	if err := e.Reopen(r.Context(), ident.AssetID, in.Note); errors.Is(err, importer.ErrNotADecision) {
		return errConflict("not_a_decision", "only a decision by a person (confirmed, rejected or ignored) can be reopened")
	} else if err != nil {
		return err
	}
	// The links of the asset are gone from the plan: publish when asked to.
	s.autoPublish(r.Context(), "a reopen")
	return s.writeCurrent(w, r, ident.AssetID, M{"reopened_identification_id": ident.ID})
}

func (s *Server) handleReject(w http.ResponseWriter, r *http.Request) error {
	return s.setStatus(w, r, identify.StatusRejected)
}

func (s *Server) handleIgnore(w http.ResponseWriter, r *http.Request) error {
	return s.setStatus(w, r, identify.StatusIgnored)
}

// handleBulkIdentify confirms every asset of one release folder as episodes
// of one anime: the number written in each file name, plus an offset. With
// dry_run it only reports what it would do.
func (s *Server) handleBulkIdentify(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		RootID        int64  `json:"root_id"`
		ReleaseFolder string `json:"release_folder"`
		AID           int    `json:"aid"`
		Kind          string `json:"kind"`
		Offset        int    `json:"offset"`
		DryRun        bool   `json:"dry_run"`
		Remember      bool   `json:"remember"`
		Note          string `json:"note"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Kind == "" {
		in.Kind = "R"
	}
	fields := map[string]string{}
	if in.RootID <= 0 {
		fields["root_id"] = "required"
	}
	if in.ReleaseFolder == "" || len(in.ReleaseFolder) > 1024 || strings.ContainsAny(in.ReleaseFolder, "/\x00") {
		fields["release_folder"] = "the name of one folder, without a slash"
	}
	if in.AID <= 0 {
		fields["aid"] = "must be a positive AniDB anime ID"
	}
	if !domain.ValidKind(domain.EpKind(in.Kind)) {
		fields["kind"] = "one of R, S, C, T, P, O"
	}
	if in.Offset < -100_000 || in.Offset > 100_000 {
		fields["offset"] = "out of range"
	}
	if utf8.RuneCountInString(in.Note) > 2000 {
		fields["note"] = "at most 2000 characters"
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	ctx := r.Context()
	e, data, err := s.engine(ctx)
	if err != nil {
		return err
	}
	rec, ok := data.Index.Anime(in.AID)
	if !ok {
		return errField("aid", "this AniDB anime is not in the loaded datasets")
	}
	q := s.app.Store.Q()
	root, err := q.GetStorageRoot(ctx, in.RootID)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound("storage root")
	}
	if err != nil {
		return err
	}
	assets, err := q.ListAssetsInRoot(ctx, in.RootID)
	if err != nil {
		return err
	}
	kind := domain.EpKind(in.Kind)
	last := rec.Last[kind]
	type planned struct {
		item M
		refs []domain.EpisodeRef
		id   int64
	}
	var plan []planned
	apply, skipped := 0, 0
	for _, a := range assets {
		if a.State == "retired" || importer.ReleaseFolder(root, a.RelPath) != in.ReleaseFolder {
			continue
		}
		item := M{"asset_id": a.ID, "rel_path": a.RelPath, "state": a.State, "episodes": []domain.EpisodeRef{}, "skip_reason": nil, "current": nil}
		if cur, err := q.GetCurrentIdentification(ctx, a.ID); err == nil {
			item["current"] = M{"id": cur.ID, "status": cur.Status, "manual": cur.Manual != 0, "summary": cur.Summary}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		refs, why := bulkRefs(parse.ParsePath(importer.ReleaseName(root, a.RelPath)), in.AID, kind, in.Offset, last)
		if why != "" {
			item["skip_reason"] = why
			skipped++
		} else {
			item["episodes"] = refs
			apply++
		}
		plan = append(plan, planned{item: item, refs: refs, id: a.ID})
	}
	if len(plan) == 0 {
		return errNotFound("release folder with assets in this storage root")
	}
	if in.Remember && !in.DryRun {
		// The rules are stored first: if they cannot be, nothing changes.
		err := s.app.Store.Tx(ctx, func(q *db.Queries) error {
			if err := s.rememberRule(ctx, q, in.ReleaseFolder, "assign_anime", in.AID, 0, -1, in.Note); err != nil {
				return err
			}
			if in.Offset != 0 {
				return s.rememberRule(ctx, q, in.ReleaseFolder, "offset", 0, in.Offset, -1, in.Note)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	items := make([]M, 0, len(plan))
	confirmed := 0
	for _, pl := range plan {
		if !in.DryRun && pl.refs != nil {
			if err := e.Confirm(ctx, pl.id, pl.refs, in.Note); err != nil {
				err = fmt.Errorf("confirm asset %d after %d were confirmed: %w", pl.id, confirmed, err)
				if confirmed > 0 {
					// The files confirmed before the failure stay confirmed.
					err = errors.Join(err, s.app.AutoPublish(context.WithoutCancel(ctx)))
				}
				return err
			}
			confirmed++
		}
		items = append(items, pl.item)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i]["rel_path"].(string) < items[j]["rel_path"].(string) })
	out := M{"dry_run": in.DryRun, "aid": in.AID, "kind": in.Kind, "offset": in.Offset, "release_folder": in.ReleaseFolder,
		"would_confirm": apply, "skipped": skipped, "confirmed": confirmed, "remembered": in.Remember && !in.DryRun, "items": items}
	if in.Remember && !in.DryRun {
		// The files this request skipped are identified again under the rule.
		out["rerun_job_id"] = s.queueFolderRerun(ctx, in.ReleaseFolder)
	}
	if confirmed > 0 {
		if err := s.app.AutoPublish(ctx); err != nil {
			return err
		}
	}
	return writeJSON(w, http.StatusOK, out)
}

// bulkRefs reads the episode numbers of one release name and shifts them.
func bulkRefs(p parse.Result, aid int, kind domain.EpKind, offset, last int) ([]domain.EpisodeRef, string) {
	if p.EpisodeKind != "" {
		return nil, "the name marks a special kind (" + p.EpisodeKind + "); confirm it on its own"
	}
	if len(p.Episodes) == 0 {
		return nil, "no episode number in the name"
	}
	var refs []domain.EpisodeRef
	for _, ep := range p.Episodes {
		if ep.Fraction != "" {
			return nil, "the name carries a fractional episode number"
		}
		end := ep.Start
		if ep.IsRange() {
			end = ep.End
		}
		if end-ep.Start > 100 {
			return nil, "the range in the name is too long to be one file"
		}
		for n := ep.Start; n <= end; n++ {
			v := n + offset
			if v < 1 {
				return nil, fmt.Sprintf("number %d with offset %d is below 1", n, offset)
			}
			if last > 0 && v > last {
				return nil, fmt.Sprintf("number %d with offset %d is above the %d episodes the datasets know", n, offset, last)
			}
			refs = append(refs, domain.EpisodeRef{AID: aid, Kind: kind, Number: v})
		}
	}
	return refs, ""
}

// handleCandidates lists anime, with their episodes, that a person may
// choose from: the anime named by the identification's evidence, or, with
// q, the anime whose titles contain the query.
func (s *Server) handleCandidates(w http.ResponseWriter, r *http.Request) error {
	ident, err := s.currentIdentification(r, false)
	if err != nil {
		return err
	}
	ctx := r.Context()
	_, data, err := s.engine(ctx)
	if err != nil {
		return err
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(query) > 200 {
		return errField("q", "at most 200 characters")
	}
	var aids []int
	var evidence []db.IdentificationEvidence
	if query == "" {
		if evidence, err = s.app.Store.R().ListEvidence(ctx, ident.ID); err != nil {
			return err
		}
		aids = evidenceAnime(evidence)
	} else {
		norm := parse.NormalizeTitle(query)
		type hit struct{ aid, rank int }
		var hits []hit
		for _, rec := range data.Effective.Anime {
			best := 0
			for _, t := range rec.Titles {
				n := parse.NormalizeTitle(t.Value)
				switch {
				case norm != "" && n == norm:
					best = max(best, 3)
				case norm != "" && strings.HasPrefix(n, norm):
					best = max(best, 2)
				case norm != "" && strings.Contains(n, norm):
					best = max(best, 1)
				}
			}
			if query == strconv.Itoa(rec.AID) {
				best = 4
			}
			if best > 0 {
				hits = append(hits, hit{rec.AID, best})
			}
		}
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].rank > hits[j].rank })
		for _, h := range hits {
			if len(aids) >= 25 {
				break
			}
			aids = append(aids, h.aid)
		}
	}
	have, err := s.haveEpisodes(ctx)
	if err != nil {
		return err
	}
	meta, err := s.app.MergedMeta(ctx)
	if err != nil {
		return err
	}
	const maxEpisodes = 500
	items := []M{}
	for _, aid := range aids {
		rec, ok := data.Index.Anime(aid)
		if !ok {
			continue
		}
		title, titles := mainTitle(rec), append([]domain.Title{}, rec.Titles...)
		var known map[library.EpisodeKey]library.EpisodeMeta
		if m := meta[aid]; m != nil {
			known = m.Episodes
		}
		eps := []M{}
		truncated := false
		for _, kind := range []domain.EpKind{domain.KindRegular, domain.KindSpecial, domain.KindCredit, domain.KindTrailer, domain.KindParody, domain.KindOther} {
			for n := 1; n <= rec.Last[kind]; n++ {
				if len(eps) >= maxEpisodes {
					truncated = true
					break
				}
				ref := domain.EpisodeRef{AID: aid, Kind: kind, Number: n}
				eps = append(eps, M{"kind": kind, "number": n, "label": ref.Label(), "in_library": have[ref],
					"title": optStr(known[library.EpisodeKey{Kind: kind, Number: n}].Title)})
			}
		}
		items = append(items, M{"aid": aid, "title": title, "type": rec.Type, "year": rec.Year, "titles": titles, "last": rec.Last,
			"episodes": eps, "episodes_truncated": truncated,
			// Without a count the datasets cannot list episodes; any number may be confirmed.
			"episode_count_known": len(rec.Last) > 0})
	}
	out := M{"items": items, "total": len(items), "query": query, "refs": []M{}, "anime": []M{}, "suggestions": []suggestion{}}
	if query == "" {
		if err := s.reviewHelp(ctx, out, ident, evidence, aids, data, meta, have); err != nil {
			return err
		}
	}
	return writeJSON(w, http.StatusOK, out)
}

// haveEpisodes returns the episodes that a usable asset is linked to.
func (s *Server) haveEpisodes(ctx context.Context) (map[domain.EpisodeRef]bool, error) {
	rows, err := s.app.Store.ReadDB().QueryContext(ctx, `SELECT DISTINCT an.anidb_aid, e.kind, e.number
		FROM asset_episodes ae JOIN episodes e ON e.id = ae.episode_id JOIN anime an ON an.id = e.anime_id
		JOIN identifications i ON i.id = ae.identification_id JOIN media_assets a ON a.id = ae.asset_id
		WHERE a.state <> 'retired' AND an.anidb_aid IS NOT NULL AND i.current = 1 AND i.status IN ('auto', 'confirmed')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.EpisodeRef]bool{}
	for rows.Next() {
		var aid, number int
		var kind string
		if err := rows.Scan(&aid, &kind, &number); err != nil {
			return nil, err
		}
		out[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(kind), Number: number}] = true
	}
	return out, rows.Err()
}
