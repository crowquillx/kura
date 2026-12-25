package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// sourcesOf finds every dataset that gives a segment's coordinates. Index
// results carry the winning segment only; the list of sources lives on the
// effective segment.
func sourcesOf(eff *mapping.Effective, seg domain.Segment) (sources []string, origin string) {
	for i := range eff.Segments {
		es := &eff.Segments[i]
		if es.AID == seg.AID && es.Kind == seg.Kind && es.Provider == seg.Provider && es.ExternalID == seg.ExternalID && es.Ordering == seg.Ordering &&
			es.SrcStart == seg.SrcStart && es.SrcEnd == seg.SrcEnd && es.Season == seg.Season && es.TgtStart == seg.TgtStart {
			return es.Sources, es.Origin
		}
	}
	if seg.Source != "" {
		return []string{seg.Source}, ""
	}
	return []string{}, ""
}

// handleMappingLookup resolves in either direction. With aid it maps an
// AniDB episode to a provider; with provider and external_id it maps a
// provider episode (season and number, or absolute) to AniDB.
func (s *Server) handleMappingLookup(w http.ResponseWriter, r *http.Request) error {
	_, data, err := s.engine(r.Context())
	if err != nil {
		return err
	}
	q := r.URL.Query()
	number, hasNumber, err := queryInt(r, "number", 0, 1_000_000)
	if err != nil {
		return err
	}
	if aid, ok, err := queryInt(r, "aid", 1, 1<<31-1); err != nil {
		return err
	} else if ok {
		kind := domain.EpKind(q.Get("kind"))
		if kind == "" {
			kind = domain.KindRegular
		}
		if !domain.ValidKind(kind) {
			return errField("kind", "one of R, S, C, T, P, O")
		}
		if !hasNumber || number < 1 {
			return errField("number", "required: the AniDB episode number")
		}
		rec, found := data.Index.Anime(aid)
		if !found {
			return errNotFound("AniDB anime in the loaded datasets")
		}
		ref := domain.EpisodeRef{AID: aid, Kind: kind, Number: number}
		providers := []string{q.Get("provider")}
		if providers[0] == "" {
			providers = []string{"tvdb", "tmdb", "anilist", "mal", "imdb"}
		}
		orderings := []string{q.Get("ordering")}
		if orderings[0] == "" {
			orderings = []string{"aired", "absolute", "entry"}
		}
		targets := []M{}
		for _, provider := range providers {
			for _, ordering := range orderings {
				for _, t := range data.Index.ToProvider(ref, provider, ordering) {
					src, origin := sourcesOf(data.Effective, t.Segment)
					eps := t.Episodes
					if eps == nil {
						eps = []domain.ProviderEpisode{}
					}
					targets = append(targets, M{"provider": provider, "ordering": ordering, "episodes": eps, "episode_ids": t.EpisodeIDs,
						"state": t.State, "confidence": t.Confidence, "segment": t.Segment, "sources": src, "origin": origin})
				}
			}
		}
		return writeJSON(w, http.StatusOK, M{"direction": "to_provider", "episode": ref, "label": ref.Label(), "anime": M{"aid": rec.AID, "type": rec.Type, "last": rec.Last},
			"links": data.Index.Links(aid), "targets": targets, "dataset_version": data.Version})
	}
	provider, ext := q.Get("provider"), q.Get("external_id")
	switch {
	case provider == "" && ext == "":
		return errInvalid(map[string]string{"aid": "give aid, kind and number, or provider, external_id and a number"})
	case provider == "":
		return errField("provider", "required with external_id")
	case ext == "":
		return errField("external_id", "required with provider, unless aid is given")
	}
	if len(provider) > 32 || len(ext) > 64 {
		return errField("external_id", "too long")
	}
	var matches []mapping.Match
	coord := M{"provider": provider, "external_id": ext}
	if abs, ok, err := queryInt(r, "absolute", 1, 1_000_000); err != nil {
		return err
	} else if ok {
		matches = data.Index.FromAbsolute(provider, ext, abs)
		coord["absolute"] = abs
	} else {
		season, hasSeason, err := queryInt(r, "season", 0, 10_000)
		if err != nil {
			return err
		}
		if !hasNumber {
			return errField("number", "required: the provider's episode number, or use absolute")
		}
		if !hasSeason {
			return errField("season", "required with number; use absolute for an absolute number")
		}
		matches = data.Index.FromProvider(provider, ext, season, number)
		coord["season"], coord["number"] = season, number
	}
	items := []M{}
	for _, m := range matches {
		src, origin := sourcesOf(data.Effective, m.Segment)
		items = append(items, M{"refs": m.Refs, "part_index": m.PartIndex, "part_count": m.PartCount, "state": m.State, "confidence": m.Confidence,
			"segment": m.Segment, "sources": src, "origin": origin})
	}
	return writeJSON(w, http.StatusOK, M{"direction": "from_provider", "coordinate": coord, "anime": data.Index.AnimeByExternal(provider, ext),
		"matches": items, "dataset_version": data.Version})
}

