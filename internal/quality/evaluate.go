package quality

import (
	"fmt"
	"slices"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/release"
)

// Score bands. A band's step is larger than everything the bands below it
// can add up to, so a small preference never outvotes a large one.
const (
	pointsSeaDexBest = 20_000_000
	pointsSeaDexAlt  = 10_000_000
	stepSource       = 1_000_000 // per rung of the source ladder
	pointsResolution = 100_000   // the preferred height; half for another allowed one; see resolutionPoints
	stepGroup        = 10_000    // per group tier
	pointsPreference = 1_000     // one satisfied preference
	stepVersion      = 100       // per release version
	pointsBatch      = 50
	pointsIndexer    = 30
)

// Bands of a contribution.
const (
	BandCurated    = "curated"
	BandSource     = "source"
	BandResolution = "resolution"
	BandGroup      = "group"
	BandPreference = "preference"
	BandTieBreak   = "tie_break"
)

// Rejection is one typed reason a release is refused.
type Rejection struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
	// Attr and Provenance name the attribute that triggered it, when one
	// did.
	Attr       string             `json:"attr,omitempty"`
	Provenance release.Provenance `json:"provenance,omitempty"`
}

// Contribution is one attributed part of the score.
type Contribution struct {
	Rule       string             `json:"rule"`
	Points     int                `json:"points"`
	Attr       string             `json:"attr"`
	Provenance release.Provenance `json:"provenance"`
	Band       string             `json:"band"`
	// Note says why the points are what they are, in particular when an
	// unknown or inferred value was scored at a reduced rate.
	Note string `json:"note,omitempty"`
}

// Decision is the evaluation of one release against a profile.
type Decision struct {
	Accepted      bool           `json:"accepted"`
	Rejections    []Rejection    `json:"rejections"`
	Score         int            `json:"score"`
	Contributions []Contribution `json:"contributions"`
	// MeetsCutoff reports whether the release, once in the library, would
	// be at or above the profile's cutoff.
	MeetsCutoff bool `json:"meets_cutoff"`
	// Arr is set for a profile that takes its scoring from a Sonarr
	// profile: the Sonarr quality, and the custom formats that match.
	Arr *ArrDecision `json:"arr,omitempty"`
}

// SeaDex marks.
const (
	SeaDexBest = "best"
	SeaDexAlt  = "alt"
)

// Candidate is a release with what the search learned about it.
type Candidate struct {
	// Key identifies the candidate; it is the last tie-breaker.
	Key   string
	Title string
	// MatchTitles are the names the custom-format patterns of an
	// arr-scored profile are tried on: the indexer's title and, when the
	// release is described from somewhere else, the file name it was
	// described from. Empty means Title.
	MatchTitles []string
	Attrs       release.Attrs
	Size        int64
	// Indexer is the name PreferredIndexers is matched against.
	Indexer  string
	Coverage []domain.EpisodeRef
	// SeaDex is "", "best" or "alt". SeaDexListed is true when SeaDex has
	// an entry for the anime at all.
	SeaDex       string
	SeaDexListed bool
	OffTarget    bool
	Blocklisted  bool
	BlockReason  string
	// RuntimeMinutes is the average runtime of the covered episodes; 0
	// when it is not known.
	RuntimeMinutes int
	// NotGrabbable, when not empty, says why the release cannot be acquired
	// at all whatever the profile: it is in the library already, it has no
	// download payload, its coverage is a guess.
	NotGrabbable string
}

type eval struct {
	p Profile
	d Decision
}

func (e *eval) reject(code, attr string, prov release.Provenance, format string, args ...any) {
	e.d.Rejections = append(e.d.Rejections, Rejection{Code: code, Detail: fmt.Sprintf(format, args...), Attr: attr, Provenance: prov})
}

func (e *eval) add(band, rule, attr string, prov release.Provenance, points int, note string) {
	if e.p.Arr != nil && band != BandTieBreak && band != BandArrQuality {
		// The Sonarr profile replaces Kura's own bands; the typed rules
		// that still run reject, and add nothing.
		return
	}
	e.d.Contributions = append(e.d.Contributions, Contribution{Rule: rule, Points: points, Attr: attr, Provenance: prov, Band: band, Note: note})
	e.d.Score += points
}

