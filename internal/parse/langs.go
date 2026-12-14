package parse

import (
	"strings"
	"unicode"
)

// ruleLanguageRoles decides, for every language the name states, whether it
// is an audio language or a subtitle language. It runs last and only reads
// what the other rules classified, so a word of the title or of the leading
// group is never a language here: "French" in a title stays a title word and
// "ITA" inside "ITADAKI" is no token at all.
//
// The rules, in the order of the name:
//
//   - A tag with a fixed role keeps it: "VFF" and "Lektor PL" are audio,
//     "CHS" and "简体" are subtitles.
//   - A subtitle word followed by languages governs them until the next
//     technical token: "Sub Ita Eng", "[Multiple Subtitle] [ENG][FRE]".
//   - A subtitle word right after a language, in the same bracket and not
//     joined by "+", takes that language: "Arabic Subs", "Gr Subbed".
//     "JAP+Sub" leaves Japanese as audio.
//   - Every other language is audio: "Ita Jap", "ENGLISH-HINDI", "RUS".
//   - A two-letter code counts only next to another language or to a
//     subtitle or audio word ("EN-DE-JP", "Napisy PL"). Alone it is too often
//     something else: "IT BD" is an Italian disc, "PL" a group.
//   - English alone, with no dub, dual or multi tag, states nothing: "[ENG]"
//     is as often the subtitle language as the audio.
//   - Chinese tags are read inside a token: "粤语" and "国语" are audio,
//     "中字", "简繁", "简繁英字幕" are subtitles ("英" adds English).
func (p *parser) ruleLanguageRoles() {
	r := p.res
	const (
		audio = roleAudio
		sub   = roleSub
	)
	type stated struct {
		code string
		role uint8
		// free is true for a bare language the context gave its role.
		free bool
	}
	var found []stated
	add := func(code string, role uint8, free bool) {
		found = append(found, stated{code, role, free})
	}
	isLang := func(i int) bool {
		return i >= 0 && i < len(p.toks) && p.toks[i].class == ClassLanguage && p.toks[i].kw != nil
	}
	subWord := func(i int) bool {
		if i < 0 || i >= len(p.toks) {
			return false
		}
		t := &p.toks[i]
		return t.class == ClassSubtitleFlag && t.kw != nil && (t.kw.val == "Subbed" || t.kw.val == "Multi-Subs")
	}
	audioWord := func(i int) bool {
		if i < 0 || i >= len(p.toks) {
			return false
		}
		t := &p.toks[i]
		if t.class == ClassAudioFlag {
			return true
		}
		switch t.low {
		case "audio", "audios", "áudio", "dubbing", "lektor":
			return !isTitleClass(t.class)
		}
		return false
	}
	// near: tokens i and j stand in the same bracket group, or both outside.
	near := func(i, j int) bool {
		return i >= 0 && j >= 0 && i < len(p.toks) && j < len(p.toks) && p.toks[i].group == p.toks[j].group
	}
	mode := audio
	dubWord := false // an audio word gave English its role
	for i := range p.toks {
		t := &p.toks[i]
		switch {
		case isTitleClass(t.class):
			continue
		case t.class == ClassSubtitleFlag && t.kw != nil:
			own := t.kw.languages()
			switch {
			case len(own) > 0 && strings.HasPrefix(t.low, "eng") && isLang(i+1) && near(i, i+1):
				// "Ita.Jap.Eng.Sub.Ita.Eng": the compound "Eng Sub" is the
				// end of the audio list and the start of the subtitle list.
				for _, c := range own {
					add(c, audio, true)
				}
				mode = sub
			case len(own) > 0:
				for _, c := range own {
					add(c, sub, false)
				}
				if subWord(i) && isLang(i+1) {
					mode = sub // "Subtitulado Esp", "Legendado[PT-BR]"
				}
			case subWord(i) && isLang(i+1):
				mode = sub
			case t.kw.val == "Subbed" && isLang(i-1) && near(i-1, i) && !strings.ContainsAny(t.pre, "+&") && t.pre != "" && !t.afterClose:
				// "Arabic Subs": the language just named is the subtitles'.
				for k := len(found) - 1; k >= 0; k-- {
					if found[k].free {
						found[k].role = sub
						break
					}
				}
			}
		case audioWord(i):
			mode = audio
			dubWord = true
			if t.kw != nil {
				for _, c := range t.kw.languages() {
					add(c, audio, false)
				}
			}
		case isLang(i):
			d := t.kw
			if d.role != roleAny {
				add(d.val, d.role, false)
				continue
			}
			if len(t.norm) == 2 {
				beside := (isLang(i-1) && near(i-1, i)) || (isLang(i+1) && near(i, i+1)) ||
					((subWord(i-1) || audioWord(i-1)) && near(i-1, i))
				if !beside {
					continue
				}
			}
			add(d.val, mode, true)
		case hasHan(t.text):
			if t.class == ClassReleaseGroup && t.group >= 0 && t.group == p.lead {
				continue // a fansub group's name: "[桜都字幕组]"
			}
			a, s := hanLanguages(t.text)
			for _, c := range a {
				add(c, audio, false)
			}
			for _, c := range s {
				add(c, sub, false)
			}
		case resetsLanguageMode(t.class):
			mode = audio
		}
	}
	var audios, subs []string
	freeAudio := 0
	for _, f := range found {
		if f.role == sub {
			addUnique(&subs, f.code)
			continue
		}
		addUnique(&audios, f.code)
		if f.free {
			freeAudio++
		}
	}
	// "[ENG]" by itself: not a statement about the audio.
	if len(audios) == 1 && audios[0] == "en" && freeAudio > 0 && !dubWord && !r.Dubbed && !r.DualAudio && !r.MultiAudio {
		audios = nil
	}
	r.AudioLanguages, r.SubtitleLanguages = audios, subs
}

