package quality

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dlclark/regexp2"

	"github.com/crowquillx/kura/internal/release"
)

// This file is the second scoring model of a profile (ADR 0024): the
// quality profile and the custom formats of a Sonarr instance, evaluated
// the way Sonarr evaluates them. A profile with an "arr" section takes its
// quality allow-list, its ranking and its cutoff from that section; Kura's
// own typed rejections still apply on top.
//
// The Sonarr rules implemented here were read from Sonarr's source
// (github.com/Sonarr/Sonarr, branch develop, 2026-12-01):
//
//   - CustomFormats/CustomFormatCalculationService.cs, ParseCustomFormat:
//     the specifications of a format are grouped by their type, and the
//     format matches when every group matched.
//   - CustomFormats/SpecificationMatchesGroup.cs: a group matched unless a
//     required specification of it is not satisfied, or none of its
//     specifications is satisfied:
//     DidMatch => !(Matches.Any(m => m.Key.Required && m.Value == false) ||
//     Matches.All(m => m.Value == false)).
//   - CustomFormats/Specifications/CustomFormatSpecificationBase.cs:
//     "negate" inverts the result of one specification before the group
//     rule sees it.
//   - CustomFormats/Specifications/RegexSpecificationBase.cs: a pattern is
//     compiled with RegexOptions.Compiled | RegexOptions.IgnoreCase.
//   - ReleaseTitleSpecification.cs: the pattern is tried on the release
//     title, then on the file name; either may match.
//   - Parser/QualityParser.cs, ParseQualityName: how a source and a
//     resolution become one of Sonarr's qualities, and what a missing one
//     defaults to.
//   - DecisionEngine/DownloadDecisionComparer.cs: releases are ordered by
//     the position of their quality in the profile first, then by the
//     custom-format score.
//   - DecisionEngine/Specifications/UpgradableSpecification.cs: the cutoff
//     and what counts as an upgrade.

// Implementations of a custom-format specification, by Sonarr's names.
const (
	ArrSpecTitle       = "ReleaseTitleSpecification"
	ArrSpecGroup       = "ReleaseGroupSpecification"
	ArrSpecSource      = "SourceSpecification"
	ArrSpecResolution  = "ResolutionSpecification"
	ArrSpecLanguage    = "LanguageSpecification"
	ArrSpecIndexerFlag = "IndexerFlagSpecification"
)

// ArrSpecSupported reports whether Kura can evaluate a specification of
// this implementation. A format with any other one is skipped at import.
func ArrSpecSupported(implementation string) bool {
	return oneOf(implementation, ArrSpecTitle, ArrSpecGroup, ArrSpecSource, ArrSpecResolution, ArrSpecLanguage, ArrSpecIndexerFlag)
}

// Sonarr's QualitySource values, as SourceSpecification stores them.
const (
	ArrSourceUnknown       = 0
	ArrSourceTelevision    = 1
	ArrSourceTelevisionRaw = 2
	ArrSourceWeb           = 3
	ArrSourceWebRip        = 4
	ArrSourceDVD           = 5
	ArrSourceBluray        = 6
	ArrSourceBlurayRaw     = 7
)

// arrSourceNames are the names the quality profile API uses for a source.
var arrSourceNames = []string{"unknown", "television", "televisionRaw", "web", "webRip", "dvd", "bluray", "blurayRaw"}

// ArrSourceName is the API name of a QualitySource value.
func ArrSourceName(v int) string {
	if v < 0 || v >= len(arrSourceNames) {
		return "unknown"
	}
	return arrSourceNames[v]
}

func arrSourceValue(name string) int {
	for i, n := range arrSourceNames {
		if strings.EqualFold(n, name) {
			return i
		}
	}
	return ArrSourceUnknown
}

