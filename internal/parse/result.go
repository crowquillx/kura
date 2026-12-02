// Package parse is Kura's deterministic anime release-name parser.
//
// It tokenizes a name, classifies tokens with keyword tables and then runs a
// fixed list of named rules. It never decides what an episode number means:
// it reports the number, the marker it was written with and its digit width,
// and leaves absolute-versus-seasonal resolution to a resolver that has
// mapping data. See README.md for the rule order.
package parse

import "unicode/utf8"

// Class is the kind of a recognised token.
type Class string

// Token classes. They follow the table in
// docs/research/mappings-and-parsing.md section 5.5.
const (
	ClassReleaseGroup   Class = "release_group"
	ClassTitle          Class = "title"
	ClassTitleAlt       Class = "title_alt"
	ClassTitleNative    Class = "title_native"
	ClassTitleQualifier Class = "title_qualifier" // "(TV)" after a title
	ClassEpisodeTitle   Class = "episode_title"
	ClassYear           Class = "year"
	ClassSeason         Class = "season"
	ClassPart           Class = "part"
	ClassCour           Class = "cour"
	ClassEpisode        Class = "episode"
	ClassEpisodeRange   Class = "episode_range"
	ClassEpisodeAlt     Class = "episode_alt"
	ClassEpisodeKind    Class = "episode_kind"
	ClassVolume         Class = "volume"
	ClassVersion        Class = "release_version"
	ClassChecksum       Class = "checksum"
	ClassResolution     Class = "resolution"
	ClassSource         Class = "source"
	ClassService        Class = "service"
	ClassVideoCodec     Class = "video_codec"
	ClassBitDepth       Class = "bit_depth"
	ClassHDR            Class = "hdr"
	ClassAudioCodec     Class = "audio_codec"
	ClassAudioChannels  Class = "audio_channels"
	ClassAudioFlag      Class = "audio_flags"
	ClassSubtitleFlag   Class = "subtitle_flags"
	ClassLanguage       Class = "language"
	ClassFlag           Class = "release_flags"
	ClassContainer      Class = "container"
	ClassID             Class = "id"
	ClassInfo           Class = "info"
	ClassUnknown        Class = "unknown"
)

// Episode markers: how an episode number was written.
const (
	MarkerNone   = "none"   // bare number: "103", "[01]"
	MarkerE      = "E"      // "E03"
	MarkerSxxEyy = "SxxEyy" // "S01E03"
	MarkerEP     = "EP"     // "EP03", "Episode 3"
	MarkerHash   = "#"      // "#03"
	MarkerJP     = "第…話"    // "第05話", "05話"
	MarkerDash   = "dash"   // " - 03"
	MarkerOf     = "of"     // "[07 of 25]"
)

// Token is one classified span of the input. Start and End are byte offsets
// into Result.Raw. Rule names the rule that produced the classification.
type Token struct {
	Class Class  `json:"class"`
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Rule  string `json:"rule"`
}

// Episode is an episode number or range exactly as written. A range is never
// expanded; for a single episode End equals Start.
type Episode struct {
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Marker   string `json:"marker"`   // one of the Marker constants
	Width    int    `json:"width"`    // digits of Start as written ("003" is 3)
	Fraction string `json:"fraction"` // ".5" for 11.5, "A" for 07A, else ""
}

// IsRange reports whether the episode covers more than one number.
func (e Episode) IsRange() bool { return e.End != e.Start }

