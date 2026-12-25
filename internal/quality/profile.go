// Package quality is Kura's release-preference model for anime. It is not a
// port of Sonarr's quality ladder and custom formats: a release is a set of
// typed attributes, each with a provenance, and a profile is a set of typed
// rules over them. Evaluation is two phases, typed hard rejections and then
// banded additive scoring in which every point is attributed to a rule.
//
// Everything here is a pure function of its arguments: no clock, no
// randomness, no I/O. See README.md for the bands and the cost model.
package quality

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// SchemaVersion is the version of the profile document this build writes.
const SchemaVersion = 1

// Preference levels shared by several rules.
const (
	Ignore  = "ignore"
	Prefer  = "prefer"
	Require = "require"
	Avoid   = "avoid"
)

// Dual-audio rules.
const (
	DualWanted   = "wanted"
	DualRequired = "required"
	DualUnwanted = "unwanted"
)

// SeaDex modes.
const (
	SeaDexIgnore        = "ignore"
	SeaDexPrefer        = "prefer"
	SeaDexRequire       = "require"
	SeaDexUpgradeTarget = "upgrade_target"
)

// Batch preferences.
const (
	BatchPrefer  = "prefer"
	BatchNeutral = "neutral"
	BatchAvoid   = "avoid"
)

// Uncached policies: what to do with a release the debrid cache does not
// hold when a backend marked "uncached" is configured.
const (
	UncachedNever    = "never"
	UncachedFallback = "fallback"    // after every candidate missed the cache
	UncachedBest     = "prefer_best" // at the first miss of the best candidate
)

// Foreign-release rule: what to do with a release whose name is written in
// a script that marks it as made for another language.
const (
	ForeignReject = "reject"
	ForeignIgnore = "ignore"
)

// SourceTiers is the full source ladder, best first.
var SourceTiers = []string{"bd_remux", "bd", "web_dl", "webrip", "dvd", "tv", "other"}

// Profile is the stored document of a quality profile.
type Profile struct {
	SchemaVersion int `json:"schema_version"`
	// Sources is the ladder of accepted source tiers, best first. A known
	// source that is not listed is rejected.
	Sources []string `json:"sources"`
	// SourceStrict rejects a release whose source is unknown or inferred.
	SourceStrict bool           `json:"source_strict"`
	Resolution   ResolutionRule `json:"resolution"`
	Video        VideoRule      `json:"video"`
	Audio        AudioRule      `json:"audio"`
	Subtitles    SubtitleRule   `json:"subtitles"`
	Groups       GroupRule      `json:"groups"`
	// PreferHigherVersion scores v2 above v1. Within one group and source
	// a higher version is always an upgrade, whatever the increment.
	PreferHigherVersion bool     `json:"prefer_higher_version"`
	Size                SizeRule `json:"size"`
	// PreferredIndexers and PreferredBackends are names, best first. The
	// indexer is a tie-breaker in the score; the backend order is used when
	// a release is submitted.
	PreferredIndexers []string `json:"preferred_indexers"`
	PreferredBackends []string `json:"preferred_backends"`
	Batch             string   `json:"batch"`
	SeaDex            string   `json:"seadex"`
	Uncensored        string   `json:"uncensored"` // ignore or prefer
	Cutoff            Cutoff   `json:"cutoff"`
	Upgrades          Upgrades `json:"upgrades"`
	Uncached          string   `json:"uncached"`
	// ForeignRelease is "reject" (the default, also for a document that
	// lacks the field) or "ignore". A release named in Cyrillic, Arabic,
	// Hangul, Thai, Hebrew or Devanagari script is rejected with
	// foreign_release unless its name states an audio language and a
	// subtitle language that satisfy the profile's required ones.
	ForeignRelease string `json:"foreign_release"`
	// ComparableMargin is the score difference inside which two releases
	// count as comparable for the batch optimiser. 0 means 10000, one
	// group tier.
	ComparableMargin int `json:"comparable_margin"`
	// Arr, when present, is a Sonarr quality profile with its custom
	// formats (ADR 0024). The profile then takes its quality allow-list,
	// its ranking and its cutoff from it: sources, resolution, video,
	// groups, the codec ranks, cutoff and upgrades.min_increment are not
	// read. Every other typed rule still rejects on top.
	Arr *Arr `json:"arr,omitempty"`
}

// UpgradesAllowed reports whether an episode below the cutoff may be
// replaced. An arr-scored profile needs both switches on: Sonarr's and
// Kura's own.
func (p Profile) UpgradesAllowed() bool {
	return p.Upgrades.Allowed && (p.Arr == nil || p.Arr.UpgradeAllowed)
}

