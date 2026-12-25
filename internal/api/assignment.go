package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store/db"
)

// The assignment of an acquisition's files to episodes in one step, for a
// pack whose files name no episode (an obfuscated usenet pack above all;
// ADR 0028). The server only ever suggests a pairing; what is confirmed is
// what a person submits, file by file, as /identifications/{id}/confirm
// would record it.

// assignFile is one video file of an acquisition, as the assignment sees
// it.
type assignFile struct {
	asset   db.MediaAsset
	name    string
	nzb     *acquire.NZBFile
	nzbPos  int // 1-based position in the stored NZB list, 0 when not in it
	match   string
	ident   *db.Identification
	refs    []domain.EpisodeRef
	decided bool // a person confirmed, rejected or ignored it
	auto    bool // the identifier gave it episodes on its own
}

// encodedFits reports whether the size an NZB states for a file can be the
// size of a file of size bytes. An NZB's segment sizes are those of the
// encoded articles (yEnc: escapes, line breaks and part headers, about 2 to
// 3 per cent more than the file), so equality is the exception. The bound
// is 5 per cent and 64 KiB more than the file, never less.
func encodedFits(nzbSize, size int64) bool {
	return size > 0 && nzbSize >= size && nzbSize-size <= size/20+64<<10
}

// matchNZB pairs the files with the NZB's entries: same base name, and a
// size that is the file's exactly or as encoded. Each entry is used once;
// an exact size is preferred over an encoded one.
func matchNZB(files []*assignFile, list []acquire.NZBFile) {
	used := make([]bool, len(list))
	for _, pass := range []string{"exact", "encoded"} {
		for _, f := range files {
			if f.nzb != nil {
				continue
			}
			for i := range list {
				e := list[i]
				if used[i] || path.Base(e.Name) != f.name {
					continue
				}
				if (pass == "exact" && e.Size == f.asset.Size) || (pass == "encoded" && encodedFits(e.Size, f.asset.Size)) {
					used[i] = true
					f.nzb, f.nzbPos, f.match = &list[i], i+1, pass
					break
				}
			}
		}
	}
}

// suggestOrder sorts the files of a suggestion: those found in the NZB in
// the NZB's order, then the others by name.
func suggestOrder(files []*assignFile) {
	sort.SliceStable(files, func(i, j int) bool {
		a, b := files[i], files[j]
		switch {
		case a.nzb != nil && b.nzb != nil:
			return a.nzb.Index < b.nzb.Index
		case (a.nzb != nil) != (b.nzb != nil):
			return a.nzb != nil
		case a.name != b.name:
			return a.name < b.name
		}
		return a.asset.ID < b.asset.ID
	})
}

func refDTO(r domain.EpisodeRef) M {
	return M{"aid": r.AID, "kind": string(r.Kind), "number": r.Number, "label": r.Label()}
}

// refList is refsDTO that gives [] rather than null for no episodes.
func refList(refs []domain.EpisodeRef) []M {
	out := make([]M, 0, len(refs))
	for _, r := range refs {
		out = append(out, refDTO(r))
	}
	return out
}

// assignmentFiles loads the acquisition's video files that are not
// retired, with their current identification and episodes.
func (s *Server) assignmentFiles(ctx context.Context, a db.Acquisition) ([]*assignFile, error) {
	q := s.app.Store.R()
	assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
	if err != nil {
		return nil, err
	}
	var files []*assignFile
	for _, as := range assets {
		if as.State == "retired" || !importer.IsVideo(as.RelPath) {
			continue
		}
		f := &assignFile{asset: as, name: path.Base(as.RelPath)}
		switch cur, err := q.GetCurrentIdentification(ctx, as.ID); {
		case err == nil:
			f.ident = &cur
			manual := cur.Manual != 0
			f.decided = manual && cur.Status != identify.StatusReview
			f.auto = !manual && cur.Status == identify.StatusAuto
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
		eps, err := q.ListAssetEpisodesOf(ctx, as.ID)
		if err != nil {
			return nil, err
		}
		for _, e := range eps {
			f.refs = append(f.refs, domain.EpisodeRef{AID: int(e.AnidbAid.Int64), Kind: domain.EpKind(e.Kind), Number: int(e.Number)})
		}
		files = append(files, f)
	}
	var list []acquire.NZBFile
	if a.NzbFiles != "" {
		_ = json.Unmarshal([]byte(a.NzbFiles), &list)
	}
	matchNZB(files, list)
	return files, nil
}

// episodeTitles returns the stored titles of an anime's episodes.
func (s *Server) episodeTitles(ctx context.Context, aid int) (map[domain.EpisodeRef]string, error) {
	rows, err := s.app.Store.ReadDB().QueryContext(ctx, `SELECT e.kind, e.number, e.title FROM episodes e JOIN anime an ON an.id = e.anime_id
		WHERE an.anidb_aid = ? AND e.title <> ''`, aid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.EpisodeRef]string{}
	for rows.Next() {
		var kind, title string
		var number int
		if err := rows.Scan(&kind, &number, &title); err != nil {
			return nil, err
		}
		out[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(kind), Number: number}] = title
	}
	return out, rows.Err()
}