var episodeLabel = regexp.MustCompile(`^([SCTPOsctpo]?)([0-9]{1,7})$`)

// parseEpisodeLabel reads an AniDB episode label as file names carry it:
// "250" is regular episode 250, "S2" special 2.
func parseEpisodeLabel(label string) (domain.EpKind, int, bool) {
	m := episodeLabel.FindStringSubmatch(label)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n < 1 || n > 1_000_000 {
		return "", 0, false
	}
	kind := domain.EpKind(strings.ToUpper(m[1]))
	if kind == "" {
		kind = domain.KindRegular
	}
	return kind, n, true
}

func placementDTO(p mapping.Placement) M {
	out := M{"external_id": p.ExternalID, "season": p.Season, "number": p.Number, "episode_id": nil}
	if p.EpisodeID != "" {
		out["episode_id"] = p.EpisodeID
	}
	return out
}

// handleResolveEpisode gives one normalised answer per provider to "where
// is this AniDB episode, and does it stand alone there". All the judgement
// is in mapping.Index.ResolveEpisode; this is its JSON.
func (s *Server) handleResolveEpisode(w http.ResponseWriter, r *http.Request) error {
	_, data, err := s.engine(r.Context())
	if err != nil {
		return err
	}
	q := r.URL.Query()
	aid, ok, err := queryInt(r, "aid", 1, 1<<31-1)
	if err != nil {
		return err
	}
	if !ok {
		return errField("aid", "required: the AniDB anime ID")
	}
	kind, number, ok := parseEpisodeLabel(q.Get("label"))
	if !ok {
		return errField("label", "required: the AniDB episode label, such as 250 or S2")
	}
	providers := q["provider"]
	if len(providers) == 0 {
		providers = []string{"tmdb", "tvdb"}
	}
	seen := map[string]bool{}
	for _, p := range providers {
		if p != "tmdb" && p != "tvdb" {
			return errField("provider", "tmdb or tvdb; repeat the parameter for both")
		}
		if seen[p] {
			return errField("provider", "each provider once")
		}
		seen[p] = true
	}
	if _, found := data.Index.Anime(aid); !found {
		return errNotFound("AniDB anime in the loaded datasets")
	}
	ref := domain.EpisodeRef{AID: aid, Kind: kind, Number: number}
	results := make([]M, 0, len(providers))
	for _, p := range providers {
		res := data.Index.ResolveEpisode(ref, p)
		item := M{"provider": res.Provider, "state": res.State, "confidence": res.Confidence, "shape": res.Shape, "series": nil, "movie": nil, "sources": res.Sources}
		if res.Series != nil {
			item["series"] = placementDTO(*res.Series)
		}
		if res.MovieID != "" {
			item["movie"] = M{"external_id": res.MovieID}
		}
		if len(res.Episodes) > 0 {
			eps := make([]M, 0, len(res.Episodes))
			for _, e := range res.Episodes {
				eps = append(eps, placementDTO(e))
			}
			item["episodes"] = eps
		}
		if res.PartCount > 0 {
			item["part_index"], item["part_count"] = res.PartIndex, res.PartCount
		}
		results = append(results, item)
	}
	return writeJSON(w, http.StatusOK, M{"episode": M{"aid": ref.AID, "kind": ref.Kind, "number": ref.Number, "label": ref.Label()},
		"results": results, "dataset_version": data.Version})
}

