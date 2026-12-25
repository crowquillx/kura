package acquire

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"time"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Library is what the library holds for one anime, judged under a profile.
type Library struct {
	// Have is the best present asset per episode.
	Have map[domain.EpisodeRef]quality.Existing
	// State is the same for the monitor: identified, published, at cutoff.
	State map[domain.EpisodeRef]monitor.Have
	// AcquisitionOf is the acquisition the best asset of an episode came
	// from, when it came from one.
	AcquisitionOf map[domain.EpisodeRef]int64
	InFlight      map[domain.EpisodeRef]bool
	Hashes        map[string]bool // info hashes of assets in the library
	// MissingHashes are the info hashes of assets that went missing. Such
	// a release is not "in the library": grabbing it again is the cheapest
	// way to heal a file a debrid provider dropped, and it is tried first.
	MissingHashes map[string]bool
	// ByAsset is every present asset, scored, the best one of an episode
	// and the others alike.
	ByAsset map[int64]quality.Existing
}

// replacedBy lists, each once, the acquisitions that the best assets of the
// episodes came from.
func (l Library) replacedBy(refs []domain.EpisodeRef) []int64 {
	var ids []int64
	for _, ref := range refs {
		if id, ok := l.AcquisitionOf[ref]; ok && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// attrsOfAsset returns the release attributes of an asset: the ones stored
// when it was acquired, or else what its stored name parse says.
func attrsOfAsset(releaseJSON, hintsJSON string) (release.Attrs, string) {
	h := importer.DecodeHints(hintsJSON)
	if len(h.Attrs) > 0 {
		var a release.Attrs
		if json.Unmarshal(h.Attrs, &a) == nil {
			return a, h.SeaDex
		}
	}
	// The stored parse is compact (parse.Result.Compact); a row without
	// one reads as the zero result.
	p, _ := parse.Expand(releaseJSON, "")
	return release.FromParse(p), h.SeaDex
}

// assetNames are the names the custom formats of an arr-scored profile are
// tried on for a file in the library: the folder it is in, which is the
// release name for anything a backend delivered, and the file name.
func assetNames(relPath string) []string {
	names := []string{path.Base(relPath)}
	if dir := path.Base(path.Dir(relPath)); dir != "." && dir != "/" && dir != "" {
		names = append(names, dir)
	}
	return names
}

// library reads what the library holds for an anime and scores it under a
// profile. listing may be the zero value.
func (e *Engine) library(ctx context.Context, aid int, p quality.Profile, listing seadex.Listing) (Library, error) {
	return readLibrary(ctx, e.Store.Q(), aid, p, listing)
}

// readLibrary is library on any connection. It runs once per monitor, so
// every query in it is limited to the anime or answered from an index.
func readLibrary(ctx context.Context, q *db.Queries, aid int, p quality.Profile, listing seadex.Listing) (Library, error) {
	lib := Library{Have: map[domain.EpisodeRef]quality.Existing{}, State: map[domain.EpisodeRef]monitor.Have{},
		AcquisitionOf: map[domain.EpisodeRef]int64{}, InFlight: map[domain.EpisodeRef]bool{}, Hashes: map[string]bool{}, MissingHashes: map[string]bool{}, ByAsset: map[int64]quality.Existing{}}
	rows, err := q.ListEpisodeAssets(ctx, sql.NullInt64{Int64: int64(aid), Valid: true})
	if err != nil {
		return lib, err
	}
	rootOf, err := rootsByID(ctx, q)
	if err != nil {
		return lib, err
	}
	listed := listing.Listed()
	// The files of an acquisition its backend still reports broken after a
	// recheck and a re-add do not hold their episodes: the episodes are
	// wanted, and a replacement takes the acquisition's place (Replaces),
	// so its link stays until the replacement is imported. The release is
	// not grabbed again: it was added again in place already.
	replace, err := q.ListBrokenReplacedAssets(ctx)
	if err != nil {
		return lib, err
	}
	brokenAsset := map[int64]bool{}
	for _, b := range replace {
		brokenAsset[b.AssetID] = true
	}
	brokenOf := map[domain.EpisodeRef]int64{}
	for _, r := range rows {
		if brokenAsset[r.AssetID] && r.AcquisitionID.Valid {
			if r.InfoHash != "" {
				lib.Hashes[r.InfoHash] = true
			}
			brokenOf[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(r.Kind), Number: int(r.Number)}] = r.AcquisitionID.Int64
			continue
		}
		if r.State == importer.StateMissing {
			// A missing asset does not count as having the episode, and
			// does not hold its release against being grabbed again.
			if r.InfoHash != "" {
				lib.MissingHashes[r.InfoHash] = true
			}
			continue
		}
		if r.InfoHash != "" {
			lib.Hashes[r.InfoHash] = true
		}
		ref := domain.EpisodeRef{AID: aid, Kind: domain.EpKind(r.Kind), Number: int(r.Number)}
		attrs, mark := attrsOfAsset(r.Release, r.IdentHints)
		if mark == "" && listed {
			mark = listing.Mark(r.InfoHash, []seadex.File{{Name: path.Base(r.RelPath), Length: r.Size}})
		}
		ex := quality.EvaluateExisting(p, r.AssetID, attrs, assetNames(r.RelPath), mark, listed, r.Manual != 0)
		lib.ByAsset[r.AssetID] = ex
		cur, has := lib.Have[ref]
		// The best asset: a pinned one first, then the higher score.
		if has && !(ex.Manual && !cur.Manual) && !(ex.Manual == cur.Manual && ex.Score > cur.Score) {
			continue
		}
		lib.Have[ref] = ex
		if r.AcquisitionID.Valid {
			lib.AcquisitionOf[ref] = r.AcquisitionID.Int64
		} else {
			delete(lib.AcquisitionOf, ref)
		}
		published := r.Published
		// The row's answer is for the two paths as stored. Where cleaning
		// changes the joined path, the link is looked up by the clean one.
		root := rootOf[r.StorageRootID]
		if target := importer.MediaPath(root, r.RelPath); target != root.MediaPath+"/"+r.RelPath {
			links, err := q.CountPublishedLinksTo(ctx, target)
			if err != nil {
				return lib, err
			}
			published = links > 0
		}
		lib.State[ref] = monitor.Have{Identified: true, Published: published, MeetsCutoff: ex.MeetsCutoff, Manual: ex.Manual}
	}
	for ref, id := range brokenOf {
		if _, had := lib.Have[ref]; !had {
			lib.AcquisitionOf[ref] = id
		}
	}
	// A release with any file missing is not in the library as a whole:
	// grabbing it again restores the missing files.
	for h := range lib.MissingHashes {
		delete(lib.Hashes, h)
	}
	flying, err := q.ListInFlightEpisodes(ctx, int64(aid))
	if err != nil {
		return lib, err
	}
	for _, f := range flying {
		lib.InFlight[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(f.Kind), Number: int(f.Number)}] = true
	}
	return lib, nil
}

