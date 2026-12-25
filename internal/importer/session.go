package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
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
	// SettingFolderMinFiles and SettingFolderMinAgreement tune the
	// release-folder consensus (identify.FolderConsensus): how many files
	// of a folder must be identified under one reading of their numbers,
	// and what share of the files with library links must have a link that
	// agrees. A file count of 0 turns the rule off.
	SettingFolderMinFiles     = "identify.folder_consensus_min_files"
	SettingFolderMinAgreement = "identify.folder_consensus_min_agreement"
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
	reason string
}

// folderAsset is one file of a release folder with its present links.
type folderAsset struct {
	row   assetRow
	links []string
}

// folderMemo holds what one session has worked out about one release folder
// of its folder index. It is as old as the index and is dropped with it.
type folderMemo struct {
	// at gives the position of an asset among the folder's files.
	at map[int64]int
	// first holds the first-pass result of every file as recorded, in the
	// order of the index.
	first []identify.Result
	// settled is the consensus over first; nil until it is asked for.
	settled []identify.Result
}

// deferredAsset is an asset whose decision waits for the end of the run,
// when every file of its release folder is known.
type deferredAsset struct {
	folderAsset
	first identify.Result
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
// and the anime and episode IDs it has created. A run over the library loads
// all of them first (loadAll); a session for a few files reads the rows of
// those files only, inside the transaction that writes them.
type session struct {
	e      *Engine
	roots  map[int64]db.StorageRoot
	rules  []identify.Rule
	opt    identify.Options
	idents map[int64]currentIdent
	anime  map[int]int64
	eps    map[[2]int64]map[domain.EpKind]int64 // (anime id, number) -> kind -> episode id
	stats  IdentifyStats
	// whole says that loadAll ran: idents, anime, eps and findings then hold
	// every row, and one that is not there does not exist.
	whole bool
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

	// folderOpt tunes the release-folder consensus.
	folderOpt identify.FolderOptions
	// folders indexes every asset that is not retired by its release
	// folder, and assets by ID; both are loaded when first needed and
	// dropped before the consensus pass, which must see the run's writes.
	// folderMemos holds the results per folder and lives as long as folders.
	folders     map[string][]folderAsset
	byAsset     map[int64]folderAsset
	folderMemos map[string]*folderMemo
	// folderEvals counts the evaluations of the consensus; tests read it.
	folderEvals int
	// judged are the assets a session without loadAll identifies. Their
	// release folders are all read when the first is needed, so that every
	// one of them is judged by the folders as they were at that moment.
	judged []assetRow
	// deferFolder is set by a scan and by a re-identification, which end
	// with consensusPass. deferred holds the positional conflicts of this
	// run that the pass decides.
	deferFolder bool
	deferred    []deferredAsset
	isDeferred  map[int64]bool

	// eventCap bounds the per-asset events of each kind one run writes
	// (capEvents); 0 means no bound. written and withheld count them.
	eventCap int
	written  map[string]int
	withheld map[string]int
}

// SettingEventCap is the most per-asset events of one kind (a file found,
// an identification made by Kura) that one scan or re-identification
// writes to the event log. What goes beyond is counted, and the run ends
// with one scan.events_capped event that holds the counts. 0 writes every
// event. The facts themselves are in the tables whatever this is: an asset
// row has the time it was first seen, an identification its evidence.
const SettingEventCap = "import.events_per_run"

// DefaultEventCap is the default of SettingEventCap.
const DefaultEventCap = 500

// capEvents switches the bound on for this session, from the setting.
func (s *session) capEvents(ctx context.Context) error {
	limit := float64(DefaultEventCap)
	if _, err := s.e.Store.Setting(ctx, SettingEventCap, &limit); err != nil {
		return fmt.Errorf("setting %s: %w", SettingEventCap, err)
	}
	s.eventCap, s.written, s.withheld = int(limit), map[string]int{}, map[string]int{}
	return nil
}

// emit writes a per-asset event unless the run has written its share of
// that kind already.
func (s *session) emit(ctx context.Context, q *db.Queries, kind string, payload any) error {
	if s.eventCap > 0 {
		if s.written[kind] >= s.eventCap {
			s.withheld[kind]++
			return nil
		}
		s.written[kind]++
	}
	return s.e.Store.Emit(ctx, q, kind, payload)
}

// flushCapped ends a run: when events were withheld, one event says how
// many of each kind.
func (s *session) flushCapped(ctx context.Context, scope string) error {
	if len(s.withheld) == 0 {
		return nil
	}
	kinds := s.withheld
	s.withheld = map[string]int{}
	return s.e.Store.Emit(ctx, s.e.Store.Q(), "scan.events_capped", map[string]any{"scope": scope, "cap": s.eventCap, "withheld": kinds})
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

// newSession returns a session with the storage roots, the match rules and
// the settings, and nothing of the library.
func (e *Engine) newSession(ctx context.Context) (*session, error) {
	s := &session{e: e, roots: map[int64]db.StorageRoot{}, idents: map[int64]currentIdent{}, anime: map[int]int64{},
		eps: map[[2]int64]map[domain.EpKind]int64{}, stats: IdentifyStats{ByStatus: map[string]int{}}, findings: map[int64][]openFinding{}}
	// The read pool: the single writer connection may be busy with the
	// batches of a scan, and every statement on it would wait for one.
	q := e.Store.R()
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
		s.rules = append(s.rules, identify.Rule{ScopeKind: r.ScopeKind, ScopeValue: r.ScopeValue, Action: r.Action, AID: int(r.AnidbAid.Int64), Offset: int(r.EpisodeOffset),
			HasSeason: r.Season >= 0, Season: int(max(r.Season, 0))})
	}
	if _, err := e.Store.ReadSetting(ctx, SettingAutoThreshold, &s.opt.AutoThreshold); err != nil {
		return nil, fmt.Errorf("setting %s: %w", SettingAutoThreshold, err)
	}
	var floor float64
	if found, err := e.Store.ReadSetting(ctx, SettingMinBytesPerEpisode, &floor); err != nil {
		return nil, fmt.Errorf("setting %s: %w", SettingMinBytesPerEpisode, err)
	} else if found {
		// The identifier reads 0 as "use the default"; the setting's 0
		// means "off".
		if s.opt.MinBytesPerEpisode = int64(floor); s.opt.MinBytesPerEpisode <= 0 {
			s.opt.MinBytesPerEpisode = -1
		}
	}
	s.folderOpt.AutoThreshold = s.opt.AutoThreshold
	var minFiles float64
	if found, err := e.Store.ReadSetting(ctx, SettingFolderMinFiles, &minFiles); err != nil {
		return nil, fmt.Errorf("setting %s: %w", SettingFolderMinFiles, err)
	} else if found {
		// As with the size floor: the function reads 0 as "the default",
		// the setting's 0 means "off".
		if s.folderOpt.MinFiles = int(minFiles); s.folderOpt.MinFiles <= 0 {
			s.folderOpt.MinFiles = -1
		}
	}
	if _, err := e.Store.ReadSetting(ctx, SettingFolderMinAgreement, &s.folderOpt.MinAgreement); err != nil {
		return nil, fmt.Errorf("setting %s: %w", SettingFolderMinAgreement, err)
	}
	return s, nil
}

// loadAll reads every open finding, current identification, anime and
// episode, and the file lookups, for a run over the whole library. A session
// without it asks the database for the rows of an asset when it gets there.
func (s *session) loadAll(ctx context.Context) error {
	q := s.e.Store.R()
	open, err := q.ListOpenSourceFindings(ctx)
	if err != nil {
		return err
	}
	for _, f := range open {
		s.findings[f.AssetID] = append(s.findings[f.AssetID], findingOf(f))
	}
	idents, err := q.ListCurrentIdentifications(ctx)
	if err != nil {
		return err
	}
	for _, i := range idents {
		s.idents[i.AssetID] = currentIdent{id: i.ID, status: i.Status, manual: i.Manual != 0, hash: i.ResultHash, reason: i.Reason}
	}
	anime, err := q.ListAnime(ctx)
	if err != nil {
		return err
	}
	for _, a := range anime {
		if a.AnidbAid.Valid {
			s.anime[int(a.AnidbAid.Int64)] = a.ID
		}
	}
	eps, err := q.ListEpisodes(ctx)
	if err != nil {
		return err
	}
	for _, ep := range eps {
		s.rememberEpisode(ep.AnimeID, domain.EpKind(ep.Kind), ep.Number, ep.ID)
	}
	s.whole = true
	return s.loadLookups(ctx)
}

// loadLookups reads the AniDB file records found. Every session that
// identifies files needs them; one that only stores a person's decision does
// not.
func (s *session) loadLookups(ctx context.Context) error {
	found, err := s.e.Store.R().ListFoundAniDBFileLookups(ctx)
	if err != nil {
		return err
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
	return nil
}

func findingOf(f db.AssetSourceFinding) openFinding {
	return openFinding{id: f.ID, sourceID: f.AssetSourceID, kind: f.Kind, claimed: f.Claimed, actual: f.Actual}
}

// ident returns the current identification of an asset; false when it has
// none.
func (s *session) ident(ctx context.Context, q *db.Queries, assetID int64) (currentIdent, bool, error) {
	if s.whole {
		cur, has := s.idents[assetID]
		return cur, has, nil
	}
	return readIdent(ctx, q, assetID)
}

func readIdent(ctx context.Context, q *db.Queries, assetID int64) (currentIdent, bool, error) {
	row, err := q.GetCurrentIdentification(ctx, assetID)
	if errors.Is(err, sql.ErrNoRows) {
		return currentIdent{}, false, nil
	}
	if err != nil {
		return currentIdent{}, false, err
	}
	return currentIdent{id: row.ID, status: row.Status, manual: row.Manual != 0, hash: row.ResultHash, reason: row.Reason}, true, nil
}

// openFindings returns the open source findings of an asset, oldest first.
func (s *session) openFindings(ctx context.Context, q *db.Queries, assetID int64) ([]openFinding, error) {
	if s.whole {
		return s.findings[assetID], nil
	}
	rows, err := q.ListOpenSourceFindingsOfAsset(ctx, assetID)
	if err != nil {
		return nil, err
	}
	var out []openFinding
	for _, f := range rows {
		out = append(out, findingOf(f))
	}
	return out, nil
}

// episodeID returns the row of an episode, if there is one.
func (s *session) episodeID(ctx context.Context, q *db.Queries, animeID int64, kind domain.EpKind, number int64) (int64, bool, error) {
	if id, ok := s.eps[[2]int64{animeID, number}][kind]; ok || s.whole {
		return id, ok, nil
	}
	id, err := q.GetEpisodeID(ctx, db.GetEpisodeIDParams{AnimeID: animeID, Kind: string(kind), Number: number})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	s.rememberEpisode(animeID, kind, number, id)
	return id, true, nil
}

func (s *session) rememberEpisode(animeID int64, kind domain.EpKind, number, id int64) {
	k := [2]int64{animeID, number}
	if s.eps[k] == nil {
		s.eps[k] = map[domain.EpKind]int64{}
	}
	s.eps[k][kind] = id
}

// ReleaseName returns the path the release parse is made from: the content
// path inside its root, without the root's sentinel directory, which is a
// fixed part of the mount and not of any release.
func ReleaseName(root db.StorageRoot, rel string) string {
	if root.Sentinel != "" && strings.HasPrefix(rel, root.Sentinel+"/") {
		return rel[len(root.Sentinel)+1:]
	}
	return rel
}

// ReleaseFolder is the scope value of a "release_folder" match rule for an
// asset: the directory that holds the file inside its mount. It is empty for
// an asset that is not on a mount or that sits directly in the mount root.
func ReleaseFolder(root db.StorageRoot, rel string) string {
	if root.Kind != "mount" {
		return ""
	}
	if d := path.Dir(ReleaseName(root, rel)); d != "." {
		return path.Base(d)
	}
	return ""
}

// input builds the identifier's input for an asset from names only.
func (s *session) input(a assetRow, links []string) identify.Input {
	root := s.roots[a.rootID]
	in := identify.Input{Size: a.size, Rules: s.rules}
	if h := DecodeHints(a.hints); !h.empty() {
		in.Context, in.Manifest, in.GrabFiles = h.Context, h.Manifest, h.GrabFiles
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
		in.Release = s.parse(ReleaseName(root, a.rel))
		in.ReleaseFolder = ReleaseFolder(root, a.rel)
	} else if len(in.Sources) == 0 {
		in.Sources = []identify.Source{{Path: a.rel, Parsed: s.parse(a.rel)}}
	}
	return in
}

// stored renders a parse result for storage: without the token list,
// without the fields that are empty, and without the raw name when it is
// known, the name the row holds anyway.
func stored(p parse.Result, known string) string {
	p.Tokens = nil
	return p.Compact(known)
}

// originMark opens a reference into an identification's origins list.
const originMark = "\x1f"

// minOrigin is the length from which a provenance is worth a reference.
const minOrigin = 16

// compactProvenance replaces the long part of a provenance ("link:<path>",
// "name:<release name>") by a reference into origins, appending to origins
// when the string is new. A short provenance is kept as it is.
func compactProvenance(prov string, origins *[]string) string {
	scheme, rest, ok := strings.Cut(prov, ":")
	if !ok || len(rest) < minOrigin || strings.Contains(prov, originMark) {
		return prov
	}
	for i, o := range *origins {
		if o == rest {
			return scheme + ":" + originMark + strconv.Itoa(i)
		}
	}
	*origins = append(*origins, rest)
	return scheme + ":" + originMark + strconv.Itoa(len(*origins)-1)
}

// ExpandProvenance returns the provenance of an evidence row as it was
// given: a reference is replaced by the string of the identification's
// origins list (the stored JSON) it points at. A provenance stored in full
// is returned as it is.
func ExpandProvenance(prov, origins string) string {
	scheme, ref, ok := strings.Cut(prov, ":"+originMark)
	if !ok {
		return prov
	}
	var list []string
	if err := json.Unmarshal([]byte(origins), &list); err != nil {
		return scheme + ":"
	}
	if i, err := strconv.Atoi(ref); err == nil && i >= 0 && i < len(list) {
		return scheme + ":" + list[i]
	}
	return scheme + ":"
}

// decide identifies one asset and stores the result when it differs from the
// current identification. A manual identification is never replaced.
func (s *session) decide(ctx context.Context, q *db.Queries, a assetRow, links []string) error {
	s.stats.Considered++
	cur, has, err := s.ident(ctx, q, a.id)
	if err != nil {
		return err
	}
	if has && cur.manual {
		s.stats.ManualKept++
		return nil
	}
	res := identify.Identify(s.input(a, links), s.e.Data.Index, s.e.Titles, s.opt)
	if s.folderCandidate(a, res) && (!s.deferFolder || has && !folderDependent(cur)) {
		// Outside a scan or a re-identification the folder is judged as it
		// is recorded now. So is, inside one, an asset whose current
		// identification the next run would not look at again if this one
		// stopped before the consensus pass, which judges it once more.
		if res, err = s.withFolder(ctx, q, folderAsset{row: a, links: links}, res); err != nil {
			return err
		}
	} else if s.folderCandidate(a, res) {
		// Whether the rest of the release folder settles this conflict can
		// only be said once every file of the folder is recorded: the
		// consensus pass at the end of the run decides, and writes once.
		if !s.isDeferred[a.id] {
			if s.isDeferred == nil {
				s.isDeferred = map[int64]bool{}
			}
			s.isDeferred[a.id] = true
			s.deferred = append(s.deferred, deferredAsset{folderAsset: folderAsset{row: a, links: append([]string(nil), links...)}, first: res})
		}
		return nil
	}
	hash := res.Hash()
	if has && cur.hash == hash {
		s.stats.Unchanged++
		return nil
	}
	return s.persist(ctx, q, a.id, res, hash, false, nil)
}

// folderOn reports whether the release-folder consensus is switched on.
func (s *session) folderOn() bool { return s.folderOpt.MinFiles >= 0 }

// folderKey names the release folder of an asset: its parent directory in
// its mount. It is empty for an asset outside a mount and for a file that
// sits directly in the mount root or its sentinel directory.
func (s *session) folderKey(a assetRow) string {
	root := s.roots[a.rootID]
	if ReleaseFolder(root, a.rel) == "" {
		return ""
	}
	return strconv.FormatInt(a.rootID, 10) + ":" + path.Dir(a.rel)
}

// folderCandidate reports whether a first-pass result is the kind the
// release-folder consensus may settle.
func (s *session) folderCandidate(a assetRow, res identify.Result) bool {
	return s.folderOn() && res.Status == identify.StatusReview && res.Reason == identify.ReasonPositionalConflict && s.folderKey(a) != ""
}

// folderDependent reports whether an identification rests on the other files
// of the release folder: the consensus pass of every run looks at it again.
func folderDependent(cur currentIdent) bool {
	return (cur.status == identify.StatusReview && cur.reason == identify.ReasonPositionalConflict) || cur.reason == identify.ReasonFolderConsensus
}

// loadFolders reads every asset that is not retired, with its present
// links, and groups the ones in a release folder. A session without loadAll
// reads the release folders of its own assets only.
func (s *session) loadFolders(ctx context.Context, q *db.Queries) error {
	if s.folders != nil {
		return nil
	}
	if !s.whole {
		return s.loadJudgedFolders(ctx, q)
	}
	assets, err := q.ListAssets(ctx)
	if err != nil {
		return err
	}
	srcs, err := q.ListAssetSources(ctx)
	if err != nil {
		return err
	}
	links := map[int64][]string{}
	for _, src := range srcs {
		if src.Present != 0 {
			links[src.AssetID] = append(links[src.AssetID], src.LinkPath)
		}
	}
	s.folders, s.byAsset, s.folderMemos = map[string][]folderAsset{}, map[int64]folderAsset{}, map[string]*folderMemo{}
	for _, a := range assets {
		if a.State == StateRetired {
			continue
		}
		fa := folderAsset{row: assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath, size: a.Size, state: a.State, hints: a.IdentHints}, links: links[a.ID]}
		s.byAsset[a.ID] = fa
		if k := s.folderKey(fa.row); k != "" {
			s.folders[k] = append(s.folders[k], fa)
		}
	}
	return nil
}

// loadJudgedFolders is loadFolders for the release folders of s.judged.
func (s *session) loadJudgedFolders(ctx context.Context, q *db.Queries) error {
	if len(s.judged) == 0 {
		return errors.New("importer: a session that did not load the library does not say which assets it identifies")
	}
	s.folders, s.byAsset, s.folderMemos = map[string][]folderAsset{}, map[int64]folderAsset{}, map[string]*folderMemo{}
	for _, a := range s.judged {
		key := s.folderKey(a)
		if _, done := s.folders[key]; done || key == "" {
			continue
		}
		// Paths compare byte by byte, and "0" follows "/": the range holds
		// what is below the folder and no sibling, whatever its name.
		dir := path.Dir(a.rel)
		assets, err := q.ListAssetsUnder(ctx, db.ListAssetsUnderParams{StorageRootID: a.rootID, After: dir + "/", Before: dir + "0"})
		if err != nil {
			return err
		}
		srcs, err := q.ListPresentLinksUnder(ctx, db.ListPresentLinksUnderParams{StorageRootID: a.rootID, After: dir + "/", Before: dir + "0"})
		if err != nil {
			return err
		}
		links := map[int64][]string{}
		for _, src := range srcs {
			links[src.AssetID] = append(links[src.AssetID], src.LinkPath)
		}
		members := []folderAsset{}
		for _, m := range assets {
			fa := folderAsset{row: assetRow{id: m.ID, rootID: a.rootID, rel: m.RelPath, size: m.Size, state: m.State, hints: m.IdentHints}, links: links[m.ID]}
			if s.folderKey(fa.row) != key {
				continue // in a folder below this one
			}
			s.byAsset[m.ID] = fa
			members = append(members, fa)
		}
		s.folders[key] = members
	}
	return nil
}

// sameInput reports whether the identifier is given the same input for two
// views of one asset, and so gives the same first-pass result: input reads
// these fields and nothing else of the asset. The order of the links counts,
// because the evidence follows it.
func sameInput(a, b folderAsset) bool {
	hints := func(h string) string {
		if h == "" {
			return "{}" // an asset inserted in this run, before it is read back
		}
		return h
	}
	return a.row.rootID == b.row.rootID && a.row.rel == b.row.rel && a.row.size == b.row.size &&
		hints(a.row.hints) == hints(b.row.hints) && slices.Equal(a.links, b.links)
}

// firstPass identifies one asset from its names alone.
func (s *session) firstPass(fa folderAsset) identify.Result {
	return identify.Identify(s.input(fa.row, fa.links), s.e.Data.Index, s.e.Titles, s.opt)
}

// folderMemo returns the first-pass results of a folder of the loaded index,
// computed once.
func (s *session) folderMemo(key string) *folderMemo {
	if m := s.folderMemos[key]; m != nil {
		return m
	}
	members := s.folders[key]
	m := &folderMemo{at: make(map[int64]int, len(members)), first: make([]identify.Result, len(members))}
	for i, fa := range members {
		m.at[fa.row.id], m.first[i] = i, s.firstPass(fa)
	}
	s.folderMemos[key] = m
	return m
}

// folderConsensus evaluates the consensus over the files of a folder.
func (s *session) folderConsensus(a assetRow, results []identify.Result) []identify.Result {
	s.folderEvals++
	return identify.FolderConsensus(ReleaseFolder(s.roots[a.rootID], a.rel), results, s.folderOpt)
}

// withFolder applies the release-folder consensus to the first-pass result
// of one asset. The other files of the folder are identified in memory,
// from their names as recorded; nothing is read from any of them and
// nothing about them is written.
//
// The consensus is a function of the first-pass results of the whole folder,
// the asset's own included, so one evaluation answers for every file whose
// result is the one the index gives. An asset the index does not hold, or
// holds with other names, is judged by an evaluation of its own, in which
// its result stands in for the recorded one.
func (s *session) withFolder(ctx context.Context, q *db.Queries, fa folderAsset, first identify.Result) (identify.Result, error) {
	if !s.folderCandidate(fa.row, first) {
		return first, nil
	}
	if err := s.loadFolders(ctx, q); err != nil {
		return first, err
	}
	key := s.folderKey(fa.row)
	m := s.folderMemo(key)
	at, recorded := m.at[fa.row.id]
	if recorded && sameInput(fa, s.folders[key][at]) {
		if m.settled == nil {
			m.settled = s.folderConsensus(fa.row, m.first)
		}
		return m.settled[at], nil
	}
	results := slices.Clone(m.first)
	if recorded {
		results[at] = first
	} else {
		at = len(results)
		results = append(results, first)
	}
	return s.folderConsensus(fa.row, results)[at], nil
}

// consensusPass ends an identification run. It decides the positional
// conflicts the run deferred, and looks again at the ones on record and at
// the claims that rest on a folder consensus, because both depend on the
// other files of the folder and those may have changed. A result equal to
// the current one writes nothing; a manual decision is never replaced.
func (s *session) consensusPass(ctx context.Context) error {
	if !s.folderOn() {
		return nil
	}
	// The folder index must show what this run wrote.
	s.folders, s.byAsset, s.folderMemos = nil, nil, nil
	var extra []int64
	for id, cur := range s.idents {
		if cur.manual || s.isDeferred[id] {
			continue
		}
		if folderDependent(cur) {
			extra = append(extra, id)
		}
	}
	deferred := s.deferred
	s.deferred, s.isDeferred = nil, nil
	if len(deferred) == 0 && len(extra) == 0 {
		return nil
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i] < extra[j] })
	return s.e.Store.Tx(ctx, func(q *db.Queries) error {
		for _, d := range deferred {
			res, err := s.withFolder(ctx, q, d.folderAsset, d.first)
			if err != nil {
				return err
			}
			hash := res.Hash()
			if cur, has := s.idents[d.row.id]; has && cur.hash == hash {
				s.stats.Unchanged++
				continue
			}
			if err := s.persist(ctx, q, d.row.id, res, hash, false, nil); err != nil {
				return err
			}
		}
		if len(extra) == 0 {
			return nil
		}
		if err := s.loadFolders(ctx, q); err != nil {
			return err
		}
		for _, id := range extra {
			fa, ok := s.byAsset[id]
			if !ok {
				continue // retired since
			}
			var first identify.Result
			if m := s.folderMemos[s.folderKey(fa.row)]; m != nil {
				first = m.first[m.at[id]]
			} else {
				first = s.firstPass(fa)
			}
			res, err := s.withFolder(ctx, q, fa, first)
			if err != nil {
				return err
			}
			hash := res.Hash()
			if s.idents[id].hash == hash {
				continue
			}
			s.stats.Considered++
			if err := s.persist(ctx, q, id, res, hash, false, nil); err != nil {
				return err
			}
		}
		return nil
	})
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
	cur, has, err := readIdent(ctx, q, assetID)
	if err != nil {
		return err
	}
	if has {
		s.idents[assetID] = cur
	} else {
		delete(s.idents, assetID)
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
	// The link paths and the release name the evidence refers to, once.
	var origins []string
	provenance := make([]string, len(res.Evidence))
	for i, ev := range res.Evidence {
		provenance[i] = compactProvenance(ev.Provenance, &origins)
	}
	originsJSON := []byte("[]")
	if len(origins) > 0 {
		originsJSON, _ = json.Marshal(origins)
	}
	id, err := q.InsertIdentification(ctx, db.InsertIdentificationParams{
		AssetID: assetID, Status: res.Status, Tier: string(res.Tier), Confidence: res.Confidence, Manual: store.Bool(manual),
		Reason: res.Reason, Summary: res.Summary, ResultHash: hash, CreatedAt: now, DecidedAt: decided, Origins: string(originsJSON),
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
	for i, ev := range res.Evidence {
		detail, _ := json.Marshal(ev.Detail)
		if ev.Detail == nil {
			detail = []byte("{}")
		}
		cands, _ := json.Marshal(ev.Readings)
		if ev.Readings == nil {
			cands = []byte("[]")
		}
		if err := q.InsertEvidence(ctx, db.InsertEvidenceParams{IdentificationID: id, Kind: ev.Kind, Provenance: provenance[i],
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
	s.idents[assetID] = currentIdent{id: id, status: res.Status, manual: manual, hash: hash, reason: res.Reason}
	s.stats.Created++
	s.stats.ByStatus[res.Status]++
	payload := map[string]any{
		"asset_id": assetID, "identification_id": id, "status": res.Status, "tier": res.Tier,
		"confidence": res.Confidence, "reason": res.Reason, "manual": manual, "refs": res.Refs,
	}
	if manual || res.Status == identify.StatusReview {
		// A person's decision, and a file that needs one, are always in
		// the log.
		return s.e.Store.Emit(ctx, q, "identification.decided", payload)
	}
	return s.emit(ctx, q, "identification.decided", payload)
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
	open, err := s.openFindings(ctx, q, assetID)
	if err != nil {
		return err
	}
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
		f               identify.SourceFinding
		claimed, actual string
		sourceID        int64
		alreadyOpen     bool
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
	if !s.whole {
		row, err := q.GetAnimeByAID(ctx, sql.NullInt64{Int64: int64(aid), Valid: true})
		if err == nil {
			s.anime[aid] = row.ID
			return row.ID, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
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
	if err := s.e.Store.Emit(ctx, q, "anime.added", map[string]any{"anime_id": id, "aid": aid, "title": title}); err != nil {
		return 0, err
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
	if id, ok, err := s.episodeID(ctx, q, animeID, ref.Kind, int64(ref.Number)); ok || err != nil {
		return id, err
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
	if err := s.loadAll(ctx); err != nil {
		return s.stats, err
	}
	s.deferFolder = true
	if err := s.capEvents(ctx); err != nil {
		return s.stats, err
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
	if err := s.consensusPass(ctx); err != nil {
		return s.stats, err
	}
	return s.stats, s.flushCapped(ctx, "reidentify")
}

// ErrNoAsset reports an unknown asset ID.
var ErrNoAsset = errors.New("importer: no such asset")

// Confirm records a person's decision that an asset is the given episodes.
// It becomes the current identification with manual=1 and status
// "confirmed"; later runs never replace it.
func (e *Engine) Confirm(ctx context.Context, assetID int64, refs []domain.EpisodeRef, note string) error {
	return e.ConfirmWith(ctx, assetID, refs, note, nil)
}

// ConfirmWith is Confirm with more to write in the same transaction: after
// runs once the decision is stored and sees it through q, and an error from
// it leaves the asset as it was. The caller uses it for what belongs to the
// decision (the percent ranges a person gave, a remembered rule), so that a
// failure cannot leave a decision without them. after may be nil.
func (e *Engine) ConfirmWith(ctx context.Context, assetID int64, refs []domain.EpisodeRef, note string, after func(q *db.Queries) error) error {
	if len(refs) == 0 {
		return errors.New("importer: confirm needs at least one episode")
	}
	return e.confirm(ctx, []Confirmation{{AssetID: assetID, Refs: refs, Note: note}}, after)
}

// Confirmation is one asset and the episodes a person gives it.
type Confirmation struct {
	AssetID int64
	Refs    []domain.EpisodeRef
	Note    string
}

// ConfirmMany records several decisions by a person, as Confirm does for
// one, in one transaction: either every asset is confirmed or none is.
func (e *Engine) ConfirmMany(ctx context.Context, items []Confirmation) error {
	for _, it := range items {
		if len(it.Refs) == 0 {
			return fmt.Errorf("importer: confirm asset %d needs at least one episode", it.AssetID)
		}
	}
	return e.confirm(ctx, items, nil)
}

// confirm stores the decisions, then runs after unless it is nil, in one
// transaction.
func (e *Engine) confirm(ctx context.Context, items []Confirmation, after func(q *db.Queries) error) error {
	s, err := e.newSession(ctx)
	if err != nil {
		return err
	}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		for _, it := range items {
			if _, err := q.GetAsset(ctx, it.AssetID); errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: %d", ErrNoAsset, it.AssetID)
			} else if err != nil {
				return err
			}
			res := manualResult(it.Refs, it.Note)
			if err := s.persist(ctx, q, it.AssetID, res, res.Hash(), true, nil); err != nil {
				return err
			}
		}
		if after == nil {
			return nil
		}
		return after(q)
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
	res := identify.Result{Status: status, Tier: domain.TierWeak, Reason: "manual_" + status, Summary: status + " by a person",
		Evidence: []identify.Evidence{{Kind: "manual", Provenance: "user", Verdict: identify.VerdictNeutral, Weight: 1,
			Detail: map[string]any{"note": note}}}}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetAsset(ctx, assetID); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %d", ErrNoAsset, assetID)
		} else if err != nil {
			return err
		}
		return s.persist(ctx, q, assetID, res, res.Hash(), true, nil)
	})
}

// ReasonReopened is the reason of a review a person asked for by undoing a
// decision, where the names alone would have given an automatic claim.
const ReasonReopened = "reopened"

// ErrNotADecision reports a reopen of an identification no person decided.
var ErrNotADecision = errors.New("importer: the identification is not a decision by a person")

// Reopen undoes a person's decision on an asset (confirmed, rejected or
// ignored): the asset goes back to review and its episode links are
// removed. The decision itself stays in the history, superseded.
//
// What the review shows is what the names say now. When they give a review
// anyway, that review is stored as the identifier's own, and a later run
// may settle it like any other. When they would give an automatic claim,
// the asset is held in review for the person who reopened it (manual, reason
// "reopened", the claim among its candidates), so that the next run does
// not apply at once what was just taken back.
func (e *Engine) Reopen(ctx context.Context, assetID int64, note string) error {
	s, err := e.newSession(ctx)
	if err != nil {
		return err
	}
	if err := s.loadLookups(ctx); err != nil {
		return err
	}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		a, err := q.GetAsset(ctx, assetID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %d", ErrNoAsset, assetID)
		} else if err != nil {
			return err
		}
		cur, has, err := s.ident(ctx, q, assetID)
		if err != nil {
			return err
		}
		if !has || !cur.manual || cur.status == identify.StatusReview {
			return ErrNotADecision
		}
		links, err := presentLinks(ctx, q, assetID)
		if err != nil {
			return err
		}
		row := assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath, size: a.Size, state: a.State, hints: a.IdentHints}
		s.judged = []assetRow{row}
		res := identify.Identify(s.input(row, links), e.Data.Index, e.Titles, s.opt)
		res, err = s.withFolder(ctx, q, folderAsset{row: row, links: links}, res)
		if err != nil {
			return err
		}
		manual := false
		if res.Status != identify.StatusReview {
			// Held for a person: the automatic claim becomes a candidate.
			was := res
			res = identify.Result{Status: identify.StatusReview, Tier: domain.TierWeak, Reason: ReasonReopened, Candidates: was.Candidates,
				Summary:  "reopened by a person; the names alone say: " + was.Summary,
				Evidence: append(append([]identify.Evidence(nil), was.Evidence...), identify.Evidence{Kind: "manual", Provenance: "user", Verdict: identify.VerdictNeutral, Weight: 1, Detail: map[string]any{"note": note, "action": "reopen", "would_be": was.Status}})}
			if len(res.Candidates) == 0 && len(was.Refs) > 0 {
				res.Candidates = []identify.Candidate{{Refs: was.Refs, SupportedBy: []string{"the names (" + was.Reason + ")"}}}
			}
			manual = true
		}
		// persist replaces a manual decision only for a manual write; the
		// reopen is the person's own act either way.
		if err := s.persistReopen(ctx, q, assetID, res, manual); err != nil {
			return err
		}
		return e.Store.Emit(ctx, q, "identification.reopened", map[string]any{"asset_id": assetID, "previous_identification_id": cur.id,
			"previous_status": cur.status, "held_for_a_person": manual})
	})
}

// presentLinks returns the library links that point at an asset now.
func presentLinks(ctx context.Context, q *db.Queries, assetID int64) ([]string, error) {
	srcs, err := q.ListAssetSourcesOfAsset(ctx, assetID)
	if err != nil {
		return nil, err
	}
	var links []string
	for _, src := range srcs {
		if src.Present != 0 {
			links = append(links, src.LinkPath)
		}
	}
	return links, nil
}

// persistReopen stores the result of a reopen over a manual decision.
func (s *session) persistReopen(ctx context.Context, q *db.Queries, assetID int64, res identify.Result, manual bool) error {
	// The identifier's own review replaces the decision: written as a
	// manual write so that persist accepts it, then handed back to the
	// identifier.
	if err := s.persist(ctx, q, assetID, res, res.Hash(), true, nil); err != nil || manual {
		return err
	}
	cur := s.idents[assetID]
	if err := q.SetIdentificationManual(ctx, db.SetIdentificationManualParams{Manual: 0, ID: cur.id}); err != nil {
		return err
	}
	cur.manual = false
	s.idents[assetID] = cur
	return nil
}