func overrideDTO(o db.MappingOverride) M {
	return M{"id": o.ID, "action": o.Action, "aid": o.AnidbAid, "kind": o.Kind, "src_start": o.SrcStart, "src_end": o.SrcEnd, "provider": o.Provider,
		"segments": rawJSON(o.Segments), "reason": o.Reason, "enabled": o.Enabled != 0, "created_at": o.CreatedAt}
}

func (s *Server) handleListOverrides(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.R().ListAllMappingOverrides(r.Context())
	if err != nil {
		return err
	}
	aid, filter, err := queryInt(r, "aid", 1, 1<<31-1)
	if err != nil {
		return err
	}
	items := []M{}
	for _, o := range rows {
		if !filter || o.AnidbAid == int64(aid) {
			items = append(items, overrideDTO(o))
		}
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items)})
}

var overrideProviders = map[string]bool{"tvdb": true, "tmdb": true, "anilist": true, "mal": true, "imdb": true}

// overrideInput is the body of an override.
type overrideInput struct {
	Action   string           `json:"action"`
	AID      int              `json:"aid"`
	Kind     string           `json:"kind"`
	SrcStart int              `json:"src_start"`
	SrcEnd   int              `json:"src_end"`
	Provider string           `json:"provider"`
	Segments []domain.Segment `json:"segments"`
	Reason   string           `json:"reason"`
}

// validate checks an override and completes its segments. It returns the
// invalid fields.
func (in *overrideInput) validate() map[string]string {
	fields := map[string]string{}
	if in.Action != "replace" && in.Action != "add" && in.Action != "suppress" {
		fields["action"] = "one of replace, add, suppress"
	}
	if in.AID <= 0 {
		fields["aid"] = "must be a positive AniDB anime ID"
	}
	if in.Kind != "" && !domain.ValidKind(domain.EpKind(in.Kind)) {
		fields["kind"] = "one of R, S, C, T, P, O, or empty for every kind"
	}
	if in.SrcStart < 0 || in.SrcEnd < 0 || in.SrcStart > 1_000_000 || in.SrcEnd > 1_000_000 || (in.SrcEnd != 0 && in.SrcEnd < in.SrcStart) {
		fields["src_start"] = "need 0 <= src_start <= src_end, or src_end 0 for open"
	}
	if !overrideProviders[in.Provider] {
		fields["provider"] = "one of tvdb, tmdb, anilist, mal, imdb"
	}
	if utf8.RuneCountInString(in.Reason) > 2000 {
		fields["reason"] = "at most 2000 characters"
	}
	if in.Action == "suppress" && len(in.Segments) > 0 {
		fields["segments"] = "a suppress override has no segments"
	}
	if in.Action != "suppress" && len(in.Segments) == 0 {
		fields["segments"] = "at least one segment is required"
	}
	if len(in.Segments) > 100 {
		fields["segments"] = "at most 100 segments"
	}
	if in.Segments == nil {
		in.Segments = []domain.Segment{} // stored as [], not null
	}
	for n := range in.Segments {
		seg := &in.Segments[n]
		at := "segments[" + strconv.Itoa(n) + "]"
		// The override decides whose episodes and which provider; a segment
		// that says otherwise is a mistake, not a second opinion.
		if seg.AID == 0 {
			seg.AID = in.AID
		}
		if seg.Provider == "" {
			seg.Provider = in.Provider
		}
		if seg.Kind == "" {
			seg.Kind = domain.EpKind(in.Kind)
		}
		if seg.SrcPerStep == 0 {
			seg.SrcPerStep = 1
		}
		if seg.TgtPerStep == 0 {
			seg.TgtPerStep = 1
		}
		if seg.State == "" {
			seg.State = "mapped"
		}
		seg.Source = "override"
		switch {
		case seg.AID != in.AID:
			fields[at+".aid"] = "must equal the override's aid"
		case seg.Provider != in.Provider:
			fields[at+".provider"] = "must equal the override's provider"
		case !domain.ValidKind(seg.Kind):
			fields[at+".kind"] = "one of R, S, C, T, P, O"
		case seg.SrcStart < 1 || seg.SrcEnd < 0 || (seg.SrcEnd != 0 && seg.SrcEnd < seg.SrcStart) || seg.SrcStart > 1_000_000 || seg.SrcEnd > 1_000_000:
			fields[at+".src_start"] = "need 1 <= src_start <= src_end, or src_end 0 for open"
		case seg.TgtStart < 0 || seg.TgtEnd < 0 || seg.TgtStart > 1_000_000 || seg.TgtEnd > 1_000_000 || seg.Season < 0 || seg.Season > 10_000:
			fields[at+".tgt_start"] = "target numbers are out of range"
		case seg.SrcPerStep < 1 || seg.TgtPerStep < 1 || seg.SrcPerStep > 1000 || seg.TgtPerStep > 1000:
			fields[at+".src_per_step"] = "steps must be 1 to 1000"
		case seg.State != "mapped" && seg.State != "absent" && seg.State != "default":
			fields[at+".state"] = "one of mapped, absent, default"
		case seg.ExternalID == "" || len(seg.ExternalID) > 64:
			fields[at+".external_id"] = "required"
		case seg.ObjKind != "series" && seg.ObjKind != "movie" && seg.ObjKind != "anime":
			fields[at+".obj_kind"] = "one of series, movie, anime"
		case seg.Ordering != "aired" && seg.Ordering != "absolute" && seg.Ordering != "entry":
			fields[at+".ordering"] = "one of aired, absolute, entry"
		}
	}
	return fields
}