// SameReleaseFirst moves the candidates whose info hash is that of a
// missing asset to the front, keeping the order otherwise. On a debrid
// backend the same release is usually still cached, so adding it again is
// the cheapest heal; the other candidates stay as fallbacks.
func SameReleaseFirst(cands []Candidate, missing map[string]bool) []Candidate {
	if len(missing) == 0 {
		return cands
	}
	out := make([]Candidate, 0, len(cands))
	for _, c := range cands {
		if c.InfoHash != "" && missing[c.InfoHash] {
			out = append(out, c)
		}
	}
	for _, c := range cands {
		if c.InfoHash == "" || !missing[c.InfoHash] {
			out = append(out, c)
		}
	}
	return out
}

// LibraryOf is what the library holds of an anime, scored under a profile
// (the default one when profileID is not valid). Without seaDex no SeaDex
// listing is asked for, so the answer comes from the database alone and a
// profile's SeaDex preference does not count.
func (e *Engine) LibraryOf(ctx context.Context, aid int, profileID sql.NullInt64, seaDex bool) (Library, quality.Profile, error) {
	p := e.profileOf(ctx, profileID)
	listing := seadex.Listing{AID: aid}
	if seaDex {
		listing, _ = e.listing(ctx, aid, p)
	}
	lib, err := e.library(ctx, aid, p, listing)
	return lib, p, err
}

func (e *Engine) listing(ctx context.Context, aid int, p quality.Profile) (seadex.Listing, bool) {
	if p.SeaDex == quality.SeaDexIgnore || e.SeaDex == nil {
		return seadex.Listing{AID: aid}, false
	}
	return e.SeaDex(ctx, aid)
}

// WantedOf computes the wanted episodes of a monitor from the library and,
// when Airing is set, from the air dates stored metadata gives: a missing
// episode is wanted once it aired and Settings.AirDelay has passed.
func (e *Engine) WantedOf(ctx context.Context, m db.Monitor) ([]monitor.Want, quality.Profile, Library, error) {
	w, err := e.wanted(ctx, m, e.Settings.AirDelay)
	return w.wants, w.profile, w.lib, err
}

// WantedForFeed is the wanted set an RSS sync judges a monitor's items
// against: an item in a feed was released, so an episode counts from the
// moment it aired, without Settings.AirDelay.
func (e *Engine) WantedForFeed(ctx context.Context, m db.Monitor) ([]monitor.Want, error) {
	w, err := e.wanted(ctx, m, 0)
	return w.wants, err
}

// wantedState is a monitor's wanted set with what it was computed from.
type wantedState struct {
	wants   []monitor.Want
	profile quality.Profile
	lib     Library
	input   monitor.Input
}

// Input returns the input of a monitor's wanted set without the library:
// the counts, the schedule and the clock. It reads stored metadata and the
// datasets only.
func (e *Engine) Input(ctx context.Context, m db.Monitor) (monitor.Input, error) {
	data, _, err := e.Data(ctx)
	if err != nil {
		return monitor.Input{}, err
	}
	aid := int(m.AnidbAid)
	rec, _ := data.Index.Anime(aid)
	in := monitor.Input{AID: aid, Mode: m.Mode, Last: rec.Last, AirDelay: e.Settings.AirDelay}
	_ = json.Unmarshal([]byte(m.Episodes), &in.Selected)
	_ = json.Unmarshal([]byte(m.Baseline), &in.Baseline)
	if e.Airing != nil {
		in.Schedule = e.Airing(ctx, aid)
		in.Now = e.Store.Clock()
		if t, err := store.ParseTime(m.CreatedAt); err == nil {
			in.Created = t
		}
	}
	return in, nil
}

func (e *Engine) wanted(ctx context.Context, m db.Monitor, delay time.Duration) (wantedState, error) {
	w := wantedState{profile: e.profileOf(ctx, sql.NullInt64{Int64: m.ProfileID, Valid: true})}
	in, err := e.Input(ctx, m)
	if err != nil {
		return w, err
	}
	listing, _ := e.listing(ctx, in.AID, w.profile)
	if w.lib, err = e.library(ctx, in.AID, w.profile, listing); err != nil {
		return w, err
	}
	in.Have, in.InFlight, in.AirDelay = w.lib.State, w.lib.InFlight, delay
	w.input = in
	w.wants = monitor.Wanted(in)
	return w, nil
}

// Found is one search result with everything decided about it.
type Found struct {
	Key        string             `json:"key"`
	Release    release.Release    `json:"release"`
	Resolution indexer.Resolution `json:"resolution"`
	Queries    []string           `json:"queries"`
	// Flags: seadex_best, seadex_alt, off_target, blocklisted, in_library,
	// coverage_assumed, likely_other_work, low_confidence, no_payload,
	// owned_elsewhere, chosen.
	Flags    []string         `json:"flags"`
	Decision quality.Decision `json:"decision"`
	Verdict  quality.Verdict  `json:"verdict"`
	// Chosen is true when the batch optimiser picked the release.
	Chosen bool `json:"chosen"`

	cand Candidate
}