// requirement applies one "required" rule. A value that is confirmed,
// declared or parsed decides it: satisfied scores full points, violated
// rejects with missCode. A value that is inferred or unknown never
// satisfies it: under a strict rule the release is rejected with
// unconfirmed_<attr>, otherwise it scores reduced points (half when the
// inference agrees, none otherwise) and the contribution says so.
func (e *eval) requirement(rule, attr string, prov release.Provenance, satisfied, strict bool, missCode, have, want string) {
	switch {
	case prov.Known() && satisfied:
		e.add(BandPreference, rule, attr, prov, pointsPreference, "")
	case prov.Known():
		e.reject(missCode, attr, prov, "%s is %s (%s); %s", attr, have, prov, want)
	case strict:
		what := "unknown"
		if prov == release.Inferred {
			what = "only inferred (" + have + ")"
		}
		e.reject("unconfirmed_"+attr, attr, prov, "%s is %s and the profile requires it strictly; %s", attr, what, want)
	case prov == release.Inferred && satisfied:
		e.add(BandPreference, rule, attr, prov, pointsPreference/2, "inferred, not stated: scored at half and not counted as satisfying the requirement")
	default:
		e.add(BandPreference, rule, attr, prov, 0, "unknown: not counted as satisfying the requirement")
	}
}

func hasAll(have []string, want []string) (missing string, ok bool) {
	for _, w := range want {
		if !slices.ContainsFunc(have, func(h string) bool { return h == w || strings.HasPrefix(h, w+"-") }) {
			return w, false
		}
	}
	return "", true
}

// meetsCutoff evaluates the cutoff predicate on attributes alone.
func meetsCutoff(p Profile, a release.Attrs, seadex string, listed bool) bool {
	if p.SeaDex == SeaDexUpgradeTarget && listed {
		// The SeaDex pick is the target: nothing else is good enough, and
		// the pick is, whatever its source.
		return seadex == SeaDexBest
	}
	rank := slices.Index(p.Sources, a.SourceTier())
	if rank < 0 || !a.Source.Provenance.Known() {
		return false
	}
	want := 0
	if p.Cutoff.Source != "" {
		want = slices.Index(p.Sources, p.Cutoff.Source)
	}
	if want < 0 || rank > want {
		return false
	}
	if p.Cutoff.Resolution > 0 && (!a.Resolution.Provenance.Known() || a.Resolution.Value < p.Cutoff.Resolution) {
		return false
	}
	return true
}

// resolutionPoints is what the preferred height scores. It doubles for a
// profile with so many group tiers that the first one would make up for
// another height.
func resolutionPoints(g GroupRule) int {
	for _, tiers := range g.Tiers {
		if len(tiers)*stepGroup >= pointsResolution/2 {
			return 2 * pointsResolution
		}
	}
	return pointsResolution
}

