// Package identify decides which AniDB episodes a file is, from names alone.
//
// Identify is a pure function of its Input, a mapping.Index and a
// TitleIndex: no I/O, no clock, no randomness. Evidence producers each return
// named evidence with provenance and the episode sets they could mean; one
// deterministic rule, described in README.md, turns the evidence into a
// decision and explains it in Result.Summary.
package identify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/release"
)

// Statuses an identification can have. Identify itself returns only auto,
// review and ignored; the others are set by a person.
const (
	StatusAuto      = "auto"
	StatusReview    = "review"
	StatusConfirmed = "confirmed"
	StatusRejected  = "rejected"
	StatusIgnored   = "ignored"
)

// Evidence kinds.
const (
	KindIDTag            = "id_tag"
	KindLibraryNumbering = "library_numbering"
	KindLibraryAbsolute  = "library_absolute"
	KindReleaseNumbering = "release_numbering"
	KindTitleMatch       = "title_match"
	KindReleaseTags      = "release_tags"
	KindMatchRule        = "match_rule"
	// KindAniDBFile is an AniDB file record that matched the file's exact
	// size and an ED2K hash an external index supplied. It is positional
	// and authoritative, and the only evidence that gives tier "verified".
	// Kura did not read the file: wherever it is shown it carries the label
	// LabelHashFromIndex.
	KindAniDBFile = "anidb_file"
	// KindSizePlausibility compares the file size with the number of regular
	// episodes the names claim. It is never positional and never supports a
	// claim: it is neutral, or it conflicts.
	KindSizePlausibility = "size_plausibility"
	// KindSearchContext is the search a release was found by: which anime
	// the query was for. It names an anime, never an episode: it can break
	// a tie between anime and it counts as a second account of the anime,
	// and it never chooses between two episodes.
	KindSearchContext = "search_context"
	// KindManifestMatch is an exact name-and-size correspondence between
	// the file and a file list a catalogue publishes for a release (SeaDex,
	// an external index). It ties the file to the catalogue's anime. It is
	// not a content check and never yields tier "verified". An entry
	// matched by size alone (ManifestEntry.MatchedBy "size") also lends its
	// name to a file whose own name is obfuscated; see Input.Manifest.
	KindManifestMatch = "manifest_match"
	// KindGrabCoverage is the episode an acquisition was grabbed for, given
	// to the acquisition's only video file when no name of the file carries
	// an episode (a usenet file with an obfuscated name, a film without a
	// number). It is positional only in that case: the acquisition has
	// exactly one video file (Input.GrabFiles) and the grab covered exactly
	// one episode (Context.Wanted). It never applies when any name of the
	// file gives an episode, so it never overrules or contradicts a name,
	// and it never chooses between two episodes. Its claim is tier
	// "inferred" at ConfGrab.
	KindGrabCoverage = "grab_coverage"
)

// MatchedBySize is the value of ManifestEntry.MatchedBy for an entry found
// by exact byte length alone.
const MatchedBySize = "size"

// Verdicts of one piece of evidence relative to the decision.
const (
	VerdictSupports  = "supports"
	VerdictConflicts = "conflicts"
	VerdictNeutral   = "neutral"
)

// Review reasons. They are stable codes, used to group the review queue.
const (
	ReasonPositionalConflict = "positional_conflict" // two names point at different real episodes
	ReasonAmbiguousAnime     = "ambiguous_anime"     // candidates in more than one anime, no tie-breaker
	ReasonAmbiguousEpisode   = "ambiguous_episode"   // several readings inside one anime
	ReasonNoAnime            = "no_anime_candidate"  // no ID tag, rule or title match
	ReasonNoNumber           = "no_episode_number"   // an anime is known but no name carries a usable number
	ReasonUnmapped           = "unmapped_numbering"  // numbers were found but resolve to no real episode
	ReasonSpecialKind        = "special_kind"        // an NCOP/SP/OVA-style file would land on a regular TV episode
	ReasonBelowThreshold     = "below_threshold"
	ReasonRuleIgnore         = "rule_ignore"
	ReasonImplausibleRange   = "implausible_range" // the file is too small for the episodes its names claim
	ReasonUnknownAnime       = "unknown_anime"     // the release has a title, and no dataset anime carries it
	// ReasonAniDBDisagrees: the names gave an automatic claim, and an AniDB
	// file record for the file's size and index-supplied hash names other
	// episodes. Both are shown; a person decides.
	ReasonAniDBDisagrees = "anidb_disagrees"

	// ReasonSourceLinkConflict is the reason of an automatic claim, not of a
	// review: the identity is settled, and at least one library link points
	// at the wrong file. Each such link is in Result.SourceFindings.
	ReasonSourceLinkConflict = "source_link_conflict"
)

// FindingWrongLink is the kind of a SourceFinding: a library link that
// claims other episodes than the file it points at is.
const FindingWrongLink = "wrong_link"