// Sonarr language IDs (Languages/Language.cs) of the language codes Kura's
// parser produces. A code that is not listed matches no language
// specification.
var arrLanguageIDs = map[string]int{
	"en": 1, "fr": 2, "es": 3, "de": 4, "it": 5, "da": 6, "nl": 7, "ja": 8, "is": 9, "zh": 10, "yue": 10, "cmn": 10,
	"ru": 11, "pl": 12, "vi": 13, "sv": 14, "no": 15, "fi": 16, "tr": 17, "pt": 18, "el": 20, "ko": 21, "hu": 22,
	"he": 23, "lt": 24, "cs": 25, "ar": 26, "hi": 27, "bg": 28, "ml": 29, "uk": 30, "sk": 31, "th": 32, "pt-br": 33,
	"es-419": 34, "ro": 35, "lv": 36, "fa": 37, "ca": 38, "hr": 39, "sr": 40, "bs": 41, "et": 42, "ta": 43, "id": 44,
	"mk": 45, "sl": 46,
}

// Sonarr's two special language IDs.
const (
	arrLanguageOriginal = -2
	arrLanguageJapanese = 8
)

// ArrRegexTimeout bounds one match of one pattern, so that a pathological
// pattern cannot hang a search. A match that runs out of time rejects the
// release (format_timeout): a format that could not be evaluated may be the
// one that forbids it.
var ArrRegexTimeout = 250 * time.Millisecond

// ArrRejectScore is the score at or below which a matching format is named
// as the reason of a rejection (format_rejected) instead of the sum.
const ArrRejectScore = -10000

// Arr is the section of a profile that was taken from a Sonarr quality
// profile and its custom formats. Kura does not edit it: it is replaced as
// a whole by a sync.
type Arr struct {
	Source ArrOrigin `json:"source"`
	// UpgradeAllowed is Sonarr's switch. Upgrades happen only while this
	// and the profile's own upgrades.allowed are both on.
	UpgradeAllowed        bool `json:"upgrade_allowed"`
	MinFormatScore        int  `json:"min_format_score"`
	CutoffFormatScore     int  `json:"cutoff_format_score"`
	MinUpgradeFormatScore int  `json:"min_upgrade_format_score"`
	// Cutoff is the ID of the quality item (a quality or a group) at which
	// the quality is good enough.
	Cutoff int `json:"cutoff"`
	// Qualities are the items of the profile in Sonarr's order: worst
	// first. The qualities of one group are equal.
	Qualities []ArrQualityItem `json:"qualities"`
	Formats   []ArrFormat      `json:"formats"`
	// Skipped lists the formats of the instance that Kura could not take
	// over, with the reason. They add nothing to any score.
	Skipped []ArrSkipped `json:"skipped"`
	SeaDex  ArrSeaDex    `json:"seadex"`
}

// ArrOrigin says where the section came from. It never holds a secret.
type ArrOrigin struct {
	Instance    string `json:"instance"`
	Kind        string `json:"kind"`
	URL         string `json:"url"`
	ProfileID   int    `json:"profile_id"`
	ProfileName string `json:"profile_name"`
	SyncedAt    string `json:"synced_at"`
	// Hash is the SHA-256 of the content that was imported (everything in
	// the section but this struct): a sync that finds the same hash changed
	// nothing.
	Hash string `json:"hash"`
}

// ArrQualityItem is one rung of the profile: a quality, or a named group of
// qualities that rank the same.
type ArrQualityItem struct {
	ID        int          `json:"id"`
	Name      string       `json:"name"`
	Allowed   bool         `json:"allowed"`
	Qualities []ArrQuality `json:"qualities"`
}

// ArrQuality is one of Sonarr's quality definitions.
type ArrQuality struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Resolution int    `json:"resolution"`
}

// ArrFormat is a custom format with the score the profile gives it.
type ArrFormat struct {
	ID             int       `json:"id"`
	Name           string    `json:"name"`
	Score          int       `json:"score"`
	Specifications []ArrSpec `json:"specifications"`
}

// ArrSpec is one specification of a custom format.
type ArrSpec struct {
	Name           string `json:"name"`
	Implementation string `json:"implementation"`
	Negate         bool   `json:"negate,omitempty"`
	Required       bool   `json:"required,omitempty"`
	// Pattern is the regular expression of a title or group specification,
	// in .NET syntax.
	Pattern string `json:"pattern,omitempty"`
	// Value is the source, resolution, language or indexer flag.
	Value int `json:"value,omitempty"`
	// ExceptLanguage inverts a language specification the way Sonarr's
	// "except language" does: any other language satisfies it.
	ExceptLanguage bool `json:"except_language,omitempty"`
}