// native is the part of Kura's own model that an arr section replaces: the
// source ladder, the resolution bounds, the group tiers and the video
// preferences.
func (e *eval) native(c Candidate) {
	p, a := e.p, c.Attrs
	// Source.
	tier := a.SourceTier()
	rank := slices.Index(p.Sources, tier)
	switch {
	case tier == "" || !a.Source.Provenance.Known():
		if p.SourceStrict {
			e.reject("unconfirmed_source", "source", a.Source.Provenance, "the source is unknown and the profile requires it strictly")
		} else {
			e.add(BandSource, "source_tier", "source", a.Source.Provenance, 0, "unknown source: no points")
		}
	case rank < 0:
		e.reject("source_not_allowed", "source", a.Source.Provenance, "source %s is not in the profile's ladder", tier)
	default:
		e.add(BandSource, "source_tier:"+tier, "source", a.Source.Provenance, (len(p.Sources)-rank)*stepSource, "")
	}

	// Resolution.
	res, rp := a.Resolution.Value, a.Resolution.Provenance
	points := resolutionPoints(p.Groups)
	bounded := p.Resolution.Min > 0 || p.Resolution.Max > 0
	switch {
	case !rp.Known() || res == 0:
		if p.Resolution.Strict && bounded {
			e.reject("unconfirmed_resolution", "resolution", rp, "the resolution is unknown and the profile requires it strictly")
		} else {
			e.add(BandResolution, "resolution", "resolution", rp, 0, "unknown resolution: no points")
		}
	case p.Resolution.Min > 0 && res < p.Resolution.Min:
		e.reject("resolution_too_low", "resolution", rp, "%dp is below the minimum %dp", res, p.Resolution.Min)
	case p.Resolution.Max > 0 && res > p.Resolution.Max:
		e.reject("resolution_too_high", "resolution", rp, "%dp is above the maximum %dp", res, p.Resolution.Max)
	case p.Resolution.Preferred == 0 || res == p.Resolution.Preferred:
		e.add(BandResolution, "resolution_preferred", "resolution", rp, points, "")
	default:
		e.add(BandResolution, "resolution_allowed", "resolution", rp, points/2, fmt.Sprintf("%dp is allowed; %dp is preferred", res, p.Resolution.Preferred))
	}

	// Release group.
	group := a.Group.Value
	if p.Groups.rejected(group) {
		e.reject("group_rejected", "group", a.Group.Provenance, "group %s is on the profile's rejected list", group)
	}
	class := a.SourceClass()
	if t, n := p.Groups.groupTier(class, group); t >= 0 {
		e.add(BandGroup, fmt.Sprintf("group_tier:%s:%d", class, t+1), "group", a.Group.Provenance, (n-t)*stepGroup, "")
	} else {
		e.add(BandGroup, "group_unlisted", "group", a.Group.Provenance, 0, "the group has no tier for source class "+class)
	}

	// Video.
	if codec := a.VideoCodec.Value; codec != "" {
		if indexFold(p.Video.RejectCodecs, codec) >= 0 {
			e.reject("codec_rejected", "video_codec", a.VideoCodec.Provenance, "codec %s is rejected by the profile", codec)
		} else if i := indexFold(p.Video.PreferCodecs, codec); i >= 0 {
			e.add(BandPreference, "video_codec:"+codec, "video_codec", a.VideoCodec.Provenance, max(pointsPreference-100*i, 100), "")
		}
	}
	tenBit := a.BitDepth.Provenance.Known() && a.BitDepth.Value >= 10
	switch {
	case p.Video.TenBit == Prefer && tenBit:
		e.add(BandPreference, "ten_bit", "bit_depth", a.BitDepth.Provenance, pointsPreference, "")
	case p.Video.TenBit == Avoid && tenBit:
		e.add(BandPreference, "ten_bit_avoided", "bit_depth", a.BitDepth.Provenance, -pointsPreference, "")
	}
	hdr := a.HDR.Provenance.Known() && len(a.HDR.Value) > 0
	switch {
	case p.Video.HDR == Prefer && hdr:
		e.add(BandPreference, "hdr", "hdr", a.HDR.Provenance, pointsPreference, "")
	case p.Video.HDR == Avoid && hdr:
		e.add(BandPreference, "hdr_avoided", "hdr", a.HDR.Provenance, -pointsPreference, "")
	}
}

