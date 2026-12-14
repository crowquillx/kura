package parse

import "strings"

// Keyword strength.
const (
	// lvlStrong keywords are classified wherever they appear.
	lvlStrong uint8 = iota
	// lvlWeak keywords are also ordinary words. They are classified inside
	// brackets, after the first unmistakable token, and at the end of a title.
	lvlWeak
	// lvlCtx keywords are classified only inside brackets or in the technical
	// tail of a name. They are never peeled off the end of a title.
	lvlCtx
)

// effect is an extra field a keyword sets ("VOSTFR" also means French).
type effect struct {
	class Class
	val   string
}

// Roles of a language keyword: which track it speaks of.
const (
	// roleAny is a bare language name or code ("ITA", "German"). The words
	// around it decide: subtitles after a subtitle word, otherwise audio.
	roleAny uint8 = iota
	// roleAudio is a tag that only ever names an audio track ("VFF",
	// "TRUEFRENCH", "Lektor PL").
	roleAudio
	// roleSub is a tag that only ever names subtitles ("CHS", "简体").
	roleSub
)

// kwDef describes one keyword.
type kwDef struct {
	class Class
	val   string
	lvl   uint8
	exact []string // when set, the token must be written exactly like one of these
	also  []effect
	role  uint8 // for a language keyword
}

var (
	keywords  = map[string]*kwDef{} // key: lower-case token
	compounds = map[string]*kwDef{} // key: lower-case tokens joined by one space
)

func kw(class Class, val string, lvl uint8, keys ...string) *kwDef {
	d := &kwDef{class: class, val: val, lvl: lvl}
	for _, k := range keys {
		if strings.Contains(k, " ") {
			compounds[k] = d
		} else {
			keywords[k] = d
		}
	}
	return d
}

// kwExact registers a case-sensitive keyword under each written form.
func kwExact(class Class, val string, lvl uint8, forms ...string) *kwDef {
	d := &kwDef{class: class, val: val, lvl: lvl, exact: forms}
	for _, f := range forms {
		keywords[strings.ToLower(f)] = d
	}
	return d
}

func (d *kwDef) with(class Class, val string) *kwDef {
	d.also = append(d.also, effect{class, val})
	return d
}

// as fixes the track a language keyword speaks of.
func (d *kwDef) as(role uint8) *kwDef {
	d.role = role
	return d
}

// languages are the language codes a keyword states: its own value for a
// language keyword, and the languages among its extra effects.
func (d *kwDef) languages() []string {
	var out []string
	if d.class == ClassLanguage {
		out = append(out, d.val)
	}
	for _, e := range d.also {
		if e.class == ClassLanguage {
			out = append(out, e.val)
		}
	}
	return out
}