// ArrSkipped is a format that was not imported.
type ArrSkipped struct {
	Name   string `json:"name"`
	Score  int    `json:"score"`
	Reason string `json:"reason"`
}

// ArrSeaDex maps Kura's SeaDex mark, which comes from the info hash, onto
// formats of the profile, which in Sonarr are fed by a title tag or an
// indexer flag that Kura never sees. For each list the first format that
// exists is added once, unless a format of the list matched by itself.
type ArrSeaDex struct {
	Best []string `json:"best"`
	Alt  []string `json:"alt"`
	// Remux is added to a marked release (best or alternative) whose
	// source is a Blu-ray remux.
	Remux []string `json:"remux"`
}

// DefaultArrSeaDex are the format names of the profile this was written
// for: the TRaSH-style names and the ones Dumpstarr adds.
func DefaultArrSeaDex() ArrSeaDex {
	return ArrSeaDex{Best: []string{"SeaDex (best)", "SeaDex Best"}, Alt: []string{"SeaDex (alt)", "SeaDex Alt"}, Remux: []string{"SeaDex Remux", "SeaDex remux"}}
}

func (a *Arr) normalize() {
	if a.Qualities == nil {
		a.Qualities = []ArrQualityItem{}
	}
	if a.Formats == nil {
		a.Formats = []ArrFormat{}
	}
	if a.Skipped == nil {
		a.Skipped = []ArrSkipped{}
	}
	def := DefaultArrSeaDex()
	if a.SeaDex.Best == nil {
		a.SeaDex.Best = def.Best
	}
	if a.SeaDex.Alt == nil {
		a.SeaDex.Alt = def.Alt
	}
	if a.SeaDex.Remux == nil {
		a.SeaDex.Remux = def.Remux
	}
}

func (a *Arr) validate(bad map[string]string) {
	if len(a.Formats) > 2000 || len(a.Qualities) > 200 {
		bad["arr"] = "too many formats or qualities"
		return
	}
	allowed := false
	ids := map[int]bool{}
	for i, it := range a.Qualities {
		allowed = allowed || it.Allowed
		ids[it.ID] = true
		if len(it.Qualities) == 0 {
			bad[fmt.Sprintf("arr.qualities[%d]", i)] = "an item needs at least one quality"
		}
	}
	if !allowed {
		bad["arr.qualities"] = "no quality is allowed"
	}
	if len(a.Qualities) > 0 && !ids[a.Cutoff] {
		bad["arr.cutoff"] = "must be the id of one of the quality items"
	}
	for i, f := range a.Formats {
		if strings.TrimSpace(f.Name) == "" {
			bad[fmt.Sprintf("arr.formats[%d].name", i)] = "required"
		}
		for j, s := range f.Specifications {
			if why := CheckArrSpec(s); why != "" {
				bad[fmt.Sprintf("arr.formats[%d].specifications[%d]", i, j)] = why
			}
		}
	}
}

// CheckArrSpec returns what keeps a specification from being evaluated, or
// "" when nothing does.
func CheckArrSpec(s ArrSpec) string {
	if !ArrSpecSupported(s.Implementation) {
		return "specification type " + s.Implementation + " is not supported"
	}
	if s.Implementation == ArrSpecTitle || s.Implementation == ArrSpecGroup {
		if strings.TrimSpace(s.Pattern) == "" {
			return "the pattern is empty"
		}
		if c := arrRegex(s.Pattern); c.err != nil {
			return "the pattern does not compile: " + c.err.Error()
		}
	}
	return ""
}

// Counts of a section, for a summary.
func (a *Arr) Counts() (formats, specifications, skipped, allowedQualities int) {
	for _, f := range a.Formats {
		specifications += len(f.Specifications)
	}
	for _, it := range a.Qualities {
		if it.Allowed {
			allowedQualities += len(it.Qualities)
		}
	}
	return len(a.Formats), specifications, len(a.Skipped), allowedQualities
}

// --- Patterns ---

var arrRegexCache sync.Map // pattern -> arrCompiled

type arrCompiled struct {
	re  *regexp2.Regexp
	err error
	// literals: a folded title that holds none of them cannot match. nil
	// when nothing is known and the pattern has to be run.
	literals []string
}