// Evaluate judges one candidate against a profile: hard rejections first,
// then the score. The score is computed even for a rejected release, so two
// rejected releases can still be compared in an explanation.
func Evaluate(p Profile, c Candidate) Decision {
	p.Normalize()
	e := &eval{p: p}
	a := c.Attrs

	// Phase 1 and 2 are interleaved per attribute, so each attribute is
	// read once; rejections never depend on the score.
	if c.Blocklisted {
		e.reject("blocklisted", "", "", "the release is on the blocklist: %s", c.BlockReason)
	}
	if c.NotGrabbable != "" {
		e.reject("not_grabbable", "", "", "%s", c.NotGrabbable)
	}
	if c.OffTarget {
		e.reject("off_target", "", "", "the release resolves to another anime than the one searched")
	}
	if len(c.Coverage) == 0 {
		e.reject("no_coverage", "", "", "the release resolves to no episode")
	}

	// Curated band.
	switch p.SeaDex {
	case SeaDexPrefer, SeaDexUpgradeTarget, SeaDexRequire:
		switch c.SeaDex {
		case SeaDexBest:
			e.add(BandCurated, "seadex_best", "seadex", release.Declared, pointsSeaDexBest, "")
		case SeaDexAlt:
			e.add(BandCurated, "seadex_alt", "seadex", release.Declared, pointsSeaDexAlt, "")
		default:
			if p.SeaDex == SeaDexRequire && c.SeaDexListed {
				e.reject("not_seadex", "seadex", release.Declared, "SeaDex lists this anime and the release is not one of its picks")
			}
		}
	}

	if p.Arr != nil {
		e.arrEvaluate(c)
	} else {
		e.native(c)
	}

	// Audio.
	if want := p.Audio.RequiredLanguages; len(want) > 0 {
		al := a.AudioLanguages
		missing, ok := hasAll(al.Value, want)
		have := strings.Join(al.Value, "+")
		if have == "" {
			have = "not stated"
		}
		if a.DubOnly.Value {
			have += " dub"
		}
		need := "audio in " + strings.Join(want, "+") + " is required"
		if missing != "" {
			need += "; " + missing + " is missing"
		}
		e.requirement("audio_languages", "audio_language", al.Provenance, ok, p.Audio.Strict, "audio_language_missing", have, need)
	}
	da := a.DualAudio
	switch p.Audio.DualAudio {
	case DualRequired:
		// The absence of a dual-audio tag is the absence of evidence.
		e.requirement("dual_audio", "dual_audio", da.Provenance, da.Value, p.Audio.DualAudioStrict, "dual_audio_missing", "single audio", "dual audio is required")
	case DualWanted:
		if da.Value && da.Provenance.Known() {
			e.add(BandPreference, "dual_audio", "dual_audio", da.Provenance, pointsPreference, "")
		}
	case DualUnwanted:
		if da.Value && da.Provenance.Known() {
			e.reject("dual_audio_unwanted", "dual_audio", da.Provenance, "the release is dual audio and the profile does not want that")
		}
	}
	if codec := a.AudioCodec.Value; codec != "" {
		if i := indexFold(p.Audio.CodecRanks, codec); i >= 0 {
			e.add(BandPreference, "audio_codec:"+codec, "audio_codec", a.AudioCodec.Provenance, max(pointsPreference-100*i, 100), "")
		}
	}

	// Subtitles.
	if want := p.Subtitles.RequiredLanguages; len(want) > 0 {
		sl := a.SubtitleLanguages
		missing, ok := hasAll(sl.Value, want)
		have := strings.Join(sl.Value, "+")
		if have == "" {
			have = "not stated"
		}
		need := "subtitles in " + strings.Join(want, "+") + " are required"
		if missing != "" {
			need += "; " + missing + " is missing"
		}
		e.requirement("subtitle_languages", "subtitle_language", sl.Provenance, ok, p.Subtitles.Strict, "subtitle_language_missing", have, need)
	}
	// A release named in the script of another language. An inferred audio
	// language cannot reject by the rule above, so this is a rule of its
	// own: it stands unless the name states both required languages.
	if ns := a.NameScript; p.ForeignRelease == ForeignReject && ns.Value != "" && ns.Provenance.Known() {
		stated := func(l release.List, want []string) bool {
			_, ok := hasAll(l.Value, want)
			return len(want) == 0 || (l.Provenance.Known() && ok)
		}
		audioOK, subsOK := stated(a.AudioLanguages, p.Audio.RequiredLanguages), stated(a.SubtitleLanguages, p.Subtitles.RequiredLanguages)
		needsAny := len(p.Audio.RequiredLanguages)+len(p.Subtitles.RequiredLanguages) > 0
		if needsAny && !(audioOK && subsOK) {
			e.reject("foreign_release", "name_script", ns.Provenance,
				"the release is named in %s script, which marks a release made for another language, and its name does not state both the required audio and the required subtitle language", ns.Value)
		}
	}
	sf := a.SubtitleFormat
	switch p.Subtitles.ASS {
	case Require:
		have := sf.Value
		if have == "" {
			have = "not stated"
		}
		e.requirement("subtitle_format_ass", "subtitle_format", sf.Provenance, sf.Value == release.SubASS, p.Subtitles.ASSStrict, "subtitle_format_not_ass", have, "ASS subtitles are required")
	case Prefer:
		if sf.Value == release.SubASS && sf.Provenance.Known() {
			e.add(BandPreference, "subtitle_format_ass", "subtitle_format", sf.Provenance, pointsPreference, "")
		}
	}
	if p.Subtitles.RejectSignsOnly && a.SignsOnly.Value && a.SignsOnly.Provenance.Known() {
		e.reject("signs_only", "signs_only", a.SignsOnly.Provenance, "the subtitles are signs and songs only")
	}
	if p.Uncensored == Prefer && a.Uncensored.Value && a.Uncensored.Provenance.Known() {
		e.add(BandPreference, "uncensored", "uncensored", a.Uncensored.Provenance, pointsPreference, "")
	}

	// Size per episode.
	if n := int64(len(c.Coverage)); n > 0 && c.Size > 0 {
		perEpisode := float64(c.Size) / float64(n) / (1 << 20)
		lo, hi, unit, v := p.Size.MinMBPerEpisode, p.Size.MaxMBPerEpisode, "MB per episode", perEpisode
		if c.RuntimeMinutes > 0 && p.Size.PerMinute() {
			lo, hi, unit, v = p.Size.MinMBPerMinute, p.Size.MaxMBPerMinute, "MB per minute", perEpisode/float64(c.RuntimeMinutes)
		}
		switch {
		case lo > 0 && v < lo:
			e.reject("size_too_small", "size", release.Declared, "%.1f %s is below the minimum %.1f", v, unit, lo)
		case hi > 0 && v > hi:
			e.reject("size_too_large", "size", release.Declared, "%.1f %s is above the maximum %.1f", v, unit, hi)
		}
	}

	// Tie-breakers.
	if p.PreferHigherVersion && a.Version.Value > 0 {
		e.add(BandTieBreak, fmt.Sprintf("version:v%d", a.Version.Value), "version", a.Version.Provenance, min(a.Version.Value, 9)*stepVersion, "")
	}
	batch := len(c.Coverage) > 1
	switch {
	case p.Batch == BatchPrefer && batch:
		e.add(BandTieBreak, "batch_preferred", "batch", a.Batch.Provenance, pointsBatch, "")
	case p.Batch == BatchAvoid && batch:
		e.add(BandTieBreak, "batch_avoided", "batch", a.Batch.Provenance, -pointsBatch, "")
	}
	if i := indexFold(p.PreferredIndexers, c.Indexer); i >= 0 {
		e.add(BandTieBreak, "preferred_indexer", "indexer", release.Declared, max(pointsIndexer-i, 1), "")
	}

	if e.d.Rejections == nil {
		e.d.Rejections = []Rejection{}
	}
	e.d.Accepted = len(e.d.Rejections) == 0
	e.d.MeetsCutoff = meetsCutoff(p, a, c.SeaDex, c.SeaDexListed)
	if p.Arr != nil && !(p.SeaDex == SeaDexUpgradeTarget && c.SeaDexListed) {
		e.d.MeetsCutoff = arrMeetsCutoff(p.Arr, e.d.Arr)
	}
	return e.d
}