// Confidence values of the decision rule.
const (
	ConfVerified = 1.0
	ConfAgreed   = 0.95 // two independent names agree
	ConfSingle   = 0.70 // one name only
	// ConfLinkConflict: the release name and at least one library link
	// agree, and every other origin that disagrees is a library link.
	ConfLinkConflict = 0.90
	// ConfContext: one name, and the search that found the release asked
	// for the same anime.
	ConfContext = 0.80
	// ConfManifest: one name, and a catalogue's file list holds a file of
	// this exact name and size under the same anime.
	ConfManifest = 0.90
	// ConfManifestSize: one name, and that name is a catalogue's file of
	// exactly this byte length, the only one of that length in the anime's
	// file lists and in the acquisition. The catalogue names the anime, as
	// the search context does; the name it lends is not a second,
	// independent account of the episode, so it stays below an exact
	// name-and-size correspondence (0.90) and level with the search
	// context (0.80).
	ConfManifestSize = 0.80
	// ConfGrab: no name gives an episode; the acquisition is one video file
	// and the grab covered one episode. The grab's episode is the release
	// title as the search read it, one name only, so it is level with one
	// name (0.70). The search context is the same account and does not
	// raise it. It meets the default auto threshold and no stricter one.
	ConfGrab         = 0.70
	PenaltyConflict  = 0.15
	PenaltyDefault   = 0.10
	maxNumbers       = 100 // a longer range names a batch, not a file
	originGrab       = "grab"
	originLibrary    = "library"
	originRelease    = "release"
	DefaultThreshold = 0.70
	// DefaultMinBytesPerEpisode is the size floor per claimed regular
	// episode below which a claim of more than sizeCheckAbove episodes goes
	// to review. 15 MB per episode is far below any real encode of a
	// 20-minute episode; a file that small naming a long range is far more
	// likely one episode, a sample or a mislabelled extra.
	DefaultMinBytesPerEpisode = 15_000_000
	sizeCheckAbove            = 3
)

// Source is one library link (or the library file itself) that leads to the
// asset. Parsed is parse.ParsePath of the library-relative Path.
type Source struct {
	Path   string
	Parsed parse.Result
}

// Rule is a remembered user correction.
type Rule struct {
	ScopeKind  string // "release_folder" or "title_group"
	ScopeValue string
	Action     string // "assign_anime", "offset" or "ignore"
	AID        int
	Offset     int
	// HasSeason limits the rule to files whose name states Season, and to
	// files that state none. A folder can hold several seasons of a pack,
	// and a rule remembered from a season 2 file is about season 2.
	HasSeason bool
	Season    int
}

// ExternalFile is one file of a release as an external index lists it.
type ExternalFile struct {
	Name  string
	Size  int64
	ED2K  string
	CRC32 string
}

// LabelHashFromIndex is the label every "verified" claim is shown with: the
// hash that matched the AniDB file record came from an external index, not
// from the file. content_verified stays false.
const LabelHashFromIndex = "hash from index"

// LabelRecordFromAniZip is the label of a "verified" claim whose AniDB file
// record Kura did not get from AniDB: ani.zip's file API returned it for the
// index's hash. Two parties stand between the file and the claim, and the
// label names both.
const LabelRecordFromAniZip = "hash from index, file record from ani.zip"

// ExternalEpisode is one episode an AniDB file record covers, with the
// percentage of the episode the file holds (100 for a whole episode).
// AniDB states no position inside the episode.
type ExternalEpisode struct {
	Ref     domain.EpisodeRef `json:"ref"`
	EID     int               `json:"eid,omitempty"`
	Percent int               `json:"percent"`
}

// ExternalMatch is an AniDB file record found for an exact size and ED2K
// hash that an external index supplied. Kura did not read the bytes.
type ExternalMatch struct {
	Provider string `json:"provider"`
	FID      int    `json:"fid"`
	ED2K     string `json:"ed2k"`
	Size     int64  `json:"size"`
	// Refs are the episodes the record covers, the primary one first.
	Refs []domain.EpisodeRef `json:"refs"`
	// Episodes holds the same episodes with their percentages; when it is
	// empty every episode in Refs counts as covered whole.
	Episodes []ExternalEpisode `json:"episodes,omitempty"`
	// Deprecated is AniDB's flag for a file record that was replaced.
	Deprecated bool   `json:"deprecated,omitempty"`
	Version    int    `json:"version,omitempty"`
	Group      string `json:"group,omitempty"`
	// Label is the wording the claim is shown with; "" means
	// LabelHashFromIndex. A record that came through a relay (ani.zip)
	// says so here.
	Label string `json:"label,omitempty"`
}

// label returns the wording the claim is shown with.
func (x *ExternalMatch) label() string {
	if x.Label != "" {
		return x.Label
	}
	return LabelHashFromIndex
}

// ExternalIndex is the contract for sources of content hashes that Kura does
// not compute itself. internal/extindex implements FilesByInfoHash for the
// AnimeTosho-successor JSON API, and its AniDBFile through the AniDB UDP
// client the application hands it (it fails with a typed error while AniDB
// is not configured). The caller performs the lookups (they are I/O). A
// file list becomes Input.Manifest, which raises confidence and never the
// tier; only an AniDB file record, passed as Input.External, gives tier
// "verified".
type ExternalIndex interface {
	// FilesByInfoHash lists the files of a torrent with their hashes.
	FilesByInfoHash(ctx context.Context, infoHash string) ([]ExternalFile, error)
	// AniDBFile returns the AniDB file record for a size and ED2K hash, or
	// nil when AniDB has none.
	AniDBFile(ctx context.Context, ed2k string, size int64) (*ExternalMatch, error)
}

