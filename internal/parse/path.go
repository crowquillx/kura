package parse

import (
	"strconv"
	"strings"
)

// maxFolders is how many parent folders ParsePath consults, nearest first.
const maxFolders = 3

// ParsePath parses a file path. The file name and each of its nearest parent
// folders (up to three) are parsed separately with Parse and then merged: the
// file's own fields win, and a folder fills only fields the file left empty.
// Every field filled that way is listed in Result.FromFolder by its JSON
// name. Episode numbers, version, CRC and release flags are never taken from
// a folder, because on a folder they describe the batch, not the file.
//
// Pass a path relative to the library root; ParsePath cannot tell a mount
// point from a series folder. Token offsets refer to the whole path.
func ParsePath(path string) Result {
	type comp struct {
		text string
		off  int
	}
	var comps []comp
	for off := 0; off <= len(path); {
		end := strings.IndexByte(path[off:], '/')
		if end < 0 {
			end = len(path) - off
		}
		if end > 0 {
			comps = append(comps, comp{path[off : off+end], off})
		}
		off += end + 1
	}
	if len(comps) == 0 {
		return Result{Raw: path}
	}
	shift := func(toks []Token, off int) []Token {
		for i := range toks {
			toks[i].Start += off
			toks[i].End += off
		}
		return toks
	}
	file := comps[len(comps)-1]
	res := Parse(file.text)
	res.Raw = path
	res.Tokens = shift(res.Tokens, file.off)

	for k := len(comps) - 2; k >= 0 && k >= len(comps)-1-maxFolders; k-- {
		f := Parse(comps[k].text)
		mergeFolder(&res, &f)
		res.Tokens = append(shift(f.Tokens, comps[k].off), res.Tokens...)
	}
	return res
}

// mergeFolder fills the empty fields of r from the folder result f.
func mergeFolder(r, f *Result) {
	from := func(field string) { addUnique(&r.FromFolder, field) }
	str := func(field string, dst *string, v string) {
		if *dst == "" && v != "" {
			*dst = v
			from(field)
		}
	}
	num := func(field string, dst *int, v int) {
		if *dst == 0 && v != 0 {
			*dst = v
			from(field)
		}
	}
	flag := func(field string, dst *bool, v bool) {
		if !*dst && v {
			*dst = true
			from(field)
		}
	}
	list := func(field string, dst *[]string, v []string) {
		if len(*dst) == 0 && len(v) > 0 {
			*dst = append([]string(nil), v...)
			from(field)
		}
	}

	// A folder named after the file's own number ("163/163.mkv") is not a title.
	title := f.Title
	if allDigits(title) && len(r.Episodes) > 0 {
		if n, _ := strconv.Atoi(title); n == r.Episodes[0].Start {
			title = ""
		}
	}
	// "[Group] Title (Complete)/[Group] S1 - 01 - Name.mkv": the file has no
	// title, so Parse took its leading bracket for one. The folder names the
	// same bracket as its release group: it is the group, and the folder's
	// title is the file's.
	if title != "" && r.ReleaseGroup == "" && r.Title != "" && r.Title == f.ReleaseGroup && leadingBracketTitle(r) {
		r.ReleaseGroup, r.Title = r.Title, ""
		for i := range r.Tokens {
			if r.Tokens[i].Rule == "title_leading_bracket" {
				r.Tokens[i].Class, r.Tokens[i].Rule = ClassReleaseGroup, "group_leading"
			}
		}
		amb := r.Ambiguities[:0]
		for _, a := range r.Ambiguities {
			if !strings.HasPrefix(a, "title/release_group: ") {
				amb = append(amb, a)
			}
		}
		r.Ambiguities = amb
		r.Ambiguous = len(r.Ambiguities) > 0
	}
	if r.Title == "" && title != "" {
		r.Title = title
		from("title")
		list("alt_titles", &r.AltTitles, f.AltTitles)
		str("native_title", &r.NativeTitle, f.NativeTitle)
		num("season_hint", &r.SeasonHint, f.SeasonHint)
	}
	str("release_group", &r.ReleaseGroup, f.ReleaseGroup)
	num("year", &r.Year, f.Year)
	// A folder that names one episode ("Title - S00E26 (...)") describes that
	// episode, so its season is not a default for the files inside.
	single := len(f.Episodes) > 0 && f.Episodes[0].Marker == MarkerSxxEyy
	if !r.HasSeason && f.HasSeason && f.SeasonEnd == 0 && !single {
		r.Season, r.HasSeason, r.SeasonRaw = f.Season, true, f.SeasonRaw
		from("season")
	}
	num("part", &r.Part, f.Part)
	num("cour", &r.Cour, f.Cour)
	num("volume", &r.Volume, f.Volume)
	// A kind is inherited only from a folder that is nothing but a kind
	// ("Specials", "NCOP", "Extras").
	if r.EpisodeKind == "" && f.Title == "" {
		kind := f.EpisodeKind
		for _, fl := range f.Flags {
			if fl == "Extras" && kind == "" {
				kind = "Extra"
			}
		}
		str("episode_kind", &r.EpisodeKind, kind)
	}
	if r.Resolution == 0 && f.Resolution != 0 {
		r.Resolution, r.ResolutionRaw = f.Resolution, f.ResolutionRaw
		from("resolution")
	}
	if r.Source == "" && f.Source != "" {
		r.Source, r.Remux = f.Source, r.Remux || f.Remux
		from("source")
	}
	str("service", &r.Service, f.Service)
	str("video_codec", &r.VideoCodec, f.VideoCodec)
	num("bit_depth", &r.BitDepth, f.BitDepth)
	list("hdr", &r.HDR, f.HDR)
	if r.AudioCodec == "" && f.AudioCodec != "" {
		r.AudioCodec = f.AudioCodec
		from("audio_codec")
		str("audio_channels", &r.AudioChannels, f.AudioChannels)
	}
	flag("dual_audio", &r.DualAudio, f.DualAudio)
	flag("multi_audio", &r.MultiAudio, f.MultiAudio)
	flag("dubbed", &r.Dubbed, f.Dubbed)
	list("languages", &r.Languages, f.Languages)
	list("audio_languages", &r.AudioLanguages, f.AudioLanguages)
	list("subtitle_languages", &r.SubtitleLanguages, f.SubtitleLanguages)
	flag("original_audio", &r.OriginalAudio, f.OriginalAudio)
	list("subtitle_flags", &r.SubtitleFlags, f.SubtitleFlags)
	for k, v := range f.IDs {
		if r.IDs == nil {
			r.IDs = map[string]string{}
		}
		if _, ok := r.IDs[k]; !ok {
			r.IDs[k] = v
			from("ids")
		}
	}
	for _, t := range f.InfoTags {
		addUnique(&r.InfoTags, t)
	}
}

// leadingBracketTitle reports whether r's title is its leading bracket,
// taken for a title because the name has no other.
func leadingBracketTitle(r *Result) bool {
	for _, t := range r.Tokens {
		if t.Rule == "title_leading_bracket" {
			return true
		}
	}
	return false
}