func isTitleClass(c Class) bool {
	switch c {
	case ClassTitle, ClassTitleAlt, ClassTitleNative, ClassTitleQualifier, ClassEpisodeTitle:
		return true
	}
	return false
}

// resetsLanguageMode: a token of one of these classes ends a list of
// subtitle languages. Leftover words do not: "[POR-BR][SPA-LA]" has two.
func resetsLanguageMode(c Class) bool {
	switch c {
	case ClassResolution, ClassSource, ClassService, ClassVideoCodec, ClassBitDepth, ClassHDR,
		ClassAudioCodec, ClassAudioChannels, ClassContainer, ClassChecksum, ClassYear,
		ClassEpisode, ClassEpisodeRange, ClassSeason, ClassVersion, ClassReleaseGroup:
		return true
	}
	return false
}

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// hanGroupWords are words that hold "字幕" (subtitles) and name a group, not
// a subtitle track.
var hanGroupWords = strings.NewReplacer("字幕组", "", "字幕組", "", "字幕社", "", "汉化组", "", "漢化組", "")

// hanSubMarks: a token that holds one of these describes the subtitles.
var hanSubMarks = []string{"字幕", "中字", "简中", "繁中", "簡中", "简体", "繁体", "繁體", "簡體", "简繁", "簡繁", "简日", "繁日", "简英", "繁英", "双语", "雙語"}

// hanLanguages reads the Chinese tags of one token. Audio: "粤语" Cantonese,
// "国语" Mandarin, "日语" Japanese, "英语" English. Subtitles, in a token that
// holds a subtitle mark: "简" simplified, "繁" traditional, "中" Chinese,
// "英" English, "日" Japanese. A token with a subtitle mark and no language
// character ("字幕", "双语字幕") states nothing.
func hanLanguages(text string) (audio, subs []string) {
	s := hanGroupWords.Replace(foldString(text))
	for _, a := range []struct{ code, words string }{
		{"yue", "粤语 粵語 粤配"}, {"zh", "国语 國語 国配 中配 普通话"}, {"ja", "日语 日語 日配"}, {"en", "英语 英語 英配"},
	} {
		for _, w := range strings.Fields(a.words) {
			if strings.Contains(s, w) {
				addUnique(&audio, a.code)
				s = strings.ReplaceAll(s, w, "")
			}
		}
	}
	marked := false
	for _, m := range hanSubMarks {
		if strings.Contains(s, m) {
			marked = true
		}
	}
	if !marked {
		return audio, nil
	}
	for _, r := range s {
		switch r {
		case '简', '簡':
			addUnique(&subs, "zh-Hans")
		case '繁':
			addUnique(&subs, "zh-Hant")
		case '中':
			addUnique(&subs, "zh")
		case '英':
			addUnique(&subs, "en")
		case '日':
			addUnique(&subs, "ja")
		}
	}
	// "简中" and "繁中" already said which Chinese.
	if len(subs) > 1 {
		out := subs[:0]
		for _, c := range subs {
			if c != "zh" || !(hasStr(subs, "zh-Hans") || hasStr(subs, "zh-Hant")) {
				out = append(out, c)
			}
		}
		subs = out
	}
	return audio, subs
}

func hasStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// scriptWord is how many letters in a row make a word of a script.
const scriptWord = 3

var foreignScripts = []struct {
	name  string
	table *unicode.RangeTable
}{
	{"cyrillic", unicode.Cyrillic}, {"arabic", unicode.Arabic}, {"hangul", unicode.Hangul},
	{"thai", unicode.Thai}, {"hebrew", unicode.Hebrew}, {"devanagari", unicode.Devanagari},
}

// foreignScript names the first script, other than Latin, kana and Han, that
// the name holds a word of scriptWord letters in. A release named in
// Cyrillic is made for Russian speakers whatever else its name says; a
// Japanese or Chinese name says nothing of the kind, because Chinese fansub
// Blu-ray rips carry the Japanese audio. Greek is left out: "ΠΛΑΝΗΤΕΣ" is a
// title.
func foreignScript(s string) string {
	run, cur := 0, ""
	for _, r := range s {
		name := ""
		if r > 0x7f && unicode.IsLetter(r) {
			for _, fs := range foreignScripts {
				if unicode.Is(fs.table, r) {
					name = fs.name
					break
				}
			}
		}
		if name == "" || name != cur {
			run = 0
		}
		cur = name
		if name != "" {
			run++
			if run >= scriptWord {
				return name
			}
		}
	}
	return ""
}