// Input is everything known about one asset without reading it.
type Input struct {
	Sources []Source
	// Release is the parse of the content path (release folder and file
	// name). HasRelease is false when the asset is a regular file in the
	// library, whose only name is the library name.
	Release       parse.Result
	HasRelease    bool
	ReleaseFolder string
	Size          int64
	Rules         []Rule
	External      *ExternalMatch
	// Context is the search the release was found by, when there was one.
	Context *Context
	// Manifest holds catalogue file-list entries whose name and size equal
	// this file's. The caller establishes the correspondence; Identify
	// checks the size again and ignores an entry that differs.
	//
	// An entry with MatchedBy "size" was found by exact byte length alone,
	// for a file whose own name is obfuscated. The caller sets it only for
	// a match it accepted for the whole acquisition: the length is unique
	// among the anime's catalogue files and among the acquisition's files.
	// When the release name is flagged obfuscated and every such entry of
	// this size carries one base name, Identify reads that name in place
	// of the file's (see catalogueName).
	Manifest []ManifestEntry
	// GrabFiles is the number of video files of the acquisition that
	// brought this file; 0 when the file was not acquired or the number is
	// not known. KindGrabCoverage applies only when it is 1.
	GrabFiles int
}

// Context is the search context of a release: the anime the query was for
// and the episodes that were wanted.
type Context struct {
	AID    int
	Wanted []domain.EpisodeRef
	// Year is the year the anime first aired and Episodes its number of
	// regular episodes, as the caller knows them from stored metadata; 0
	// when it does not. Identify does not use them. The release resolver
	// (indexer.Resolve) falls back on them where the datasets and the title
	// index state nothing, so that it need not look anything up itself.
	Year     int
	Episodes int
}

// ManifestEntry is one file of a catalogue's file list.
type ManifestEntry struct {
	// Provider names the catalogue: "seadex", "animetosho".
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	// AIDs are the AniDB anime the catalogue files the release under;
	// empty when it says nothing usable.
	AIDs []int `json:"aids,omitempty"`
	// ED2K and CRC32 are hashes the catalogue lists for the file. Kura
	// records them for a later AniDB lookup and checks nothing with them.
	ED2K  string `json:"ed2k,omitempty"`
	CRC32 string `json:"crc32,omitempty"`
	// Note is the catalogue's own label, such as "best" on SeaDex.
	Note string `json:"note,omitempty"`
	// MatchedBy is "size" (MatchedBySize) for an entry matched by exact
	// byte length alone; empty for a match by name and size.
	MatchedBy string `json:"matched_by,omitempty"`
}

// Options tunes the decision rule.
type Options struct {
	// AutoThreshold is the lowest confidence applied without review.
	// Setting "identify.auto_threshold"; 0 means DefaultThreshold.
	AutoThreshold float64
	// MinBytesPerEpisode is the floor of the size_plausibility check.
	// Setting "identify.min_bytes_per_episode"; 0 means
	// DefaultMinBytesPerEpisode, a negative value turns the check off.
	MinBytesPerEpisode int64
	// MaxRange is the longest episode range one name may claim. 0 means
	// 100, the limit for a file; a release title that names a whole batch
	// is resolved with a larger one.
	MaxRange int
}

// Reading is one meaning a piece of positional evidence could have.
type Reading struct {
	Via  string              `json:"via"`
	Refs []domain.EpisodeRef `json:"refs"`
	// MappingConfidence is the dataset confidence of the segment used
	// ("agreed", "single", "default", "conflict", "derived"), empty when no
	// mapping was involved.
	MappingConfidence string `json:"mapping_confidence,omitempty"`
}

// Evidence is one named observation.
type Evidence struct {
	Kind       string         `json:"kind"`
	Provenance string         `json:"provenance"`
	Verdict    string         `json:"verdict"`
	Weight     float64        `json:"weight"`
	Detail     map[string]any `json:"detail,omitempty"`
	Readings   []Reading      `json:"readings,omitempty"`

	positional bool
	origin     string
	// originKey names the one origin this evidence comes from: "release",
	// or the provenance of one library link. Evidence with the same key is
	// one account of the file, however many kinds it produced.
	originKey string
	written   string
	// nums are the numbers a release name carries, with the rule offset
	// applied, when it names episodes by number and not by a kind marker.
	nums []int
}

// Candidate is one episode set some positional evidence supports.
type Candidate struct {
	Refs        []domain.EpisodeRef `json:"refs"`
	SupportedBy []string            `json:"supported_by"`
}

// SourceFinding says that one library link is wrong although the identity of
// the asset is settled.
type SourceFinding struct {
	Kind string `json:"kind"`
	// Link is the library-relative path of the link.
	Link string `json:"link"`
	// Claims is the episode set the link's own name resolves to; empty when
	// the link's name has no single reading. Is is what the file is.
	Claims []domain.EpisodeRef `json:"claims"`
	Is     []domain.EpisodeRef `json:"is"`
}

// Result is the decision for one asset.
type Result struct {
	Status     string              `json:"status"`
	Tier       domain.Tier         `json:"tier"`
	Confidence float64             `json:"confidence"`
	Reason     string              `json:"reason,omitempty"`
	Summary    string              `json:"summary"`
	Refs       []domain.EpisodeRef `json:"refs,omitempty"` // set only when Status is auto
	Candidates []Candidate         `json:"candidates,omitempty"`
	Evidence   []Evidence          `json:"evidence"`
	// SourceFindings is set only on an automatic claim with reason
	// source_link_conflict.
	SourceFindings []SourceFinding `json:"source_findings,omitempty"`
	// Coverage is set only on a "verified" claim: per episode in Refs, the
	// percentage of the episode the file covers according to AniDB.
	Coverage []Coverage `json:"coverage,omitempty"`
}

// Coverage is the part of one episode a file holds. AniDB gives a
// percentage and no position, so a partial file is recorded from 0 to that
// percentage and the position is to be read as unknown.
type Coverage struct {
	Ref          domain.EpisodeRef `json:"ref"`
	PercentStart int               `json:"percent_start"`
	PercentEnd   int               `json:"percent_end"`
}

