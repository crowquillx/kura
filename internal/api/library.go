package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

func nullStr(v sql.NullString) any {
	if v.Valid {
		return v.String
	}
	return nil
}

func nullInt(v sql.NullInt64) any {
	if v.Valid {
		return v.Int64
	}
	return nil
}

// animeAgg is one anime row with what the library holds of it.
type animeAgg struct {
	row      db.Anime
	have     int // distinct regular episodes with a usable asset
	expected int // highest regular episode number known to the datasets; 0 = unknown
	missing  int
	review   int // identifications in review that name this anime as a candidate
}

func (a animeAgg) dto() M {
	out := M{"id": a.row.ID, "aid": nullInt(a.row.AnidbAid), "title": a.row.MainTitle, "type": a.row.Type, "year": nullInt(a.row.Year),
		"folder_name": nullStr(a.row.FolderName), "provisional": a.row.Provisional != 0, "episodes_have": a.have,
		"episodes_expected": nil, "episodes_missing": nil, "review_count": a.review, "created_at": a.row.CreatedAt,
		// What a person said about the length of a provisional anime.
		"episode_count": nullInt(a.row.EpisodeCount)}
	if a.expected > 0 {
		out["episodes_expected"], out["episodes_missing"] = a.expected, a.missing
	}
	return out
}

// animeAggs loads every anime with its episode and review counts. The
// library holds at most a few thousand anime, so this is computed in memory
// and filtered, sorted and paged by the caller.
func (s *Server) animeAggs(ctx context.Context) ([]animeAgg, error) { return s.animeAggsOf(ctx, 0) }

// animeAggsOf is animeAggs for one anime row when only is not 0: the same
// figures, read through the episodes of that anime alone instead of every
// episode of the library.
func (s *Server) animeAggsOf(ctx context.Context, only int64) ([]animeAgg, error) {
	rd := s.app.Store.ReadDB()
	var rows []db.Anime
	scope, args := "", []any{}
	if only != 0 {
		row, err := s.app.Store.R().GetAnime(ctx, only)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rows, scope, args = []db.Anime{row}, " AND e.anime_id = ?", []any{only}
	} else {
		var err error
		if rows, err = s.app.Store.R().ListAnime(ctx); err != nil {
			return nil, err
		}
	}
	// held is what the library has of one anime: how many distinct regular
	// episodes, and the highest of their numbers.
	type held struct{ n, highest int }
	const usable = ` FROM asset_episodes ae JOIN episodes e ON e.id = ae.episode_id
		JOIN identifications i ON i.id = ae.identification_id JOIN media_assets a ON a.id = ae.asset_id
		WHERE e.kind = 'R' AND i.current = 1 AND i.status IN ('auto', 'confirmed') AND a.state <> 'retired'`
	have := map[int64]held{}
	hr, err := rd.QueryContext(ctx, `SELECT e.anime_id, COUNT(DISTINCT e.number), MAX(e.number)`+usable+scope+` GROUP BY e.anime_id`, args...)
	if err != nil {
		return nil, err
	}
	defer hr.Close()
	for hr.Next() {
		var id int64
		var h held
		if err := hr.Scan(&id, &h.n, &h.highest); err != nil {
			return nil, err
		}
		have[id] = h
	}
	if err := hr.Err(); err != nil {
		return nil, err
	}
	review, err := s.reviewByAID(ctx)
	if err != nil {
		return nil, err
	}
	data, _, _ := s.app.Data(ctx)
	out := make([]animeAgg, 0, len(rows))
	for _, r := range rows {
		a := animeAgg{row: r, have: have[r.ID].n}
		if r.AnidbAid.Valid {
			a.review = review[r.AnidbAid.Int64]
			if data != nil {
				if rec, ok := data.Index.Anime(int(r.AnidbAid.Int64)); ok {
					a.expected = rec.Last[domain.KindRegular]
				}
			}
		}
		// What is missing is counted among the expected numbers only. An
		// episode numbered above the known count (a count the datasets
		// have not caught up with, or a wrong claim) fills no gap below
		// it. That is rare, so only then are the anime's numbers counted
		// again, within the count.
		within := a.have
		if a.expected > 0 && have[r.ID].highest > a.expected {
			if err := rd.QueryRowContext(ctx, `SELECT COUNT(DISTINCT e.number)`+usable+` AND e.anime_id = ? AND e.number <= ?`, r.ID, a.expected).Scan(&within); err != nil {
				return nil, err
			}
		}
		if a.expected > within {
			a.missing = a.expected - within
		}
		out = append(out, a)
	}
	return out, nil
}