// handleGetAssignment lists an acquisition's video files, the episodes it
// was grabbed for, and a suggested pairing of the two. With
// include_identified, the files a person decided and the files the
// identifier placed are part of the suggestion too; otherwise they are
// listed but left out of it, and so are the episodes they hold.
func (s *Server) handleGetAssignment(w http.ResponseWriter, r *http.Request) error {
	a, err := s.acquisitionByID(r)
	if err != nil {
		return err
	}
	includeAll := false
	switch v := r.URL.Query().Get("include_identified"); v {
	case "", "false", "0":
	case "true", "1":
		includeAll = true
	default:
		return errField("include_identified", "true or false")
	}
	ctx := r.Context()
	files, err := s.assignmentFiles(ctx, a)
	if err != nil {
		return err
	}
	covered, err := s.app.Store.R().ListAcquisitionEpisodes(ctx, a.ID)
	if err != nil {
		return err
	}
	titles := map[int]map[domain.EpisodeRef]string{}
	titleOf := func(ref domain.EpisodeRef) any {
		if titles[ref.AID] == nil {
			t, err := s.episodeTitles(ctx, ref.AID)
			if err != nil {
				t = map[domain.EpisodeRef]string{}
			}
			titles[ref.AID] = t
		}
		if t := titles[ref.AID][ref]; t != "" {
			return t
		}
		return nil
	}
	heldBy := map[domain.EpisodeRef][]int64{}
	for _, f := range files {
		for _, ref := range f.refs {
			heldBy[ref] = append(heldBy[ref], f.asset.ID)
		}
	}
	// The suggestion's files and episodes.
	var pool []*assignFile
	held := map[domain.EpisodeRef]bool{}
	for _, f := range files {
		if includeAll || (!f.decided && !f.auto) {
			pool = append(pool, f)
			continue
		}
		for _, ref := range f.refs {
			held[ref] = true
		}
	}
	episodes := make([]M, 0, len(covered))
	coveredSet := map[domain.EpisodeRef]bool{}
	var regular []domain.EpisodeRef
	for _, e := range covered {
		ref := domain.EpisodeRef{AID: int(e.AnidbAid), Kind: domain.EpKind(e.Kind), Number: int(e.Number)}
		coveredSet[ref] = true
		holders := heldBy[ref]
		if holders == nil {
			holders = []int64{}
		}
		m := refDTO(ref)
		m["title"], m["held_by"] = titleOf(ref), holders
		episodes = append(episodes, m)
		if ref.Kind == domain.KindRegular && !held[ref] {
			regular = append(regular, ref)
		}
	}
	sort.SliceStable(regular, func(i, j int) bool {
		if regular[i].AID != regular[j].AID {
			return regular[i].AID < regular[j].AID
		}
		return regular[i].Number < regular[j].Number
	})
	// Other episodes of the anime, for a file the pack holds beyond what it
	// was grabbed for: the regular and special episodes the datasets know.
	others := []M{}
	if data, _, err := s.app.Data(ctx); err == nil && a.AnidbAid > 0 {
		if rec, ok := data.Index.Anime(int(a.AnidbAid)); ok {
			for _, kind := range []domain.EpKind{domain.KindRegular, domain.KindSpecial} {
				for n := 1; n <= rec.Last[kind] && len(others) < 500; n++ {
					ref := domain.EpisodeRef{AID: int(a.AnidbAid), Kind: kind, Number: n}
					if !coveredSet[ref] {
						m := refDTO(ref)
						m["title"] = titleOf(ref)
						others = append(others, m)
					}
				}
			}
		}
	}

	suggestOrder(pool)
	inPool := map[int64]bool{}
	for _, f := range pool {
		inPool[f.asset.ID] = true
	}
	sugg := M{"is_suggestion": true, "available": false, "reason": nil, "message": "", "order_basis": nil, "pairs": []M{}, "files": len(pool), "episodes": len(regular)}
	matched := 0
	for _, f := range pool {
		if f.nzb != nil {
			matched++
		}
	}
	switch {
	case len(pool) == 0:
		sugg["reason"], sugg["message"] = "no_open_files", "Every file already has its episodes. Include the identified files to change them."
	case len(regular) == 0:
		sugg["reason"], sugg["message"] = "no_open_episodes", "This download was grabbed for no regular episode that is still without a file. Choose the episodes by hand."
	case len(pool) != len(regular):
		sugg["reason"] = "counts_differ"
		sugg["message"] = fmt.Sprintf("%d files and %d episodes: they cannot be paired in order. Choose the episodes by hand.", len(pool), len(regular))
	default:
		pairs := make([]M, 0, len(pool))
		for i, f := range pool {
			pairs = append(pairs, M{"asset_id": f.asset.ID, "episodes": []M{refDTO(regular[i])}})
		}
		sugg["available"], sugg["pairs"] = true, pairs
		switch {
		case matched == len(pool):
			sugg["order_basis"] = "nzb"
			sugg["message"] = "The files in the order the NZB lists them, paired with the episodes in number order. Check it before you confirm: a pack is usually posted in episode order, but not always."
		case matched > 0:
			sugg["order_basis"] = "nzb_partial"
			sugg["message"] = "Some files were not found in the NZB's list; they come last, by name. Check every pair before you confirm."
		default:
			sugg["order_basis"] = "name"
			sugg["message"] = "No file was found in the NZB's list, so the order is by file name. For scrambled names that order means nothing: check every pair."
		}
	}

	items := make([]M, 0, len(files))
	byName := append([]*assignFile(nil), files...)
	suggestOrder(byName)
	for _, f := range byName {
		var ident any
		if f.ident != nil {
			ident = M{"id": f.ident.ID, "status": f.ident.Status, "tier": f.ident.Tier, "tier_label": tierLabel(f.ident.Tier), "manual": f.ident.Manual != 0,
				"reason": f.ident.Reason, "summary": f.ident.Summary}
		}
		var nzbIndex, nzbPos, match any
		if f.nzb != nil {
			nzbIndex, nzbPos, match = f.nzb.Index, f.nzbPos, f.match
		}
		items = append(items, M{"asset_id": f.asset.ID, "name": f.name, "rel_path": f.asset.RelPath, "size": f.asset.Size, "state": f.asset.State,
			"nzb_index": nzbIndex, "nzb_position": nzbPos, "nzb_match": match, "identification": ident, "episodes": refList(f.refs),
			"in_review": f.ident == nil || f.ident.Status == identify.StatusReview, "decided_by_person": f.decided, "auto_identified": f.auto,
			"in_suggestion": inPool[f.asset.ID]})
	}
	return writeJSON(w, http.StatusOK, M{"acquisition_id": a.ID, "aid": a.AnidbAid, "anime_title": s.animeTitle(ctx, int(a.AnidbAid)), "protocol": a.Protocol,
		"nzb_obfuscated": a.NzbObfuscated != 0, "nzb_listed": nzbCount(a.NzbFiles), "include_identified": includeAll,
		"files": items, "episodes": episodes, "other_episodes": others, "suggestion": sugg})
}