// Margin is the score difference inside which two releases count as
// comparable for the batch optimiser: comparable_margin when it is set,
// else one group tier, or 100 custom-format points for an arr-scored
// profile.
func (p Profile) Margin() int {
	switch {
	case p.ComparableMargin > 0:
		return p.ComparableMargin
	case p.Arr != nil:
		// 100 format points, and Kura's tie-breakers on top of them.
		return arrMarginPoints*arrFormatUnit + arrFormatUnit - 1
	}
	return stepGroup
}

// ResolutionRule bounds and prefers a video height.
type ResolutionRule struct {
	Min       int `json:"min"`
	Max       int `json:"max"`
	Preferred int `json:"preferred"`
	// Strict rejects a release whose resolution is unknown when a bound is
	// set.
	Strict bool `json:"strict"`
}

// VideoRule holds codec, bit-depth and HDR preferences.
type VideoRule struct {
	PreferCodecs []string `json:"prefer_codecs"` // families: H.264, HEVC, AV1
	RejectCodecs []string `json:"reject_codecs"`
	TenBit       string   `json:"ten_bit"` // ignore, prefer, avoid
	HDR          string   `json:"hdr"`     // ignore, prefer, avoid
}

// AudioRule holds audio requirements and preferences.
type AudioRule struct {
	// RequiredLanguages must all be present.
	RequiredLanguages []string `json:"required_languages"`
	// Strict rejects a release whose audio languages are unknown or only
	// inferred.
	Strict          bool     `json:"strict"`
	DualAudio       string   `json:"dual_audio"` // ignore, wanted, required, unwanted
	DualAudioStrict bool     `json:"dual_audio_strict"`
	CodecRanks      []string `json:"codec_ranks"` // best first: FLAC, Opus, AAC...
}

// SubtitleRule holds subtitle requirements and preferences.
type SubtitleRule struct {
	RequiredLanguages []string `json:"required_languages"`
	Strict            bool     `json:"strict"`
	ASS               string   `json:"ass"` // ignore, prefer, require
	ASSStrict         bool     `json:"ass_strict"`
	// RejectSignsOnly refuses a release whose subtitles are declared to be
	// signs and songs only.
	RejectSignsOnly bool `json:"reject_signs_only"`
}

// GroupRule ranks release groups per source class.
type GroupRule struct {
	// Tiers maps a source class ("bd", "web", "other") to tiers of group
	// names, best tier first.
	Tiers    map[string][][]string `json:"tiers"`
	Rejected []string              `json:"rejected"`
}

// SizeRule bounds the size of a release per episode. The per-minute bounds,
// when one is set, apply when the episode runtime is known; otherwise the
// per-episode bounds do. 0 means no bound.
type SizeRule struct {
	MinMBPerMinute  float64 `json:"min_mb_per_minute"`
	MaxMBPerMinute  float64 `json:"max_mb_per_minute"`
	MinMBPerEpisode float64 `json:"min_mb_per_episode"`
	MaxMBPerEpisode float64 `json:"max_mb_per_episode"`
}

// PerMinute reports whether a per-minute bound is set.
func (s SizeRule) PerMinute() bool { return s.MinMBPerMinute > 0 || s.MaxMBPerMinute > 0 }

// Cutoff is the predicate "good enough": an episode that meets it is not
// upgraded. Source is a tier of the ladder; empty means the top one.
type Cutoff struct {
	Source     string `json:"source"`
	Resolution int    `json:"resolution"`
}

// Upgrades says whether and when an existing episode may be replaced.
type Upgrades struct {
	Allowed      bool `json:"allowed"`
	MinIncrement int  `json:"min_increment"`
}

// Default returns the profile a new installation starts with: Japanese
// audio, English subtitles, Blu-ray preferred, 1080p, SeaDex preferred.
func Default() Profile {
	return Profile{
		SchemaVersion: SchemaVersion,
		Sources:       []string{"bd_remux", "bd", "web_dl", "webrip", "dvd", "tv"},
		Resolution:    ResolutionRule{Min: 480, Max: 1080, Preferred: 1080},
		Video:         VideoRule{PreferCodecs: []string{"HEVC", "H.264"}, RejectCodecs: []string{}, TenBit: Prefer, HDR: Ignore},
		Audio: AudioRule{RequiredLanguages: []string{"ja"}, DualAudio: Ignore,
			CodecRanks: []string{"FLAC", "Opus", "AAC", "AC3", "EAC3"}},
		Subtitles:           SubtitleRule{RequiredLanguages: []string{"en"}, ASS: Prefer, RejectSignsOnly: true},
		Groups:              DefaultGroups(),
		PreferHigherVersion: true,
		Size:                SizeRule{MinMBPerEpisode: 30, MaxMBPerEpisode: 12000},
		PreferredIndexers:   []string{},
		PreferredBackends:   []string{},
		Batch:               BatchPrefer,
		SeaDex:              SeaDexPrefer,
		Uncensored:          Prefer,
		Cutoff:              Cutoff{Source: "bd", Resolution: 1080},
		Upgrades:            Upgrades{Allowed: true, MinIncrement: 1},
		Uncached:            UncachedNever,
		ForeignRelease:      ForeignReject,
	}
}