// Result is everything the parser found in one name or path.
type Result struct {
	Raw string `json:"raw"`

	ReleaseGroup string   `json:"release_group"`
	Title        string   `json:"title"`
	AltTitles    []string `json:"alt_titles"`
	// NativeTitle is the title in CJK script, when one is present. If the
	// name has no Latin title, Title holds the same string.
	NativeTitle  string `json:"native_title"`
	EpisodeTitle string `json:"episode_title"`
	Year         int    `json:"year"`

	// Season is meaningful only when HasSeason is set. SeasonEnd is non-zero
	// for a season range such as "S01-S03". SeasonRaw keeps the written form
	// ("S2", "2nd Season"). SeasonHint is a Roman numeral at the end of the
	// title ("Overlord II" gives 2); it stays in Title and never sets Season.
	Season     int    `json:"season"`
	SeasonEnd  int    `json:"season_end"`
	HasSeason  bool   `json:"has_season"`
	SeasonRaw  string `json:"season_raw"`
	SeasonHint int    `json:"season_hint"`
	Part       int    `json:"part"`
	Cour       int    `json:"cour"`

	Episodes     []Episode `json:"episodes"`
	AltEpisodes  []Episode `json:"alt_episodes"`
	EpisodeTotal int       `json:"episode_total"` // the 25 in "[07 of 25]"
	// StatedEpisodes is how many episodes the name says the release holds:
	// the 10 in "全10集" and in "10 Episodes". 0 when it says nothing.
	StatedEpisodes int `json:"stated_episodes"`
	// EpisodeKind is "", SP, OVA, OAD, ONA, Movie, NCOP, NCED, OP, ED, PV, CM,
	// Menu, Preview, Recap, Trailer or Extra. KindIndex is the number written
	// with the kind ("NCOP2" gives 2); such a number is not put in Episodes.
	EpisodeKind string `json:"episode_kind"`
	KindIndex   int    `json:"kind_index"`
	Volume      int    `json:"volume"`
	VolumeEnd   int    `json:"volume_end"`
	Version     int    `json:"version"`
	CRC32       string `json:"crc32"`

	Resolution    int      `json:"resolution"` // height in pixels
	ResolutionRaw string   `json:"resolution_raw"`
	Source        string   `json:"source"` // BD, DVD, WEB, TV, VHS, LD
	Remux         bool     `json:"remux"`
	Service       string   `json:"service"`
	VideoCodec    string   `json:"video_codec"` // the term found: x264, H.264, AVC, HEVC...
	BitDepth      int      `json:"bit_depth"`
	HDR           []string `json:"hdr"`
	AudioCodec    string   `json:"audio_codec"`
	AudioChannels string   `json:"audio_channels"`
	DualAudio     bool     `json:"dual_audio"`
	MultiAudio    bool     `json:"multi_audio"`
	Dubbed        bool     `json:"dubbed"`
	// Languages holds lower-case ISO 639-1 style codes in the order found
	// ("ja", "en", "zh-Hans"). The written form is in Tokens.
	Languages []string `json:"languages"`
	// AudioLanguages and SubtitleLanguages are the languages the name states
	// for the audio and for the subtitles, as the same codes ("fr", "pt-BR",
	// "yue"). A bare language tag counts as audio unless a subtitle word
	// governs it; see ruleLanguageRoles. Both are empty when the name states
	// nothing, which is the usual case.
	AudioLanguages    []string `json:"audio_languages"`
	SubtitleLanguages []string `json:"subtitle_languages"`
	// OriginalAudio is set by "VO", "VOSTFR" and "VOSTA": the original audio
	// track is present, whatever else is.
	OriginalAudio bool `json:"original_audio"`
	// Script is "cyrillic", "arabic", "hangul", "thai", "hebrew" or
	// "devanagari" when the name holds a word of three or more letters in
	// that script, else "". Latin, kana and Han are never reported.
	Script        string   `json:"script"`
	SubtitleFlags []string `json:"subtitle_flags"`
	Flags         []string `json:"flags"`
	Container     string   `json:"container"`

	InfoTags []string          `json:"info_tags"`
	IDs      map[string]string `json:"ids"`
	Unknown  []string          `json:"unknown"`

	Ambiguous   bool     `json:"ambiguous"`
	Ambiguities []string `json:"ambiguities"`
	// FromFolder lists the JSON names of fields that ParsePath filled from a
	// parent folder because the file name did not carry them.
	FromFolder []string `json:"from_folder"`

	Tokens []Token `json:"tokens"`
}

// SceneStyle reports whether the name is written the way scene and P2P
// releases of television are: no bracket group at its start, as in
// "Title.S01.1080p.NF.WEB-DL.DDP5.1.H.264-GROUP". Anime groups write
// "[Group] Title ...". A site banner in front of the name does not count as
// a group. It needs the tokens, so it is false for a stored, compact parse.
func (r Result) SceneStyle() bool {
	for _, t := range r.Tokens {
		if t.Class == ClassInfo {
			continue
		}
		if t.Class != ClassReleaseGroup || t.Start == 0 || t.Start > len(r.Raw) {
			return true
		}
		prev, _ := utf8.DecodeLastRuneInString(r.Raw[:t.Start])
		_, opener := bracketPairs[foldRune(prev)]
		return !opener
	}
	return false
}

// VideoCodecFamily maps VideoCodec to its codec family: "H.264", "HEVC",
// "AV1", or the term itself when it has no wider family.
func (r Result) VideoCodecFamily() string { return codecFamily(r.VideoCodec) }

func codecFamily(c string) string {
	switch c {
	case "x264", "H.264", "AVC":
		return "H.264"
	case "x265", "H.265", "HEVC":
		return "HEVC"
	}
	return c
}