// match runs the pattern on a title, given also as arrFold folds it, unless
// the title cannot match. A title that is ruled out this way cannot run out
// of time either: its answer is known. The error is a match that did.
func (c arrCompiled) match(title, folded string) (bool, error) {
	if c.literals != nil && !containsAny(folded, c.literals) {
		return false, nil
	}
	return c.re.MatchString(title)
}

// arrRegex compiles a .NET pattern once. Sonarr compiles custom-format
// patterns with RegexOptions.IgnoreCase and nothing else, so does this;
// regexp2 in its default mode follows the .NET syntax, lookaround included.
func arrRegex(pattern string) arrCompiled {
	if v, ok := arrRegexCache.Load(pattern); ok {
		return v.(arrCompiled)
	}
	var c arrCompiled
	c.re, c.err = regexp2.Compile(pattern, regexp2.IgnoreCase)
	if c.err == nil {
		c.re.MatchTimeout = ArrRegexTimeout
		c.literals = arrLiterals(pattern, regexp2.IgnoreCase)
	}
	arrRegexCache.Store(pattern, c)
	return c
}

var arrVideoExtensions = []string{".mkv", ".mp4", ".avi", ".m4v", ".ts", ".m2ts", ".webm", ".ogm", ".wmv", ".mov", ".mpg", ".mpeg"}

// arrTitle prepares a title the way Sonarr's parser does before it keeps
// it as the release title (Parser.ParseTitle): the file extension goes, and
// lenticular brackets become square ones.
func arrTitle(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	for _, ext := range arrVideoExtensions {
		if strings.HasSuffix(low, ext) {
			s = s[:len(s)-len(ext)]
			break
		}
	}
	return strings.NewReplacer("【", "[", "】", "]").Replace(s)
}

// --- Qualities ---

// arrHeight maps a height to one of the resolutions Sonarr knows. Sonarr
// reads only these from a name; a height in between is taken down to the
// next one.
func arrHeight(h int) int {
	switch {
	case h <= 0:
		return 0
	case h >= 2160:
		return 2160
	case h >= 1080:
		return 1080
	case h >= 720:
		return 720
	case h >= 576:
		return 576
	case h >= 540:
		return 540
	case h >= 480:
		return 480
	}
	return 360
}

// ArrQualityOf maps Kura's parsed attributes to Sonarr's source and
// resolution, following QualityParser.ParseQualityName. ok is false when
// Sonarr would call the quality Unknown: neither a source nor a resolution
// is known.
//
//	bd + remux   blurayRaw   2160 or 1080; 1080 when the height is unknown;
//	                         a 720p "remux" is bluray 720, lower ones bluray
//	bd           bluray      2160, 1080, 576, 480 (for 360 to 540);
//	                         720 when the height is unknown
//	web-dl       web         2160, 1080, 720; 480 otherwise
//	webrip       webRip      2160, 1080, 720; 480 otherwise
//	dvd          dvd         480
//	tv           television  2160, 1080, 720; 480 (SDTV) otherwise
//	unknown      television  when the height is known (Sonarr's fallback:
//	                         HDTV-720p/1080p/2160p, SDTV below), blurayRaw
//	                         for a name that says remux
//
// VHS and laserdisc have no Sonarr source and are treated as unknown.
// Sonarr's Raw-HD (televisionRaw) is never produced.
func ArrQualityOf(a release.Attrs) (source, resolution int, ok bool) {
	h := arrHeight(a.Resolution.Value)
	hd := func(sd int) int {
		if h >= 720 {
			return h
		}
		return sd
	}
	switch a.Source.Value {
	case release.SourceBD:
		switch {
		case a.Remux.Value && (h == 0 || h >= 1080):
			return ArrSourceBlurayRaw, max(h, 1080), true
		case h >= 1080 || h == 576:
			return ArrSourceBluray, h, true
		case h == 0 || h == 720:
			return ArrSourceBluray, 720, true
		}
		return ArrSourceBluray, 480, true
	case release.SourceWeb:
		if a.Processing.Value == release.ProcWebRip {
			return ArrSourceWebRip, hd(480), true
		}
		return ArrSourceWeb, hd(480), true
	case release.SourceDVD:
		return ArrSourceDVD, 480, true
	case release.SourceTV:
		return ArrSourceTelevision, hd(480), true
	}
	if h == 0 {
		return ArrSourceUnknown, 0, false
	}
	if a.Remux.Value {
		switch {
		case h >= 1080:
			return ArrSourceBlurayRaw, h, true
		case h == 720:
			return ArrSourceBluray, 720, true
		}
		return ArrSourceBluray, 480, true
	}
	return ArrSourceTelevision, hd(480), true
}