// SearchResult is a judged search.
type SearchResult struct {
	AID        int                 `json:"aid"`
	Wanted     []domain.EpisodeRef `json:"wanted"`
	Queries    []indexer.Query     `json:"queries"`
	Candidates []Found             `json:"candidates"`
	Plan       quality.Plan        `json:"plan"`
	Failures   []indexer.Failure   `json:"failures"`
	// partial: some indexers were left out of the search.
	partial bool
	SeaDex  SeaDexStatus `json:"seadex"`
	// OwnedElsewhere is set when a reference library holds the anime or a
	// member of its franchise; OwnedPolicy is the setting that applies.
	OwnedElsewhere *library.Ownership `json:"owned_elsewhere"`
	OwnedPolicy    string             `json:"owned_elsewhere_policy"`
}

// SeaDexStatus says what SeaDex contributed to a search.
type SeaDexStatus struct {
	Used   bool `json:"used"`
	Listed bool `json:"listed"`
}

// averageRuntime is the average length of the episodes of a coverage whose
// length is known, rounded to the minute; 0 when none is.
func averageRuntime(runtimes map[domain.EpisodeRef]int, coverage []domain.EpisodeRef) int {
	sum, n := 0, 0
	for _, ref := range coverage {
		if m := runtimes[ref]; m > 0 {
			sum, n = sum+m, n+1
		}
	}
	if n == 0 {
		return 0
	}
	return max((sum+n/2)/n, 1)
}

// Judge evaluates search results for one anime against a profile and the
// library, and plans which to take. It is the one admission path: the
// scheduled search, the RSS sync and the interactive search all use it.
func (e *Engine) Judge(ctx context.Context, aid int, results []indexer.Result, wanted []domain.EpisodeRef, p quality.Profile, lib Library) (SearchResult, error) {
	out := SearchResult{AID: aid, Wanted: wanted, Candidates: []Found{}, Failures: []indexer.Failure{}, Queries: []indexer.Query{}}
	if out.Wanted == nil {
		out.Wanted = []domain.EpisodeRef{}
	}
	listing, used := e.listing(ctx, aid, p)
	out.SeaDex = SeaDexStatus{Used: used, Listed: used && listing.Listed()}
	blocked, err := e.blocked(ctx)
	if err != nil {
		return out, err
	}
	e.Settings.defaults()
	out.OwnedPolicy = e.Settings.OwnedElsewhere
	if out.OwnedElsewhere, err = e.ownedBy(ctx, aid); err != nil {
		return out, err
	}
	p.Normalize()
	year := 0
	if e.Facts != nil {
		year, _ = e.Facts(ctx, aid)
	}
	var runtimes map[domain.EpisodeRef]int
	if e.Runtimes != nil && p.Size.PerMinute() {
		runtimes = e.Runtimes(ctx, aid)
	}
	// Ownership of every anime a result resolves to, asked once each.
	ownedOf := map[int]*library.Ownership{aid: out.OwnedElsewhere}
	cands := make([]quality.Candidate, 0, len(results))
	// The mapping data is read only when a SeaDex record has to be resolved.
	var (
		data   *datasets.Loaded
		titles *identify.TitleIndex
	)
	for _, r := range results {
		rel, res := r.Release, r.Resolution
		mark := ""
		if used {
			mark = listing.MarkRelease(&rel)
			// A result that is, by info hash, a SeaDex torrent record is
			// described from the record's file list, not from what the
			// indexer said about it.
			if t, ok := listing.Record(rel.InfoHash); ok {
				if data == nil {
					if data, titles, err = e.Data(ctx); err != nil {
						return out, err
					}
				}
				if over, ok := seadexOverlay(&rel, t, aid, wanted, data.Index, titles); ok {
					res = over
				}
			}
		}
		// The guards against another work of the same name, with what
		// stored metadata knows about the anime: the resolver applied them
		// only as far as the title index knew the year (an RSS item is
		// resolved with no search context). A SeaDex pick is the anime.
		if mark == "" && !res.OffTarget && (res.AID == 0 || res.AID == aid) {
			seriesYear := 0
			if e.Facts != nil && res.SeriesAID != 0 && rel.Parsed.Year > 0 {
				seriesYear, _ = e.Facts(ctx, res.SeriesAID)
			}
			indexer.Recheck(&res, &rel, year, seriesYear)
			// A web release taken to be the whole run on the strength of
			// its title needs somebody to vouch for it.
			indexer.WebBatchPolicy(&res, &rel, p.Groups.Known(rel.Attrs.Group.Value), false)
		}
		f := Found{Key: rel.Key(), Release: rel, Resolution: res, Queries: r.Queries, Flags: []string{}}
		if res.Reason == indexer.ReasonOtherWork || res.Reason == indexer.ReasonWebBatch {
			f.Flags = append(f.Flags, "likely_other_work")
		}
		if f.Queries == nil {
			f.Queries = []string{}
		}
		shown := rel.Title
		if rel.DisplayTitle != "" {
			shown = rel.DisplayTitle
		}
		// The custom formats of an arr-scored profile are tried on the
		// indexer's title and on the file name the release was described
		// from; never on the display title, which Kura wrote.
		matchTitles := []string{rel.Title}
		if rel.FileName != "" {
			matchTitles = append(matchTitles, rel.FileName)
		}
		qc := quality.Candidate{Key: f.Key, Title: shown, MatchTitles: matchTitles, Attrs: rel.Attrs, Size: rel.Size, Indexer: rel.Indexer,
			Coverage: res.Coverage, SeaDex: mark, SeaDexListed: out.SeaDex.Listed, RuntimeMinutes: averageRuntime(runtimes, res.Coverage)}
		switch mark {
		case seadex.MarkBest:
			f.Flags = append(f.Flags, "seadex_best")
		case seadex.MarkAlt:
			f.Flags = append(f.Flags, "seadex_alt")
		}
		// A release is off target when it resolves to another anime than
		// the one this judgement is for.
		if res.OffTarget || (res.AID != 0 && res.AID != aid) {
			qc.OffTarget = true
			f.Flags = append(f.Flags, "off_target")
		}
		for _, k := range rel.BlockKeys() {
			if b, ok := blocked[k]; ok {
				qc.Blocklisted, qc.BlockReason = true, b.Reason
			}
		}
		if qc.Blocklisted {
			f.Flags = append(f.Flags, "blocklisted")
		}
		c := Candidate{Key: f.Key, Title: rel.Title, DisplayTitle: rel.DisplayTitle, Protocol: rel.Protocol, InfoHash: rel.InfoHash, Magnet: rel.Magnet, DownloadURL: rel.DownloadURL,
			GUID: rel.GUID, InfoURL: rel.InfoURL, Indexer: rel.Indexer, IndexerID: rel.IndexerID, Size: rel.Size, Files: rel.Files, Attrs: rel.Attrs,
			Coverage: res.Coverage, Confidence: res.Confidence, SeaDex: mark, SeaDexListed: out.SeaDex.Listed}
		inLibrary := rel.InfoHash != "" && lib.Hashes[rel.InfoHash]
		// inFlight: an acquisition of this release exists and has not
		// reached the library yet. It is in_library as well, which is what
		// makes the release ungrabbable; in_flight only tells a person why.
		inFlight := false
		if rel.InfoHash != "" && !inLibrary {
			if a, err := e.Store.Q().GetLiveAcquisitionByHash(ctx, rel.InfoHash); err == nil {
				inLibrary, inFlight = true, a.State != StAvailable
			} else if !errors.Is(err, sql.ErrNoRows) {
				return out, err
			}
		}
		_, perr := c.payload()
		switch {
		case inLibrary:
			f.Flags = append(f.Flags, "in_library")
			if inFlight {
				f.Flags = append(f.Flags, "in_flight")
			}
			qc.NotGrabbable = "the release is in the library, or on its way, already"
		case perr != nil:
			f.Flags = append(f.Flags, "no_payload")
			qc.NotGrabbable = perr.Error()
		case len(res.Coverage) > 0 && res.Confidence < e.Settings.MinConfidence:
			f.Flags = append(f.Flags, "low_confidence")
			qc.NotGrabbable = fmt.Sprintf("the episode coverage is a guess (confidence %.2f, below %.2f); a person can grab it from an interactive search",
				res.Confidence, e.Settings.MinConfidence)
		}
		if res.Assumed {
			f.Flags = append(f.Flags, "coverage_assumed")
		}
		target := aid
		if res.AID != 0 {
			target = res.AID
		}
		owned, asked := ownedOf[target]
		if !asked {
			if owned, err = e.ownedBy(ctx, target); err != nil {
				return out, err
			}
			ownedOf[target] = owned
		}
		if owned != nil {
			// Marked under every policy; held back from the automatic
			// plan only under "refuse". A person can still grab it from
			// an interactive search, with an explicit override.
			f.Flags = append(f.Flags, "owned_elsewhere")
			if e.refusesOwned() && qc.NotGrabbable == "" {
				qc.NotGrabbable = ownedText(target, owned) + "; a person can override this from an interactive search"
			}
		}
		f.cand = c
		cands = append(cands, qc)
		out.Candidates = append(out.Candidates, f)
	}
	out.Plan = quality.Optimise(p, cands, wanted, lib.Have)
	for i := range out.Candidates {
		s := out.Plan.Scored[i]
		f := &out.Candidates[i]
		f.Decision, f.Verdict = s.Decision, s.Verdict
		f.cand.Score, f.cand.Decision = s.Decision.Score, s.Decision
	}
	for _, ch := range out.Plan.Chosen {
		out.Candidates[ch.Index].Chosen = true
		out.Candidates[ch.Index].Flags = append(out.Candidates[ch.Index].Flags, "chosen")
	}
	return out, nil
}