// Hash identifies the decision and its evidence. Two runs that reach the same
// result give the same hash.
func (r Result) Hash() string {
	b, _ := json.Marshal(r)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:16])
}

type series struct{ provider, id string }

type alt struct {
	refs []domain.EpisodeRef
	conf string
}

type identifier struct {
	in     Input
	ix     *mapping.Index
	titles *TitleIndex
	opt    Options

	ev        []Evidence
	pin       map[int]bool // anime fixed by an anidb tag or a rule
	cand      []int        // candidate anime, sorted
	series    []series
	titleAIDs map[int]bool
	offset    int
	// yearConflict is set when the title names one candidate of a tie and
	// the year another.
	yearConflict bool
	// title is the release title when the name carries one.
	title string
	// lent is the catalogue entry whose name stands in for the file's
	// obfuscated name; nil when the file's own name is read.
	lent *ManifestEntry
}

// Identify applies every evidence producer and the decision rule.
func Identify(in Input, ix *mapping.Index, titles *TitleIndex, opt Options) Result {
	if opt.AutoThreshold == 0 {
		opt.AutoThreshold = DefaultThreshold
	}
	if opt.MinBytesPerEpisode == 0 {
		opt.MinBytesPerEpisode = DefaultMinBytesPerEpisode
	}
	if opt.MaxRange <= 0 {
		opt.MaxRange = maxNumbers
	}
	if x := in.External; x != nil && len(x.Refs) > 0 {
		names := in
		names.External = nil
		return withAniDBFile(Identify(names, ix, titles, opt), x)
	}
	d := &identifier{in: in, ix: ix, titles: titles, opt: opt, pin: map[int]bool{}, titleAIDs: map[int]bool{}}
	if m, ok := catalogueName(in); ok {
		d.lent = &m
		d.in.Release = parse.ParsePath(path.Join(path.Dir(in.Release.Raw), path.Base(m.Name)))
	}
	if res, done := d.rules(); done {
		return res
	}
	d.idTags()
	d.titleMatch()
	d.library()
	d.release()
	d.grabCoverage()
	d.releaseTags()
	return d.decide()
}

// catalogueName returns the catalogue entry whose name is read in place of
// the file's own: the release name is flagged obfuscated, and the manifest
// entries matched by size alone for this exact size all carry one base
// name. The caller has already made sure the match is unique and
// one-to-one across the acquisition.
func catalogueName(in Input) (ManifestEntry, bool) {
	if !in.HasRelease || in.Size <= 0 || !Obfuscated(in.Release) {
		return ManifestEntry{}, false
	}
	var found *ManifestEntry
	for i, m := range in.Manifest {
		if m.MatchedBy != MatchedBySize || m.Size != in.Size {
			continue
		}
		name := path.Base(m.Name)
		if name == "." || name == "/" || name == "" {
			continue
		}
		if found != nil && path.Base(found.Name) != name {
			return ManifestEntry{}, false
		}
		if found == nil {
			found = &in.Manifest[i]
		}
	}
	if found == nil {
		return ManifestEntry{}, false
	}
	return *found, true
}

// Obfuscated reports whether the parser flagged a name as obfuscated: one
// long scrambled run with nothing readable in it. ParsePath never takes the
// flag from a folder, so it describes the file name.
func Obfuscated(p parse.Result) bool {
	return slices.Contains(p.Flags, "Obfuscated")
}

// grabCoverage gives the acquisition's only video file the one episode the
// grab covered, when no name of the file gives an episode. When the names
// give none and the rule does not apply, it records why, as neutral
// evidence, so that the review explains it.
func (d *identifier) grabCoverage() {
	c := d.in.Context
	if c == nil || d.in.GrabFiles <= 0 {
		return
	}
	for _, e := range d.ev {
		if e.positional {
			return // a name gives an episode: the names decide
		}
	}
	e := Evidence{Kind: KindGrabCoverage, Provenance: "acquisition", Verdict: VerdictNeutral,
		Detail: map[string]any{"video_files": d.in.GrabFiles, "grab_episodes": len(c.Wanted),
			"note": "the episode the acquisition was grabbed for; no name of the file gives one"}}
	notApplied := ""
	switch {
	case d.in.GrabFiles != 1:
		notApplied = fmt.Sprintf("the acquisition has %d video files; the grab's episode is given only to a single file", d.in.GrabFiles)
	case len(c.Wanted) != 1:
		notApplied = fmt.Sprintf("the grab covered %d episodes; the rule never chooses between episodes", len(c.Wanted))
	}
	var ref domain.EpisodeRef
	if notApplied == "" {
		ref = c.Wanted[0]
		inCand := len(d.cand) == 0
		for _, a := range d.cand {
			inCand = inCand || a == ref.AID
		}
		switch {
		case ref.AID <= 0 || ref.Number < 1:
			notApplied = "the grab's episode is not a valid AniDB episode"
		case len(d.pin) > 0 && !d.pin[ref.AID]:
			notApplied = fmt.Sprintf("an ID tag or match rule names anime %v, not anime %d of the grab", sortedKeys(d.pin), ref.AID)
		case !inCand:
			notApplied = fmt.Sprintf("the names point at anime %v, not anime %d of the grab", d.cand, ref.AID)
		}
	}
	if notApplied != "" {
		e.Detail["not_applied"] = notApplied
		d.ev = append(d.ev, e)
		return
	}
	e.positional, e.origin, e.originKey = true, originGrab, originGrab
	e.written = RefsLabel([]domain.EpisodeRef{ref})
	e.Detail["episode"] = ref
	e.Readings = []Reading{{Via: "grab_coverage", Refs: []domain.EpisodeRef{ref}}}
	if len(d.cand) == 0 {
		d.cand = []int{ref.AID}
	}
	d.ev = append(d.ev, e)
}