// DefaultGroups is the default group tier table. It is data written for
// Kura, in the spirit of the TRaSH Guides anime tiers (MIT) and of SeaDex's
// picks, which inspired the idea of ranking a group per source class; it is
// not a copy of either and it claims nothing about any group. It is a
// starting point that a person is expected to edit.
func DefaultGroups() GroupRule {
	return GroupRule{
		Tiers: map[string][][]string{
			"bd": {
				{"MTBB", "smol", "Vodes", "LYS1TH3A", "Arid", "Okay-Subs", "sam"},
				{"Kulot", "ZeroBuild", "Aergia", "Legion", "Kametsu", "Kaleido-subs"},
				{"Beatrice-Raws", "Commie", "GJM", "Doki", "Nii-sama", "Orphan"},
				{"Judas", "EMBER", "DB", "Cleo", "Anime Time"},
			},
			"web": {
				{"MTBB", "GJM", "Kaleido-subs", "Commie", "Chihiro", "Nii-sama", "Orphan"},
				{"SubsPlease", "Erai-raws", "ToonsHub", "VARYG", "Tsundere-Raws"},
				{"HorribleSubs", "ASW", "Judas", "EMBER"},
			},
		},
		Rejected: []string{"DeadFish", "AnimeRG", "bonkai77", "Pantsu"},
	}
}

func oneOf(v string, allowed ...string) bool {
	return slices.Contains(allowed, v)
}

// Normalize fills the empty fields of a profile with their neutral values,
// so a document written by an older build or by hand evaluates the same
// way every time.
func (p *Profile) Normalize() {
	if p.SchemaVersion == 0 {
		p.SchemaVersion = SchemaVersion
	}
	def := func(dst *string, v string) {
		if *dst == "" {
			*dst = v
		}
	}
	def(&p.Video.TenBit, Ignore)
	def(&p.Video.HDR, Ignore)
	def(&p.Audio.DualAudio, Ignore)
	def(&p.Subtitles.ASS, Ignore)
	def(&p.Batch, BatchNeutral)
	def(&p.SeaDex, SeaDexIgnore)
	def(&p.Uncensored, Ignore)
	def(&p.Uncached, UncachedNever)
	// Not a neutral value, on purpose: a profile written before the rule
	// existed gets it.
	def(&p.ForeignRelease, ForeignReject)
	if len(p.Sources) == 0 {
		p.Sources = append([]string(nil), SourceTiers...)
	}
	if p.Groups.Tiers == nil {
		p.Groups.Tiers = map[string][][]string{}
	}
	if p.Arr != nil {
		// A copy: Normalize runs on profiles passed by value.
		a := *p.Arr
		a.normalize()
		p.Arr = &a
	}
}

