package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// SettingAutoThreshold and SettingPathMap are the settings keys read here.
const (
	SettingAutoThreshold = "identify.auto_threshold"
	SettingPathMap       = "import.path_map"
)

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
		eps: map[[2]int64]map[domain.EpKind]int64{}, stats: IdentifyStats{ByStatus: map[string]int{}}}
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
	return s.persist(ctx, q, a.id, res, hash, false)
}

// persist stores a decision as the asset's current identification and
// supersedes the previous one.
func (s *session) persist(ctx context.Context, q *db.Queries, assetID int64, res identify.Result, hash string, manual bool) error {
	now := s.e.Store.Now()
	cur, has := s.idents[assetID]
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
		n := int64(len(res.Refs))
		for i, ref := range res.Refs {
			epID, err := s.ensureEpisode(ctx, q, ref)
			if err != nil {
				return err
			}
			if err := q.InsertAssetEpisode(ctx, db.InsertAssetEpisodeParams{AssetID: assetID, EpisodeID: epID, IdentificationID: id,
				PercentStart: int64(i) * 100 / n, PercentEnd: int64(i+1) * 100 / n}); err != nil {
				return fmt.Errorf("asset %d: link episode: %w", assetID, err)
			}
		}
	}
	s.idents[assetID] = currentIdent{id: id, status: res.Status, manual: manual, hash: hash}
	s.stats.Created++
	s.stats.ByStatus[res.Status]++
	return s.e.Store.Emit(ctx, q, "identification.decided", map[string]any{
		"asset_id": assetID, "identification_id": id, "status": res.Status, "tier": res.Tier,
		"confidence": res.Confidence, "reason": res.Reason, "manual": manual, "refs": res.Refs,
	})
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

// Reidentify runs the identifier again for every asset that is not retired.
// A result equal to the current one changes nothing; a different one
// supersedes it; manual identifications are left alone.
func (e *Engine) Reidentify(ctx context.Context) (IdentifyStats, error) {
	s, err := e.newSession(ctx)
	if err != nil {
		return IdentifyStats{}, err
	}
	q := e.Store.Q()
	assets, err := q.ListAssets(ctx)
	if err != nil {
		return s.stats, err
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
		end := min(start+batchSize, len(assets))
		s.nextBatch()
		err := e.Store.Tx(ctx, func(q *db.Queries) error {
			for _, a := range assets[start:end] {
				if a.State == "retired" {
					continue
				}
				row := assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath, size: a.Size, state: a.State}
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
		return s.persist(ctx, q, assetID, res, res.Hash(), true)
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
		return s.persist(ctx, q, assetID, res, res.Hash(), true)
	})
}