// rules applies match rules. An "ignore" rule ends identification.
func (d *identifier) rules() (Result, bool) {
	rel := d.namedRelease()
	tg := ScopeTitleGroup(rel.Title, rel.ReleaseGroup)
	for _, r := range d.in.Rules {
		hit := (r.ScopeKind == "release_folder" && d.in.ReleaseFolder != "" && r.ScopeValue == d.in.ReleaseFolder) ||
			(r.ScopeKind == "title_group" && rel.Title != "" && r.ScopeValue == tg)
		if !hit || !r.coversSeason(rel) {
			continue
		}
		e := Evidence{Kind: KindMatchRule, Provenance: r.ScopeKind + ":" + r.ScopeValue, Verdict: VerdictSupports, Weight: 1,
			Detail: map[string]any{"action": r.Action}}
		switch r.Action {
		case "ignore":
			d.ev = append(d.ev, e)
			return Result{Status: StatusIgnored, Tier: domain.TierWeak, Reason: ReasonRuleIgnore,
				Summary: fmt.Sprintf("ignored by a match rule on %s %q", r.ScopeKind, r.ScopeValue), Evidence: d.ev}, true
		case "assign_anime":
			e.Detail["aid"] = r.AID
			d.pin[r.AID] = true
		case "offset":
			e.Detail["offset"] = r.Offset
			d.offset += r.Offset
		default:
			continue
		}
		d.ev = append(d.ev, e)
	}
	return Result{}, false
}

// coversSeason reports whether a rule applies to a file with this parse: a
// rule without a season applies to every file, one with a season to the
// files that state that season or a range holding it, and to those that
// state none.
func (r Rule) coversSeason(p parse.Result) bool {
	if !r.HasSeason || !p.HasSeason {
		return true
	}
	return r.Season >= p.Season && r.Season <= max(p.Season, p.SeasonEnd)
}

// namedRelease returns the parse that stands for the release name: the
// content path, or the library name for a file that has no other.
func (d *identifier) namedRelease() parse.Result {
	if d.in.HasRelease || len(d.in.Sources) == 0 {
		return d.in.Release
	}
	return d.in.Sources[0].Parsed
}

// idTags turns tvdb/tmdb/imdb/anidb tags into candidate anime. An anidb tag
// pins the anime.
func (d *identifier) idTags() {
	type tag struct{ provider, id, prov string }
	var tags []tag
	seen := map[[2]string]bool{}
	add := func(ids map[string]string, prov string) {
		for _, p := range []string{"anidb", "tvdb", "tmdb", "imdb"} {
			if id := ids[p]; id != "" && !seen[[2]string{p, id}] {
				seen[[2]string{p, id}] = true
				tags = append(tags, tag{p, id, prov})
			}
		}
	}
	for _, s := range d.in.Sources {
		add(s.Parsed.IDs, "link:"+s.Path)
	}
	if d.in.HasRelease {
		add(d.in.Release.IDs, "release:"+d.in.Release.Raw)
	}
	candSet := map[int]bool{}
	for _, t := range tags {
		e := Evidence{Kind: KindIDTag, Provenance: t.prov, Verdict: VerdictNeutral, Weight: 0.5,
			Detail: map[string]any{"provider": t.provider, "id": t.id}}
		var aids []int
		switch t.provider {
		case "anidb":
			if aid, err := strconv.Atoi(t.id); err == nil && aid > 0 {
				aids = []int{aid}
				d.pin[aid] = true
				_, known := d.ix.Anime(aid)
				e.Detail["known_to_datasets"] = known
			}
		case "tvdb":
			aids = d.ix.AnimeByExternalKind("tvdb", mapping.ObjSeries, t.id)
			if len(aids) == 0 {
				aids = d.ix.AnimeByExternal("tvdb", t.id)
			}
			d.series = append(d.series, series{"tvdb", t.id})
		default:
			aids = d.ix.AnimeByExternal(t.provider, t.id)
			if t.provider == "tmdb" {
				d.series = append(d.series, series{"tmdb", t.id})
			}
		}
		e.Detail["anime"] = aids
		for _, a := range aids {
			candSet[a] = true
		}
		d.ev = append(d.ev, e)
	}
	if len(d.pin) > 0 { // a pin overrides every other source of candidates
		candSet = d.pin
	}
	d.cand = sortedKeys(candSet)
	if len(d.pin) > 0 && len(d.series) == 0 {
		d.seriesFromAnime(d.cand)
	}
}

func (d *identifier) seriesFromAnime(aids []int) {
	seen := map[series]bool{}
	for _, s := range d.series {
		seen[s] = true
	}
	for _, a := range aids {
		for _, l := range d.ix.Links(a) {
			s := series{l.Provider, l.ExternalID}
			if l.Provider == "tvdb" && l.ObjKind == mapping.ObjSeries && !seen[s] {
				seen[s] = true
				d.series = append(d.series, s)
			}
		}
	}
}

