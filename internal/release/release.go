// Package release is the normalised model of something an indexer offers: a
// torrent or an NZB, with the facts Kura knows about it and where each fact
// came from.
//
// An attribute never stands alone. It carries a provenance: confirmed
// (measured from the content or matched by content hash; nothing in Kura
// produces this yet), declared (stated by a catalogue or by a structured
// indexer field for this exact release), parsed (read from the release
// name) or inferred (derived by a rule). The quality model treats the
// classes differently: an inferred value never satisfies a requirement.
package release

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/parse"
)

// Protocols.
const (
	Torrent = "torrent"
	Usenet  = "usenet"
)

// Provenance says where an attribute value came from.
type Provenance string

// Provenance classes, strongest first. The empty value means unknown: there
// is no evidence at all.
const (
	Confirmed Provenance = "confirmed"
	Declared  Provenance = "declared"
	Parsed    Provenance = "parsed"
	Inferred  Provenance = "inferred"
	Unknown   Provenance = ""
)

func (p Provenance) rank() int {
	switch p {
	case Confirmed:
		return 4
	case Declared:
		return 3
	case Parsed:
		return 2
	case Inferred:
		return 1
	}
	return 0
}

// Known reports whether a value with this provenance may satisfy a
// requirement: it was confirmed, declared or parsed. An inferred or unknown
// value may not.
func (p Provenance) Known() bool { return p.rank() >= Parsed.rank() }

// Stronger reports whether p outranks q.
func (p Provenance) Stronger(q Provenance) bool { return p.rank() > q.rank() }

// Str, Int, Flag and List are attribute values with their provenance and,
// for people, the source of the value ("release name", "indexer field
// files").
type Str struct {
	Value      string     `json:"value"`
	Provenance Provenance `json:"provenance"`
	Source     string     `json:"source,omitempty"`
}

// Int is a numeric attribute.
type Int struct {
	Value      int        `json:"value"`
	Provenance Provenance `json:"provenance"`
	Source     string     `json:"source,omitempty"`
}

// Flag is a boolean attribute. A false value with a known provenance is a
// statement ("not dual audio"); with Unknown it is the absence of evidence.
type Flag struct {
	Value      bool       `json:"value"`
	Provenance Provenance `json:"provenance"`
	Source     string     `json:"source,omitempty"`
}

// List is a list attribute, for languages and HDR formats.
type List struct {
	Value      []string   `json:"value"`
	Provenance Provenance `json:"provenance"`
	Source     string     `json:"source,omitempty"`
}

// Has reports whether the list holds v.
func (l List) Has(v string) bool {
	for _, x := range l.Value {
		if x == v {
			return true
		}
	}
	return false
}

// Source media.
const (
	SourceBD   = "bd"
	SourceWeb  = "web"
	SourceDVD  = "dvd"
	SourceTV   = "tv"
	SourceVHS  = "vhs"
	SourceLD   = "ld"
	SourceNone = ""
)

// Processing of a source.
const (
	ProcRemux  = "remux"
	ProcEncode = "encode"
	ProcWebDL  = "web-dl"
	ProcWebRip = "webrip"
)

// Subtitle formats.
const (
	SubASS = "ass"
	SubSRT = "srt"
	SubPGS = "pgs"
	SubVob = "vobsub"
)

// Attrs are the typed attributes of a release.
type Attrs struct {
	Source     Str  `json:"source"`     // bd, web, dvd, tv, vhs, ld
	Processing Str  `json:"processing"` // remux, encode, web-dl, webrip
	Remux      Flag `json:"remux"`
	Resolution Int  `json:"resolution"` // height in pixels
	VideoCodec Str  `json:"video_codec"`
	BitDepth   Int  `json:"bit_depth"`
	HDR        List `json:"hdr"`
	AudioCodec Str  `json:"audio_codec"`
	// AudioChannels is as written: "2.0", "5.1".
	AudioChannels  Str  `json:"audio_channels"`
	AudioLanguages List `json:"audio_languages"`
	DualAudio      Flag `json:"dual_audio"`
	// DubOnly is true when the name declares a dub and names its language:
	// the listed audio languages are then all the audio there is.
	DubOnly           Flag `json:"dub_only"`
	SubtitleLanguages List `json:"subtitle_languages"`
	SubtitleFormat    Str  `json:"subtitle_format"`
	// SignsOnly is true when the subtitles are signs and songs only.
	SignsOnly  Flag `json:"signs_only"`
	Group      Str  `json:"group"`
	Version    Int  `json:"version"`
	Batch      Flag `json:"batch"`
	Complete   Flag `json:"complete"`
	Uncensored Flag `json:"uncensored"`
	// NameScript is the script the release name is written in when that is
	// neither Latin nor Japanese or Chinese: "cyrillic", "arabic", "hangul",
	// "thai", "hebrew", "devanagari". Such a release is made for speakers of
	// another language (the profile's foreign_release rule).
	NameScript Str `json:"name_script"`
}