// Search plans and runs the queries for an anime and judges the results.
func (e *Engine) Search(ctx context.Context, aid int, wanted []domain.EpisodeRef, p quality.Profile, lib Library) (SearchResult, error) {
	return e.search(ctx, aid, wanted, p, lib, nil, "")
}

// SearchOnly is Search with the query plan limited as
// indexer.PlanOptions.Only says: indexer.OnlyBatch asks only the batch
// queries, indexer.OnlyEpisodes only the per-episode ones, "" both.
func (e *Engine) SearchOnly(ctx context.Context, aid int, wanted []domain.EpisodeRef, p quality.Profile, lib Library, only string) (SearchResult, error) {
	return e.search(ctx, aid, wanted, p, lib, nil, only)
}

// search is Search over the indexers keep accepts (all when nil), with the
// plan limited as indexer.PlanOptions.Only says.
func (e *Engine) search(ctx context.Context, aid int, wanted []domain.EpisodeRef, p quality.Profile, lib Library, keep func(*indexer.Client) bool, only string) (SearchResult, error) {
	data, titles, err := e.Data(ctx)
	if err != nil {
		return SearchResult{}, err
	}
	all, err := e.Indexers(ctx)
	if err != nil {
		return SearchResult{}, err
	}
	clients := all
	if keep != nil {
		clients = nil
		for _, c := range all {
			if keep(c) {
				clients = append(clients, c)
			}
		}
	}
	var source indexer.TitleSource = indexer.IndexTitles{Index: data.Index}
	if e.SearchTitles != nil {
		source = e.SearchTitles(ctx, data)
	}
	queries := indexer.Plan(aid, source, wanted, data.Index, indexer.PlanOptions{MaxQueries: e.Settings.MaxQueries, Only: only})
	sc := &identify.Context{AID: aid, Wanted: wanted}
	if e.Facts != nil {
		// What stored metadata knows about the anime, for the resolver's
		// guards against another work of the same name. Read here, once:
		// the resolver looks nothing up.
		sc.Year, sc.Episodes = e.Facts(ctx, aid)
	}
	results, failures, err := indexer.Search(ctx, clients, queries, sc, data.Index, titles)
	if err != nil {
		return SearchResult{}, err
	}
	out, err := e.Judge(ctx, aid, results, wanted, p, lib)
	if queries != nil {
		out.Queries = queries
	}
	if failures != nil {
		out.Failures = failures
	}
	out.partial = len(clients) < len(all)
	return out, err
}