// titleMatch looks the release title up in the title index. It yields
// candidate anime only, and supplies them when no tag did.
func (d *identifier) titleMatch() {
	rel := d.namedRelease()
	if rel.Title == "" {
		return
	}
	d.title = rel.Title
	m := d.titles.Lookup(rel.Title)
	e := Evidence{Kind: KindTitleMatch, Provenance: "name:" + rel.Raw, Verdict: VerdictNeutral, Weight: 0.25,
		Detail: map[string]any{"title": rel.Title, "normalised": m.Normalised, "stage": m.Stage, "anime": m.AIDs}}
	if m.Stage == "" {
		e.Detail["stage"] = "none"
	}
	d.ev = append(d.ev, e)
	for _, a := range m.AIDs {
		d.titleAIDs[a] = true
	}
	if len(d.cand) == 0 && len(m.AIDs) > 0 {
		d.cand = m.AIDs
		d.seriesFromAnime(m.AIDs)
	}
}

// expand lists the numbers a parsed episode list names. ok is false for a
// fractional number or a range too long to be one file.
func (d *identifier) expand(eps []parse.Episode, offset int) (nums []int, written string, ok bool) {
	var parts []string
	for _, e := range eps {
		if e.Fraction != "" || e.End < e.Start {
			return nil, "", false
		}
		if e.IsRange() {
			parts = append(parts, fmt.Sprintf("%02d-%02d", e.Start, e.End))
		} else {
			parts = append(parts, fmt.Sprintf("%02d", e.Start))
		}
		for n := e.Start; n <= e.End; n++ {
			if len(nums) >= d.opt.MaxRange {
				return nil, "", false
			}
			nums = append(nums, n+offset)
		}
	}
	return nums, strings.Join(parts, ","), len(nums) > 0
}

// real reports whether an episode exists as far as the datasets know. known
// is false when the anime has no episode counts.
func (d *identifier) real(ref domain.EpisodeRef) (known, ok bool) {
	a, found := d.ix.Anime(ref.AID)
	if !found || a.Last == nil {
		return false, ref.Number >= 1
	}
	return true, ref.Number >= 1 && ref.Number <= a.Last[ref.Kind]
}

// alts filters mapping matches down to real episodes.
func (d *identifier) alts(ms []mapping.Match) []alt {
	var out []alt
	for _, m := range ms {
		if m.State == mapping.StateAbsent || len(m.Refs) == 0 {
			continue
		}
		good := true
		for _, r := range m.Refs {
			if _, ok := d.real(r); !ok {
				good = false
			}
			if len(d.pin) > 0 && !d.pin[r.AID] {
				good = false
			}
		}
		if good {
			out = append(out, alt{refs: m.Refs, conf: m.Confidence})
		}
	}
	return out
}

// maxCombinations bounds the readings combine builds for one anime and kind.
// Once it is reached, the numbers that follow take their first alternative.
// A cut list still holds several, so it never looks unambiguous.
const maxCombinations = 64

// combine turns per-number alternatives into readings. When every number has
// one alternative the reading is their union. Otherwise readings are built
// per (anime, kind) that offers an alternative for every number, one for each
// way to choose among several episodes behind the same number.
func combine(via string, per [][]alt) []Reading {
	if len(per) == 0 {
		return nil
	}
	for i := range per {
		per[i] = dedupeAlts(per[i])
		if len(per[i]) == 0 {
			return nil
		}
	}
	type gk struct {
		aid  int
		kind domain.EpKind
	}
	single := true
	for _, a := range per {
		if len(a) != 1 {
			single = false
		}
	}
	build := func(match func(alt) bool) []Reading {
		sets := []alt{{}}
		for i := range per {
			var opts []alt
			for _, a := range per[i] {
				if match(a) {
					opts = append(opts, a)
				}
			}
			if len(opts) == 0 {
				return nil
			}
			if len(opts) == 1 || len(sets) == maxCombinations {
				for j := range sets {
					sets[j].refs = append(sets[j].refs, opts[0].refs...)
					sets[j].conf = worseConf(sets[j].conf, opts[0].conf)
				}
				continue
			}
			var next []alt
			for _, s := range sets {
				for _, a := range opts {
					next = append(next, alt{refs: slices.Concat(s.refs, a.refs), conf: worseConf(s.conf, a.conf)})
				}
			}
			next = dedupeAlts(next)
			sets = next[:min(len(next), maxCombinations)]
		}
		sets = dedupeAlts(sets)
		out := make([]Reading, 0, len(sets))
		for _, s := range sets {
			out = append(out, Reading{Via: via, Refs: release.SortRefs(s.refs), MappingConfidence: s.conf})
		}
		return out
	}
	if single {
		return build(func(alt) bool { return true })
	}
	var out []Reading
	seen := map[gk]bool{}
	for _, first := range per[0] {
		k := gk{first.refs[0].AID, first.refs[0].Kind}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, build(func(a alt) bool { return a.refs[0].AID == k.aid && a.refs[0].Kind == k.kind })...)
	}
	return out
}

func dedupeAlts(in []alt) []alt {
	var out []alt
	idx := map[string]int{}
	for _, a := range in {
		k := refsKey(release.SortRefs(append([]domain.EpisodeRef(nil), a.refs...)))
		if i, ok := idx[k]; ok {
			out[i].conf = betterConf(out[i].conf, a.conf)
			continue
		}
		idx[k] = len(out)
		out = append(out, a)
	}
	return out
}

func confRank(c string) int {
	switch c {
	case mapping.ConfConflict:
		return 3
	case mapping.ConfDefault:
		return 2
	case "":
		return 0
	}
	return 1
}

func worseConf(a, b string) string {
	if confRank(b) > confRank(a) {
		return b
	}
	return a
}

// betterConf returns the better-rated of two confidences. The empty value
// means "no mapping segment was involved" and is the best: such a reading
// carries no dataset doubt.
func betterConf(a, b string) string {
	if confRank(b) < confRank(a) {
		return b
	}
	return a
}