// SourceClass is the class a release-group tier is looked up under: "bd",
// "web" or "other".
func (a Attrs) SourceClass() string {
	switch a.Source.Value {
	case SourceBD, SourceDVD:
		return "bd"
	case SourceWeb:
		return "web"
	}
	return "other"
}

// SourceTier names the rung of the source ladder: bd_remux, bd, web_dl,
// webrip, dvd, tv, other, or "" when the source is unknown.
func (a Attrs) SourceTier() string {
	switch a.Source.Value {
	case SourceBD:
		if a.Remux.Value {
			return "bd_remux"
		}
		return "bd"
	case SourceWeb:
		if a.Processing.Value == ProcWebRip {
			return "webrip"
		}
		return "web_dl"
	case SourceDVD:
		return "dvd"
	case SourceTV:
		return "tv"
	case SourceVHS, SourceLD:
		return "other"
	}
	return ""
}

// Release is one result of an indexer search, normalised.
type Release struct {
	Title string `json:"title"`
	// DisplayTitle, when set, is what to show a person instead of Title:
	// the indexer's title is kept for the payload, and is known to describe
	// the release badly (see acquire's SeaDex overlay).
	DisplayTitle string `json:"display_title,omitempty"`
	// FileName, when set, is the name of the file the attributes were read
	// from instead of Title (acquire's SeaDex overlay: the largest video
	// file of the record). The custom formats of an arr-scored profile are
	// tried on it as well as on Title.
	FileName string `json:"file_name,omitempty"`
	Protocol string `json:"protocol"`
	// InfoHash is the lower-case hex v1 info hash; empty for usenet and
	// for a torrent whose indexer gave none.
	InfoHash string `json:"info_hash,omitempty"`
	Magnet   string `json:"-"`
	// DownloadURL fetches the .torrent or the NZB. It may contain an
	// indexer API key: it is never logged, never returned by the API and
	// never part of an error.
	DownloadURL string `json:"-"`
	// GUID is the indexer's own identifier of the item.
	GUID    string `json:"guid,omitempty"`
	InfoURL string `json:"info_url,omitempty"`
	Size    int64  `json:"size"`
	Files   int    `json:"files,omitempty"`
	Seeders int    `json:"seeders,omitempty"`
	// Leechers is -1 when the indexer gave none.
	Leechers    int       `json:"leechers,omitempty"`
	PublishedAt time.Time `json:"published_at,omitzero"`
	IndexerID   string    `json:"indexer_id"`
	Indexer     string    `json:"indexer"`
	// SourceIDs holds identifiers at the origin site: "nyaa" is the number
	// in a nyaa details URL.
	SourceIDs  map[string]string `json:"source_ids,omitempty"`
	Categories []int             `json:"categories,omitempty"`
	Attrs      Attrs             `json:"attrs"`
	// Parsed is the parse of Title, kept for episode resolution.
	Parsed parse.Result `json:"-"`
}

// HasPayload reports whether the release can be sent to a backend.
func (r *Release) HasPayload() bool { return r.Magnet != "" || r.DownloadURL != "" }

var hex40 = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
var btih = regexp.MustCompile(`(?i)urn:btih:([0-9a-f]{40}|[a-z2-7]{32})`)

// NormalizeInfoHash returns the lower-case 40-hex form of an info hash, or
// "" when the text is not one. A base32 hash from a magnet link is decoded.
func NormalizeInfoHash(s string) string {
	s = strings.TrimSpace(s)
	if hex40.MatchString(s) {
		return strings.ToLower(s)
	}
	if len(s) == 32 {
		if b, ok := base32Decode(strings.ToUpper(s)); ok {
			return fmt.Sprintf("%x", b)
		}
	}
	return ""
}

func base32Decode(s string) ([]byte, bool) {
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	var out []byte
	var buf, bits uint
	for _, c := range s {
		i := strings.IndexRune(alpha, c)
		if i < 0 {
			return nil, false
		}
		buf = buf<<5 | uint(i)
		bits += 5
		if bits >= 8 {
			bits -= 8
			out = append(out, byte(buf>>bits))
			buf &= 1<<bits - 1
		}
	}
	return out, len(out) == 20
}