// Existing is what the library already has for one episode, evaluated under
// the same profile as the candidates it is compared with.
type Existing struct {
	AssetID     int64  `json:"asset_id"`
	Score       int    `json:"score"`
	MeetsCutoff bool   `json:"meets_cutoff"`
	Group       string `json:"group,omitempty"`
	SourceTier  string `json:"source_tier,omitempty"`
	Version     int    `json:"version,omitempty"`
	// Manual is true when a person pinned the asset to the episode; a
	// pinned episode is never upgraded automatically.
	Manual bool `json:"manual,omitempty"`
	// QualityRank and FormatScore are set under an arr-scored profile.
	QualityRank int `json:"quality_rank,omitempty"`
	FormatScore int `json:"format_score,omitempty"`
}

// EvaluateExisting scores an asset the library already holds from its
// attributes. Rejections do not apply to something already owned; the score
// and the cutoff do.
//
// names are what the asset is called: the title of the release it came
// from when that is known, and its file name. Only an arr-scored profile
// reads them, for the custom formats that match on a title.
func EvaluateExisting(p Profile, assetID int64, a release.Attrs, names []string, seadex string, listed, manual bool) Existing {
	d := Evaluate(p, Candidate{Attrs: a, MatchTitles: names, SeaDex: seadex, SeaDexListed: listed, Coverage: []domain.EpisodeRef{{}}})
	ex := Existing{AssetID: assetID, Score: d.Score, MeetsCutoff: d.MeetsCutoff, Group: a.Group.Value, SourceTier: a.SourceTier(),
		Version: a.Version.Value, Manual: manual}
	if d.Arr != nil {
		ex.QualityRank, ex.FormatScore = d.Arr.QualityRank, d.Arr.FormatScore
	}
	return ex
}