func penalty(conf string) float64 {
	switch conf {
	case mapping.ConfConflict:
		return PenaltyConflict
	case mapping.ConfDefault:
		return PenaltyDefault
	}
	return 0
}

func (d *identifier) seasonal(via string, season int, nums []int) []Reading {
	per := make([][]alt, len(nums))
	for i, n := range nums {
		for _, s := range d.series {
			per[i] = append(per[i], d.alts(d.ix.FromProvider(s.provider, s.id, season, n))...)
		}
	}
	return combine(via, per)
}

// seasonAnime lists the anime that hold the first episode of a provider
// season of the candidate series.
func (d *identifier) seasonAnime(season int) []int {
	seen := map[int]bool{}
	for _, r := range d.seasonal("", season, []int{1}) {
		for _, a := range aidsOf(r.Refs) {
			seen[a] = true
		}
	}
	return sortedKeys(seen)
}

func (d *identifier) absolute(via string, nums []int) []Reading {
	per := make([][]alt, len(nums))
	for i, n := range nums {
		for _, s := range d.series {
			per[i] = append(per[i], d.alts(d.ix.FromAbsolute(s.provider, s.id, n))...)
		}
	}
	return combine(via, per)
}

// relative reads the numbers as AniDB episodes of one kind of each candidate
// anime. A reading is kept only when every number is a real episode; an anime
// without episode counts qualifies only when it is pinned.
func (d *identifier) relative(via string, kind domain.EpKind, nums []int, only func(domain.AnimeRecord) bool) []Reading {
	var out []Reading
	for _, aid := range d.cand {
		rec, _ := d.ix.Anime(aid)
		if only != nil && !only(rec) {
			continue
		}
		r := Reading{Via: via}
		good := true
		for _, n := range nums {
			ref := domain.EpisodeRef{AID: aid, Kind: kind, Number: n}
			known, ok := d.real(ref)
			if !ok || (!known && !d.pin[aid]) {
				good = false
				break
			}
			r.Refs = append(r.Refs, ref)
		}
		if good {
			r.Refs = release.SortRefs(r.Refs)
			out = append(out, r)
		}
	}
	return out
}

// library produces library_numbering and library_absolute for every link.
func (d *identifier) library() {
	for _, s := range d.in.Sources {
		p := s.Parsed
		prov := "link:" + s.Path
		if len(p.Episodes) > 0 && p.Episodes[0].Marker == parse.MarkerSxxEyy && p.HasSeason {
			nums, written, ok := d.expand(p.Episodes, 0)
			e := Evidence{Kind: KindLibraryNumbering, Provenance: prov, positional: true, origin: originLibrary, originKey: prov,
				written: fmt.Sprintf("S%02dE%s", p.Season, written), Detail: map[string]any{"season": p.Season, "episodes": written}}
			if ok {
				e.Readings = d.seasonal("provider_season_episode", p.Season, nums)
			}
			d.ev = append(d.ev, e)
			if len(p.AltEpisodes) > 0 {
				nums, written, ok := d.expand(p.AltEpisodes[:1], 0)
				e := Evidence{Kind: KindLibraryAbsolute, Provenance: prov, positional: true, origin: originLibrary, originKey: prov,
					written: "absolute " + written, Detail: map[string]any{"absolute": written}}
				if ok {
					e.Readings = d.absolute("provider_absolute", nums)
				}
				d.ev = append(d.ev, e)
			}
		}
	}
}

// KindOf maps the parser's EpisodeKind to the AniDB kind it steers towards.
// alsoRegular is true for kinds that are regular episodes of an anime whose
// own type is not TV (an OVA's episode 2, a movie's episode 1).
func KindOf(k string) (kind domain.EpKind, alsoRegular, ok bool) {
	switch k {
	case "NCOP", "NCED", "OP", "ED":
		return domain.KindCredit, false, true
	case "SP", "Recap":
		return domain.KindSpecial, false, true
	case "OVA", "OAD", "ONA", "Movie":
		return domain.KindSpecial, true, true
	case "PV", "CM", "Trailer", "Preview":
		return domain.KindTrailer, false, true
	case "Menu", "Extra":
		return domain.KindOther, false, true
	}
	return "", false, false
}