// InfoHashFromMagnet extracts the v1 info hash of a magnet link.
func InfoHashFromMagnet(magnet string) string {
	if m := btih.FindStringSubmatch(magnet); m != nil {
		return NormalizeInfoHash(m[1])
	}
	return ""
}

// MagnetFromInfoHash builds a minimal magnet link. Prowlarr's Torznab XML
// carries the hash but no magnet (research/acquisition-and-storage.md,
// section 8), so this is how a magnet exists for such a result.
func MagnetFromInfoHash(hash, title string) string {
	hash = NormalizeInfoHash(hash)
	if hash == "" {
		return ""
	}
	m := "magnet:?xt=urn:btih:" + hash
	if title != "" {
		m += "&dn=" + url.QueryEscape(title)
	}
	return m
}

var nyaaView = regexp.MustCompile(`(?i)^https?://(?:[a-z0-9-]+\.)?nyaa\.[a-z]+/view/(\d+)`)

// NyaaID returns the number in a nyaa details URL, or "".
func NyaaID(urls ...string) string {
	for _, u := range urls {
		if m := nyaaView.FindStringSubmatch(strings.TrimSpace(u)); m != nil {
			return m[1]
		}
	}
	return ""
}

// Key is the deduplication key of a release: the info hash when there is
// one, otherwise the normalised title with the size and the indexer. Two
// indexers listing the same torrent share a key; two NZB postings of the
// same name and size on one indexer do too.
func (r *Release) Key() string {
	if r.InfoHash != "" {
		return "btih:" + r.InfoHash
	}
	return fmt.Sprintf("t:%s|%d|%s", strings.ToLower(strings.Join(strings.Fields(r.Title), " ")), r.Size, r.IndexerID)
}

// BlockKeys are the identities a blocklist entry is stored under: the info
// hash when there is one, otherwise the indexer GUID, otherwise the Key. One
// identity per release keeps the blocklist one row per release.
func (r *Release) BlockKeys() []string {
	switch {
	case r.InfoHash != "":
		return []string{"btih:" + r.InfoHash}
	case r.GUID != "":
		return []string{"guid:" + r.IndexerID + ":" + r.GUID}
	}
	return []string{r.Key()}
}

// Normalize fills the derived fields of a release whose raw fields an
// indexer client set: the info hash form, the magnet, source IDs, the parse
// and the attributes.
func (r *Release) Normalize() {
	r.Title = strings.TrimSpace(r.Title)
	r.InfoHash = NormalizeInfoHash(r.InfoHash)
	if r.InfoHash == "" && r.Magnet != "" {
		r.InfoHash = InfoHashFromMagnet(r.Magnet)
	}
	if r.Protocol == "" {
		r.Protocol = Torrent
	}
	if r.Protocol == Torrent && r.Magnet == "" && r.InfoHash != "" {
		r.Magnet = MagnetFromInfoHash(r.InfoHash, r.Title)
	}
	if id := NyaaID(r.InfoURL, r.GUID); id != "" {
		if r.SourceIDs == nil {
			r.SourceIDs = map[string]string{}
		}
		r.SourceIDs["nyaa"] = id
	}
	r.Parsed = parse.Parse(r.Title)
	r.Attrs = FromParse(r.Parsed)
	if r.Files > 1 && !r.Attrs.Batch.Provenance.Stronger(Declared) {
		r.Attrs.Batch = Flag{Value: true, Provenance: Declared, Source: "indexer field files=" + strconv.Itoa(r.Files)}
	}
}

// Declare records attribute values an indexer stated in structured fields.
// A declared value replaces a parsed or inferred one.
func (r *Release) Declare(audioLanguages, subtitleLanguages []string, source string) {
	if l := cleanLangs(audioLanguages); len(l) > 0 {
		r.Attrs.AudioLanguages = List{Value: l, Provenance: Declared, Source: source}
	}
	if l := cleanLangs(subtitleLanguages); len(l) > 0 {
		r.Attrs.SubtitleLanguages = List{Value: l, Provenance: Declared, Source: source}
	}
}