// reviewByAID counts, per AniDB anime, the identifications in review whose
// evidence names that anime in one of its readings.
func (s *Server) reviewByAID(ctx context.Context) (map[int64]int, error) {
	rows, err := s.app.Store.ReadDB().QueryContext(ctx, `SELECT DISTINCT i.id, CAST(json_extract(r.value, '$.aid') AS INTEGER)
		FROM identifications i JOIN identification_evidence ev ON ev.identification_id = i.id,
		     json_each(ev.candidates) c, json_each(c.value, '$.refs') r
		WHERE i.current = 1 AND i.status = 'review'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id, aid int64
		if err := rows.Scan(&id, &aid); err != nil {
			return nil, err
		}
		out[aid]++
	}
	return out, rows.Err()
}

func (s *Server) handleListAnime(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	hasReview, filterReview, err := queryBool(r, "has_review")
	if err != nil {
		return err
	}
	incomplete, filterIncomplete, err := queryBool(r, "incomplete")
	if err != nil {
		return err
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 200 {
		return errField("q", "at most 200 characters")
	}
	lf, err := readLibraryFilter(r)
	if err != nil {
		return err
	}
	sortKey := r.URL.Query().Get("sort")
	if sortKey == "" {
		sortKey = "title"
	}
	desc := strings.HasPrefix(sortKey, "-")
	sortKey = strings.TrimPrefix(sortKey, "-")
	less := map[string]func(a, b animeAgg) bool{
		"title":   func(a, b animeAgg) bool { return strings.ToLower(a.row.MainTitle) < strings.ToLower(b.row.MainTitle) },
		"aid":     func(a, b animeAgg) bool { return a.row.AnidbAid.Int64 < b.row.AnidbAid.Int64 },
		"year":    func(a, b animeAgg) bool { return a.row.Year.Int64 < b.row.Year.Int64 },
		"missing": func(a, b animeAgg) bool { return a.missing < b.missing },
		"review":  func(a, b animeAgg) bool { return a.review < b.review },
		"added":   func(a, b animeAgg) bool { return a.row.ID < b.row.ID },
	}[sortKey]
	if less == nil {
		return errField("sort", "one of title, aid, year, missing, review, added; prefix - for descending")
	}
	ctx := r.Context()
	all, err := s.animeAggs(ctx)
	if err != nil {
		return err
	}
	extras, err := s.loadLibraryExtras(ctx)
	if err != nil {
		return err
	}
	matched := map[int64]bool{}
	if q != "" {
		rows, err := s.app.Store.ReadDB().QueryContext(ctx, `SELECT id FROM anime WHERE main_title LIKE ?1 ESCAPE '\'
			UNION SELECT anime_id FROM anime_titles WHERE value LIKE ?1 ESCAPE '\'`, "%"+likeEscape(q)+"%")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			matched[id] = true
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	// Every type the library holds, for a filter to offer.
	typeSet := map[string]bool{}
	for _, a := range all {
		if a.row.Type != "" {
			typeSet[a.row.Type] = true
		}
	}
	types := make([]string, 0, len(typeSet))
	for t := range typeSet {
		types = append(types, t)
	}
	sort.Strings(types)
	kept := all[:0]
	for _, a := range all {
		if q != "" && !matched[a.row.ID] {
			continue
		}
		if filterReview && (a.review > 0) != hasReview {
			continue
		}
		if filterIncomplete && (a.missing > 0) != incomplete {
			continue
		}
		if lf.active() && !lf.keeps(extras, a) {
			continue
		}
		kept = append(kept, a)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if desc {
			return less(kept[j], kept[i])
		}
		return less(kept[i], kept[j])
	})
	meta, franchises, err := s.animeMetaIndex(ctx)
	if err != nil {
		return err
	}
	owned, err := s.app.OwnershipIndex(ctx)
	if err != nil {
		return err
	}
	items := []M{}
	for _, a := range slicePage(kept, p) {
		item := a.dto()
		addAnimeMeta(item, a.row.AnidbAid.Int64, a.row.AnidbAid.Valid, meta, franchises)
		item["owned_elsewhere"] = ownedDTO(owned.Of(int(a.row.AnidbAid.Int64)))
		extras.add(item, a)
		items = append(items, item)
	}
	out := p.envelope(items, len(kept))
	out["types"] = types
	return writeJSON(w, http.StatusOK, out)
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (s *Server) animeByID(ctx context.Context, id int64) (animeAgg, error) {
	one, err := s.animeAggsOf(ctx, id)
	if err != nil {
		return animeAgg{}, err
	}
	if len(one) != 1 {
		return animeAgg{}, errNotFound("anime")
	}
	return one[0], nil
}

// episodeList builds the per-episode availability of an anime: every
// episode row, plus an empty entry for each regular episode up to the
// highest known number that the library does not hold.
func (s *Server) episodeList(ctx context.Context, a animeAgg) ([]M, *animeQuality, error) {
	eps, q, err := s.episodeRows(ctx, a)
	if err != nil {
		return nil, nil, err
	}
	for _, ep := range eps {
		n, _ := ep["number"].(int64)
		if v, ok := ep["number"].(int); ok {
			n = int64(v)
		}
		kind, _ := ep["kind"].(string)
		ep["upgrade_wanted"] = q.upgradeWanted(kind, n)
	}
	return eps, q, nil
}

func (s *Server) episodeRows(ctx context.Context, a animeAgg) ([]M, *animeQuality, error) {
	rd := s.app.Store.ReadDB()
	roots, err := s.app.Store.R().ListStorageRoots(ctx)
	if err != nil {
		return nil, nil, err
	}
	aq, err := s.animeQuality(ctx, a)
	if err != nil {
		return nil, nil, err
	}
	rootByID := map[int64]db.StorageRoot{}
	for _, r := range roots {
		rootByID[r.ID] = r
	}
	// Published links of this anime, by target.
	type pubLink struct {
		pres int64
		rel  string
	}
	published := map[string][]pubLink{}
	{
		// Link keys start with the anime's identity: its AniDB ID, or its
		// row ID while it is provisional.
		prefix := domain.EpisodeKeyPrefix(int(a.row.AnidbAid.Int64), a.row.ID)
		// A range over the key, which the index (presentation_id, key)
		// serves once per presentation; substr(key, …) = prefix read every
		// published link of the library. The prefix ends in ':', so the
		// keys that start with it lie below the same text ending in ';'.
		pr, err := rd.QueryContext(ctx, `SELECT l.presentation_id, l.rel_path, l.target FROM presentations p JOIN published_links l
			ON l.presentation_id = p.id AND l.key >= ?1 AND l.key < ?2 ORDER BY l.presentation_id, l.rel_path`,
			prefix, prefix[:len(prefix)-1]+";")
		if err != nil {
			return nil, nil, err
		}
		defer pr.Close()
		for pr.Next() {
			var l pubLink
			var target string
			if err := pr.Scan(&l.pres, &l.rel, &target); err != nil {
				return nil, nil, err
			}
			published[target] = append(published[target], l)
		}
		if err := pr.Err(); err != nil {
			return nil, nil, err
		}
	}
	rows, err := rd.QueryContext(ctx, `SELECT e.id, e.kind, e.number, e.anidb_eid, e.title,
		ae.asset_id, ae.percent_start, ae.percent_end, a.storage_root_id, a.rel_path, a.size, a.state, a.resolution, a.release_version,
		i.id, i.status, i.tier, i.confidence, i.manual
		FROM episodes e
		LEFT JOIN asset_episodes ae ON ae.episode_id = e.id
		LEFT JOIN media_assets a ON a.id = ae.asset_id
		LEFT JOIN identifications i ON i.id = ae.identification_id
		WHERE e.anime_id = ?
		ORDER BY CASE e.kind WHEN 'R' THEN 0 WHEN 'S' THEN 1 ELSE 2 END, e.kind, e.number, a.id`, a.row.ID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []M
	index := map[[2]any]int{}
	for rows.Next() {
		var (
			epID, number                       int64
			kind                               string
			eid, assetID, ps, pe, rootID, size sql.NullInt64
			res, ver, identID, manual          sql.NullInt64
			title, rel, state, status, tier    sql.NullString
			conf                               sql.NullFloat64
		)
		if err := rows.Scan(&epID, &kind, &number, &eid, &title, &assetID, &ps, &pe, &rootID, &rel, &size, &state, &res, &ver,
			&identID, &status, &tier, &conf, &manual); err != nil {
			return nil, nil, err
		}
		key := [2]any{kind, number}
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, M{"episode_id": epID, "kind": kind, "number": number, "label": domain.EpisodeRef{Kind: domain.EpKind(kind), Number: int(number)}.Label(),
				"anidb_eid": nullInt(eid), "title": nullStr(title), "available": false, "assets": []M{}, "published": []M{}, "alternates": []int64{}})
		}
		if !assetID.Valid {
			continue
		}
		root := rootByID[rootID.Int64]
		target := importer.MediaPath(root, rel.String)
		usable := state.String != "retired" && (status.String == "auto" || status.String == "confirmed")
		asset := M{"asset_id": assetID.Int64, "storage_root_id": rootID.Int64, "storage_root": root.Name, "rel_path": rel.String, "size": size.Int64,
			"state": state.String, "resolution": res.Int64, "release_version": ver.Int64, "percent_start": ps.Int64, "percent_end": pe.Int64,
			"identification_id": identID.Int64, "status": status.String, "tier": tier.String, "tier_label": tierLabel(tier.String), "confidence": conf.Float64, "manual": manual.Int64 != 0,
			"published": len(published[target]) > 0}
		aq.addAssetQuality(asset, assetID.Int64)
		ep := out[i]
		ep["assets"] = append(ep["assets"].([]M), asset)
		if usable && state.String == "available" {
			ep["available"] = true
		}
		if links := published[target]; len(links) > 0 {
			for _, l := range links {
				ep["published"] = append(ep["published"].([]M), M{"presentation_id": l.pres, "rel_path": l.rel, "target": target, "asset_id": assetID.Int64})
			}
		} else if usable {
			ep["alternates"] = append(ep["alternates"].([]int64), assetID.Int64)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// An alternate exists only next to a published asset.
	for _, ep := range out {
		if len(ep["published"].([]M)) == 0 {
			ep["alternates"] = []int64{}
		}
	}
	var epMeta map[[2]any]episodeMeta
	var titleOrder []string
	if a.row.AnidbAid.Valid {
		if epMeta, titleOrder, err = s.episodeMetaIndex(ctx, a.row.AnidbAid.Int64); err != nil {
			return nil, nil, err
		}
	}
	for n := 1; n <= a.expected && n <= 5000; n++ {
		if _, ok := index[[2]any{"R", int64(n)}]; !ok {
			out = append(out, M{"episode_id": nil, "kind": "R", "number": n, "label": fmt.Sprint(n), "anidb_eid": nil, "title": nil,
				"available": false, "assets": []M{}, "published": []M{}, "alternates": []int64{}})
		}
	}
	stills := map[library.EpisodeKey]bool{}
	if a.row.AnidbAid.Valid {
		stills = s.app.StillsOf(ctx, int(a.row.AnidbAid.Int64))
	}
	for _, ep := range out {
		n, _ := ep["number"].(int64)
		if v, ok := ep["number"].(int); ok {
			n = int64(v)
		}
		m, ok := epMeta[[2]any{ep["kind"], n}]
		addEpisodeMeta(ep, m, ok, titleOrder)
		// The still is served from the image cache; null until Kura has
		// downloaded it.
		ep["still_url"] = nil
		if id, isRow := ep["episode_id"].(int64); isRow {
			if kind, _ := ep["kind"].(string); stills[library.EpisodeKey{Kind: domain.EpKind(kind), Number: int(n)}] {
				ep["still_url"] = Prefix + "/episodes/" + strconv.FormatInt(id, 10) + "/still"
			}
		}
	}
	rank := map[string]int{"R": 0, "S": 1, "C": 2, "T": 3, "P": 4, "O": 5}
	num := func(m M) int64 {
		switch v := m["number"].(type) {
		case int64:
			return v
		case int:
			return int64(v)
		}
		return 0
	}
	sort.SliceStable(out, func(i, j int) bool {
		ki, kj := rank[out[i]["kind"].(string)], rank[out[j]["kind"].(string)]
		if ki != kj {
			return ki < kj
		}
		return num(out[i]) < num(out[j])
	})
	if out == nil {
		out = []M{}
	}
	return out, aq, nil
}

func (s *Server) handleGetAnime(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	return s.writeAnime(w, r, id)
}

// handleGetAnimeByAID is GET /anime/by-aid/{aid}: the same answer as
// GET /anime/{id}, addressed by the AniDB ID that monitors, searches and
// acquisitions carry. An anime Kura holds no row for is 404, with what the
// datasets and the reference libraries know about it in the details.
func (s *Server) handleGetAnimeByAID(w http.ResponseWriter, r *http.Request) error {
	aid, err := pathID(r, "aid")
	if err != nil {
		return err
	}
	ctx := r.Context()
	row, err := s.app.Store.Q().GetAnimeByAID(ctx, sql.NullInt64{Int64: aid, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		details := M{"aid": aid, "in_library": false, "known_to_datasets": false, "title": nil, "owned_elsewhere": nil}
		if data, _, derr := s.app.Data(ctx); derr == nil {
			if rec, ok := data.Index.Anime(int(aid)); ok {
				details["known_to_datasets"], details["type"] = true, rec.Type
				if len(rec.Titles) > 0 {
					details["title"] = rec.Titles[0].Value
				}
			}
		}
		if owned, oerr := s.app.OwnedElsewhere(ctx, int(aid)); oerr == nil {
			details["owned_elsewhere"] = ownedDTO(owned)
		}
		return &Error{Status: http.StatusNotFound, Code: "not_found", Message: "the library holds no anime with this AniDB ID", Details: details}
	}
	if err != nil {
		return err
	}
	return s.writeAnime(w, r, row.ID)
}

// writeAnime writes the detail of one anime row.
func (s *Server) writeAnime(w http.ResponseWriter, r *http.Request, id int64) error {
	ctx := r.Context()
	a, err := s.animeByID(ctx, id)
	if err != nil {
		return err
	}
	rd := s.app.Store.ReadDB()
	out := a.dto()
	meta, franchises, err := s.animeMetaIndex(ctx)
	if err != nil {
		return err
	}
	addAnimeMeta(out, a.row.AnidbAid.Int64, a.row.AnidbAid.Valid, meta, franchises)
	owned, err := s.app.OwnedElsewhere(ctx, int(a.row.AnidbAid.Int64))
	if err != nil {
		return err
	}
	out["owned_elsewhere"] = ownedDTO(owned)
	titles := []M{}
	tr, err := rd.QueryContext(ctx, `SELECT lang, type, value FROM anime_titles WHERE anime_id = ? ORDER BY id`, id)
	if err != nil {
		return err
	}
	defer tr.Close()
	for tr.Next() {
		var lang, typ, value string
		if err := tr.Scan(&lang, &typ, &value); err != nil {
			return err
		}
		titles = append(titles, M{"lang": lang, "type": typ, "value": value})
	}
	if err := tr.Err(); err != nil {
		return err
	}
	links := []M{}
	lr, err := rd.QueryContext(ctx, `SELECT provider, obj_kind, external_id, source FROM anime_links WHERE anime_id = ? ORDER BY provider, obj_kind, external_id`, id)
	if err != nil {
		return err
	}
	defer lr.Close()
	for lr.Next() {
		var provider, kind, ext, source string
		if err := lr.Scan(&provider, &kind, &ext, &source); err != nil {
			return err
		}
		links = append(links, M{"provider": provider, "obj_kind": kind, "external_id": ext, "source": source})
	}
	if err := lr.Err(); err != nil {
		return err
	}
	eps, aq, err := s.episodeList(ctx, a)
	if err != nil {
		return err
	}
	out["titles"], out["links"], out["episodes"], out["quality"] = titles, links, eps, nil
	if aq != nil {
		out["quality"] = aq.info
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAnimeEpisodes(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	available, filter, err := queryBool(r, "available")
	if err != nil {
		return err
	}
	a, err := s.animeByID(r.Context(), id)
	if err != nil {
		return err
	}
	eps, _, err := s.episodeList(r.Context(), a)
	if err != nil {
		return err
	}
	if filter {
		kept := eps[:0]
		for _, e := range eps {
			if e["available"].(bool) == available {
				kept = append(kept, e)
			}
		}
		eps = kept
	}
	return writeJSON(w, http.StatusOK, p.envelope(slicePage(eps, p), len(eps)))
}

var assetStates = map[string]bool{"available": true, "missing": true, "mount_unavailable": true, "retired": true}
var identStatuses = map[string]bool{"auto": true, "review": true, "confirmed": true, "rejected": true, "ignored": true}

// assetCount is the count behind the total of the asset list, up to its
// conditions. Every asset has its storage root and at most one current
// identification, and every identification has its asset, so no join of the
// list changes how many rows there are: the count reads only the tables its
// filters are about.
func assetCount(byStatus, byAsset bool) string {
	switch {
	case byStatus && byAsset:
		return `SELECT COUNT(*) FROM media_assets a JOIN identifications i ON i.asset_id = a.id AND i.current = 1 WHERE `
	case byStatus:
		return `SELECT COUNT(*) FROM identifications i WHERE i.current = 1 AND `
	}
	return `SELECT COUNT(*) FROM media_assets a WHERE `
}

func (s *Server) handleListAssets(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	where, args := []string{"1=1"}, []any{}
	if v := q.Get("state"); v != "" {
		if !assetStates[v] {
			return errField("state", "one of available, missing, mount_unavailable, retired")
		}
		where, args = append(where, "a.state = ?"), append(args, v)
	}
	if v := q.Get("status"); v != "" {
		if !identStatuses[v] {
			return errField("status", "one of auto, review, confirmed, rejected, ignored")
		}
		where, args = append(where, "i.status = ?"), append(args, v)
	}
	if n, ok, err := queryInt(r, "root_id", 1, 1<<31-1); err != nil {
		return err
	} else if ok {
		where, args = append(where, "a.storage_root_id = ?"), append(args, n)
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		if len(v) > 200 {
			return errField("q", "at most 200 characters")
		}
		where, args = append(where, `a.rel_path LIKE ? ESCAPE '\'`), append(args, "%"+likeEscape(v)+"%")
	}
	sortKey := q.Get("sort")
	if sortKey == "" {
		sortKey = "id"
	}
	dir := "ASC"
	if strings.HasPrefix(sortKey, "-") {
		dir, sortKey = "DESC", sortKey[1:]
	}
	col := map[string]string{"id": "a.id", "path": "a.rel_path", "size": "a.size", "last_seen": "a.last_seen_at", "first_seen": "a.first_seen_at"}[sortKey]
	if col == "" {
		return errField("sort", "one of id, path, size, last_seen, first_seen; prefix - for descending")
	}
	const from = ` FROM media_assets a JOIN storage_roots r ON r.id = a.storage_root_id
		LEFT JOIN identifications i ON i.asset_id = a.id AND i.current = 1 WHERE `
	cond := strings.Join(where, " AND ")
	rd, ctx := s.app.Store.ReadDB(), r.Context()
	var total int
	byStatus := q.Get("status") != ""
	// Besides "1=1" and the status, every condition is on the asset.
	byAsset := len(where) > 2 || !byStatus
	if err := rd.QueryRowContext(ctx, assetCount(byStatus, byAsset)+cond, args...).Scan(&total); err != nil {
		return err
	}
	rows, err := rd.QueryContext(ctx, `SELECT a.id, a.storage_root_id, r.name, a.rel_path, a.size, a.state, a.first_seen_at, a.last_seen_at, a.missing_since,
		a.resolution, a.release_version, a.unreferenced, i.id, i.status, i.tier, i.confidence, i.reason, i.manual`+from+cond+
		` ORDER BY `+col+` `+dir+`, a.id LIMIT ? OFFSET ?`, append(args, p.Limit, p.Offset)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []M{}
	for rows.Next() {
		var (
			id, rootID, size, res, ver  int64
			unref                       bool
			root, rel, state, first, ls string
			missing, status, tier, why  sql.NullString
			identID, manual             sql.NullInt64
			conf                        sql.NullFloat64
		)
		if err := rows.Scan(&id, &rootID, &root, &rel, &size, &state, &first, &ls, &missing, &res, &ver, &unref, &identID, &status, &tier, &conf, &why, &manual); err != nil {
			return err
		}
		item := M{"id": id, "storage_root_id": rootID, "storage_root": root, "rel_path": rel, "size": size, "state": state, "first_seen_at": first,
			"last_seen_at": ls, "missing_since": nullStr(missing), "resolution": res, "release_version": ver, "unreferenced": unref, "identification": nil}
		if identID.Valid {
			item["identification"] = M{"id": identID.Int64, "status": status.String, "tier": tier.String, "tier_label": tierLabel(tier.String), "confidence": conf.Float64,
				"reason": why.String, "manual": manual.Int64 != 0}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, p.envelope(items, total))
}

// parsedDTO renders a parse result with its tokens.
func parsedDTO(name string) M {
	res := parse.ParsePath(name)
	return M{"name": name, "parsed": res}
}

func (s *Server) handleGetAsset(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	ctx, q := r.Context(), s.app.Store.R()
	a, err := q.GetAsset(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound("asset")
	}
	if err != nil {
		return err
	}
	root, err := q.GetStorageRoot(ctx, a.StorageRootID)
	if err != nil {
		return err
	}
	srcs, err := q.ListAssetSourcesFull(ctx, id)
	if err != nil {
		return err
	}
	sources := []M{}
	for _, src := range srcs {
		sroot, _ := q.GetStorageRoot(ctx, src.StorageRootID)
		sources = append(sources, M{"id": src.ID, "storage_root_id": src.StorageRootID, "storage_root": sroot.Name, "link_path": src.LinkPath,
			"link_target": src.LinkTarget, "present": src.Present != 0, "first_seen_at": src.FirstSeenAt, "last_seen_at": src.LastSeenAt,
			"parsed": parse.ParsePath(src.LinkPath)})
	}
	out := M{"id": a.ID, "storage_root_id": a.StorageRootID, "storage_root": root.Name, "storage_root_kind": root.Kind, "rel_path": a.RelPath,
		"path": path.Join(root.Path, a.RelPath), "media_path": importer.MediaPath(root, a.RelPath), "size": a.Size, "mtime": nullStr(a.Mtime), "state": a.State,
		"first_seen_at": a.FirstSeenAt, "last_seen_at": a.LastSeenAt, "missing_since": nullStr(a.MissingSince), "resolution": a.Resolution,
		"release_version": a.ReleaseVersion, "unreferenced": a.Unreferenced != 0, "release_folder": importer.ReleaseFolder(root, a.RelPath), "sources": sources,
		"release": parsedDTO(importer.ReleaseName(root, a.RelPath)), "identification": nil,
		// Kura reads names and sizes only. This is stated here so that no
		// client presents the asset as inspected.
		"content_read": false}
	// Findings about this asset's library links, open ones first.
	findings, _, err := s.sourceFindings(ctx, "f.asset_id = ?", []any{id}, page{})
	if err != nil {
		return err
	}
	out["source_findings"] = findings
	cur, err := q.GetCurrentIdentification(ctx, id)
	if err == nil {
		detail, err := s.identificationDetail(ctx, cur)
		if err != nil {
			return err
		}
		out["identification"] = detail
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return writeJSON(w, http.StatusOK, out)
}

func healthDTO(pr fsmeta.ProbeResult) M {
	return M{"health": string(pr.Health), "healthy": pr.Health.OK(), "reason": pr.Reason}
}

// handleDashboard gathers the totals shown on the first page.
func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) error {
	ctx, q, rd := r.Context(), s.app.Store.R(), s.app.Store.ReadDB()
	out := M{}
	animeCount, err := q.CountAnime(ctx)
	if err != nil {
		return err
	}
	episodes, err := q.CountEpisodes(ctx)
	if err != nil {
		return err
	}
	out["anime"], out["episodes"] = animeCount, episodes
	states, err := q.CountAssetsByState(ctx)
	if err != nil {
		return err
	}
	byState := M{}
	for st := range assetStates {
		byState[st] = int64(0)
	}
	var assetTotal int64
	for _, st := range states {
		byState[st.State] = st.N
		assetTotal += st.N
	}
	out["assets"] = M{"total": assetTotal, "by_state": byState}
	idents, err := q.CountIdentificationsByStatusTier(ctx)
	if err != nil {
		return err
	}
	identItems := []M{}
	var reviewCount int64
	for _, i := range idents {
		identItems = append(identItems, M{"status": i.Status, "tier": i.Tier, "count": i.N})
		if i.Status == "review" {
			reviewCount += i.N
		}
	}
	reasons, err := q.CountReviewReasons(ctx)
	if err != nil {
		return err
	}
	reasonItems := []M{}
	for _, re := range reasons {
		reasonItems = append(reasonItems, M{"reason": re.Reason, "count": re.N})
	}
	out["identifications"] = identItems
	out["review"] = M{"count": reviewCount, "by_reason": reasonItems}
	// Library links that point at the wrong file, while the file's own
	// identity is settled.
	if out["source_findings"], err = s.openFindingCounts(ctx); err != nil {
		return err
	}

	aggs, err := s.animeAggs(ctx)
	if err != nil {
		return err
	}
	known, incomplete, missing := 0, 0, 0
	for _, a := range aggs {
		if a.expected > 0 {
			known++
			if a.missing > 0 {
				incomplete++
				missing += a.missing
			}
		}
	}
	// Counted only where the datasets give the highest episode number.
	out["missing_episodes"] = M{"anime_with_known_count": known, "incomplete_anime": incomplete, "missing_episodes": missing,
		"datasets_loaded": s.app.DataStatus().Loaded}

	roots, err := q.ListStorageRoots(ctx)
	if err != nil {
		return err
	}
	rootItems := []M{}
	rootNames := map[string]int64{}
	for _, root := range roots {
		item := rootDTO(root)
		for k, v := range healthDTO(s.app.ProbeRoot(ctx, root)) {
			item[k] = v
		}
		rootItems = append(rootItems, item)
		rootNames[root.Name] = root.ID
	}
	out["storage_roots"] = rootItems

	var failed int64
	if err := rd.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE state = 'failed'`).Scan(&failed); err != nil {
		return err
	}
	recentFailed, _, err := s.listJobs(ctx, "state = 'failed'", nil, page{Limit: 5})
	if err != nil {
		return err
	}
	jobCounts, err := q.CountJobsByState(ctx)
	if err != nil {
		return err
	}
	jc := []M{}
	for _, j := range jobCounts {
		jc = append(jc, M{"kind": j.Kind, "state": j.State, "count": j.N})
	}
	out["jobs"] = M{"failed": failed, "recent_failed": recentFailed, "by_kind_state": jc}

	evRows, err := rd.QueryContext(ctx, `SELECT id, ts, kind, payload FROM events ORDER BY id DESC LIMIT 10`)
	if err != nil {
		return err
	}
	defer evRows.Close()
	events := []M{}
	for evRows.Next() {
		var e db.Event
		if err := evRows.Scan(&e.ID, &e.Ts, &e.Kind, &e.Payload); err != nil {
			return err
		}
		events = append(events, eventDTO(e))
	}
	if err := evRows.Err(); err != nil {
		return err
	}
	out["recent_events"] = events

	ioRows, err := q.SumIOCounters(ctx)
	if err != nil {
		return err
	}
	live := s.app.LiveIO()
	ioItems := []M{}
	var metaCalls, opens, bytesRead uint64
	for _, c := range ioRows {
		l := live[rootNames[c.RootName]]
		item := M{"root": c.RootName, "snapshots": c.Snapshots,
			"readdir_calls": uint64(c.ReaddirCalls) + l.ReadDir.Calls, "lstat_calls": uint64(c.LstatCalls) + l.Lstat.Calls,
			"stat_calls": uint64(c.StatCalls) + l.Stat.Calls, "readlink_calls": uint64(c.ReadlinkCalls) + l.Readlink.Calls,
			"errors":        uint64(c.Errors) + l.ReadDir.Errors + l.Lstat.Errors + l.Stat.Errors + l.Readlink.Errors,
			"timeouts":      uint64(c.Timeouts) + l.ReadDir.Timeouts + l.Lstat.Timeouts + l.Stat.Timeouts + l.Readlink.Timeouts,
			"content_opens": uint64(c.ContentOpens) + l.ContentOpens, "content_bytes_read": uint64(c.ContentBytesRead) + l.ContentBytesRead}
		metaCalls += uint64(c.ReaddirCalls+c.LstatCalls+c.StatCalls+c.ReadlinkCalls) + l.MetadataCalls()
		opens += uint64(c.ContentOpens) + l.ContentOpens
		bytesRead += uint64(c.ContentBytesRead) + l.ContentBytesRead
		ioItems = append(ioItems, item)
	}
	out["io"] = M{"roots": ioItems, "metadata_calls": metaCalls, "content_opens": opens, "content_bytes_read": bytesRead}
	out["datasets"] = s.app.DataStatus()
	// Acquisitions: what is on its way, what gave up, how often the debrid
	// cache missed in the last 24 hours, and upgrades under way (an
	// acquisition that waits to be replaced by a better release).
	acq := M{"in_flight": 0, "failed": 0, "not_cached_24h": 0}
	var inFlight, failedAcq, pendingUpgrades, notCached int
	ar, err := rd.QueryContext(ctx, `SELECT state, COUNT(*) FROM acquisitions GROUP BY state`)
	if err != nil {
		return err
	}
	for ar.Next() {
		var st string
		var n int
		if err := ar.Scan(&st, &n); err != nil {
			ar.Close()
			return err
		}
		switch {
		case acquire.InFlight(st):
			inFlight += n
		case st == acquire.StFailed:
			failedAcq += n
		case st == acquire.StReplacementPending:
			pendingUpgrades += n
		}
	}
	if err := ar.Close(); err != nil {
		return err
	}
	since := store.FormatTime(s.app.Store.Clock().Add(-24 * time.Hour))
	if err := rd.QueryRowContext(ctx, `SELECT COUNT(*) FROM acquisition_history WHERE to_state = ? AND ts >= ?`, acquire.StNotCached, since).Scan(&notCached); err != nil {
		return err
	}
	acq["in_flight"], acq["failed"], acq["not_cached_24h"] = inFlight, failedAcq, notCached
	out["acquisitions"], out["pending_upgrades"] = acq, pendingUpgrades
	// "locked" when the key file does not fit the database: stored
	// secrets cannot be read until it is back or they are reset.
	out["secrets"] = s.app.SecretsStatus().State
	// Library anime that a reference library already holds.
	if out["ownership_conflicts"], err = q.CountOwnershipConflicts(ctx); err != nil {
		return err
	}
	// What automatic downloads need: the interface prompts for setup while
	// any of the first three is 0. Disabled rows do not count.
	var indexers, backends, monitors, profiles int64
	if err := rd.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM indexers WHERE enabled = 1), (SELECT COUNT(*) FROM backends WHERE enabled = 1),
		(SELECT COUNT(*) FROM monitors WHERE enabled = 1), (SELECT COUNT(*) FROM quality_profiles)`).Scan(&indexers, &backends, &monitors, &profiles); err != nil {
		return err
	}
	out["setup"] = M{"indexers": indexers, "backends": backends, "monitors": monitors, "quality_profiles": profiles}
	return writeJSON(w, http.StatusOK, out)
}