// Actions of a verdict.
const (
	ActionGrab    = "grab"
	ActionUpgrade = "upgrade"
	ActionSkip    = "skip"
)

// Verdict is the comparison of a candidate with the library.
type Verdict struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
	// Grab lists the wanted episodes the library lacks and the release
	// covers; Upgrade the covered episodes it would improve; Needless the
	// covered episodes the library already has as good or better.
	Grab     []domain.EpisodeRef `json:"grab"`
	Upgrade  []domain.EpisodeRef `json:"upgrade"`
	Needless []domain.EpisodeRef `json:"needless"`
}

// Compare decides what a candidate would do to the library. wanted is the
// set of episodes the monitor asks for; have is what the library holds.
func Compare(p Profile, c Candidate, d Decision, wanted map[domain.EpisodeRef]bool, have map[domain.EpisodeRef]Existing) Verdict {
	v := Verdict{Grab: []domain.EpisodeRef{}, Upgrade: []domain.EpisodeRef{}, Needless: []domain.EpisodeRef{}}
	if !d.Accepted {
		v.Action, v.Reason = ActionSkip, "rejected: "+d.Rejections[0].Code
		return v
	}
	inc := max(p.Upgrades.MinIncrement, 1)
	var why []string
	for _, ref := range c.Coverage {
		ex, has := have[ref]
		switch {
		case !has && wanted[ref]:
			v.Grab = append(v.Grab, ref)
		case !has:
			// Covered, not wanted and not owned: it comes along for free.
		case !wanted[ref]:
			v.Needless = append(v.Needless, ref)
		case ex.Manual:
			v.Needless = append(v.Needless, ref)
			why = append(why, "episode "+ref.Label()+" is pinned by a person")
		case ex.MeetsCutoff:
			v.Needless = append(v.Needless, ref)
			why = append(why, "episode "+ref.Label()+" is at the cutoff already")
		case !p.UpgradesAllowed():
			v.Needless = append(v.Needless, ref)
			why = append(why, "the profile does not allow upgrades")
		case p.SeaDex == SeaDexUpgradeTarget && c.SeaDexListed && c.SeaDex == SeaDexBest:
			// The target itself, and the library holds something else.
			v.Upgrade = append(v.Upgrade, ref)
		case ex.Group != "" && strings.EqualFold(ex.Group, c.Attrs.Group.Value) && ex.SourceTier == c.Attrs.SourceTier() && c.Attrs.Version.Value > ex.Version:
			v.Upgrade = append(v.Upgrade, ref) // a higher version of the same release
		case p.Arr != nil:
			// Sonarr's rule: quality rank first, then the format score.
			if ok, reason := arrUpgrade(p.Arr, d, ex); ok {
				v.Upgrade = append(v.Upgrade, ref)
			} else {
				v.Needless = append(v.Needless, ref)
				why = append(why, reason+" for episode "+ref.Label())
			}
		case d.Score >= ex.Score+inc:
			v.Upgrade = append(v.Upgrade, ref)
		default:
			v.Needless = append(v.Needless, ref)
			why = append(why, fmt.Sprintf("score %d is not %d above the library's %d for episode %s", d.Score, inc, ex.Score, ref.Label()))
		}
	}
	switch {
	case len(v.Grab) > 0:
		v.Action = ActionGrab
		v.Reason = fmt.Sprintf("covers %d wanted episode(s) the library lacks", len(v.Grab))
		if len(v.Upgrade) > 0 {
			v.Reason += fmt.Sprintf(" and improves %d", len(v.Upgrade))
		}
	case len(v.Upgrade) > 0:
		v.Action = ActionUpgrade
		v.Reason = fmt.Sprintf("improves %d episode(s) that are below the cutoff", len(v.Upgrade))
	default:
		v.Action = ActionSkip
		v.Reason = "covers nothing that is wanted"
		if len(why) > 0 {
			v.Reason = why[0]
		}
	}
	return v
}