// Validate checks a profile document. The result maps a field path to what
// is wrong with it; it is empty for a valid profile.
func (p Profile) Validate() map[string]string {
	bad := map[string]string{}
	if p.SchemaVersion != SchemaVersion {
		bad["schema_version"] = fmt.Sprintf("must be %d", SchemaVersion)
	}
	seen := map[string]bool{}
	for i, s := range p.Sources {
		if !oneOf(s, SourceTiers...) {
			bad[fmt.Sprintf("sources[%d]", i)] = "must be one of " + strings.Join(SourceTiers, ", ")
		}
		if seen[s] {
			bad[fmt.Sprintf("sources[%d]", i)] = "listed twice"
		}
		seen[s] = true
	}
	if len(p.Sources) == 0 {
		bad["sources"] = "at least one source tier is needed"
	}
	r := p.Resolution
	if r.Min < 0 || r.Max < 0 || r.Preferred < 0 || r.Min > 4320 || r.Max > 4320 || r.Preferred > 4320 {
		bad["resolution"] = "heights must be from 0 to 4320"
	} else if r.Max != 0 && r.Min > r.Max {
		bad["resolution"] = "min is above max"
	} else if r.Preferred != 0 && ((r.Min != 0 && r.Preferred < r.Min) || (r.Max != 0 && r.Preferred > r.Max)) {
		bad["resolution.preferred"] = "outside the bounds"
	}
	if !oneOf(p.Video.TenBit, Ignore, Prefer, Avoid) {
		bad["video.ten_bit"] = "must be ignore, prefer or avoid"
	}
	if !oneOf(p.Video.HDR, Ignore, Prefer, Avoid) {
		bad["video.hdr"] = "must be ignore, prefer or avoid"
	}
	for _, c := range p.Video.PreferCodecs {
		for _, x := range p.Video.RejectCodecs {
			if strings.EqualFold(c, x) {
				bad["video.reject_codecs"] = c + " is both preferred and rejected"
			}
		}
	}
	if !oneOf(p.Audio.DualAudio, Ignore, DualWanted, DualRequired, DualUnwanted) {
		bad["audio.dual_audio"] = "must be ignore, wanted, required or unwanted"
	}
	for name, list := range map[string][]string{"audio.required_languages": p.Audio.RequiredLanguages, "subtitles.required_languages": p.Subtitles.RequiredLanguages} {
		for _, l := range list {
			if len(l) < 2 || len(l) > 8 || strings.ToLower(l) != l {
				bad[name] = "languages are lower-case codes such as ja and en"
			}
		}
	}
	if !oneOf(p.Subtitles.ASS, Ignore, Prefer, Require) {
		bad["subtitles.ass"] = "must be ignore, prefer or require"
	}
	for class, tiers := range p.Groups.Tiers {
		if !oneOf(class, "bd", "web", "other") {
			bad["groups.tiers."+class] = "the source class must be bd, web or other"
		}
		if len(tiers) > 9 {
			bad["groups.tiers."+class] = "at most 9 tiers"
		}
	}
	s := p.Size
	if s.MinMBPerMinute < 0 || s.MaxMBPerMinute < 0 || s.MinMBPerEpisode < 0 || s.MaxMBPerEpisode < 0 {
		bad["size"] = "bounds must not be negative"
	} else if (s.MaxMBPerMinute != 0 && s.MinMBPerMinute > s.MaxMBPerMinute) || (s.MaxMBPerEpisode != 0 && s.MinMBPerEpisode > s.MaxMBPerEpisode) {
		bad["size"] = "a minimum is above its maximum"
	}
	if !oneOf(p.Batch, BatchPrefer, BatchNeutral, BatchAvoid) {
		bad["batch"] = "must be prefer, neutral or avoid"
	}
	if !oneOf(p.SeaDex, SeaDexIgnore, SeaDexPrefer, SeaDexRequire, SeaDexUpgradeTarget) {
		bad["seadex"] = "must be ignore, prefer, require or upgrade_target"
	}
	if !oneOf(p.ForeignRelease, ForeignReject, ForeignIgnore) {
		bad["foreign_release"] = "must be reject or ignore"
	}
	if !oneOf(p.Uncensored, Ignore, Prefer) {
		bad["uncensored"] = "must be ignore or prefer"
	}
	if !oneOf(p.Uncached, UncachedNever, UncachedFallback, UncachedBest) {
		bad["uncached"] = "must be never, fallback or prefer_best"
	}
	if c := p.Cutoff.Source; c != "" && !seen[c] {
		bad["cutoff.source"] = "must be one of the profile's sources"
	}
	if p.Cutoff.Resolution < 0 || p.Cutoff.Resolution > 4320 {
		bad["cutoff.resolution"] = "must be from 0 to 4320"
	}
	if p.Upgrades.MinIncrement < 0 {
		bad["upgrades.min_increment"] = "must not be negative"
	}
	if p.ComparableMargin < 0 {
		bad["comparable_margin"] = "must not be negative"
	}
	if p.Arr != nil {
		p.Arr.validate(bad)
	}
	return bad
}

// ParseProfile reads a stored profile document. Unknown fields are refused,
// so a typing mistake in a hand-edited document is not silently ignored.
func ParseProfile(doc []byte) (Profile, error) {
	var p Profile
	dec := json.NewDecoder(strings.NewReader(string(doc)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fmt.Errorf("quality profile: %w", err)
	}
	p.Normalize()
	if bad := p.Validate(); len(bad) > 0 {
		keys := make([]string, 0, len(bad))
		for k := range bad {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return p, fmt.Errorf("quality profile: %s: %s", keys[0], bad[keys[0]])
	}
	return p, nil
}

func normGroup(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// groupTier returns the 0-based tier of a group for a source class and the
// number of tiers in that class; tier is -1 for a group that is not listed.
func (g GroupRule) groupTier(class, group string) (tier, tiers int) {
	list := g.Tiers[class]
	n := normGroup(group)
	for i, t := range list {
		for _, name := range t {
			if n != "" && normGroup(name) == n {
				return i, len(list)
			}
		}
	}
	return -1, len(list)
}

// Known reports whether a release group has a tier in any source class: the
// profile vouches for it as an anime release group.
func (g GroupRule) Known(group string) bool {
	for class := range g.Tiers {
		if t, _ := g.groupTier(class, group); t >= 0 {
			return true
		}
	}
	return false
}

func (g GroupRule) rejected(group string) bool {
	n := normGroup(group)
	for _, r := range g.Rejected {
		if n != "" && normGroup(r) == n {
			return true
		}
	}
	return false
}

func indexFold(list []string, v string) int {
	return slices.IndexFunc(list, func(x string) bool { return strings.EqualFold(x, v) })
}