// handleCreateOverride stores a mapping override, rebuilds the in-memory
// index with it and queues a re-identification.
func (s *Server) handleCreateOverride(w http.ResponseWriter, r *http.Request) error {
	var in overrideInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if fields := in.validate(); len(fields) > 0 {
		return errInvalid(fields)
	}
	b, err := json.Marshal(in.Segments)
	if err != nil {
		return err
	}
	st, ctx := s.app.Store, r.Context()
	var id int64
	err = st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if id, err = q.InsertMappingOverride(ctx, db.InsertMappingOverrideParams{Action: in.Action, AnidbAid: int64(in.AID), Kind: in.Kind, SrcStart: int64(in.SrcStart),
			SrcEnd: int64(in.SrcEnd), Provider: in.Provider, Segments: string(b), Reason: in.Reason, CreatedAt: st.Now()}); err != nil {
			return err
		}
		return st.Emit(ctx, q, "mapping_override.created", M{"override_id": id, "action": in.Action, "aid": in.AID, "provider": in.Provider})
	})
	if err != nil {
		return err
	}
	if err := s.overridesChanged(r); err != nil {
		return err
	}
	rows, err := st.Q().ListAllMappingOverrides(ctx)
	if err != nil {
		return err
	}
	for _, o := range rows {
		if o.ID == id {
			return writeJSON(w, http.StatusCreated, overrideDTO(o))
		}
	}
	return errNotFound("mapping override")
}

// overridesChanged swaps in an index built with the current overrides and
// queues a re-identification, when datasets are loaded at all.
func (s *Server) overridesChanged(r *http.Request) error {
	if !s.app.DataStatus().Loaded {
		return nil
	}
	if err := s.app.Reload(r.Context()); err != nil {
		return err
	}
	_, _, err := s.app.EnqueueIdentifyRerun(r.Context())
	return err
}