func init() {
	// Source media.
	kw(ClassSource, "BD", lvlStrong, "bd", "bdrip", "bluray", "blu ray", "bdmv", "brrip", "bd rip", "blurayrip", "bdiso")
	// "ITBD", "JPBD", "USBD": the Blu-ray edition of one country.
	kw(ClassSource, "BD", lvlStrong, "itbd", "jpbd", "usbd")
	kw(ClassSource, "BD", lvlStrong, "bdremux", "bd remux").with(ClassFlag, "Remux")
	kw(ClassSource, "DVD", lvlStrong, "dvd", "dvdrip", "dvd rip", "dvdr", "dvd5", "dvd9", "r2j", "r2dvd", "r1dvd", "dvdiso", "r2jdvd")
	kw(ClassSource, "WEB", lvlStrong, "web dl", "webdl", "webrip", "web rip", "webdlrip", "webhd")
	kw(ClassSource, "WEB", lvlWeak, "web")
	kw(ClassSource, "TV", lvlStrong, "hdtv", "hdtvrip", "tvrip", "tv rip", "sdtv", "dtv", "bs11", "tokyomx")
	kwExact(ClassSource, "TV", lvlCtx, "TV")
	kw(ClassSource, "VHS", lvlStrong, "vhs", "vhsrip")
	kw(ClassSource, "LD", lvlStrong, "ldrip", "laserdisc")
	kwExact(ClassSource, "LD", lvlCtx, "LD")
	kw(ClassFlag, "Remux", lvlStrong, "remux")

	// Streaming services.
	kwExact(ClassService, "CR", lvlCtx, "CR")
	kw(ClassService, "CR", lvlWeak, "crunchyroll")
	kw(ClassService, "AMZN", lvlStrong, "amzn")
	kw(ClassService, "AMZN", lvlCtx, "amazon")
	kwExact(ClassService, "NF", lvlCtx, "NF")
	kw(ClassService, "NF", lvlWeak, "netflix")
	kw(ClassService, "DSNP", lvlStrong, "dsnp", "dsny")
	kw(ClassService, "HIDIVE", lvlStrong, "hidive", "hidi")
	kwExact(ClassService, "FUNi", lvlWeak, "FUNi", "FUNI", "Funi")
	kw(ClassService, "FUNi", lvlWeak, "funimation")
	kw(ClassService, "Baha", lvlWeak, "baha", "bahamut")
	kw(ClassService, "B-Global", lvlStrong, "b global", "bglobal")
	kw(ClassService, "B-Global", lvlWeak, "bilibili", "bili")
	kw(ClassService, "ADN", lvlStrong, "adn")
	kw(ClassService, "ABEMA", lvlStrong, "abema")
	kw(ClassService, "HMAX", lvlStrong, "hmax")
	kwExact(ClassService, "HMAX", lvlCtx, "MAX")
	kw(ClassService, "HULU", lvlWeak, "hulu")
	kw(ClassService, "ATVP", lvlStrong, "atvp")
	kw(ClassService, "U-NEXT", lvlStrong, "u next", "unext")
	kw(ClassService, "WAKANIM", lvlStrong, "wakanim")
	kw(ClassService, "VRV", lvlStrong, "vrv")
	kw(ClassService, "IQIYI", lvlStrong, "iqiyi")
	kw(ClassService, "DMM", lvlCtx, "dmm")
	kw(ClassService, "Sentai", lvlCtx, "sentai")

	// Video.
	kw(ClassVideoCodec, "x264", lvlStrong, "x264")
	kw(ClassVideoCodec, "H.264", lvlStrong, "h264", "h.264", "h 264", "x.264")
	kw(ClassVideoCodec, "AVC", lvlStrong, "avc")
	kw(ClassVideoCodec, "x265", lvlStrong, "x265")
	kw(ClassVideoCodec, "H.265", lvlStrong, "h265", "h.265", "h 265", "x.265")
	kw(ClassVideoCodec, "HEVC", lvlStrong, "hevc")
	kw(ClassVideoCodec, "AV1", lvlStrong, "av1")
	kw(ClassVideoCodec, "XviD", lvlStrong, "xvid")
	kw(ClassVideoCodec, "DivX", lvlStrong, "divx")
	kw(ClassVideoCodec, "MPEG-2", lvlStrong, "mpeg2", "mpeg 2")
	kw(ClassVideoCodec, "VP9", lvlStrong, "vp9")
	kw(ClassVideoCodec, "VC-1", lvlStrong, "vc1", "vc 1")
	kw(ClassBitDepth, "10", lvlStrong, "hi10p", "hi10", "10 bit", "ma10p", "main10", "yuv420p10", "yuv420p10le", "yuv444p10")
	kw(ClassBitDepth, "8", lvlStrong, "8 bit", "hi444pp", "yuv420p8")
	kw(ClassBitDepth, "12", lvlStrong, "12 bit")
	kw(ClassHDR, "HDR", lvlStrong, "hdr", "hdr10", "hlg")
	kw(ClassHDR, "HDR10+", lvlStrong, "hdr10+", "hdr10plus", "hdr10p")
	kw(ClassHDR, "DV", lvlStrong, "dovi", "dolby vision")
	kwExact(ClassHDR, "DV", lvlCtx, "DV")

	// Audio.
	kw(ClassAudioCodec, "FLAC", lvlStrong, "flac")
	kw(ClassAudioCodec, "AAC", lvlStrong, "aac", "aac lc")
	kw(ClassAudioCodec, "AC3", lvlStrong, "ac3", "ac 3")
	kwExact(ClassAudioCodec, "AC3", lvlWeak, "DD")
	kw(ClassAudioCodec, "EAC3", lvlStrong, "eac3", "e ac 3", "e ac3", "ddp", "dd+")
	kw(ClassAudioCodec, "Opus", lvlWeak, "opus")
	kw(ClassAudioCodec, "DTS", lvlStrong, "dts")
	kw(ClassAudioCodec, "DTS-HD", lvlStrong, "dts hd", "dtshd")
	kw(ClassAudioCodec, "DTS-HD MA", lvlStrong, "dts hd ma", "dts hdma", "dtshd ma", "dtshdma")
	kw(ClassAudioCodec, "TrueHD", lvlStrong, "truehd")
	kw(ClassAudioCodec, "Atmos", lvlCtx, "atmos")
	kw(ClassAudioCodec, "LPCM", lvlStrong, "lpcm")
	kw(ClassAudioCodec, "PCM", lvlStrong, "pcm")
	kw(ClassAudioCodec, "MP3", lvlStrong, "mp3")
	kw(ClassAudioCodec, "Vorbis", lvlStrong, "vorbis")
	kw(ClassAudioFlag, "dual", lvlStrong, "dual audio", "dualaudio", "dual dub")
	kwExact(ClassAudioFlag, "dual", lvlWeak, "DUAL", "Dual")
	kw(ClassAudioFlag, "multi", lvlStrong, "multi audio", "multiaudio", "multi dub", "tri audio", "triaudio", "multilang")
	kwExact(ClassAudioFlag, "multi", lvlWeak, "MULTi", "MULTI", "Multi")
	kw(ClassAudioFlag, "dub", lvlWeak, "dub", "dubbed")
	kw(ClassAudioFlag, "dub", lvlStrong, "english dub", "eng dub", "english dubbed", "eng dubbed").with(ClassLanguage, "en")
	// "Dublado": dubbed, on Portuguese-language trackers.
	kw(ClassAudioFlag, "dub", lvlWeak, "dublado").with(ClassLanguage, "pt")
	// "VO" (version originale): the original audio track is there.
	kwExact(ClassAudioFlag, "original", lvlCtx, "VO")
	kw(ClassAudioFlag, "multi", lvlStrong, "multi audio subs").with(ClassSubtitleFlag, "Multi-Subs")
	// The German scene's "DL" (dual language: German and the original) and
	// "ML" (multi language).
	kwExact(ClassAudioFlag, "dual", lvlWeak, "DL")
	kwExact(ClassAudioFlag, "multi", lvlWeak, "ML")

	// Subtitles.
	kw(ClassSubtitleFlag, "Multi-Subs", lvlStrong, "multi subs", "multi sub", "multisub", "multisubs",
		"multiple subtitle", "multiple subtitles", "msubs")
	kwExact(ClassSubtitleFlag, "ASS", lvlCtx, "ASS")
	kwExact(ClassSubtitleFlag, "SRT", lvlCtx, "SRT")
	kwExact(ClassSubtitleFlag, "PGS", lvlCtx, "PGS")
	kw(ClassSubtitleFlag, "Softsubs", lvlStrong, "softsub", "softsubs", "soft subs", "softsubbed", "内封", "外挂")
	kw(ClassSubtitleFlag, "Hardsubs", lvlStrong, "hardsub", "hardsubs", "hard subs", "hardsubbed", "内嵌")
	kwExact(ClassSubtitleFlag, "Hardsubs", lvlCtx, "HC")
	// "VOSTFR", "VOSTA": the original audio with French, or English,
	// subtitles. "SUBFRENCH" is the scene's word for the first.
	kw(ClassSubtitleFlag, "VOSTFR", lvlStrong, "vostfr", "subfrench").with(ClassLanguage, "fr").with(ClassAudioFlag, "original")
	kw(ClassSubtitleFlag, "VOSTA", lvlStrong, "vosta").with(ClassLanguage, "en").with(ClassAudioFlag, "original")
	// Subtitle words of other languages; each names the subtitle language.
	kw(ClassSubtitleFlag, "Subbed", lvlStrong, "napisy pl").with(ClassLanguage, "pl")
	kw(ClassSubtitleFlag, "Subbed", lvlWeak, "legendado").with(ClassLanguage, "pt")
	kw(ClassSubtitleFlag, "Subbed", lvlWeak, "subtitulado").with(ClassLanguage, "es")
	kw(ClassSubtitleFlag, "Subbed", lvlStrong, "eng sub", "eng subs", "engsub", "engsubs", "english sub",
		"english subs", "english subbed").with(ClassLanguage, "en")
	kw(ClassSubtitleFlag, "ESub", lvlStrong, "esub", "esubs").with(ClassLanguage, "en")
	kw(ClassSubtitleFlag, "Subbed", lvlWeak, "subbed")
	kw(ClassSubtitleFlag, "Subbed", lvlCtx, "sub", "subs", "subtitle", "subtitles")
	kw(ClassSubtitleFlag, "Raw", lvlCtx, "raw")

	// Languages.
	lang := func(code string, lvl uint8, keys ...string) { kw(ClassLanguage, code, lvl, keys...) }
	lang("ja", lvlWeak, "japanese", "日语", "日語")
	lang("en", lvlWeak, "english")
	lang("hi", lvlWeak, "hindi")
	lang("ta", lvlWeak, "tamil")
	lang("te", lvlWeak, "telugu")
	lang("fr", lvlWeak, "french")
	lang("de", lvlWeak, "german")
	lang("es", lvlWeak, "spanish")
	lang("it", lvlWeak, "italian")
	lang("pt", lvlWeak, "portuguese")
	lang("ru", lvlWeak, "russian")
	lang("ko", lvlWeak, "korean")
	lang("zh", lvlWeak, "chinese")
	lang("ar", lvlWeak, "arabic")
	lang("th", lvlWeak, "thai")
	lang("id", lvlWeak, "indonesian")
	lang("vi", lvlWeak, "vietnamese")
	lang("pl", lvlWeak, "polish")
	lang("tr", lvlWeak, "turkish")
	lang("hu", lvlWeak, "hungarian")
	lang("uk", lvlWeak, "ukrainian")
	lang("yue", lvlWeak, "cantonese")
	lang("zh", lvlWeak, "mandarin")
	// Tags that only ever name an audio track. "VF" and its variants are
	// the French scene's words for a French dub; "Lektor PL" is a Polish
	// voice-over.
	kw(ClassLanguage, "fr", lvlStrong, "truefrench").as(roleAudio)
	kwExact(ClassLanguage, "fr", lvlStrong, "VFF", "VFQ", "VFI", "VF2", "VFi").as(roleAudio)
	kwExact(ClassLanguage, "fr", lvlWeak, "VF").as(roleAudio)
	kw(ClassLanguage, "pl", lvlStrong, "lektor pl", "dubbing pl").as(roleAudio)
	kw(ClassLanguage, "es", lvlWeak, "latino", "castellano").as(roleAudio)
	kw(ClassLanguage, "pt-BR", lvlCtx, "pt br", "por br", "ptbr")
	// Three-letter codes are too word-like for free text ("Ara", "Chi").
	for code, keys := range map[string][]string{
		"ja": {"jpn", "jap"}, "en": {"eng"}, "hi": {"hin"}, "fr": {"fre", "fra"},
		"de": {"ger", "deu"}, "es": {"spa", "esp"}, "it": {"ita"}, "pt": {"por"},
		"ru": {"rus"}, "ko": {"kor"}, "zh": {"chi"}, "ar": {"ara"},
		"hu": {"hun"}, "uk": {"ukr"}, "pl": {"pol"}, "nl": {"dut"}, "tr": {"tur"}, "sv": {"swe"},
	} {
		lang(code, lvlCtx, keys...)
	}
	// Chinese script tags name the subtitles of a Chinese fansub release.
	kw(ClassLanguage, "zh-Hans", lvlStrong, "chs", "简体", "简中", "简日", "gb2312").as(roleSub)
	kw(ClassLanguage, "zh-Hant", lvlStrong, "cht", "繁体", "繁體", "繁中", "繁日", "big5").as(roleSub)
	for code, form := range map[string]string{
		"ja": "JA", "en": "EN", "fr": "FR", "de": "DE", "es": "ES", "it": "IT",
		"pt": "PT", "ru": "RU", "ko": "KO", "zh": "ZH", "hi": "HI", "ar": "AR",
		"pl": "PL", "nl": "NL", "sv": "SV", "tr": "TR", "id": "ID", "th": "TH",
		"vi": "VI", "uk": "UK", "cs": "CS", "hu": "HU", "ro": "RO", "el": "EL",
		"he": "HE", "da": "DA", "fi": "FI", "no": "NO", "ta": "TA", "te": "TE",
		"ms": "MS", "tl": "TL", "ca": "CA", "bg": "BG",
	} {
		kwExact(ClassLanguage, code, lvlCtx, form)
	}
	kwExact(ClassLanguage, "ja", lvlCtx, "JP")
	kwExact(ClassLanguage, "zh-Hans", lvlCtx, "GB").as(roleSub)
	// "JPSC", "JPTC": Japanese audio with simplified or traditional Chinese
	// subtitles, as Chinese fansub groups tag it.
	kwExact(ClassLanguage, "zh-Hans", lvlCtx, "JPSC").as(roleSub)
	kwExact(ClassLanguage, "zh-Hant", lvlCtx, "JPTC").as(roleSub)

	// Release flags.
	kw(ClassFlag, "REPACK", lvlStrong, "repack", "rerip")
	kw(ClassFlag, "PROPER", lvlStrong, "proper")
	kw(ClassFlag, "Batch", lvlWeak, "batch")
	kw(ClassFlag, "Complete", lvlWeak, "complete")
	kw(ClassFlag, "Complete", lvlStrong, "complete series", "complete collection", "complete batch", "complete season")
	kw(ClassFlag, "Uncensored", lvlStrong, "uncensored", "無修正", "无修正")
	kw(ClassFlag, "Uncensored", lvlWeak, "uncen")
	kw(ClassFlag, "Uncut", lvlWeak, "uncut")
	kw(ClassFlag, "Remastered", lvlWeak, "remastered", "remaster")
	kwExact(ClassFlag, "END", lvlCtx, "END")
	kwExact(ClassFlag, "FINAL", lvlCtx, "FINAL")
	kw(ClassFlag, "Extras", lvlCtx, "extras")
	kw(ClassFlag, "Patch", lvlCtx, "patch")
	kw(ClassContainer, "mkv", lvlCtx, "mkv")
	kw(ClassContainer, "mp4", lvlCtx, "mp4")
	kw(ClassContainer, "avi", lvlCtx, "avi")

	// Episode kinds. The kind rule decides when these apply.
	kw(ClassEpisodeKind, "NCOP", lvlStrong, "ncop", "creditless op", "creditless opening", "clean op", "clean opening", "nc op", "textless op", "textless opening")
	kw(ClassEpisodeKind, "NCED", lvlStrong, "nced", "creditless ed", "creditless ending", "clean ed", "clean ending", "nc ed", "textless ed", "textless ending")
	kw(ClassEpisodeKind, "OVA", lvlStrong, "ova")
	kw(ClassEpisodeKind, "OAD", lvlStrong, "oad")
	kw(ClassEpisodeKind, "ONA", lvlStrong, "ona")
	kwExact(ClassEpisodeKind, "PV", lvlStrong, "PV")
	kwExact(ClassEpisodeKind, "SP", lvlWeak, "SP")
	kw(ClassEpisodeKind, "SP", lvlWeak, "special", "specials")
	kw(ClassEpisodeKind, "Movie", lvlWeak, "movie", "gekijouban", "劇場版")
	kwExact(ClassEpisodeKind, "OP", lvlWeak, "OP")
	kw(ClassEpisodeKind, "OP", lvlWeak, "opening")
	kwExact(ClassEpisodeKind, "ED", lvlWeak, "ED")
	kw(ClassEpisodeKind, "ED", lvlWeak, "ending")
	kwExact(ClassEpisodeKind, "CM", lvlWeak, "CM")
	kw(ClassEpisodeKind, "Menu", lvlWeak, "menu")
	kw(ClassEpisodeKind, "Preview", lvlWeak, "preview")
	kw(ClassEpisodeKind, "Recap", lvlWeak, "recap")
	kw(ClassEpisodeKind, "Trailer", lvlWeak, "trailer")
	kw(ClassEpisodeKind, "Extra", lvlWeak, "extra")
}