// GrabInput creates one acquisition.
type GrabInput struct {
	AID       int
	MonitorID int64
	ProfileID int64
	// Candidates are the release to take and its fallbacks, best first.
	Candidates []Candidate
	// Claims are the episodes the acquisition is for.
	Claims []domain.EpisodeRef
	Action string // grab, upgrade or manual
	Cause  string
	// Replaces are acquisitions whose episodes this one improves; they are
	// marked replacement_pending.
	Replaces []int64
	// OverrideOwned is a person's explicit decision to grab an anime that
	// a reference library holds although the policy is "refuse".
	OverrideOwned bool
}

// Grab records an acquisition in state pending and claims its episodes. The
// claim is a unique index over (anime, episode) for acquisitions that are in
// flight: a second grab for an episode that is already on its way fails with
// ErrDuplicate and writes nothing.
func (e *Engine) Grab(ctx context.Context, in GrabInput) (int64, error) {
	if len(in.Candidates) == 0 || len(in.Claims) == 0 {
		return 0, errors.New("acquire: a grab needs a release and at least one episode")
	}
	first := in.Candidates[0]
	stored := append([]Candidate(nil), in.Candidates...)
	if e.SealPayload != nil {
		for i := range stored {
			var err error
			if stored[i].Magnet, err = e.SealPayload(stored[i].Magnet); err != nil {
				return 0, err
			}
			if stored[i].DownloadURL, err = e.SealPayload(stored[i].DownloadURL); err != nil {
				return 0, err
			}
		}
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return 0, err
	}
	if in.Action == "" {
		in.Action = quality.ActionGrab
	}
	// The one place every grab passes: an anime a reference library holds
	// is not grabbed under "refuse" unless a person said so.
	e.Settings.defaults()
	owned, err := e.ownedBy(ctx, in.AID)
	if err != nil {
		return 0, err
	}
	if owned != nil && e.refusesOwned() && !in.OverrideOwned {
		return 0, fmt.Errorf("%w: %s", ErrOwnedElsewhere, ownedText(in.AID, owned))
	}
	var id int64
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		now := e.Store.Now()
		var err error
		id, err = q.InsertAcquisition(ctx, db.InsertAcquisitionParams{AnidbAid: int64(in.AID), MonitorID: store.NullInt(in.MonitorID), ProfileID: store.NullInt(in.ProfileID),
			Ownership: Managed, State: StPending, Protocol: first.Protocol, Title: first.Shown(), Candidates: string(raw), Score: int64(first.Score),
			Action: in.Action, CreatedAt: now, UpdatedAt: now})
		if err != nil {
			return err
		}
		for _, ref := range release.SortRefs(append([]domain.EpisodeRef(nil), in.Claims...)) {
			if err := q.InsertAcquisitionEpisode(ctx, db.InsertAcquisitionEpisodeParams{AcquisitionID: id, AnidbAid: int64(ref.AID), Kind: string(ref.Kind), Number: int64(ref.Number), InFlight: 1}); err != nil {
				if isUnique(err) {
					return ErrDuplicate
				}
				return err
			}
		}
		detail := map[string]any{"action": in.Action, "episodes": len(in.Claims), "candidates": len(in.Candidates), "score": first.Score}
		if owned != nil {
			detail["owned_elsewhere"] = owned
			detail["owned_elsewhere_override"] = in.OverrideOwned
			if err := e.Store.Emit(ctx, q, "acquisition.owned_elsewhere", map[string]any{"acquisition_id": id, "aid": in.AID, "root": owned.Root,
				"show_folder": owned.ShowFolder, "via_aid": owned.ViaAID, "relation": owned.Relation, "policy": e.Settings.OwnedElsewhere,
				"override": in.OverrideOwned}); err != nil {
				return err
			}
		}
		rawDetail, _ := json.Marshal(detail)
		if err := q.InsertAcquisitionHistory(ctx, db.InsertAcquisitionHistoryParams{AcquisitionID: id, Ts: now, FromState: "", ToState: StPending, Cause: in.Cause, Detail: string(rawDetail)}); err != nil {
			return err
		}
		if err := e.Store.Emit(ctx, q, "acquisition.transition", map[string]any{"acquisition_id": id, "aid": in.AID, "from": "", "to": StPending,
			"cause": in.Cause, "title": first.Shown()}); err != nil {
			return err
		}
		for _, old := range in.Replaces {
			a, err := q.GetAcquisition(ctx, old)
			if err != nil || !CanTransition(a.State, StReplacementPending) {
				continue
			}
			if err := e.transition(ctx, q, &a, StReplacementPending, "upgrade_in_flight", map[string]any{"by": id}); err != nil && !errors.Is(err, ErrStale) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	e.wake(ctx, id)
	return id, nil
}

// GrabPlan turns the optimiser's choices into acquisitions. A choice whose
// episodes are already in flight is skipped, not an error.
func (e *Engine) GrabPlan(ctx context.Context, res SearchResult, monitorID, profileID int64, lib Library, cause string) (created []int64, skipped int, err error) {
	for _, ch := range res.Plan.Chosen {
		in := GrabInput{AID: res.AID, MonitorID: monitorID, ProfileID: profileID, Claims: ch.Covers, Action: ch.Action, Cause: cause,
			Candidates: []Candidate{res.Candidates[ch.Index].cand}}
		for _, alt := range ch.Alternatives {
			in.Candidates = append(in.Candidates, res.Candidates[alt].cand)
		}
		in.Candidates = SameReleaseFirst(in.Candidates, lib.MissingHashes)
		in.Replaces = lib.replacedBy(ch.Covers)
		id, gerr := e.Grab(ctx, in)
		switch {
		case errors.Is(gerr, ErrDuplicate), errors.Is(gerr, ErrOwnedElsewhere):
			skipped++
		case gerr != nil:
			return created, skipped, gerr
		default:
			created = append(created, id)
		}
	}
	return created, skipped, nil
}

// GrabFound grabs one result of an interactive search because a person
// asked for it. The profile is advisory here: a rejected release may be
// grabbed, as long as it can be downloaded and resolves to episodes.
//
// An anime that a reference library holds needs overrideOwned under the
// "refuse" policy; without it the grab fails with ErrOwnedElsewhere.
func (e *Engine) GrabFound(ctx context.Context, res SearchResult, key string, profileID int64, lib Library, overrideOwned bool) (int64, error) {
	for _, f := range res.Candidates {
		if f.Key != key {
			continue
		}
		if slices.Contains(f.Flags, "in_library") {
			return 0, fmt.Errorf("%w: the release is in the library, or on its way, already", ErrNotAllowed)
		}
		// The search may be minutes old: look again.
		if f.cand.InfoHash != "" {
			if _, err := e.Store.Q().GetLiveAcquisitionByHash(ctx, f.cand.InfoHash); err == nil {
				return 0, fmt.Errorf("%w: the release is in the library, or on its way, already", ErrNotAllowed)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return 0, err
			}
		}
		if _, err := f.cand.payload(); err != nil {
			return 0, fmt.Errorf("%w: %v", ErrNotAllowed, err)
		}
		if len(f.cand.Coverage) == 0 {
			return 0, fmt.Errorf("%w: the release resolves to no episode", ErrNotAllowed)
		}
		aid := f.cand.Coverage[0].AID
		in := GrabInput{AID: aid, ProfileID: profileID, Candidates: []Candidate{f.cand}, Claims: f.cand.Coverage, Action: "manual", Cause: "grabbed by a person",
			OverrideOwned: overrideOwned}
		in.Replaces = lib.replacedBy(f.cand.Coverage)
		return e.Grab(ctx, in)
	}
	return 0, fmt.Errorf("%w: no such search result", ErrNotAllowed)
}

// What a monitor search looks for (SearchOptions.Want).
const (
	WantAll      = "all"
	WantMissing  = "missing"
	WantUpgrades = "upgrades"
)

// ValidWant reports whether w names what a search may look for.
func ValidWant(w string) bool { return w == WantAll || w == WantMissing || w == WantUpgrades }

// SearchOptions adjust one monitor search.
type SearchOptions struct {
	// Force skips the floor between two searches of the monitor.
	Force bool
	// Want limits the search to the episodes wanted as missing or as
	// upgrades; "" or WantAll takes both. A search limited so that it has
	// nothing to look for sends nothing and is not recorded on the monitor.
	Want string
	// Indexers, when set, limits the indexers asked.
	Indexers func(c *indexer.Client) bool
	// Cause is written into the history of what is grabbed; "monitor
	// search" when empty.
	Cause string
}

// SearchReport is the stored outcome of one monitor search.
type SearchReport struct {
	MonitorID  int64             `json:"monitor_id"`
	AID        int               `json:"aid"`
	Want       string            `json:"want,omitempty"`
	Cause      string            `json:"cause,omitempty"`
	Skipped    string            `json:"skipped,omitempty"`
	Wanted     int               `json:"wanted"`
	InFlight   int               `json:"in_flight"`
	Queries    int               `json:"queries"`
	Candidates int               `json:"candidates"`
	Accepted   int               `json:"accepted"`
	Grabbed    []int64           `json:"grabbed"`
	Duplicates int               `json:"duplicates_prevented"`
	Uncovered  int               `json:"uncovered"`
	Failures   []indexer.Failure `json:"failures"`
	Reasons    []string          `json:"explanation"`
	// OwnedElsewhere is set when the search was skipped because a
	// reference library holds the anime or its franchise.
	OwnedElsewhere *library.Ownership `json:"owned_elsewhere,omitempty"`
	// Pack is the last search for packs of the anime, carried from one
	// report to the next.
	Pack *PackSearch `json:"pack_search,omitempty"`
}

// PackSearch is the outcome of a search for season packs and batches.
type PackSearch struct {
	At string `json:"at"`
	// Found: the plan chose a release that covers more than one episode.
	Found bool `json:"found"`
}

func (p *PackSearch) at() time.Time {
	t, _ := store.ParseTime(p.At)
	return t
}

// packFirst reports whether a search should look for packs first: the
// anime has finished airing and at least Settings.PackMin regular episodes
// are missing and grabbable.
func (e *Engine) packFirst(w wantedState, grabbable []domain.EpisodeRef) bool {
	if e.Settings.PackMin <= 0 || !w.input.Schedule.Finished {
		return false
	}
	can := map[domain.EpisodeRef]bool{}
	for _, ref := range grabbable {
		can[ref] = true
	}
	n := 0
	for _, x := range w.wants {
		if x.Reason == monitor.ReasonMissing && x.Ref.Kind == domain.KindRegular && can[x.Ref] {
			n++
		}
	}
	return n >= e.Settings.PackMin
}

// RunMonitorSearch searches for the wanted episodes of one monitor and
// grabs what the plan chooses. Unless force is set it does nothing when the
// monitor was searched less than Settings.SearchFloor ago.
func (e *Engine) RunMonitorSearch(ctx context.Context, monitorID int64, force bool) (SearchReport, error) {
	return e.RunMonitorSearchWith(ctx, monitorID, SearchOptions{Force: force})
}

// RunMonitorSearchWith is RunMonitorSearch with options.
func (e *Engine) RunMonitorSearchWith(ctx context.Context, monitorID int64, opt SearchOptions) (SearchReport, error) {
	e.Settings.defaults()
	force := opt.Force
	if opt.Cause == "" {
		opt.Cause = "monitor search"
	}
	if opt.Want == WantAll {
		opt.Want = ""
	}
	rep := SearchReport{MonitorID: monitorID, Want: opt.Want, Cause: opt.Cause, Grabbed: []int64{}, Failures: []indexer.Failure{}, Reasons: []string{}}
	m, err := e.Store.Q().GetMonitor(ctx, monitorID)
	if err != nil {
		return rep, err
	}
	rep.AID = int(m.AnidbAid)
	switch {
	case m.Enabled == 0:
		rep.Skipped = "the monitor is disabled"
		return rep, nil
	case m.Mode == monitor.ModeNone:
		rep.Skipped = "mode none"
		return rep, nil
	}
	if !force && m.LastSearchAt.Valid {
		if last, err := store.ParseTime(m.LastSearchAt.String); err == nil && !monitor.Due(last, e.Store.Clock(), e.Settings.SearchFloor) {
			rep.Skipped = "searched less than the floor ago"
			return rep, nil
		}
	}
	if ok, err := e.CanSubmit(ctx); err != nil {
		return rep, err
	} else if !ok {
		rep.Skipped = "no enabled backend takes submissions"
		return rep, nil
	}
	if owned, err := e.ownedBy(ctx, rep.AID); err != nil {
		return rep, err
	} else if owned != nil && e.refusesOwned() {
		// Recorded on the monitor, so a person sees why nothing is grabbed.
		// No query is sent.
		rep.Skipped, rep.OwnedElsewhere = ownedText(rep.AID, owned), owned
		raw, _ := json.Marshal(rep)
		if err := e.Store.Q().SetMonitorSearched(ctx, db.SetMonitorSearchedParams{LastSearchAt: store.NullString(e.Store.Now()), LastSearch: string(raw), ID: m.ID}); err != nil {
			return rep, err
		}
		return rep, e.Store.Emit(ctx, e.Store.Q(), "monitor.skipped", map[string]any{"monitor_id": m.ID, "aid": rep.AID, "reason": "owned_elsewhere",
			"root": owned.Root, "show_folder": owned.ShowFolder, "via_aid": owned.ViaAID, "relation": owned.Relation})
	}
	w, err := e.wanted(ctx, m, e.Settings.AirDelay)
	if err != nil {
		return rep, err
	}
	wants, p, lib := w.wants, w.profile, w.lib
	if opt.Want != "" {
		reason := monitor.ReasonMissing
		if opt.Want == WantUpgrades {
			reason = monitor.ReasonUpgrade
		}
		kept := wants[:0:0]
		for _, x := range wants {
			if x.Reason == reason {
				kept = append(kept, x)
			}
		}
		wants = kept
	}
	rep.Wanted = len(wants)
	grabbable := monitor.Grabbable(wants)
	rep.InFlight = len(wants) - len(grabbable)
	if opt.Want != "" && len(grabbable) == 0 {
		rep.Skipped = "nothing of that kind is wanted"
		return rep, nil
	}
	var prev SearchReport
	_ = json.Unmarshal([]byte(m.LastSearch), &prev)
	rep.Pack = prev.Pack
	pass := func(wanted []domain.EpisodeRef, only string) (SearchResult, error) {
		res, err := e.search(ctx, rep.AID, wanted, p, lib, opt.Indexers, only)
		if err != nil {
			return res, err
		}
		rep.Queries += len(res.Queries)
		rep.Candidates += len(res.Candidates)
		rep.Failures = append(rep.Failures, res.Failures...)
		rep.Uncovered = len(res.Plan.Uncovered)
		rep.Reasons = append(rep.Reasons, res.Plan.Explanation...)
		for _, c := range res.Candidates {
			if c.Decision.Accepted {
				rep.Accepted++
			}
		}
		grabbed, dup, err := e.GrabPlan(ctx, res, m.ID, m.ProfileID, lib, opt.Cause)
		rep.Grabbed = append(rep.Grabbed, grabbed...)
		rep.Duplicates += dup
		return res, err
	}
	switch {
	case len(grabbable) == 0:
	case e.packFirst(w, grabbable):
		// A finished anime with several regular episodes missing: season
		// packs and batches first, single episodes only for what no
		// acceptable pack covers. A pack search that found nothing is not
		// repeated for Settings.PackRetry; meanwhile only single episodes
		// are searched for.
		if last := rep.Pack; last != nil && !last.Found && e.Store.Clock().Sub(last.at()) < e.Settings.PackRetry {
			rep.Reasons = append(rep.Reasons, "no acceptable pack was found on "+last.At+"; single episodes only until the pack search is tried again")
			if _, err := pass(grabbable, indexer.OnlyEpisodes); err != nil {
				return rep, err
			}
			break
		}
		res, err := pass(grabbable, indexer.OnlyBatch)
		if err != nil {
			return rep, err
		}
		found := false
		for _, ch := range res.Plan.Chosen {
			found = found || len(ch.Covers) > 1
		}
		// An indexer that was left out or did not answer may list one: only
		// a search that every indexer answered says there is no pack.
		if found || (len(res.Failures) == 0 && !res.partial) {
			rep.Pack = &PackSearch{At: e.Store.Now(), Found: found}
		}
		// What the pack search left: single episodes, or, after a pack,
		// the usual plan for the few it did not cover.
		if rest := res.Plan.Uncovered; len(rest) > 0 {
			only := indexer.OnlyEpisodes
			if found {
				only = ""
			}
			if _, err := pass(rest, only); err != nil {
				return rep, err
			}
		}
	default:
		if _, err := pass(grabbable, ""); err != nil {
			return rep, err
		}
	}
	raw, _ := json.Marshal(rep)
	if err := e.Store.Q().SetMonitorSearched(ctx, db.SetMonitorSearchedParams{LastSearchAt: store.NullString(e.Store.Now()), LastSearch: string(raw), ID: m.ID}); err != nil {
		return rep, err
	}
	return rep, e.Store.Emit(ctx, e.Store.Q(), "monitor.searched", map[string]any{"monitor_id": m.ID, "aid": rep.AID, "wanted": rep.Wanted,
		"candidates": rep.Candidates, "grabbed": len(rep.Grabbed)})
}

// RSSIndexer is the outcome of one indexer's feed in an RSS sync.
type RSSIndexer struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Items   int    `json:"items"`
	Matched int    `json:"matched"`
	Grabbed int    `json:"grabbed"`
	Error   string `json:"error,omitempty"`
}