// handleUpdateOverride changes a stored override: any of its fields, and
// whether it is enabled. A field left out keeps its value. The result is
// validated as a whole, exactly like a new override, the in-memory index is
// rebuilt and a re-identification is queued.
func (s *Server) handleUpdateOverride(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	st, ctx := s.app.Store, r.Context()
	cur, err := st.Q().GetMappingOverride(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound("mapping override")
	} else if err != nil {
		return err
	}
	var patch struct {
		Action   *string           `json:"action"`
		AID      *int              `json:"aid"`
		Kind     *string           `json:"kind"`
		SrcStart *int              `json:"src_start"`
		SrcEnd   *int              `json:"src_end"`
		Provider *string           `json:"provider"`
		Segments *[]domain.Segment `json:"segments"`
		Reason   *string           `json:"reason"`
		Enabled  *bool             `json:"enabled"`
	}
	if err := decode(r, &patch); err != nil {
		return err
	}
	in := overrideInput{Action: cur.Action, AID: int(cur.AnidbAid), Kind: cur.Kind, SrcStart: int(cur.SrcStart), SrcEnd: int(cur.SrcEnd), Provider: cur.Provider, Reason: cur.Reason}
	if err := json.Unmarshal([]byte(cur.Segments), &in.Segments); err != nil {
		return err
	}
	identity := patch.AID != nil || patch.Provider != nil || patch.Kind != nil
	if patch.Action != nil {
		in.Action = *patch.Action
	}
	if patch.AID != nil {
		in.AID = *patch.AID
	}
	if patch.Kind != nil {
		in.Kind = *patch.Kind
	}
	if patch.SrcStart != nil {
		in.SrcStart = *patch.SrcStart
	}
	if patch.SrcEnd != nil {
		in.SrcEnd = *patch.SrcEnd
	}
	if patch.Provider != nil {
		in.Provider = *patch.Provider
	}
	if patch.Reason != nil {
		in.Reason = *patch.Reason
	}
	switch {
	case patch.Segments != nil:
		in.Segments = *patch.Segments
	case identity:
		// The stored segments carry the old anime, provider and kind; they
		// follow the override unless the request brings its own.
		for n := range in.Segments {
			in.Segments[n].AID, in.Segments[n].Provider = in.AID, in.Provider
			if patch.Kind != nil && in.Kind != "" {
				in.Segments[n].Kind = domain.EpKind(in.Kind)
			}
		}
	}
	if fields := in.validate(); len(fields) > 0 {
		return errInvalid(fields)
	}
	enabled := cur.Enabled
	if patch.Enabled != nil {
		enabled = store.Bool(*patch.Enabled)
	}
	b, err := json.Marshal(in.Segments)
	if err != nil {
		return err
	}
	err = st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.UpdateMappingOverride(ctx, db.UpdateMappingOverrideParams{Action: in.Action, AnidbAid: int64(in.AID), Kind: in.Kind, SrcStart: int64(in.SrcStart),
			SrcEnd: int64(in.SrcEnd), Provider: in.Provider, Segments: string(b), Reason: in.Reason, Enabled: enabled, ID: id}); err != nil {
			return err
		}
		return st.Emit(ctx, q, "mapping_override.updated", M{"override_id": id, "action": in.Action, "aid": in.AID, "provider": in.Provider, "enabled": enabled != 0})
	})
	if err != nil {
		return err
	}
	if err := s.overridesChanged(r); err != nil {
		return err
	}
	row, err := st.Q().GetMappingOverride(ctx, id)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, overrideDTO(row))
}

func (s *Server) handleDeleteOverride(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	st, ctx := s.app.Store, r.Context()
	var n int64
	err = st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if n, err = q.DeleteMappingOverride(ctx, id); err != nil || n == 0 {
			return err
		}
		return st.Emit(ctx, q, "mapping_override.deleted", M{"override_id": id})
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return errNotFound("mapping override")
	}
	if err := s.overridesChanged(r); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleMappingConflicts lists the ranges on which the datasets disagree.
func (s *Server) handleMappingConflicts(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	aid, filter, err := queryInt(r, "aid", 1, 1<<31-1)
	if err != nil {
		return err
	}
	_, data, err := s.engine(r.Context())
	if err != nil {
		return err
	}
	var kept []mapping.Conflict
	for _, c := range data.Effective.Conflicts {
		if !filter || c.AID == aid {
			kept = append(kept, c)
		}
	}
	items := []M{}
	for _, c := range slicePage(kept, p) {
		items = append(items, M{"aid": c.AID, "kind": c.Kind, "src_start": c.SrcStart, "src_end": c.SrcEnd, "provider": c.Provider, "winner": c.Winner, "loser": c.Loser})
	}
	return writeJSON(w, http.StatusOK, p.envelope(items, len(kept)))
}