// findQuality returns the item of the profile that holds the quality with
// this source and resolution, its position (0 is the worst) and the
// quality.
func (a *Arr) findQuality(source, resolution int) (item ArrQualityItem, rank int, q ArrQuality, ok bool) {
	for i, it := range a.Qualities {
		for _, m := range it.Qualities {
			if arrSourceValue(m.Source) == source && m.Resolution == resolution {
				return it, i, m, true
			}
		}
	}
	return ArrQualityItem{}, -1, ArrQuality{}, false
}

func (a *Arr) cutoffRank() int {
	for i, it := range a.Qualities {
		if it.ID == a.Cutoff {
			return i
		}
	}
	return len(a.Qualities) - 1
}

func (a *Arr) lowestAllowed() (ArrQualityItem, int, bool) { //nolint:unparam
	for i, it := range a.Qualities {
		if it.Allowed {
			return it, i, true
		}
	}
	return ArrQualityItem{}, -1, false
}

// --- Matching ---

// ArrInput is what the custom formats are evaluated against.
type ArrInput struct {
	// Titles are the names a title pattern may match: the indexer's title
	// first, then the file name. Sonarr tries the release title and the
	// file name the same way.
	Titles     []string
	Group      string
	Source     int
	Resolution int
	// Languages are Sonarr language IDs.
	Languages []int
}

// foldedInput is an input with its texts folded (arrFold), once for all
// patterns.
type foldedInput struct {
	ArrInput
	foldedTitles []string
	foldedGroup  string
}

func (in ArrInput) fold() foldedInput {
	out := foldedInput{ArrInput: in, foldedTitles: make([]string, len(in.Titles)), foldedGroup: arrFold(in.Group)}
	for i, t := range in.Titles {
		out.foldedTitles[i] = arrFold(t)
	}
	return out
}

// ArrFormatMatch is a format that matched, with the score it adds.
type ArrFormatMatch struct {
	Name  string `json:"name"`
	Score int    `json:"score"`
	// Via is empty for a format that matched by its specifications, and
	// "seadex_mark" for one added because Kura marked the release as a
	// SeaDex pick by its info hash.
	Via string `json:"via,omitempty"`
}

