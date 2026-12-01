package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// The settings keys read here.
const (
	SettingAutoThreshold = "identify.auto_threshold"
	SettingPathMap       = "import.path_map"
	// SettingMinBytesPerEpisode is the floor of the identifier's
	// size_plausibility check, in bytes; 0 turns the check off.
	SettingMinBytesPerEpisode = "identify.min_bytes_per_episode"
)

// openFinding is a source finding that has not been resolved.
type openFinding struct {
	id       int64
	sourceID int64
	kind     string
	claimed  string
	actual   string
}

type currentIdent struct {
	id     int64
	status string
	manual bool
	hash   string
}

type assetRow struct {
	id      int64
	rootID  int64
	rel     string
	size    int64
	mtime   string
	state   string
	missing string
	// hints is the stored ident_hints JSON of an acquired asset.
	hints string
	// unref says that no library link points at the asset any more.
	unref bool
}

// session holds what one run needs in memory: the rows it compares against
// and the anime and episode IDs it has created.
type session struct {
	e      *Engine
	roots  map[int64]db.StorageRoot
	rules  []identify.Rule
	opt    identify.Options
	idents map[int64]currentIdent
	anime  map[int]int64
	eps    map[[2]int64]map[domain.EpKind]int64 // (anime id, number) -> kind -> episode id
	stats  IdentifyStats
	// parsed memoises parse.ParsePath within one batch; a name is needed
	// for the stored JSON and again for identification.
	parsed map[string]parse.Result
	// findings holds the open source findings per asset.
	findings map[int64][]openFinding
	// anidb holds the AniDB file records found for an exact size and an
	// ED2K an index supplied, by ExternalKey. They are looked up by a job
	// of the application (anidb_file_lookups); the importer only reads
	// them.
	anidb map[string]*identify.ExternalMatch
}

// ExternalKey is the key of an AniDB file lookup: the ED2K in upper case
// and the exact size.
func ExternalKey(ed2k string, size int64) string {
	return strings.ToUpper(strings.TrimSpace(ed2k)) + "|" + strconv.FormatInt(size, 10)
}

// parse returns the parse of a path, computed once per batch.
func (s *session) parse(p string) parse.Result {
	if r, ok := s.parsed[p]; ok {
		return r
	}
	r := parse.ParsePath(p)
	if s.parsed == nil {
		s.parsed = map[string]parse.Result{}
	}
	s.parsed[p] = r
	return r
}

// nextBatch drops the memoised parses of the batch that just ended.
func (s *session) nextBatch() { s.parsed = nil }

// IdentifyStats counts what happened to identifications in one run.
type IdentifyStats struct {
	Considered int            `json:"considered"`
	Unchanged  int            `json:"unchanged"`
	Created    int            `json:"created"`
	Superseded int            `json:"superseded"`
	ManualKept int            `json:"manual_kept"`
	ByStatus   map[string]int `json:"by_status,omitempty"` // of those created
}