// RSSReport is the outcome of an RSS sync.
type RSSReport struct {
	Indexers   []RSSIndexer `json:"indexers"`
	Items      int          `json:"items"`
	Resolved   int          `json:"resolved"`
	Matched    int          `json:"matched_monitored_anime"`
	Grabbed    []int64      `json:"grabbed"`
	Duplicates int          `json:"duplicates_prevented"`
	// OwnedElsewhere counts the items of monitored anime that were passed
	// over because a reference library holds the anime or its franchise.
	OwnedElsewhere int `json:"owned_elsewhere_skipped"`
}

// RSSSync reads the feed of every indexer that offers one, resolves every
// item to AniDB coordinates without a search context, and judges the items
// of each monitored anime against that monitor's wanted episodes with the
// same admission path a search uses.
func (e *Engine) RSSSync(ctx context.Context, rssOf func(c *indexer.Client) bool) (RSSReport, error) {
	e.Settings.defaults()
	rep := RSSReport{Indexers: []RSSIndexer{}, Grabbed: []int64{}}
	if ok, err := e.CanSubmit(ctx); err != nil || !ok {
		return rep, err
	}
	data, titles, err := e.Data(ctx)
	if err != nil {
		return rep, err
	}
	clients, err := e.Indexers(ctx)
	if err != nil {
		return rep, err
	}
	byKey := map[string]*indexer.Result{}
	var order []string
	from := map[string]int{} // release key -> index into rep.Indexers
	for _, c := range clients {
		if rssOf != nil && !rssOf(c) {
			continue
		}
		cfg := c.Config()
		row := RSSIndexer{ID: cfg.ID, Name: cfg.Name}
		items, err := c.RSS(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return rep, ctx.Err()
			}
			row.Error = err.Error()
		}
		row.Items = len(items)
		rep.Items += len(items)
		for _, it := range items {
			if _, seen := byKey[it.Key()]; !seen {
				from[it.Key()] = len(rep.Indexers)
			}
			indexer.Merge(byKey, &order, it, "rss")
		}
		rep.Indexers = append(rep.Indexers, row)
	}
	results := indexer.Finish(byKey, order, nil, data.Index, titles)
	perAnime := map[int][]indexer.Result{}
	for _, r := range results {
		if len(r.Resolution.Coverage) > 0 && r.Resolution.AID != 0 {
			rep.Resolved++
			perAnime[r.Resolution.AID] = append(perAnime[r.Resolution.AID], r)
		}
	}
	monitors, err := e.Store.Q().ListMonitors(ctx)
	if err != nil {
		return rep, err
	}
	for _, m := range monitors {
		list := perAnime[int(m.AnidbAid)]
		if m.Enabled == 0 || m.Mode == monitor.ModeNone || len(list) == 0 {
			continue
		}
		rep.Matched += len(list)
		for _, r := range list {
			rep.Indexers[from[r.Release.Key()]].Matched++
		}
		// RSS never grabs an anime a reference library holds while the
		// policy is "refuse": nobody is there to override.
		if owned, err := e.ownedBy(ctx, int(m.AnidbAid)); err != nil {
			return rep, err
		} else if owned != nil && e.refusesOwned() {
			rep.OwnedElsewhere += len(list)
			continue
		}
		// An item in the feed was released: the episode is taken from the
		// moment it aired, without the delay a search waits.
		w, err := e.wanted(ctx, m, 0)
		if err != nil {
			return rep, err
		}
		p, lib := w.profile, w.lib
		grabbable := monitor.Grabbable(w.wants)
		if len(grabbable) == 0 {
			continue
		}
		res, err := e.Judge(ctx, int(m.AnidbAid), list, grabbable, p, lib)
		if err != nil {
			return rep, err
		}
		created, dup, err := e.GrabPlan(ctx, res, m.ID, m.ProfileID, lib, "rss sync")
		if err != nil {
			return rep, err
		}
		rep.Duplicates += dup
		rep.Grabbed = append(rep.Grabbed, created...)
		for _, ch := range res.Plan.Chosen {
			rep.Indexers[from[res.Candidates[ch.Index].Key]].Grabbed++
		}
	}
	now := e.Store.Now()
	for _, row := range rep.Indexers {
		if err := e.Store.Q().SetIndexerRSS(ctx, db.SetIndexerRSSParams{RssLastAt: store.NullString(now), RssLastError: row.Error, RssLastItems: int64(row.Items),
			RssLastMatched: int64(row.Matched), RssLastGrabbed: int64(row.Grabbed), ID: row.ID}); err != nil {
			return rep, err
		}
	}
	sort.Slice(rep.Grabbed, func(i, j int) bool { return rep.Grabbed[i] < rep.Grabbed[j] })
	return rep, e.Store.Emit(ctx, e.Store.Q(), "rss.synced", map[string]any{"items": rep.Items, "resolved": rep.Resolved, "matched": rep.Matched, "grabbed": len(rep.Grabbed)})
}