func arrLanguages(a release.Attrs) []int {
	var out []int
	for _, l := range a.AudioLanguages.Value {
		id, ok := arrLanguageIDs[strings.ToLower(l)]
		if !ok {
			if i := strings.IndexByte(l, '-'); i > 0 {
				id, ok = arrLanguageIDs[strings.ToLower(l[:i])]
			}
		}
		if ok {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		// Sonarr falls back to the original language of the series when a
		// name gives none (AggregateLanguages). Kura has no such field:
		// for anime it is Japanese.
		out = []int{arrLanguageJapanese}
	}
	return out
}

// arrInput builds the input of a candidate.
func arrInput(c Candidate) ArrInput {
	in := ArrInput{Group: c.Attrs.Group.Value, Languages: arrLanguages(c.Attrs)}
	seen := map[string]bool{}
	titles := c.MatchTitles
	if len(titles) == 0 {
		titles = []string{c.Title}
	}
	for _, t := range titles {
		if t = arrTitle(t); t != "" && !seen[t] {
			seen[t] = true
			in.Titles = append(in.Titles, t)
		}
	}
	in.Source, in.Resolution, _ = ArrQualityOf(c.Attrs)
	return in
}

// satisfied evaluates one specification, negation included. The error is a
// pattern that ran out of time.
func (s ArrSpec) satisfied(in foldedInput) (bool, error) {
	var match bool
	switch s.Implementation {
	case ArrSpecTitle, ArrSpecGroup:
		re := arrRegex(s.Pattern)
		if re.err != nil {
			return false, nil // refused at import; never stored
		}
		subjects, folded := in.Titles, in.foldedTitles
		if s.Implementation == ArrSpecGroup {
			subjects, folded = nil, nil
			if in.Group != "" {
				subjects, folded = []string{in.Group}, []string{in.foldedGroup}
			}
		}
		for i, t := range subjects {
			ok, err := re.match(t, folded[i])
			if err != nil {
				return false, err
			}
			if ok {
				match = true
				break
			}
		}
	case ArrSpecSource:
		match = in.Source == s.Value
	case ArrSpecResolution:
		match = in.Resolution == s.Value
	case ArrSpecLanguage:
		want := s.Value
		if want == arrLanguageOriginal {
			want = arrLanguageJapanese
		}
		for _, l := range in.Languages {
			if (l == want) != s.ExceptLanguage {
				match = true
			}
		}
	case ArrSpecIndexerFlag:
		// Kura reads no indexer flags: no release has one.
		match = false
	}
	return match != s.Negate, nil
}

// matches applies Sonarr's rule to one format: group the specifications by
// type; every group must have no unsatisfied required specification and at
// least one satisfied specification.
func (f ArrFormat) matches(in foldedInput) (bool, error) {
	if len(f.Specifications) == 0 {
		// specificationMatches.All(...) over nothing is true in Sonarr.
		return true, nil
	}
	type group struct{ any, requiredFailed bool }
	groups := map[string]*group{}
	for _, s := range f.Specifications {
		g := groups[s.Implementation]
		if g == nil {
			g = &group{}
			groups[s.Implementation] = g
		}
		if g.requiredFailed || (g.any && !s.Required) {
			continue // the group is decided as far as this one can change it
		}
		ok, err := s.satisfied(in)
		if err != nil {
			return false, err
		}
		if ok {
			g.any = true
		} else if s.Required {
			g.requiredFailed = true
		}
	}
	for _, g := range groups {
		if g.requiredFailed || !g.any {
			return false, nil
		}
	}
	return true, nil
}

// Match returns the formats that match an input, in the profile's order,
// and the names of the formats whose patterns ran out of time.
func (a *Arr) Match(in ArrInput) (matched []ArrFormatMatch, timedOut []string) {
	folded := in.fold()
	for _, f := range a.Formats {
		ok, err := f.matches(folded)
		if err != nil {
			timedOut = append(timedOut, f.Name)
			continue
		}
		if ok {
			matched = append(matched, ArrFormatMatch{Name: f.Name, Score: f.Score})
		}
	}
	return matched, timedOut
}

// firstFormat returns the format of the first name that exists.
func (a *Arr) firstFormat(names []string) (ArrFormat, bool) {
	for _, n := range names {
		for _, f := range a.Formats {
			if strings.EqualFold(f.Name, n) {
				return f, true
			}
		}
	}
	return ArrFormat{}, false
}

// addMarked adds the first existing format of a list, unless one of the
// list matched already.
func (a *Arr) addMarked(matched []ArrFormatMatch, names []string) []ArrFormatMatch {
	for _, n := range names {
		for _, m := range matched {
			if strings.EqualFold(m.Name, n) {
				return matched
			}
		}
	}
	if f, ok := a.firstFormat(names); ok {
		return append(matched, ArrFormatMatch{Name: f.Name, Score: f.Score, Via: "seadex_mark"})
	}
	return matched
}

// SeaDexFormats names the format each SeaDex mark resolves to in this
// section; "" when none of the configured names exists.
func (a *Arr) SeaDexFormats() (best, alt, remux string) {
	first := func(names []string) string {
		f, _ := a.firstFormat(names)
		return f.Name
	}
	return first(a.SeaDex.Best), first(a.SeaDex.Alt), first(a.SeaDex.Remux)
}

// ArrDecision is the Sonarr-side part of a decision.
type ArrDecision struct {
	// Quality is the name of the Sonarr quality the release maps to;
	// "Unknown" when Sonarr would not know it.
	Quality string `json:"quality"`
	// QualityItem is the profile item that holds it: the quality itself or
	// its group.
	QualityItem string `json:"quality_item"`
	// QualityRank is the position of that item, 1 for the worst; 0 when
	// the quality is not in the profile.
	QualityRank       int              `json:"quality_rank"`
	QualityAllowed    bool             `json:"quality_allowed"`
	FormatScore       int              `json:"format_score"`
	MinFormatScore    int              `json:"min_format_score"`
	CutoffFormatScore int              `json:"cutoff_format_score"`
	Formats           []ArrFormatMatch `json:"formats"`
}

// Score scale of a profile with an arr section. The quality rank is the
// top band; a format point is worth arrFormatUnit so that Kura's
// tie-breakers (under 1000 in all) stay below one format point. Above them
// all is the SeaDex best pick in mode upgrade_target: the library publishes
// the higher score, so the pick must outscore what it replaces.
const (
	pointsArrTarget = 1_000_000_000_000
	stepArrQuality  = 2_000_000_000 // above the whole spread of the format score, minus to plus the clamp
	arrFormatUnit   = 1_000
	arrFormatClamp  = 999_999 // format points that fit under one quality rank
	arrMarginPoints = 100     // default comparable margin, in format points
	arrWholePoints  = 1_000   // see wholeBelow
)

// Bands of an arr-scored contribution.
const (
	BandArrQuality = "arr_quality"
	BandArrFormat  = "arr_format"
)

// arrEvaluate does the Sonarr part of an evaluation: the quality
// allow-list, the format score with its minimum, and the two top bands of
// the score.
func (e *eval) arrEvaluate(c Candidate) {
	a := e.p.Arr
	in := arrInput(c)
	d := &ArrDecision{MinFormatScore: a.MinFormatScore, CutoffFormatScore: a.CutoffFormatScore, Formats: []ArrFormatMatch{}}
	e.d.Arr = d

	// Quality.
	src, res, known := ArrQualityOf(c.Attrs)
	prov := c.Attrs.Source.Provenance
	if !prov.Known() {
		prov = c.Attrs.Resolution.Provenance
	}
	item, rank, q, found := a.findQuality(src, res)
	note := ""
	switch {
	case !known && found && item.Allowed:
		// The profile allows Sonarr's "Unknown" quality.
	case !known && c.SeaDex != "":
		// A SeaDex pick is described from a file name of its record,
		// which may state nothing. It is not refused for that; it ranks
		// with the lowest quality the profile allows.
		if item, rank, found = a.lowestAllowed(); found {
			q = ArrQuality{Name: "Unknown"}
			note = "neither a source nor a resolution is known; a SeaDex pick is not refused for that and ranks with the lowest allowed quality"
			break
		}
		fallthrough
	case !known:
		found = false
		d.Quality = "Unknown"
		e.reject("quality_not_allowed", "source", prov, "neither a source nor a resolution is known: Sonarr calls this quality Unknown, which the profile does not allow")
	case !found:
		d.Quality = fmt.Sprintf("%s %dp", ArrSourceName(src), res)
		e.reject("quality_not_allowed", "source", prov, "the profile has no quality for source %s at %dp", ArrSourceName(src), res)
	case !item.Allowed:
		found = false
		d.Quality, d.QualityItem, d.QualityRank = q.Name, item.Name, rank+1
		e.reject("quality_not_allowed", "source", prov, "quality %s is not allowed by the profile", q.Name)
	default:
		if item.Name != q.Name {
			note = "in the group " + item.Name + ", whose qualities rank the same"
		}
		if c.Attrs.Source.Value == "" {
			note = strings.TrimPrefix(note+"; the source is not stated: Sonarr falls back to television for a name that gives only a resolution", "; ")
		}
	}
	if found {
		d.Quality, d.QualityItem, d.QualityRank, d.QualityAllowed = q.Name, item.Name, rank+1, true
		e.add(BandArrQuality, "arr_quality:"+q.Name, "source", prov, (rank+1)*stepArrQuality, note)
	}

	if e.p.SeaDex == SeaDexUpgradeTarget && c.SeaDex == SeaDexBest {
		e.d.Contributions = append(e.d.Contributions, Contribution{Rule: "seadex_target", Points: pointsArrTarget, Attr: "seadex",
			Provenance: release.Declared, Band: BandCurated, Note: "the profile's upgrade target"})
		e.d.Score += pointsArrTarget
	}

	// Formats.
	matched, timedOut := a.Match(in)
	for _, name := range timedOut {
		e.reject("format_timeout", "format", release.Parsed, "a pattern of custom format %q did not finish within %s on this title; the format could not be evaluated", name, ArrRegexTimeout)
	}
	switch c.SeaDex {
	case SeaDexBest:
		matched = a.addMarked(matched, a.SeaDex.Best)
	case SeaDexAlt:
		matched = a.addMarked(matched, a.SeaDex.Alt)
	}
	if c.SeaDex != "" && src == ArrSourceBlurayRaw {
		matched = a.addMarked(matched, a.SeaDex.Remux)
	}
	total := 0
	for _, m := range matched {
		total += m.Score
		note := fmt.Sprintf("custom format score %+d", m.Score)
		prov := release.Parsed
		if m.Via != "" {
			note += "; added for Kura's SeaDex mark, which comes from the info hash"
			prov = release.Declared
		}
		e.d.Contributions = append(e.d.Contributions, Contribution{Rule: "format:" + m.Name, Points: m.Score * arrFormatUnit, Attr: "format", Provenance: prov, Band: BandArrFormat, Note: note})
	}
	d.Formats, d.FormatScore = append(d.Formats, matched...), total
	e.d.Score += min(max(total, -arrFormatClamp), arrFormatClamp) * arrFormatUnit
	if total < a.MinFormatScore {
		named := false
		for _, m := range matched {
			if m.Score <= ArrRejectScore {
				named = true
				e.reject("format_rejected", "format", release.Parsed, "custom format %q (score %d) matches; the format score %d is below the profile's minimum %d", m.Name, m.Score, total, a.MinFormatScore)
			}
		}
		if !named {
			e.reject("format_score_too_low", "format", release.Parsed, "the custom format score %d is below the profile's minimum %d (%s)", total, a.MinFormatScore, arrFormatList(matched))
		}
	}
}

func arrFormatList(matched []ArrFormatMatch) string {
	if len(matched) == 0 {
		return "no format matches"
	}
	parts := make([]string, 0, len(matched))
	for _, m := range matched {
		parts = append(parts, fmt.Sprintf("%s %+d", m.Name, m.Score))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// arrMeetsCutoff is Sonarr's cutoff (UpgradableSpecification.CutoffNotMet):
// the quality is at or above the cutoff item and the format score is at or
// above the cutoff score. With upgrades off Sonarr uses the first allowed
// quality and the minimum score instead; Kura never upgrades then, so the
// difference cannot show.
func arrMeetsCutoff(a *Arr, d *ArrDecision) bool {
	return d != nil && d.QualityAllowed && d.QualityRank-1 >= a.cutoffRank() && d.FormatScore >= a.CutoffFormatScore
}

// arrUpgrade is Sonarr's UpgradableSpecification.IsUpgradable for an
// episode that is below the cutoff, without the revision rules (Kura has
// its own version rule). why is empty for an upgrade.
func arrUpgrade(a *Arr, d Decision, ex Existing) (bool, string) {
	if d.Arr == nil {
		return false, "the release has no Sonarr quality"
	}
	newRank, curRank := d.Arr.QualityRank, ex.QualityRank
	belowCutoff := curRank-1 < a.cutoffRank()
	switch {
	case newRank > curRank && belowCutoff:
		return true, ""
	case newRank < curRank:
		return false, "the library's quality ranks higher"
	case newRank > curRank:
		return false, "the library's quality is at the cutoff"
	case d.Arr.FormatScore <= ex.FormatScore:
		return false, fmt.Sprintf("format score %d does not improve on the library's %d", d.Arr.FormatScore, ex.FormatScore)
	case ex.FormatScore >= a.CutoffFormatScore:
		return false, "the library's format score is at the cutoff"
	case d.Arr.FormatScore < ex.FormatScore+a.MinUpgradeFormatScore:
		return false, fmt.Sprintf("format score %d is not %d above the library's %d", d.Arr.FormatScore, a.MinUpgradeFormatScore, ex.FormatScore)
	}
	return true, ""
}