func (e *Engine) newSession(ctx context.Context) (*session, error) {
	s := &session{e: e, roots: map[int64]db.StorageRoot{}, idents: map[int64]currentIdent{}, anime: map[int]int64{},
		eps: map[[2]int64]map[domain.EpKind]int64{}, stats: IdentifyStats{ByStatus: map[string]int{}}, findings: map[int64][]openFinding{}}
	q := e.Store.Q()
	roots, err := q.ListStorageRoots(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range roots {
		s.roots[r.ID] = r
	}
	rules, err := q.ListMatchRules(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		s.rules = append(s.rules, identify.Rule{ScopeKind: r.ScopeKind, ScopeValue: r.ScopeValue, Action: r.Action, AID: int(r.AnidbAid.Int64), Offset: int(r.EpisodeOffset)})
	}
	if _, err := e.Store.Setting(ctx, SettingAutoThreshold, &s.opt.AutoThreshold); err != nil {
		return nil, fmt.Errorf("setting %s: %w", SettingAutoThreshold, err)
	}
	var floor float64
	if found, err := e.Store.Setting(ctx, SettingMinBytesPerEpisode, &floor); err != nil {
		return nil, fmt.Errorf("setting %s: %w", SettingMinBytesPerEpisode, err)
	} else if found {
		// The identifier reads 0 as "use the default"; the setting's 0
		// means "off".
		if s.opt.MinBytesPerEpisode = int64(floor); s.opt.MinBytesPerEpisode <= 0 {
			s.opt.MinBytesPerEpisode = -1
		}
	}
	open, err := q.ListOpenSourceFindings(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range open {
		s.findings[f.AssetID] = append(s.findings[f.AssetID], openFinding{id: f.ID, sourceID: f.AssetSourceID, kind: f.Kind, claimed: f.Claimed, actual: f.Actual})
	}
	idents, err := q.ListCurrentIdentifications(ctx)
	if err != nil {
		return nil, err
	}
	for _, i := range idents {
		s.idents[i.AssetID] = currentIdent{id: i.ID, status: i.Status, manual: i.Manual != 0, hash: i.ResultHash}
	}
	anime, err := q.ListAnime(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range anime {
		if a.AnidbAid.Valid {
			s.anime[int(a.AnidbAid.Int64)] = a.ID
		}
	}
	eps, err := q.ListEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, ep := range eps {
		s.rememberEpisode(ep.AnimeID, domain.EpKind(ep.Kind), ep.Number, ep.ID)
	}
	found, err := q.ListFoundAniDBFileLookups(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range found {
		var m identify.ExternalMatch
		if err := json.Unmarshal([]byte(f.Match), &m); err != nil || len(m.Refs) == 0 || m.Size != f.Size {
			continue // a record whose episodes could not be resolved names nothing
		}
		if s.anidb == nil {
			s.anidb = map[string]*identify.ExternalMatch{}
		}
		s.anidb[ExternalKey(f.Ed2k, f.Size)] = &m
	}
	return s, nil
}

func (s *session) rememberEpisode(animeID int64, kind domain.EpKind, number, id int64) {
	k := [2]int64{animeID, number}
	if s.eps[k] == nil {
		s.eps[k] = map[domain.EpKind]int64{}
	}
	s.eps[k][kind] = id
}

// releaseName returns the path the release parse is made from: the content
// path inside its root, without the root's sentinel directory, which is a
// fixed part of the mount and not of any release.
func releaseName(root db.StorageRoot, rel string) string {
	if root.Sentinel != "" && strings.HasPrefix(rel, root.Sentinel+"/") {
		return rel[len(root.Sentinel)+1:]
	}
	return rel
}

// ReleaseName is the path a release is parsed from: an asset's path inside
// its mount without the mount's sentinel directory.
func ReleaseName(root db.StorageRoot, rel string) string { return releaseName(root, rel) }

// ReleaseFolder is the scope value of a "release_folder" match rule for an
// asset: the directory that holds the file inside its mount. It is empty for
// an asset that is not on a mount or that sits directly in the mount root.
func ReleaseFolder(root db.StorageRoot, rel string) string {
	if root.Kind != "mount" {
		return ""
	}
	if d := path.Dir(releaseName(root, rel)); d != "." {
		return path.Base(d)
	}
	return ""
}

// input builds the identifier's input for an asset from names only.
func (s *session) input(a assetRow, links []string) identify.Input {
	root := s.roots[a.rootID]
	in := identify.Input{Size: a.size, Rules: s.rules}
	if h := DecodeHints(a.hints); !h.empty() {
		in.Context, in.Manifest = h.Context, h.Manifest
		// An AniDB file record counts only for the hash an index listed
		// for a file of exactly this size.
		for _, m := range h.Manifest {
			if m.ED2K == "" || m.Size != a.size || a.size <= 0 {
				continue
			}
			if x := s.anidb[ExternalKey(m.ED2K, m.Size)]; x != nil {
				in.External = x
				break
			}
		}
	}
	for _, l := range links {
		in.Sources = append(in.Sources, identify.Source{Path: l, Parsed: s.parse(l)})
	}
	if root.Kind == "mount" {
		in.HasRelease = true
		in.Release = s.parse(releaseName(root, a.rel))
		in.ReleaseFolder = ReleaseFolder(root, a.rel)
	} else if len(in.Sources) == 0 {
		in.Sources = []identify.Source{{Path: a.rel, Parsed: s.parse(a.rel)}}
	}
	return in
}

// trimmed renders a parse result for storage, without the token list.
func trimmed(p parse.Result) string {
	p.Tokens = nil
	b, err := json.Marshal(p)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// decide identifies one asset and stores the result when it differs from the
// current identification. A manual identification is never replaced.
func (s *session) decide(ctx context.Context, q *db.Queries, a assetRow, links []string) error {
	s.stats.Considered++
	cur, has := s.idents[a.id]
	if has && cur.manual {
		s.stats.ManualKept++
		return nil
	}
	res := identify.Identify(s.input(a, links), s.e.Data.Index, s.e.Titles, s.opt)
	hash := res.Hash()
	if has && cur.hash == hash {
		s.stats.Unchanged++
		return nil
	}
	return s.persist(ctx, q, a.id, res, hash, false, nil)
}

// persist stores a decision as the asset's current identification and
// supersedes the previous one. episodeIDs, when not nil, are the episode rows
// to link instead of res.Refs (a provisional anime has no AniDB coordinates).
//
// The current identification is read again here, inside the caller's write
// transaction, and not taken from the session: a person may have decided the
// asset since the session was loaded, and an automatic result must never
// replace that decision.
func (s *session) persist(ctx context.Context, q *db.Queries, assetID int64, res identify.Result, hash string, manual bool, episodeIDs []int64) error {
	now := s.e.Store.Now()
	cur, has := currentIdent{}, false
	switch row, err := q.GetCurrentIdentification(ctx, assetID); {
	case err == nil:
		cur, has = currentIdent{id: row.ID, status: row.Status, manual: row.Manual != 0, hash: row.ResultHash}, true
		s.idents[assetID] = cur
	case errors.Is(err, sql.ErrNoRows):
		delete(s.idents, assetID)
	default:
		return err
	}
	if has && cur.manual && !manual {
		s.stats.ManualKept++
		return nil
	}
	if has && !manual && cur.hash == hash {
		s.stats.Unchanged++
		return nil
	}
	if has {
		if err := q.RetireIdentification(ctx, cur.id); err != nil {
			return err
		}
	}
	decided := sql.NullString{}
	if res.Status != identify.StatusReview {
		decided = store.NullString(now)
	}
	id, err := q.InsertIdentification(ctx, db.InsertIdentificationParams{
		AssetID: assetID, Status: res.Status, Tier: string(res.Tier), Confidence: res.Confidence, Manual: store.Bool(manual),
		Reason: res.Reason, Summary: res.Summary, ResultHash: hash, CreatedAt: now, DecidedAt: decided,
	})
	if err != nil {
		return fmt.Errorf("asset %d: insert identification: %w", assetID, err)
	}
	if has {
		if err := q.SetIdentificationSuperseded(ctx, db.SetIdentificationSupersededParams{SupersededBy: sql.NullInt64{Int64: id, Valid: true}, ID: cur.id}); err != nil {
			return err
		}
		s.stats.Superseded++
	}
	for _, ev := range res.Evidence {
		detail, _ := json.Marshal(ev.Detail)
		if ev.Detail == nil {
			detail = []byte("{}")
		}
		cands, _ := json.Marshal(ev.Readings)
		if ev.Readings == nil {
			cands = []byte("[]")
		}
		if err := q.InsertEvidence(ctx, db.InsertEvidenceParams{IdentificationID: id, Kind: ev.Kind, Provenance: ev.Provenance,
			Verdict: ev.Verdict, Weight: ev.Weight, Detail: string(detail), Candidates: string(cands)}); err != nil {
			return fmt.Errorf("asset %d: insert evidence: %w", assetID, err)
		}
	}
	if err := q.DeleteAssetEpisodes(ctx, assetID); err != nil {
		return err
	}
	if res.Status == identify.StatusAuto || res.Status == identify.StatusConfirmed {
		ids := episodeIDs
		if ids == nil {
			for _, ref := range res.Refs {
				epID, err := s.ensureEpisode(ctx, q, ref)
				if err != nil {
					return err
				}
				ids = append(ids, epID)
			}
		}
		n := int64(len(ids))
		// AniDB's own percentages, when the claim rests on a file record.
		cover := map[domain.EpisodeRef]identify.Coverage{}
		if episodeIDs == nil {
			for _, c := range res.Coverage {
				cover[c.Ref] = c
			}
		}
		for i, epID := range ids {
			start, end := int64(i)*100/n, int64(i+1)*100/n
			if c, ok := cover[refAt(res.Refs, i)]; ok && c.PercentStart >= 0 && c.PercentStart < c.PercentEnd && c.PercentEnd <= 100 {
				start, end = int64(c.PercentStart), int64(c.PercentEnd)
			}
			if err := q.InsertAssetEpisode(ctx, db.InsertAssetEpisodeParams{AssetID: assetID, EpisodeID: epID, IdentificationID: id,
				PercentStart: start, PercentEnd: end}); err != nil {
				return fmt.Errorf("asset %d: link episode: %w", assetID, err)
			}
		}
	}
	if err := s.syncFindings(ctx, q, assetID, res.SourceFindings); err != nil {
		return err
	}
	s.idents[assetID] = currentIdent{id: id, status: res.Status, manual: manual, hash: hash}
	s.stats.Created++
	s.stats.ByStatus[res.Status]++
	return s.e.Store.Emit(ctx, q, "identification.decided", map[string]any{
		"asset_id": assetID, "identification_id": id, "status": res.Status, "tier": res.Tier,
		"confidence": res.Confidence, "reason": res.Reason, "manual": manual, "refs": res.Refs,
	})
}

func refAt(refs []domain.EpisodeRef, i int) domain.EpisodeRef {
	if i < len(refs) {
		return refs[i]
	}
	return domain.EpisodeRef{}
}

// syncFindings makes the open source findings of an asset equal to the ones
// its new identification carries: a finding that no longer holds is resolved,
// a new one is inserted, an unchanged one is left alone. A decision without
// findings (a review, a manual decision) therefore closes them: they were
// derived from an automatic claim that no longer stands.
func (s *session) syncFindings(ctx context.Context, q *db.Queries, assetID int64, want []identify.SourceFinding) error {
	open := s.findings[assetID]
	if len(open) == 0 && len(want) == 0 {
		return nil
	}
	srcs, err := q.ListAssetSourcesOfAsset(ctx, assetID)
	if err != nil {
		return err
	}
	byPath := map[string]int64{}
	pathOf := map[int64]string{}
	for _, src := range srcs {
		pathOf[src.ID] = src.LinkPath
		if src.Present != 0 {
			byPath[src.LinkPath] = src.ID
		}
	}
	type wanted struct {
		f                identify.SourceFinding
		claimed, actual  string
		sourceID         int64
		alreadyOpen, bad bool
	}
	var ws []wanted
	for _, f := range want {
		w := wanted{f: f, sourceID: byPath[f.Link]}
		c, _ := json.Marshal(f.Claims)
		a, _ := json.Marshal(f.Is)
		w.claimed, w.actual = string(c), string(a)
		if w.sourceID == 0 {
			continue // the link is not recorded (it cannot be: the input came from these rows)
		}
		ws = append(ws, w)
	}
	now := s.e.Store.Now()
	var kept []openFinding
	for _, o := range open {
		still := false
		for i := range ws {
			if ws[i].sourceID == o.sourceID && ws[i].f.Kind == o.kind && ws[i].claimed == o.claimed && ws[i].actual == o.actual {
				ws[i].alreadyOpen, still = true, true
			}
		}
		if still {
			kept = append(kept, o)
			continue
		}
		if err := q.ResolveSourceFinding(ctx, db.ResolveSourceFindingParams{ResolvedAt: store.NullString(now), ID: o.id}); err != nil {
			return err
		}
		if err := s.e.Store.Emit(ctx, q, "source_finding.resolved", map[string]any{"finding_id": o.id, "asset_id": assetID, "kind": o.kind, "link": pathOf[o.sourceID]}); err != nil {
			return err
		}
	}
	for _, w := range ws {
		if w.alreadyOpen {
			continue
		}
		id, err := q.InsertSourceFinding(ctx, db.InsertSourceFindingParams{AssetSourceID: w.sourceID, AssetID: assetID, Kind: w.f.Kind,
			Claimed: w.claimed, Actual: w.actual, DetectedAt: now})
		if err != nil {
			return fmt.Errorf("asset %d: insert source finding: %w", assetID, err)
		}
		kept = append(kept, openFinding{id: id, sourceID: w.sourceID, kind: w.f.Kind, claimed: w.claimed, actual: w.actual})
		if err := s.e.Store.Emit(ctx, q, "source_finding.detected", map[string]any{"finding_id": id, "asset_id": assetID, "kind": w.f.Kind,
			"link": w.f.Link, "claims": w.f.Claims, "is": w.f.Is}); err != nil {
			return err
		}
	}
	if len(kept) == 0 {
		delete(s.findings, assetID)
	} else {
		s.findings[assetID] = kept
	}
	return nil
}

// resolveFindingsOfSource closes the open findings about one link, which has
// gone from the library.
func (s *session) resolveFindingsOfSource(ctx context.Context, q *db.Queries, assetID, sourceID int64, link string) error {
	var kept []openFinding
	for _, o := range s.findings[assetID] {
		if o.sourceID != sourceID {
			kept = append(kept, o)
			continue
		}
		if err := q.ResolveSourceFinding(ctx, db.ResolveSourceFindingParams{ResolvedAt: store.NullString(s.e.Store.Now()), ID: o.id}); err != nil {
			return err
		}
		if err := s.e.Store.Emit(ctx, q, "source_finding.resolved", map[string]any{"finding_id": o.id, "asset_id": assetID, "kind": o.kind, "link": link}); err != nil {
			return err
		}
	}
	if len(kept) == 0 {
		delete(s.findings, assetID)
	} else {
		s.findings[assetID] = kept
	}
	return nil
}

// ensureAnime returns the row ID of an AniDB anime, creating it with its
// titles and links from the dataset record when it is new.
func (s *session) ensureAnime(ctx context.Context, q *db.Queries, aid int) (int64, error) {
	if id, ok := s.anime[aid]; ok {
		return id, nil
	}
	rec, _ := s.e.Data.Index.Anime(aid)
	title := ""
	for _, t := range rec.Titles {
		if t.Type == "main" || title == "" {
			title = t.Value
			if t.Type == "main" {
				break
			}
		}
	}
	if title == "" {
		title = fmt.Sprintf("AniDB %d", aid)
	}
	now := s.e.Store.Now()
	id, err := q.InsertAnime(ctx, db.InsertAnimeParams{AnidbAid: sql.NullInt64{Int64: int64(aid), Valid: true}, Type: rec.Type,
		MainTitle: title, Year: store.NullInt(int64(rec.Year)), CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return 0, fmt.Errorf("insert anime %d: %w", aid, err)
	}
	for _, t := range rec.Titles {
		if err := q.InsertAnimeTitle(ctx, db.InsertAnimeTitleParams{AnimeID: id, Lang: t.Lang, Type: t.Type, Value: t.Value}); err != nil {
			return 0, err
		}
	}
	for _, l := range rec.Links {
		if err := q.InsertAnimeLink(ctx, db.InsertAnimeLinkParams{AnimeID: id, Provider: l.Provider, ObjKind: l.ObjKind, ExternalID: l.ExternalID, Source: l.Source}); err != nil {
			return 0, err
		}
	}
	s.anime[aid] = id
	return id, nil
}

func (s *session) ensureEpisode(ctx context.Context, q *db.Queries, ref domain.EpisodeRef) (int64, error) {
	if !domain.ValidKind(ref.Kind) || ref.Number < 1 {
		return 0, fmt.Errorf("invalid episode %+v", ref)
	}
	animeID, err := s.ensureAnime(ctx, q, ref.AID)
	if err != nil {
		return 0, err
	}
	if id, ok := s.eps[[2]int64{animeID, int64(ref.Number)}][ref.Kind]; ok {
		return id, nil
	}
	id, err := q.InsertEpisode(ctx, db.InsertEpisodeParams{AnimeID: animeID, Kind: string(ref.Kind), Number: int64(ref.Number),
		AnidbEid: store.NullInt(int64(s.e.Data.EIDs[ref]))})
	if err != nil {
		return 0, fmt.Errorf("insert episode %+v: %w", ref, err)
	}
	s.rememberEpisode(animeID, ref.Kind, int64(ref.Number), id)
	return id, nil
}

// Scope limits a re-identification. The zero value means every asset.
type Scope struct {
	// AssetIDs, when not empty, names the assets.
	AssetIDs []int64 `json:"asset_ids,omitempty"`
	// ReleaseFolder, when not empty, selects the assets whose content lives
	// in a release folder of that name (see ReleaseFolder).
	ReleaseFolder string `json:"release_folder,omitempty"`
}

// All reports whether the scope selects every asset.
func (sc Scope) All() bool { return len(sc.AssetIDs) == 0 && sc.ReleaseFolder == "" }

// Reidentify runs the identifier again for every asset that is not retired.
// A result equal to the current one changes nothing; a different one
// supersedes it; manual identifications are left alone.
func (e *Engine) Reidentify(ctx context.Context) (IdentifyStats, error) {
	return e.ReidentifyScope(ctx, Scope{})
}

// ReidentifyScope is Reidentify for the assets a scope selects.
func (e *Engine) ReidentifyScope(ctx context.Context, sc Scope) (IdentifyStats, error) {
	s, err := e.newSession(ctx)
	if err != nil {
		return IdentifyStats{}, err
	}
	q := e.Store.Q()
	assets, err := q.ListAssets(ctx)
	if err != nil {
		return s.stats, err
	}
	if !sc.All() {
		want := map[int64]bool{}
		for _, id := range sc.AssetIDs {
			want[id] = true
		}
		kept := assets[:0]
		for _, a := range assets {
			if want[a.ID] || (sc.ReleaseFolder != "" && ReleaseFolder(s.roots[a.StorageRootID], a.RelPath) == sc.ReleaseFolder) {
				kept = append(kept, a)
			}
		}
		assets = kept
	}
	srcs, err := q.ListAssetSources(ctx)
	if err != nil {
		return s.stats, err
	}
	links := map[int64][]string{}
	for _, src := range srcs {
		if src.Present != 0 {
			links[src.AssetID] = append(links[src.AssetID], src.LinkPath)
		}
	}
	for start := 0; start < len(assets); start += batchSize {
		if e.Beat != nil {
			if err := e.Beat(ctx); err != nil {
				return s.stats, err
			}
		}
		end := min(start+batchSize, len(assets))
		s.nextBatch()
		err := e.Store.Tx(ctx, func(q *db.Queries) error {
			for _, a := range assets[start:end] {
				if a.State == "retired" {
					continue
				}
				row := assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath, size: a.Size, state: a.State, hints: a.IdentHints}
				if err := s.decide(ctx, q, row, links[a.ID]); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return s.stats, err
		}
	}
	return s.stats, nil
}

// ErrNoAsset reports an unknown asset ID.
var ErrNoAsset = errors.New("importer: no such asset")

// Confirm records a person's decision that an asset is the given episodes.
// It becomes the current identification with manual=1 and status
// "confirmed"; later runs never replace it.
func (e *Engine) Confirm(ctx context.Context, assetID int64, refs []domain.EpisodeRef, note string) error {
	if len(refs) == 0 {
		return errors.New("importer: confirm needs at least one episode")
	}
	s, err := e.newSession(ctx)
	if err != nil {
		return err
	}
	if _, err := e.Store.Q().GetAsset(ctx, assetID); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %d", ErrNoAsset, assetID)
	} else if err != nil {
		return err
	}
	res := identify.Result{Status: identify.StatusConfirmed, Tier: domain.TierInferred, Confidence: 1, Refs: refs,
		Summary: "confirmed by a person: " + identify.RefsLabel(refs),
		Evidence: []identify.Evidence{{Kind: "manual", Provenance: "user", Verdict: identify.VerdictSupports, Weight: 1,
			Detail: map[string]any{"note": note}, Readings: []identify.Reading{{Via: "manual", Refs: refs}}}}}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		return s.persist(ctx, q, assetID, res, res.Hash(), true, nil)
	})
}

// SetStatus records a person's decision to reject or ignore an asset. Like
// Confirm it becomes the current identification with manual=1, so later runs
// never replace it; it links no episode.
func (e *Engine) SetStatus(ctx context.Context, assetID int64, status, note string) error {
	if status != identify.StatusRejected && status != identify.StatusIgnored {
		return fmt.Errorf("importer: status %q cannot be set by hand", status)
	}
	s, err := e.newSession(ctx)
	if err != nil {
		return err
	}
	if _, err := e.Store.Q().GetAsset(ctx, assetID); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %d", ErrNoAsset, assetID)
	} else if err != nil {
		return err
	}
	res := identify.Result{Status: status, Tier: domain.TierWeak, Reason: "manual_" + status, Summary: status + " by a person",
		Evidence: []identify.Evidence{{Kind: "manual", Provenance: "user", Verdict: identify.VerdictNeutral, Weight: 1,
			Detail: map[string]any{"note": note}}}}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		return s.persist(ctx, q, assetID, res, res.Hash(), true, nil)
	})
}