// attachedKinds are kind prefixes that may be glued to their index ("NCOP1").
var attachedKinds = map[string]string{
	"NCOP": "NCOP", "NCED": "NCED", "OP": "OP", "ED": "ED", "SP": "SP",
	"OVA": "OVA", "OAD": "OAD", "ONA": "ONA", "PV": "PV", "CM": "CM", "EX": "Extra",
}

// containers are file extensions stripped from a name before parsing.
var containers = map[string]bool{
	"mkv": true, "mp4": true, "avi": true, "ogm": true, "m4v": true, "webm": true,
	"ts": true, "m2ts": true, "wmv": true, "mov": true, "flv": true, "rmvb": true,
	"mpg": true, "mpeg": true, "mka": true, "ass": true, "srt": true, "ssa": true,
	"sub": true, "idx": true, "sup": true, "nfo": true, "vob": true, "iso": true,
}

// idKeys maps the prefix of an ID tag to its key in Result.IDs.
var idKeys = map[string]string{
	"tvdb": "tvdb", "tvdbid": "tvdb", "tmdb": "tmdb", "tmdbid": "tmdb",
	"imdb": "imdb", "imdbid": "imdb", "anidb": "anidb", "anidbid": "anidb",
	// "[AniDB Anime=239]": the tag a Shoko-driven library writes on a folder.
	"anidb anime": "anidb",
	"anilist":     "anilist", "anilistid": "anilist", "mal": "mal", "malid": "mal",
	"kitsu": "kitsu", "kitsuid": "kitsu", "tvmaze": "tvmaze", "tvmazeid": "tvmaze",
	"shoko series": "shoko-series", "shoko episode": "shoko-episode",
	"shoko file": "shoko-file", "shoko group": "shoko-group",
}

var ordinalWords = map[string]int{
	"first": 1, "second": 2, "third": 3, "fourth": 4, "fifth": 5,
	"sixth": 6, "seventh": 7, "eighth": 8, "ninth": 9, "tenth": 10,
}

var romanNumerals = map[string]int{
	"I": 1, "II": 2, "III": 3, "IV": 4, "V": 5, "VI": 6, "VII": 7, "VIII": 8, "IX": 9, "X": 10,
}

// bareResolutions are heights accepted without a "p" when alone in brackets.
var bareResolutions = map[int]bool{360: true, 480: true, 540: true, 576: true, 720: true, 1080: true, 2160: true}

// lookup returns the keyword for a token, honouring case-sensitive entries.
func lookup(t *tok) *kwDef {
	d := keywords[t.low]
	if d == nil {
		return nil
	}
	if len(d.exact) > 0 {
		for _, f := range d.exact {
			if f == t.norm {
				return d
			}
		}
		return nil
	}
	return d
}