// release produces release_numbering from the content name.
func (d *identifier) release() {
	p := d.in.Release
	origin := originRelease
	if !d.in.HasRelease {
		// A library file has one name. It is read as a release name only when
		// it gave no library evidence, so it is never counted twice.
		for _, e := range d.ev {
			if e.positional {
				return
			}
		}
		if len(d.in.Sources) == 0 {
			return
		}
		p, origin = d.in.Sources[0].Parsed, originLibrary
	}
	prov := "release:" + p.Raw
	if d.lent != nil && origin == originRelease {
		prov = "manifest_name:" + p.Raw
	}
	originKey := originRelease
	if origin == originLibrary {
		originKey = "link:" + d.in.Sources[0].Path
	}
	if kind, alsoRegular, ok := KindOf(p.EpisodeKind); ok {
		n := p.KindIndex
		if n == 0 && len(p.Episodes) > 0 && !p.Episodes[0].IsRange() {
			n = p.Episodes[0].Start
		}
		if n == 0 {
			n = 1
		}
		e := Evidence{Kind: KindReleaseNumbering, Provenance: prov, positional: true, origin: origin, originKey: originKey,
			written: fmt.Sprintf("%s %d", p.EpisodeKind, n), Detail: map[string]any{"episode_kind": p.EpisodeKind, "index": n, "anidb_kind": string(kind)}}
		e.Readings = d.relative("anidb_kind_"+string(kind), kind, []int{n}, nil)
		if alsoRegular {
			e.Readings = append(e.Readings, d.relative("anidb_regular_of_non_tv", domain.KindRegular, []int{n},
				func(a domain.AnimeRecord) bool { return a.Type != "" && a.Type != "TV" })...)
		}
		// "S2 - NCOP 01": a credit or special carries no provider number,
		// but the season it states belongs to an anime. The readings in
		// that anime follow the season (seasonFollowers).
		if p.HasSeason && p.Season >= 1 {
			e.Detail["season"] = p.Season
			if holders := d.seasonAnime(p.Season); len(holders) > 0 {
				e.Detail["season_anime"] = holders
				// The anime holding the season is a candidate whether or
				// not the title names it.
				for _, aid := range holders {
					if slices.Contains(d.cand, aid) {
						continue
					}
					ref := domain.EpisodeRef{AID: aid, Kind: kind, Number: n}
					if known, ok := d.real(ref); ok && (known || d.pin[aid]) {
						e.Readings = append(e.Readings, Reading{Via: "anidb_kind_" + string(kind) + "_of_stated_season", Refs: []domain.EpisodeRef{ref}})
					}
				}
			}
		}
		d.ev = append(d.ev, e)
		return
	}
	if len(p.Episodes) == 0 {
		return
	}
	nums, written, ok := d.expand(p.Episodes, d.offset)
	marker := p.Episodes[0].Marker
	e := Evidence{Kind: KindReleaseNumbering, Provenance: prov, positional: true, origin: origin, originKey: originKey,
		Detail: map[string]any{"episodes": written, "marker": marker}}
	if d.offset != 0 {
		e.Detail["offset"] = d.offset
	}
	if marker == parse.MarkerSxxEyy && p.HasSeason {
		e.written = fmt.Sprintf("S%02dE%s", p.Season, written)
		e.Detail["season"] = p.Season
		if ok {
			e.Readings = d.seasonal("provider_season_episode", p.Season, nums)
		}
	} else {
		e.written = written
		if ok {
			e.Readings = d.relative("anidb_relative", domain.KindRegular, nums, nil)
			e.Readings = append(e.Readings, d.absolute("provider_absolute", nums)...)
			if p.HasSeason {
				e.Detail["season"] = p.Season
				e.Readings = append(e.Readings, d.seasonal("provider_season_episode", p.Season, nums)...)
			}
			e.Readings = mergeReadings(e.Readings)
		}
	}
	if !ok {
		e.Detail["unusable"] = "fractional number or a range too long to be one file"
	} else {
		e.nums = nums
	}
	d.ev = append(d.ev, e)
}

// mergeReadings joins readings that name the same episodes.
func mergeReadings(in []Reading) []Reading {
	var out []Reading
	idx := map[string]int{}
	for _, r := range in {
		k := refsKey(r.Refs)
		if i, ok := idx[k]; ok {
			out[i].Via += "+" + r.Via
			out[i].MappingConfidence = betterConf(out[i].MappingConfidence, r.MappingConfidence)
			continue
		}
		idx[k] = len(out)
		out = append(out, r)
	}
	return out
}

// releaseTags records CRC32, version and group. They describe the release;
// they verify nothing, because Kura never computes a checksum.
func (d *identifier) releaseTags() {
	p := d.namedRelease()
	detail := map[string]any{}
	if p.CRC32 != "" {
		detail["crc32_in_name"] = p.CRC32
	}
	if p.Version != 0 {
		detail["version"] = p.Version
	}
	if p.ReleaseGroup != "" {
		detail["group"] = p.ReleaseGroup
	}
	if len(detail) == 0 {
		return
	}
	detail["note"] = "taken from the name; not checked against content"
	if d.lent != nil && d.in.HasRelease {
		detail["name_from"] = d.lent.Provider
		detail["note"] = "taken from the catalogue's name for a file of this exact size, read in place of the obfuscated name; not checked against content"
	}
	d.ev = append(d.ev, Evidence{Kind: KindReleaseTags, Provenance: "name:" + p.Raw, Verdict: VerdictNeutral, Detail: detail})
}

func refsKey(refs []domain.EpisodeRef) string {
	var sb strings.Builder
	for _, r := range refs {
		fmt.Fprintf(&sb, "%d:%s:%d,", r.AID, r.Kind, r.Number)
	}
	return sb.String()
}

func aidsOf(refs []domain.EpisodeRef) []int {
	m := map[int]bool{}
	for _, r := range refs {
		m[r.AID] = true
	}
	return sortedKeys(m)
}

func sortedKeys(m map[int]bool) []int {
	return slices.Sorted(maps.Keys(m))
}

// RefsLabel renders an episode set for people: "aid 239 ep 103",
// "aid 144 ep 1-26", "aid 16176 ep 1 + aid 19433 ep S26".
func RefsLabel(refs []domain.EpisodeRef) string {
	var parts []string
	for i := 0; i < len(refs); {
		j := i
		for j+1 < len(refs) && refs[j+1].AID == refs[i].AID && refs[j+1].Kind == refs[i].Kind && refs[j+1].Number == refs[j].Number+1 {
			j++
		}
		s := fmt.Sprintf("aid %d ep %s", refs[i].AID, refs[i].Label())
		if j > i {
			s += "-" + refs[j].Label()
		}
		parts = append(parts, s)
		i = j + 1
	}
	return strings.Join(parts, " + ")
}