var langNames = map[string]string{
	"japanese": "ja", "jpn": "ja", "jap": "ja", "ja": "ja", "jp": "ja",
	"english": "en", "eng": "en", "en": "en",
	"russian": "ru", "rus": "ru", "ru": "ru",
	"german": "de", "ger": "de", "deu": "de", "de": "de",
	"french": "fr", "fre": "fr", "fra": "fr", "fr": "fr",
	"spanish": "es", "spa": "es", "es": "es",
	"italian": "it", "ita": "it", "it": "it",
	"portuguese": "pt", "por": "pt", "pt": "pt",
	"chinese": "zh", "chi": "zh", "zho": "zh", "zh": "zh",
	"korean": "ko", "kor": "ko", "ko": "ko",
}

// LangCode maps a language name or code to a lower-case two-letter code, or
// "" when it is not recognised.
func LangCode(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if c, ok := langNames[s]; ok {
		return c
	}
	if i := strings.IndexByte(s, '-'); i == 2 {
		return s // "zh-hans", "pt-br": kept as written
	}
	return ""
}

func cleanLangs(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '/' || r == ' ' }) {
			if c := LangCode(part); c != "" && !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

func tokenText(p parse.Result, class parse.Class) []string {
	var out []string
	for _, t := range p.Tokens {
		if t.Class == class {
			out = append(out, t.Text)
		}
	}
	return out
}

func hasFlag(list []string, want ...string) bool {
	for _, f := range list {
		n := strings.ToLower(strings.NewReplacer("-", "", " ", "", "_", "").Replace(f))
		for _, w := range want {
			if n == w {
				return true
			}
		}
	}
	return false
}

// scriptLanguage is the language a release named in a script is taken to be
// made for.
var scriptLanguage = map[string]string{
	"cyrillic": "ru", "arabic": "ar", "hangul": "ko", "thai": "th", "hebrew": "he", "devanagari": "hi",
}

// parserLangs lower-cases and deduplicates the language codes of a parse.
func parserLangs(in []string) []string {
	var out []string
	for _, s := range in {
		if c := strings.ToLower(strings.TrimSpace(s)); c != "" && !has(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// audioFromParse turns what a name says about its audio into the attribute.
//
// Stated languages are "parsed": a list that names Japanese satisfies a
// requirement for it, and a list that does not ("ITA", "Rus Eng", "VFF")
// violates one. What a rule adds is "inferred" and decides nothing:
// Japanese when the name states no audio language, Japanese and English for
// an unnamed dual audio, Japanese beside the named languages of a "MULTi"
// release, the language of a name written in another script.
func audioFromParse(p parse.Result) (List, Flag) {
	const name = "release name"
	stated := parserLangs(p.AudioLanguages)
	var others []string
	for _, l := range stated {
		if l != "ja" {
			others = append(others, l)
		}
	}
	japanese := has(stated, "ja")
	dub := Flag{}
	if p.Dubbed {
		dub = Flag{Value: true, Provenance: Parsed, Source: name}
	}
	switch {
	case p.Dubbed && len(stated) > 0:
		return List{Value: stated, Provenance: Parsed, Source: name + " (dub)"}, dub
	case p.OriginalAudio:
		// "VO", "VOSTFR": the original track, which for an anime is the
		// Japanese one, beside whatever dub is named.
		return List{Value: append([]string{"ja"}, others...), Provenance: Parsed, Source: name + " (the original audio is marked: VO, VOSTFR or VOSTA)"}, dub
	case japanese:
		return List{Value: append([]string{"ja"}, others...), Provenance: Parsed, Source: name}, dub
	case p.DualAudio && len(others) == 1:
		return List{Value: []string{"ja", others[0]}, Provenance: Parsed, Source: name + " (dual audio with the languages named)"}, dub
	case p.MultiAudio && len(others) > 0:
		return List{Value: append([]string{"ja"}, others...), Provenance: Inferred, Source: "multi audio with " + strings.Join(others, "+") + " named: Japanese is taken to be among the tracks"}, dub
	case len(others) > 0:
		return List{Value: others, Provenance: Parsed, Source: name}, dub
	case p.DualAudio || p.MultiAudio:
		return List{Value: []string{"ja", "en"}, Provenance: Inferred, Source: "dual audio is taken to mean Japanese and English"}, dub
	case p.Dubbed:
		return List{Value: []string{"en"}, Provenance: Inferred, Source: "a dub with no language named is taken to be English"}, dub
	case scriptLanguage[p.Script] != "":
		return List{Value: []string{scriptLanguage[p.Script]}, Provenance: Inferred, Source: "the name is written in " + p.Script + " script"}, dub
	}
	return List{Value: []string{"ja"}, Provenance: Inferred, Source: "the name states no audio language; anime releases default to Japanese"}, dub
}

// FromParse builds attributes from a release-name parse. Every value read
// from the name is "parsed". Some are "inferred", and say so in their
// Source: see audioFromParse, and English subtitles under a "Multi-Subs"
// tag.
func FromParse(p parse.Result) Attrs {
	const name = "release name"
	var a Attrs
	str := func(v string) Str {
		if v == "" {
			return Str{}
		}
		return Str{Value: v, Provenance: Parsed, Source: name}
	}
	num := func(v int) Int {
		if v == 0 {
			return Int{}
		}
		return Int{Value: v, Provenance: Parsed, Source: name}
	}
	flag := func(v bool) Flag {
		if !v {
			return Flag{}
		}
		return Flag{Value: true, Provenance: Parsed, Source: name}
	}
	a.Source = str(strings.ToLower(p.Source))
	a.Remux = flag(p.Remux)
	switch {
	case p.Remux:
		a.Processing = str(ProcRemux)
	case a.Source.Value == SourceWeb:
		a.Processing = str(ProcWebDL)
		for _, t := range tokenText(p, parse.ClassSource) {
			if strings.Contains(strings.ToLower(t), "rip") {
				a.Processing = str(ProcWebRip)
			}
		}
	case a.Source.Value != "":
		a.Processing = Str{Value: ProcEncode, Provenance: Inferred, Source: "a " + p.Source + " release that is not marked as a remux"}
	}
	a.Resolution = num(p.Resolution)
	a.VideoCodec = str(p.VideoCodecFamily())
	a.BitDepth = num(p.BitDepth)
	if len(p.HDR) > 0 {
		a.HDR = List{Value: append([]string(nil), p.HDR...), Provenance: Parsed, Source: name}
	}
	a.AudioCodec = str(p.AudioCodec)
	a.AudioChannels = str(p.AudioChannels)
	a.DualAudio = flag(p.DualAudio || p.MultiAudio)
	if p.Script != "" {
		a.NameScript = Str{Value: p.Script, Provenance: Parsed, Source: name}
	}
	a.AudioLanguages, a.DubOnly = audioFromParse(p)
	switch {
	case hasFlag(p.SubtitleFlags, "ass"):
		a.SubtitleFormat = str(SubASS)
	case hasFlag(p.SubtitleFlags, "srt"):
		a.SubtitleFormat = str(SubSRT)
	case hasFlag(p.SubtitleFlags, "pgs"):
		a.SubtitleFormat = str(SubPGS)
	case hasFlag(p.SubtitleFlags, "vobsub"):
		a.SubtitleFormat = str(SubVob)
	}
	if hasFlag(p.SubtitleFlags, "signs", "signssongs", "signs&songs", "s&s") {
		a.SignsOnly = flag(true)
	}
	multiSubs := hasFlag(p.SubtitleFlags, "multisubs", "multisub", "multiplesubtitle", "multiplesubtitles")
	subs := parserLangs(p.SubtitleLanguages)
	switch {
	case multiSubs && len(subs) < 2 && !has(subs, "en"):
		// "Multi-Subs" with one language named, or none: the list is not
		// the whole of it.
		a.SubtitleLanguages = List{Value: []string{"en"}, Provenance: Inferred, Source: "Multi-Subs is taken to include English"}
	case len(subs) > 0:
		a.SubtitleLanguages = List{Value: subs, Provenance: Parsed, Source: name}
	}
	a.Group = str(p.ReleaseGroup)
	a.Version = num(p.Version)
	eps := 0
	for _, e := range p.Episodes {
		eps += e.End - e.Start + 1
	}
	a.Batch = flag(hasFlag(p.Flags, "batch") || eps > 1 || p.SeasonEnd > 0 || p.VolumeEnd > 0)
	a.Complete = flag(hasFlag(p.Flags, "complete", "completeseries"))
	a.Uncensored = flag(hasFlag(p.Flags, "uncensored", "uncut"))
	return a
}

// SortRefs orders episode coordinates by anime, kind and number and drops
// duplicates.
func SortRefs(refs []domain.EpisodeRef) []domain.EpisodeRef {
	sort.Slice(refs, func(i, j int) bool {
		a, b := refs[i], refs[j]
		if a.AID != b.AID {
			return a.AID < b.AID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Number < b.Number
	})
	out := refs[:0]
	for i, r := range refs {
		if i == 0 || r != refs[i-1] {
			out = append(out, r)
		}
	}
	return out
}