func nzbCount(raw string) int {
	var list []acquire.NZBFile
	if raw == "" || json.Unmarshal([]byte(raw), &list) != nil {
		return 0
	}
	return len(list)
}

type refInput struct {
	AID    int    `json:"aid"`
	Kind   string `json:"kind"`
	Number int    `json:"number"`
}

// handlePostAssignment confirms the episodes a person chose for several
// files of one acquisition, each as /identifications/{id}/confirm would,
// in one transaction, and publishes once when publish.auto is on. With
// dry_run it says what would change and writes nothing.
func (s *Server) handlePostAssignment(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Assignments []struct {
			AssetID  int64      `json:"asset_id"`
			Episodes []refInput `json:"episodes"`
		} `json:"assignments"`
		Note   string `json:"note"`
		DryRun bool   `json:"dry_run"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	a, err := s.acquisitionByID(r)
	if err != nil {
		return err
	}
	fields := map[string]string{}
	switch {
	case len(in.Assignments) == 0:
		fields["assignments"] = "at least one file is required"
	case len(in.Assignments) > 500:
		fields["assignments"] = "at most 500 files"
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
	files, err := s.assignmentFiles(ctx, a)
	if err != nil {
		return err
	}
	byID := map[int64]*assignFile{}
	for _, f := range files {
		byID[f.asset.ID] = f
	}
	seenAsset := map[int64]int{}
	givenTo := map[domain.EpisodeRef]int{}
	refs := make([][]domain.EpisodeRef, len(in.Assignments))
	for n, as := range in.Assignments {
		at := fmt.Sprintf("assignments[%d]", n)
		if prev, ok := seenAsset[as.AssetID]; ok {
			fields[at+".asset_id"] = fmt.Sprintf("the same file as assignments[%d]", prev)
		} else if byID[as.AssetID] == nil {
			fields[at+".asset_id"] = "not a video file of this acquisition"
		}
		seenAsset[as.AssetID] = n
		eps := make([]episodeInput, len(as.Episodes))
		for i, ep := range as.Episodes {
			eps[i] = episodeInput{AID: ep.AID, Kind: ep.Kind, Number: ep.Number}
		}
		refs[n] = episodeFields(eps, data, at+".episodes", fields)
		for i, ref := range refs[n] {
			if prev, ok := givenTo[ref]; ok && prev != n {
				fields[fmt.Sprintf("%s.episodes[%d]", at, i)] = fmt.Sprintf("%s is also given to assignments[%d]; one episode goes to one file", ref.Label(), prev)
			} else {
				givenTo[ref] = n
			}
		}
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	covered, err := s.app.Store.R().ListAcquisitionEpisodes(ctx, a.ID)
	if err != nil {
		return err
	}
	coveredSet := map[domain.EpisodeRef]bool{}
	for _, c := range covered {
		coveredSet[domain.EpisodeRef{AID: int(c.AnidbAid), Kind: domain.EpKind(c.Kind), Number: int(c.Number)}] = true
	}
	note := in.Note
	if note == "" {
		note = fmt.Sprintf("assigned with the files of acquisition %d", a.ID)
	}
	var todo []importer.Confirmation
	items := make([]M, 0, len(in.Assignments))
	unchanged := 0
	for n, as := range in.Assignments {
		f := byID[as.AssetID]
		want := refs[n]
		change := "confirm"
		var previous any
		if f.ident != nil {
			previous = M{"id": f.ident.ID, "status": f.ident.Status, "manual": f.ident.Manual != 0, "summary": f.ident.Summary, "episodes": refList(f.refs)}
			switch {
			case f.ident.Manual != 0 && f.ident.Status == identify.StatusConfirmed && sameRefs(f.refs, want):
				change = "unchanged"
			case f.decided:
				change = "replace_decision"
			}
		}
		warnings := []string{}
		for _, ref := range want {
			if !coveredSet[ref] {
				warnings = append(warnings, ref.Label()+" is not among the episodes this download was grabbed for")
			}
			for _, other := range files {
				if other.asset.ID == f.asset.ID {
					continue
				}
				if _, inRequest := seenAsset[other.asset.ID]; inRequest {
					continue
				}
				for _, held := range other.refs {
					if held == ref {
						warnings = append(warnings, fmt.Sprintf("%s is also held by %s, which this request leaves as it is", ref.Label(), other.name))
					}
				}
			}
		}
		if change == "unchanged" {
			unchanged++
		} else {
			todo = append(todo, importer.Confirmation{AssetID: f.asset.ID, Refs: want, Note: note})
		}
		items = append(items, M{"asset_id": f.asset.ID, "name": f.name, "episodes": refList(want), "label": identify.RefsLabel(want),
			"change": change, "previous": previous, "warnings": warnings})
	}
	confirmed := 0
	if !in.DryRun && len(todo) > 0 {
		if err := e.ConfirmMany(ctx, todo); err != nil {
			return err
		}
		confirmed = len(todo)
		// The links follow the decisions: one publish for all of them.
		s.assignPublishes.Add(1)
		s.autoPublish(ctx, "an assignment")
	}
	return writeJSON(w, http.StatusOK, M{"dry_run": in.DryRun, "acquisition_id": a.ID, "would_confirm": len(todo), "unchanged": unchanged,
		"confirmed": confirmed, "items": items})
}

func sameRefs(a, b []domain.EpisodeRef) bool {
	if len(a) != len(b) {
		return false
	}
	set := map[domain.EpisodeRef]bool{}
	for _, r := range a {
		set[r] = true
	}
	for _, r := range b {
		if !set[r] {
			return false
		}
	}
	return true
}
