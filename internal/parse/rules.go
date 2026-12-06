package parse

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// parser carries the state of one Parse call.
type parser struct {
	raw    string // the name as given
	base   string // raw without its file extension; as long as that prefix of raw, with site junk blanked (junk.go)
	toks   []tok
	groups []group
	dotted bool
	hasExt bool
	res    *Result

	lead       int // group index of the leading release group, -1 if none
	primary    int // first token of the primary episode, -1 if none
	primaryEnd int // last token of the primary episode
	epTail     int // last token of the primary episode and the alternates right after it
}

// rule is one named step. Rules run in the order of the rules table and each
// sees what earlier rules claimed.
type rule struct {
	name string
	run  func(*parser)
}

var rules = []rule{
	{"compound", (*parser).ruleCompounds},
	{"id_tag", (*parser).ruleIDTags},
	{"checksum", (*parser).ruleChecksum},
	{"group_leading", (*parser).ruleLeadingGroup},
	{"season_tv_n", (*parser).ruleSeasonTVN},
	{"episode_count", (*parser).ruleEpisodeCount},
	{"keyword", (*parser).ruleKeywords},
	{"episode_sxxeyy", (*parser).ruleSxxEyy},
	{"episode_kind", (*parser).ruleEpisodeKind},
	{"episode_dash", (*parser).ruleEpisodeDash},
	{"episode_marker", func(p *parser) { p.ruleEpisodeMarker(false) }},
	{"episode_marker_bracket", func(p *parser) { p.ruleEpisodeMarker(true) }},
	{"kind_weak", (*parser).ruleWeakKind},
	{"season_word", (*parser).ruleSeasonWords},
	{"bracket_number", (*parser).ruleBracketNumbers},
	{"year", (*parser).ruleYear},
	{"episode_bare", (*parser).ruleEpisodeBare},
	{"episode_leading", (*parser).ruleEpisodeLeading},
	{"group_trailing", (*parser).ruleTrailingGroup},
	{"keyword_weak", (*parser).ruleWeakKeywords},
	{"title", (*parser).ruleTitle},
	{"unknown", (*parser).ruleUnknown},
	{"language_roles", (*parser).ruleLanguageRoles},
}

// Parse parses one release name, with or without a file extension. It never
// panics and always returns the same Result for the same input.
func Parse(name string) Result {
	p := &parser{raw: name, lead: -1, primary: -1, primaryEnd: -1, epTail: -1}
	p.res = &Result{Raw: name}
	p.ruleExtension()
	p.ruleSiteJunk()
	if !p.ruleObfuscated() {
		p.toks, p.groups, p.dotted = tokenize(p.base)
		p.reindex()
		for _, r := range rules {
			r.run(p)
		}
	}
	p.res.Script = foreignScript(p.base)
	sort.SliceStable(p.res.Tokens, func(i, j int) bool { return p.res.Tokens[i].Start < p.res.Tokens[j].Start })
	p.res.Ambiguous = len(p.res.Ambiguities) > 0
	return *p.res
}

// ---- helpers ----

func (p *parser) emit(class Class, rule string, start, end int) {
	p.res.Tokens = append(p.res.Tokens, Token{Class: class, Text: p.raw[start:end], Start: start, End: end, Rule: rule})
}

// mark claims token i for a class and records it.
func (p *parser) mark(i int, class Class, rule string) {
	t := &p.toks[i]
	t.used, t.class, t.def = true, class, nil
	p.emit(class, rule, t.start, t.end)
}

func (p *parser) amb(field string, values ...string) {
	s := field + ": " + strings.Join(values, " | ")
	for _, a := range p.res.Ambiguities {
		if a == s {
			return
		}
	}
	p.res.Ambiguities = append(p.res.Ambiguities, s)
}

func (p *parser) setStr(field string, dst *string, v string) {
	if *dst == "" {
		*dst = v
	} else if *dst != v {
		p.amb(field, *dst, v)
	}
}

func (p *parser) setInt(field string, dst *int, v int) {
	if *dst == 0 {
		*dst = v
	} else if *dst != v {
		p.amb(field, strconv.Itoa(*dst), strconv.Itoa(v))
	}
}

func addUnique(dst *[]string, v string) {
	for _, s := range *dst {
		if s == v {
			return
		}
	}
	*dst = append(*dst, v)
}

func (p *parser) reindex() {
	for i := range p.groups {
		p.groups[i].first, p.groups[i].n = -1, 0
	}
	for i, t := range p.toks {
		if t.group >= 0 {
			g := &p.groups[t.group]
			if g.first < 0 {
				g.first = i
			}
			g.n++
		}
	}
}

// groupContent returns the text between the brackets of group gi and its
// byte offset.
func (p *parser) groupContent(gi int) (string, int) {
	g := p.groups[gi]
	_, o := utf8.DecodeRuneInString(p.base[g.start:g.end])
	_, c := utf8.DecodeLastRuneInString(p.base[g.start:g.end])
	if g.start+o > g.end-c {
		return "", g.start
	}
	return p.base[g.start+o : g.end-c], g.start + o
}

// claimGroup claims every token of group gi and records the content as one token.
func (p *parser) claimGroup(gi int, class Class, rule string) {
	g := &p.groups[gi]
	g.used = true
	for i := g.first; i >= 0 && i < g.first+g.n; i++ {
		p.toks[i].used, p.toks[i].class, p.toks[i].def = true, class, nil
	}
	content, off := p.groupContent(gi)
	p.emit(class, rule, off, off+len(content))
}

// sameSeq reports whether token i+1 continues the run of token i: same
// bracket group (or both outside) with no group closing in between.
func (p *parser) sameSeq(i int) bool {
	return i >= 0 && i+1 < len(p.toks) && p.toks[i+1].group == p.toks[i].group && !p.toks[i+1].afterClose
}

// followOK reports whether token i ends a unit: nothing follows, a bracket
// follows, the next token is classified or a keyword, or a spaced dash follows.
func (p *parser) followOK(i int) bool {
	if !p.sameSeq(i) {
		return true
	}
	n := &p.toks[i+1]
	return n.used || n.def != nil || isDashSep(n.pre)
}

// free reports whether token i is outside brackets and unclaimed.
func (p *parser) free(i int) bool { return p.toks[i].group < 0 && !p.toks[i].used }

func (p *parser) firstFree() int {
	for i := range p.toks {
		if p.free(i) {
			return i
		}
	}
	return -1
}

// spanText renders tokens a..b as readable text: underscores, and dots in
// dotted names, become spaces. Characters inside tokens are kept.
func (p *parser) spanText(a, b int) string {
	var sb strings.Builder
	for i := a; i <= b; i++ {
		if i > a {
			gap := p.base[p.toks[i-1].end:p.toks[i].start]
			for _, r := range gap {
				if r == '_' || (r == '.' && p.dotted) {
					r = ' '
				}
				sb.WriteRune(r)
			}
		}
		sb.WriteString(p.toks[i].text)
	}
	return strings.Join(strings.Fields(sb.String()), " ")
}

type numInfo struct {
	n, width int
	frac     string
	ver      int
	lead0    bool // written with a leading zero
	ok       bool
}

type num = numInfo

func (n numInfo) pure() bool   { return n.ok && n.frac == "" && n.ver == 0 }
func (n numInfo) padded() bool { return n.ok && n.width >= 2 && n.lead0 }

// parseNum reads "03", "03v2", "11.5", "07A" and combinations.
func parseNum(s string) (out numInfo) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i > 4 {
		return
	}
	n, _ := strconv.Atoi(s[:i])
	rest := s[i:]
	frac := ""
	if strings.HasPrefix(rest, ".5") {
		frac, rest = ".5", rest[2:]
	} else if len(rest) >= 1 && i >= 2 && ((rest[0] >= 'A' && rest[0] <= 'C') || (rest[0] >= 'a' && rest[0] <= 'c')) {
		frac, rest = rest[:1], rest[1:]
	}
	ver := 0
	if len(rest) >= 2 && len(rest) <= 3 && (rest[0] == 'v' || rest[0] == 'V') && allDigits(rest[1:]) {
		ver, _ = strconv.Atoi(rest[1:])
		rest = ""
	}
	if rest != "" {
		return
	}
	return numInfo{n: n, width: i, frac: frac, ver: ver, lead0: s[0] == '0', ok: true}
}

func yearLike(n num) bool { return n.pure() && n.width == 4 && n.n >= 1930 && n.n <= 2039 }

// rangeEnd returns the token that closes a number range starting at i, or i.
func (p *parser) rangeEnd(i int) (int, num) {
	var none num
	a := parseNum(p.toks[i].norm)
	if !a.ok || a.frac != "" || a.ver != 0 || !p.sameSeq(i) || p.toks[i+1].used || !isRangeSep(p.toks[i+1].pre) {
		return i, none
	}
	b := parseNum(p.toks[i+1].norm)
	if !b.ok || b.frac != "" || b.n <= a.n {
		return i, none
	}
	return i + 1, b
}

// addEpisode records an episode found in tokens first..last. The first one
// found is the primary reading; later ones become alternates.
func (p *parser) addEpisode(ep Episode, first, last int, rule string) {
	class := ClassEpisode
	if ep.IsRange() {
		class = ClassEpisodeRange
	}
	free := p.toks[first].group < 0
	if p.primary < 0 {
		p.res.Episodes = []Episode{ep}
		p.primary, p.primaryEnd = first, last
		if free {
			p.epTail = last
		}
	} else {
		class = ClassEpisodeAlt
		p.res.AltEpisodes = append(p.res.AltEpisodes, ep)
		if first == p.epTail+1 {
			p.epTail = last
		}
	}
	for i := first; i <= last; i++ {
		p.mark(i, class, rule)
	}
}

func (p *parser) setVersion(v int) {
	if v > 0 {
		p.setInt("version", &p.res.Version, v)
	}
}

func (p *parser) setSeason(n int, raw string) {
	r := p.res
	if r.HasSeason {
		if r.Season != n {
			p.amb("season", strconv.Itoa(r.Season)+" ("+r.SeasonRaw+")", strconv.Itoa(n)+" ("+raw+")")
		}
		return
	}
	r.Season, r.HasSeason, r.SeasonRaw = n, true, raw
}

func (p *parser) setResolution(h int, raw string) {
	r := p.res
	if r.Resolution == 0 {
		r.Resolution, r.ResolutionRaw = h, raw
	} else if r.Resolution != h {
		p.amb("resolution", r.ResolutionRaw, raw)
	}
}

// set stores a keyword value in its field.
func (p *parser) set(class Class, val string) {
	r := p.res
	switch class {
	case ClassSource:
		p.setStr("source", &r.Source, val)
	case ClassService:
		p.setStr("service", &r.Service, val)
	case ClassVideoCodec:
		switch {
		case r.VideoCodec == "":
			r.VideoCodec = val
		case codecFamily(r.VideoCodec) != codecFamily(val):
			p.amb("video_codec", r.VideoCodec, val)
		case strings.HasPrefix(val, "x"):
			r.VideoCodec = val // the encoder name says more than the family
		}
	case ClassBitDepth:
		n, _ := strconv.Atoi(val)
		p.setInt("bit_depth", &r.BitDepth, n)
	case ClassHDR:
		addUnique(&r.HDR, val)
	case ClassAudioCodec:
		if r.AudioCodec == "" || (r.AudioCodec == "Atmos" && val != "Atmos") {
			r.AudioCodec = val
		}
	case ClassAudioChannels:
		if r.AudioChannels == "" {
			r.AudioChannels = val
		}
	case ClassAudioFlag:
		switch val {
		case "dual":
			r.DualAudio = true
		case "multi":
			r.MultiAudio = true
		case "dub":
			r.Dubbed = true
		case "original":
			r.OriginalAudio = true
		}
	case ClassSubtitleFlag:
		addUnique(&r.SubtitleFlags, val)
	case ClassLanguage:
		addUnique(&r.Languages, val)
	case ClassFlag:
		if val == "Remux" {
			r.Remux = true
		} else {
			addUnique(&r.Flags, val)
		}
	case ClassContainer:
		if r.Container == "" {
			r.Container = val
		}
	case ClassVersion:
		n, _ := strconv.Atoi(val)
		p.setVersion(n)
	case ClassEpisodeKind:
		p.setStr("episode_kind", &r.EpisodeKind, val)
	}
}

// applyDef claims token i for keyword d.
func (p *parser) applyDef(i int, d *kwDef, rule string) {
	if d.class == ClassEpisodeKind {
		p.applyKind(i, d.val, rule)
		return
	}
	p.set(d.class, d.val)
	for _, e := range d.also {
		p.set(e.class, e.val)
	}
	p.mark(i, d.class, rule)
	p.toks[i].kw = d
}

// applyKind claims token i as an episode kind and takes a directly following
// number as its index ("NCED 02", "OVA 2").
func (p *parser) applyKind(i int, kind, rule string) {
	p.set(ClassEpisodeKind, kind)
	p.mark(i, ClassEpisodeKind, rule)
	if !p.sameSeq(i) || p.toks[i+1].used || !isSoftSep(p.toks[i+1].pre) || p.res.KindIndex != 0 {
		return
	}
	n := parseNum(p.toks[i+1].norm)
	if !n.ok || n.frac != "" || n.width > 3 {
		return
	}
	p.res.KindIndex = n.n
	p.setVersion(n.ver)
	p.mark(i+1, ClassEpisodeKind, rule)
}

// ---- token form parsers ----

type scanner struct {
	s string
	i int
}

func (c *scanner) eof() bool { return c.i >= len(c.s) }

// lit consumes prefix, ignoring ASCII case.
func (c *scanner) lit(prefix string) bool {
	if len(c.s)-c.i < len(prefix) || !strings.EqualFold(c.s[c.i:c.i+len(prefix)], prefix) {
		return false
	}
	c.i += len(prefix)
	return true
}

// digits consumes between 1 and max digits; width is 0 on failure.
func (c *scanner) digits(max int) (n, width int) {
	j := c.i
	for j < len(c.s) && c.s[j] >= '0' && c.s[j] <= '9' {
		j++
	}
	if j == c.i || j-c.i > max {
		return 0, 0
	}
	n, _ = strconv.Atoi(c.s[c.i:j])
	width = j - c.i
	c.i = j
	return
}

// version consumes an optional "v2" suffix.
func (c *scanner) version() int {
	save := c.i
	if c.lit("v") {
		if n, w := c.digits(2); w > 0 {
			return n
		}
	}
	c.i = save
	return 0
}

func parseResolution(s string) (int, bool) {
	l := strings.ToLower(s)
	switch l {
	case "4k", "2160p", "uhd":
		return 2160, true
	}
	c := scanner{s: l}
	a, w := c.digits(4)
	if w < 3 {
		return 0, false
	}
	if c.lit("x") || c.lit("×") {
		b, w2 := c.digits(4)
		if w2 < 3 || !c.eof() {
			return 0, false
		}
		return b, true
	}
	if !c.lit("p") && !c.lit("i") {
		return 0, false
	}
	if !c.eof() { // "1080p60"
		if _, w := c.digits(3); w == 0 || !c.eof() {
			return 0, false
		}
	}
	if a < 144 || a > 4320 {
		return 0, false
	}
	return a, true
}

var channelLayouts = map[string]string{
	"1.0": "1.0", "2.0": "2.0", "2.1": "2.1", "4.0": "4.0", "5.1": "5.1", "6.1": "6.1", "7.1": "7.1",
	"2ch": "2.0", "6ch": "5.1", "8ch": "7.1", "5.1ch": "5.1", "2.0ch": "2.0",
}

// splitCodecChannels splits "FLAC2.0" into its codec, layout and split point.
func splitCodecChannels(low string) (codec, ch string, cut int, ok bool) {
	if len(low) < 5 {
		return
	}
	cut = len(low) - 3
	ch, ok = channelLayouts[low[cut:]]
	if !ok || len(low[cut:]) != 3 {
		return "", "", 0, false
	}
	codec, ok = audioPrefixes[low[:cut]]
	return
}

var attachedSources = map[string]string{
	"bd": "BD", "bdrip": "BD", "bluray": "BD", "dvd": "DVD", "dvdrip": "DVD",
	"web": "WEB", "webrip": "WEB", "webdl": "WEB", "hdtv": "TV",
}

// splitSourceRes splits "BD1080p" into source and height.
func splitSourceRes(low string) (src string, h, cut int, ok bool) {
	for cut = 0; cut < len(low) && (low[cut] < '0' || low[cut] > '9'); cut++ {
	}
	if cut == 0 || cut == len(low) {
		return
	}
	if src, ok = attachedSources[low[:cut]]; !ok {
		return
	}
	h, ok = parseResolution(low[cut:])
	return
}

func parseBitDepth(low string) (string, bool) {
	for _, suffix := range []string{"bits", "bit"} {
		if strings.HasSuffix(low, suffix) {
			switch d := strings.TrimSuffix(low, suffix); d {
			case "8", "10", "12":
				return d, true
			}
		}
	}
	return "", false
}

type sxe struct {
	season, seasonWidth int
	eps                 []numInfo
	ver                 int
	kind                string
	kindIdx             int
}

// parseSxxEyy reads "S01E03", "S01E01E02", "S02E03v2" and "S01SP02".
func parseSxxEyy(s string) (out sxe, ok bool) {
	c := scanner{s: s}
	if !c.lit("s") {
		return
	}
	if out.season, out.seasonWidth = c.digits(3); out.seasonWidth == 0 {
		return
	}
	rest := c.s[c.i:]
	for prefix, kind := range attachedKinds {
		if strings.HasPrefix(rest, prefix) {
			k := scanner{s: rest[len(prefix):]}
			if n, w := k.digits(3); w > 0 && k.eof() {
				out.kind, out.kindIdx = kind, n
				return out, true
			}
		}
	}
	if !c.lit("e") {
		return
	}
	for {
		n, w := c.digits(4)
		if w == 0 {
			return
		}
		out.eps = append(out.eps, numInfo{n: n, width: w, ok: true})
		if !c.lit("e") {
			break
		}
	}
	out.ver = c.version()
	return out, c.eof()
}

// chainEnd returns the last number of a chained form such as "E01E02". A
// chain that runs backwards ("E05E03") is not a range and yields its start.
func chainEnd(eps []numInfo) int {
	if last := eps[len(eps)-1].n; last > eps[0].n {
		return last
	}
	return eps[0].n
}

// parseMarked reads "E03", "EP03", "Ep125", "Episode03", "E01E02", "#03".
func parseMarked(s string) (eps []numInfo, marker string, ver int, ok bool) {
	c := scanner{s: s}
	switch {
	case c.lit("#"):
		marker = MarkerHash
	case c.lit("episode"), c.lit("eps"), c.lit("ep"):
		marker = MarkerEP
	case c.lit("e"):
		marker = MarkerE
	default:
		return
	}
	for {
		n, w := c.digits(4)
		if w == 0 {
			return nil, "", 0, false
		}
		eps = append(eps, numInfo{n: n, width: w, ok: true})
		if marker == MarkerHash || !c.lit("e") {
			break
		}
	}
	if marker == MarkerE && s[0] == 'e' && eps[0].width < 2 {
		return nil, "", 0, false
	}
	ver = c.version()
	return eps, marker, ver, c.eof()
}

// parseJP reads "第05話", "05話", "第2期", "第1巻". kind is 'e', 's' or 'v';
// a bare "第05" returns kind 0 so the caller can look for a range partner.
func parseJP(s string) (n, width int, kind byte, ok bool) {
	hasDai := strings.HasPrefix(s, "第")
	c := scanner{s: strings.TrimPrefix(s, "第")}
	if n, width = c.digits(4); width == 0 {
		return
	}
	switch c.s[c.i:] {
	case "話", "话", "集", "回", "화":
		return n, width, 'e', true
	case "期", "季":
		return n, width, 's', true
	case "巻", "卷":
		return n, width, 'v', true
	case "":
		return n, width, 0, hasDai
	}
	return 0, 0, 0, false
}

func parseAttachedKind(s string) (kind string, idx, ver int, ok bool) {
	i := 0
	for i < len(s) && s[i] >= 'A' && s[i] <= 'Z' {
		i++
	}
	kind, ok = attachedKinds[s[:i]]
	if !ok {
		return
	}
	c := scanner{s: s, i: i}
	var w int
	if idx, w = c.digits(2); w == 0 {
		return "", 0, 0, false
	}
	if !c.eof() && c.s[c.i] >= 'a' && c.s[c.i] <= 'f' {
		c.i++
	}
	ver = c.version()
	return kind, idx, ver, c.eof()
}

func parseOrdinal(low string) int {
	if n, ok := ordinalWords[low]; ok {
		return n
	}
	if len(low) < 3 || len(low) > 4 {
		return 0
	}
	switch low[len(low)-2:] {
	case "st", "nd", "rd", "th":
		if d := low[:len(low)-2]; allDigits(d) {
			n, _ := strconv.Atoi(d)
			return n
		}
	}
	return 0
}

// ---- rules ----

// ruleExtension strips a known file extension.
func (p *parser) ruleExtension() {
	p.base = p.raw
	i := strings.LastIndexByte(p.raw, '.')
	if i <= 0 || i >= len(p.raw)-1 {
		return
	}
	ext := strings.ToLower(p.raw[i+1:])
	if containers[ext] {
		p.res.Container, p.hasExt, p.base = ext, true, p.raw[:i]
		p.emit(ClassContainer, "extension", i+1, len(p.raw))
	}
}

// ruleObfuscated recognises usenet-style scrambled names: one long run of
// letters and digits with no separators. Nothing can be read from them.
func (p *parser) ruleObfuscated() bool {
	s := p.base
	if len(s) < 16 {
		return false
	}
	digits, letters, hex := 0, 0, true
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			digits++
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			letters++
			if !((c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				hex = false
			}
		default:
			return false
		}
	}
	if !(hex && digits > 0) && !(digits >= 3 && letters >= 3) {
		return false
	}
	p.res.Flags = append(p.res.Flags, "Obfuscated")
	p.res.Unknown = append(p.res.Unknown, s)
	p.emit(ClassUnknown, "obfuscated", 0, len(s))
	return true
}

// ruleCompounds merges multi-word keywords ("Dual Audio", "WEB-DL",
// "DTS-HD MA") into single tokens.
func (p *parser) ruleCompounds() {
	out := make([]tok, 0, len(p.toks))
	for i := 0; i < len(p.toks); {
		t := p.toks[i]
		k := 3
		for ; k >= 2; k-- {
			if i+k > len(p.toks) {
				continue
			}
			key := t.low
			ok := true
			for j := i + 1; j < i+k; j++ {
				n := p.toks[j]
				if n.group != t.group || n.afterClose || len(n.pre) != 1 || !strings.Contains(" -_.", n.pre) {
					ok = false
					break
				}
				key += " " + n.low
			}
			if d := compounds[key]; ok && d != nil {
				t.end = p.toks[i+k-1].end
				t.text = p.base[t.start:t.end]
				t.norm = foldString(t.text)
				t.low = key
				t.def = d
				break
			}
		}
		out = append(out, t)
		if k >= 2 {
			i += k
		} else {
			i++
		}
	}
	p.toks = out
	p.reindex()
}

// ruleIDTags reads "[tvdbid-78857]", "{anidb-239}", "[Shoko Series=12]" and
// keeps any other curly group as an info tag.
func (p *parser) ruleIDTags() {
	for gi := range p.groups {
		content, _ := p.groupContent(gi)
		content = strings.TrimSpace(content)
		if i := strings.IndexAny(content, "-=:"); i > 0 {
			key := strings.Join(strings.Fields(strings.ToLower(content[:i])), " ")
			val := strings.TrimSpace(content[i+1:])
			if id, ok := idKeys[key]; ok && val != "" && len(val) <= 32 && isAlnum(val) {
				if p.res.IDs == nil {
					p.res.IDs = map[string]string{}
				}
				if old, dup := p.res.IDs[id]; dup && old != val {
					p.amb("ids."+id, old, val)
				} else {
					p.res.IDs[id] = val
				}
				p.res.InfoTags = append(p.res.InfoTags, content)
				p.claimGroup(gi, ClassID, "id_tag")
				continue
			}
		}
		if p.groups[gi].open == '{' && content != "" {
			p.res.InfoTags = append(p.res.InfoTags, content)
			p.claimGroup(gi, ClassInfo, "info_tag")
		}
	}
}

func isAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ruleChecksum reads a CRC32: exactly eight hex digits alone in [] or ().
func (p *parser) ruleChecksum() {
	for gi, g := range p.groups {
		if g.used || g.n != 1 || (g.open != '[' && g.open != '(') {
			continue
		}
		t := p.toks[g.first]
		content, _ := p.groupContent(gi)
		if strings.TrimSpace(content) != t.text || len(t.norm) != 8 || !isHex(t.norm) {
			continue
		}
		if allDigits(t.norm) {
			y, _ := strconv.Atoi(t.norm[:4])
			m, _ := strconv.Atoi(t.norm[4:6])
			d, _ := strconv.Atoi(t.norm[6:])
			if y >= 1990 && y <= 2039 && m >= 1 && m <= 12 && d >= 1 && d <= 31 {
				p.amb("crc32", "(none: "+t.norm+" read as a date)", t.norm)
				continue
			}
		}
		crc := strings.ToUpper(t.norm)
		if p.res.CRC32 != "" && p.res.CRC32 != crc {
			p.amb("crc32", p.res.CRC32, crc)
			continue
		}
		p.res.CRC32 = crc
		p.claimGroup(gi, ClassChecksum, "checksum")
	}
}

// probeTech reports whether a token is technical on its face.
func probeTech(t *tok) bool {
	if t.def != nil || lookup(t) != nil {
		return true
	}
	if _, ok := parseResolution(t.norm); ok {
		return true
	}
	if _, _, _, ok := splitCodecChannels(t.low); ok {
		return true
	}
	if _, ok := parseBitDepth(t.low); ok {
		return true
	}
	return parseNum(t.norm).ok
}

// ruleLeadingGroup reads "[SubsPlease]" at the very start as the release group.
func (p *parser) ruleLeadingGroup() {
	if len(p.groups) == 0 {
		return
	}
	g := p.groups[0]
	if g.used || g.n == 0 || g.first != 0 || (g.open != '[' && g.open != '【') {
		return
	}
	tech := true
	for i := g.first; i < g.first+g.n; i++ {
		if !probeTech(&p.toks[i]) {
			tech = false
		}
	}
	if tech {
		return
	}
	content, _ := p.groupContent(0)
	p.res.ReleaseGroup = strings.TrimSpace(content)
	p.claimGroup(0, ClassReleaseGroup, "group_leading")
	p.lead = 0
}

// ruleSeasonTVN reads the Russian pack tag "[TB-1]" (ТВ-1: first TV series).
func (p *parser) ruleSeasonTVN() {
	for gi, g := range p.groups {
		if g.used || g.n != 2 {
			continue
		}
		a, b := p.toks[g.first], p.toks[g.first+1]
		if (a.norm != "TB" && a.norm != "ТВ" && a.norm != "TV") || b.pre != "-" || !allDigits(b.norm) || len(b.norm) > 2 {
			continue
		}
		n, _ := strconv.Atoi(b.norm)
		content, _ := p.groupContent(gi)
		p.setSeason(n, content)
		p.claimGroup(gi, ClassSeason, "season_tv_n")
	}
}

// ruleKeywords classifies technical tokens. Strong keywords apply anywhere;
// weak ones apply inside brackets and otherwise wait for ruleWeakKeywords.
func (p *parser) ruleKeywords() {
	for i := range p.toks {
		t := &p.toks[i]
		if t.used {
			continue
		}
		inGroup := t.group >= 0
		plain := t.text == t.norm // sub-spans are safe to cut
		if strings.Contains(t.norm, "新番") {
			// "★10月新番★": a fansub's new-season banner, never a title.
			p.mark(i, ClassInfo, "season_banner")
			continue
		}
		if inGroup && t.norm == "TV" && p.groups[t.group].n == 1 && p.groups[t.group].open == '(' && i > 0 && p.toks[i-1].group < 0 {
			// "Black Clover (TV) - 154": AniDB-style format tag, not a source.
			p.mark(i, ClassTitleQualifier, "title_qualifier")
			continue
		}
		if t.def == nil {
			if h, ok := parseResolution(t.norm); ok {
				p.setResolution(h, t.text)
				p.mark(i, ClassResolution, "resolution")
				continue
			}
			if codec, ch, cut, ok := splitCodecChannels(t.low); ok {
				p.set(ClassAudioCodec, codec)
				p.set(ClassAudioChannels, ch)
				t.used, t.class = true, ClassAudioCodec
				if plain {
					p.emit(ClassAudioCodec, "audio_attached", t.start, t.start+cut)
					p.emit(ClassAudioChannels, "audio_attached", t.start+cut, t.end)
				} else {
					p.emit(ClassAudioCodec, "audio_attached", t.start, t.end)
				}
				continue
			}
			if src, h, cut, ok := splitSourceRes(t.low); ok {
				p.set(ClassSource, src)
				p.setResolution(h, t.norm[cut:])
				t.used, t.class = true, ClassSource
				if plain {
					p.emit(ClassSource, "source_attached", t.start, t.start+cut)
					p.emit(ClassResolution, "source_attached", t.start+cut, t.end)
				} else {
					p.emit(ClassSource, "source_attached", t.start, t.end)
				}
				continue
			}
			if bits, ok := parseBitDepth(t.low); ok {
				p.set(ClassBitDepth, bits)
				p.mark(i, ClassBitDepth, "bit_depth")
				continue
			}
			// "v2", "v10", and the point release "v2.5" (reported as 2).
			vnum := t.norm
			if len(vnum) == 4 && vnum[2] == '.' && isDigit(rune(vnum[3])) {
				vnum = vnum[:2]
			}
			if len(vnum) >= 2 && len(vnum) <= 3 && t.low[0] == 'v' && allDigits(vnum[1:]) {
				d := &kwDef{class: ClassVersion, val: vnum[1:], lvl: lvlCtx}
				if t.norm[0] == 'v' || inGroup {
					p.applyDef(i, d, "version")
				} else {
					t.def = d
				}
				continue
			}
			if ch, ok := channelLayouts[t.low]; ok {
				d := &kwDef{class: ClassAudioChannels, val: ch, lvl: lvlCtx}
				prevAudio := i > 0 && p.sameSeq(i-1) && p.toks[i-1].class == ClassAudioCodec
				if inGroup || prevAudio {
					p.applyDef(i, d, "channels")
				} else {
					t.def = d
				}
				continue
			}
		}
		d := t.def
		if d == nil {
			d = lookup(t)
		}
		if d == nil {
			continue
		}
		t.def = d
		if d.class == ClassEpisodeKind {
			continue // ruleEpisodeKind and ruleWeakKind decide
		}
		if d.lvl == lvlStrong || inGroup {
			p.applyDef(i, d, "keyword")
		}
	}
}

// ruleSxxEyy reads "S01E03" forms and lone season markers such as "S2".
func (p *parser) ruleSxxEyy() {
	for i := 0; i < len(p.toks); i++ {
		t := &p.toks[i]
		if t.used {
			continue
		}
		if x, ok := parseSxxEyy(t.norm); ok {
			raw := t.norm[:1+x.seasonWidth]
			p.setSeason(x.season, raw)
			if x.kind != "" {
				p.set(ClassEpisodeKind, x.kind)
				p.res.KindIndex = x.kindIdx
				p.mark(i, ClassEpisodeKind, "kind_sxx")
				continue
			}
			ep := Episode{Start: x.eps[0].n, End: chainEnd(x.eps), Marker: MarkerSxxEyy, Width: x.eps[0].width}
			last := i
			if p.sameSeq(i) && !p.toks[i+1].used && p.toks[i+1].pre == "-" && len(x.eps) == 1 {
				n := p.toks[i+1].norm
				if y, ok := parseSxxEyy(n); ok && y.kind == "" && y.season == x.season && y.eps[0].n > ep.Start {
					ep.End, last = max(chainEnd(y.eps), y.eps[0].n), i+1
					x.ver = y.ver
				} else if eps, m, v, ok := parseMarked(n); ok && m == MarkerE && eps[0].n > ep.Start {
					ep.End, last = max(chainEnd(eps), eps[0].n), i+1
					x.ver = v
				} else if b := parseNum(n); b.ok && b.frac == "" && b.width == ep.Width && b.n > ep.Start {
					ep.End, last = b.n, i+1
					x.ver = b.ver
				}
			}
			p.setVersion(x.ver)
			p.addEpisode(ep, i, last, "episode_sxxeyy")
			i = last
			continue
		}
		// Lone "S2" or "S02"; lower-case needs two digits.
		c := scanner{s: t.norm}
		if !c.lit("s") {
			continue
		}
		n, w := c.digits(2)
		if w == 0 || !c.eof() || (t.norm[0] == 's' && w < 2) {
			continue
		}
		p.setSeason(n, t.text)
		p.mark(i, ClassSeason, "season_s")
		if p.sameSeq(i) && !p.toks[i+1].used && p.toks[i+1].pre == "-" {
			c2 := scanner{s: p.toks[i+1].norm}
			if c2.lit("s") {
				if m, w := c2.digits(2); w > 0 && c2.eof() && m > n {
					p.res.SeasonEnd = m
					p.mark(i+1, ClassSeason, "season_range")
					i++
				}
			}
		}
	}
}

// ruleEpisodeMarker reads marked episode numbers: "E03", "EP03",
// "Episode 3", "#03", "第05話". It runs once for free text and once for
// bracket content, so that a marker in the name outranks one in a tag.
func (p *parser) ruleEpisodeMarker(inGroups bool) {
	for i := 0; i < len(p.toks); i++ {
		t := &p.toks[i]
		if t.used || (t.group >= 0) != inGroups {
			continue
		}
		if !inGroups && p.primary >= 0 && i > p.primary {
			break // "S13E30 - 290 - Power Episode 1": that is the episode title
		}
		if eps, marker, ver, ok := parseMarked(t.norm); ok {
			ep := Episode{Start: eps[0].n, End: chainEnd(eps), Marker: marker, Width: eps[0].width}
			last := i
			if len(eps) == 1 && p.sameSeq(i) && !p.toks[i+1].used && isRangeSep(p.toks[i+1].pre) {
				n := p.toks[i+1].norm
				if e2, m, v, ok := parseMarked(n); ok && m == marker && e2[0].n > ep.Start {
					ep.End, last, ver = max(chainEnd(e2), e2[0].n), i+1, v
				} else if b := parseNum(n); b.ok && b.frac == "" && b.n > ep.Start {
					ep.End, last, ver = b.n, i+1, b.ver
				}
			}
			p.setVersion(ver)
			p.addEpisode(ep, i, last, "episode_marker")
			i = last
			continue
		}
		switch t.low {
		case "ep", "eps", "episode", "episodes":
			if !p.sameSeq(i) || p.toks[i+1].used || !isSoftSep(p.toks[i+1].pre) {
				continue
			}
			n := parseNum(p.toks[i+1].norm)
			if !n.ok {
				continue
			}
			ep := Episode{Start: n.n, End: n.n, Marker: MarkerEP, Width: n.width, Fraction: n.frac}
			last, b := p.rangeEnd(i + 1)
			if last > i+1 {
				ep.End, n.ver = b.n, b.ver
			}
			p.setVersion(n.ver)
			p.addEpisode(ep, i, last, "episode_word")
			i = last
			continue
		}
		n, w, kind, ok := parseJP(t.norm)
		if !ok {
			continue
		}
		switch kind {
		case 'e':
			p.addEpisode(Episode{Start: n, End: n, Marker: MarkerJP, Width: w}, i, i, "episode_japanese")
		case 's':
			p.setSeason(n, t.text)
			p.mark(i, ClassSeason, "season_japanese")
		case 'v':
			p.setInt("volume", &p.res.Volume, n)
			p.mark(i, ClassVolume, "volume_japanese")
		case 0: // "第01-12話"
			if !p.sameSeq(i) || p.toks[i+1].used || !isRangeSep(p.toks[i+1].pre) {
				continue
			}
			if m, _, k2, ok := parseJP(p.toks[i+1].norm); ok && k2 == 'e' && m > n {
				p.addEpisode(Episode{Start: n, End: m, Marker: MarkerJP, Width: w}, i, i+1, "episode_japanese")
				i++
			}
		}
	}
}

// ruleEpisodeKind reads kinds that cannot be mistaken for words: attached
// forms ("NCOP1", "SP1"), strong keywords ("OVA", "NCED") and any kind
// keyword inside brackets.
func (p *parser) ruleEpisodeKind() {
	for i := range p.toks {
		t := &p.toks[i]
		if t.used {
			continue
		}
		if kind, idx, ver, ok := parseAttachedKind(t.norm); ok {
			p.set(ClassEpisodeKind, kind)
			if p.res.KindIndex == 0 {
				p.res.KindIndex = idx
			}
			p.setVersion(ver)
			p.mark(i, ClassEpisodeKind, "kind_attached")
			continue
		}
		if t.def != nil && t.def.class == ClassEpisodeKind && (t.def.lvl == lvlStrong || t.group >= 0) {
			p.applyKind(i, t.def.val, "kind_keyword")
		}
	}
}

// ruleEpisodeDash reads " - 03", " - 03v2", " - 11.5", " - 07A" and the
// ranges " - 1017-1018" and " - 01 ~ 16".
func (p *parser) ruleEpisodeDash() {
	var cands []int
	for i := range p.toks {
		if p.free(i) && isDashSep(p.toks[i].pre) && parseNum(p.toks[i].norm).ok {
			cands = append(cands, i)
		}
	}
	take := func(i int, rule string) {
		n := parseNum(p.toks[i].norm)
		ep := Episode{Start: n.n, End: n.n, Marker: MarkerDash, Width: n.width, Fraction: n.frac}
		last, b := p.rangeEnd(i)
		if last > i {
			ep.End, n.ver = b.n, b.ver
		}
		p.setVersion(n.ver)
		p.addEpisode(ep, i, last, rule)
	}
	if p.primary >= 0 {
		// "S01E03 - 003 - Title": a second numbering right after the first.
		// "Title - 049 - S02E24": one right before it, set off by dashes on
		// both sides and at least two digits wide, so it is not the end of
		// the title ("Title - 2 - S01E05" keeps its 2).
		for _, c := range cands {
			pt := p.toks[p.primary]
			if pt.group >= 0 {
				continue
			}
			end, _ := p.rangeEnd(c)
			switch {
			case c == p.epTail+1:
				take(c, "episode_alt_dash")
			case c < p.primary && end+1 == p.primary && isDashSep(pt.pre) && parseNum(p.toks[c].norm).width >= 2:
				take(c, "episode_alt_dash")
			}
		}
		return
	}
	pick := -1
	for k := len(cands) - 1; k >= 0 && pick < 0; k-- {
		if end, _ := p.rangeEnd(cands[k]); p.followOK(end) {
			pick = cands[k]
		}
	}
	for k := 0; k < len(cands) && pick < 0; k++ {
		if parseNum(p.toks[cands[k]].norm).width >= 2 {
			pick = cands[k]
		}
	}
	if pick < 0 {
		return
	}
	if n := parseNum(p.toks[pick].norm); yearLike(n) && p.res.Year == 0 {
		if end, _ := p.rangeEnd(pick); end == pick {
			p.res.Year = n.n
			p.mark(pick, ClassYear, "year_dash")
			p.amb("year/episodes", "year "+p.toks[pick].norm, "episode "+p.toks[pick].norm)
			return
		}
	}
	take(pick, "episode_dash")
}

// ruleWeakKind decides kind keywords that are also words ("Movie", "ED",
// "Menu", "Special") when they sit outside brackets.
func (p *parser) ruleWeakKind() {
	for i := range p.toks {
		t := &p.toks[i]
		if !p.free(i) || t.def == nil || t.def.class != ClassEpisodeKind {
			continue
		}
		afterPrimary := p.primary >= 0 && i > p.primary
		// "Movie 3", "Special 01": the keyword then its index closes the title.
		if !afterPrimary && p.sameSeq(i) && !p.toks[i+1].used && isSoftSep(p.toks[i+1].pre) {
			if n := parseNum(p.toks[i+1].norm); n.ok && n.frac == "" && n.width <= 3 && !yearLike(n) && p.followOK(i+1) {
				p.applyKind(i, t.def.val, "kind_indexed")
				continue
			}
		}
		// "Title - Menu", "Title - ED".
		if isDashSep(t.pre) && p.followOK(i) {
			p.applyKind(i, t.def.val, "kind_after_dash")
			continue
		}
		// "Menu.mkv": the keyword is the whole name.
		only := true
		for j := range p.toks {
			if j != i && p.free(j) {
				only = false
				break // one is enough; scanning on made the rule quadratic
			}
		}
		if only {
			p.applyKind(i, t.def.val, "kind_alone")
			continue
		}
		if t.def.val == "Movie" && !afterPrimary && p.res.EpisodeKind == "" {
			// "Title the Movie": report the kind, leave the word in the title.
			p.res.EpisodeKind = "Movie"
			p.emit(ClassEpisodeKind, "kind_hint", t.start, t.end)
		}
		if !afterPrimary {
			t.def = nil
		}
	}
}

// ruleSeasonWords reads "Season 2", "2nd Season", "Part 2", "Cour 2" and
// "Vol.1". Outside brackets it ignores text after the episode number, which
// is the episode title.
func (p *parser) ruleSeasonWords() {
	romanOrNum := func(i int) (int, bool) {
		t := p.toks[i]
		if n := parseNum(t.norm); n.pure() && n.width <= 2 {
			return n.n, true
		}
		if n, ok := romanNumerals[t.norm]; ok {
			return n, true
		}
		return 0, false
	}
	for i := 0; i < len(p.toks); i++ {
		t := &p.toks[i]
		if t.used || (t.group < 0 && p.primary >= 0 && i > p.primary) {
			continue
		}
		// "Vol1", "Vol01".
		if rest, ok := strings.CutPrefix(t.low, "vol"); ok && allDigits(rest) && len(rest) <= 3 {
			n, _ := strconv.Atoi(rest)
			p.setInt("volume", &p.res.Volume, n)
			p.mark(i, ClassVolume, "volume")
			continue
		}
		if !p.sameSeq(i) || p.toks[i+1].used || !isSoftSep(p.toks[i+1].pre) {
			continue
		}
		next := &p.toks[i+1]
		if ord := parseOrdinal(t.low); ord > 0 {
			switch next.low {
			case "season":
				p.setSeason(ord, p.base[t.start:next.end])
				p.mark(i, ClassSeason, "season_ordinal")
				p.mark(i+1, ClassSeason, "season_ordinal")
				i++
			case "cour":
				p.setInt("cour", &p.res.Cour, ord)
				p.mark(i, ClassCour, "cour_ordinal")
				p.mark(i+1, ClassCour, "cour_ordinal")
				i++
			}
			continue
		}
		n, ok := romanOrNum(i + 1)
		if !ok {
			continue
		}
		switch t.low {
		case "season", "seasons", "saison", "staffel", "temporada":
			p.setSeason(n, p.base[t.start:next.end])
			p.mark(i, ClassSeason, "season_word")
			p.mark(i+1, ClassSeason, "season_word")
			if end, b := p.rangeEnd(i + 1); end > i+1 && b.pure() {
				p.res.SeasonEnd = b.n
				p.mark(end, ClassSeason, "season_range")
			}
		case "part", "pt":
			p.setInt("part", &p.res.Part, n)
			p.mark(i, ClassPart, "part")
			p.mark(i+1, ClassPart, "part")
		case "cour":
			p.setInt("cour", &p.res.Cour, n)
			p.mark(i, ClassCour, "cour")
			p.mark(i+1, ClassCour, "cour")
		case "vol", "vols", "volume", "volumes", "disc", "discs", "disk", "disks":
			// A disc is a volume: "Disc 1-2" is no more an episode range
			// than "Vol 1-2".
			p.setInt("volume", &p.res.Volume, n)
			p.mark(i, ClassVolume, "volume")
			p.mark(i+1, ClassVolume, "volume")
			if end, b := p.rangeEnd(i + 1); end > i+1 && b.pure() {
				p.res.VolumeEnd = b.n
				p.mark(end, ClassVolume, "volume")
			} else if i+3 < len(p.toks) && p.sameSeq(i+1) && p.sameSeq(i+2) && p.toks[i+2].norm == "&" && !p.toks[i+3].used {
				if b := parseNum(p.toks[i+3].norm); b.pure() && b.n > n {
					p.res.VolumeEnd = b.n
					p.mark(i+2, ClassVolume, "volume")
					p.mark(i+3, ClassVolume, "volume")
				}
			}
		default:
			continue
		}
		i++
	}
}

// ruleBracketNumbers reads bracket groups that hold only numbers: "(2002)",
// "[720]", "[01]", "(01-12)", "(027)" after an episode, "[07 of 25]".
func (p *parser) ruleBracketNumbers() {
	for gi, g := range p.groups {
		if g.used || gi == p.lead || g.n == 0 {
			continue
		}
		unused := 0
		lone := -1
		for i := g.first; i < g.first+g.n; i++ {
			if !p.toks[i].used {
				unused++
				lone = i
			}
		}
		if unused == 1 && g.n > 1 {
			// "[BD 1080 FLAC]", "(2019 BD)": one number among technical tokens.
			if n := parseNum(p.toks[lone].norm); yearLike(n) {
				p.setInt("year", &p.res.Year, n.n)
				p.mark(lone, ClassYear, "year_bracket")
			} else if n.pure() && bareResolutions[n.n] && p.res.Resolution == 0 {
				p.setResolution(n.n, p.toks[lone].text)
				p.mark(lone, ClassResolution, "resolution_bare")
			}
			continue
		}
		if unused != g.n {
			continue
		}
		a := parseNum(p.toks[g.first].norm)
		if !a.ok {
			continue
		}
		adjacent := p.primary >= 0 && p.epTail >= 0 && g.first == p.epTail+1
		switch g.n {
		case 1:
			switch {
			case yearLike(a):
				p.setInt("year", &p.res.Year, a.n)
				p.mark(g.first, ClassYear, "year_bracket")
			case a.pure() && bareResolutions[a.n]:
				p.setResolution(a.n, p.toks[g.first].text)
				p.mark(g.first, ClassResolution, "resolution_bare")
			case adjacent || (p.primary < 0 && (a.width >= 2 || a.ver > 0)):
				p.setVersion(a.ver)
				p.addEpisode(Episode{Start: a.n, End: a.n, Marker: MarkerNone, Width: a.width, Fraction: a.frac}, g.first, g.first, "episode_bracket")
			}
		case 2:
			end, b := p.rangeEnd(g.first)
			if end == g.first {
				continue
			}
			if yearLike(a) && yearLike(b) {
				p.setInt("year", &p.res.Year, a.n)
				p.mark(g.first, ClassYear, "year_bracket")
				p.mark(end, ClassYear, "year_bracket")
			} else if adjacent || p.primary < 0 {
				p.setVersion(b.ver)
				p.addEpisode(Episode{Start: a.n, End: b.n, Marker: MarkerNone, Width: a.width}, g.first, end, "episode_bracket")
			}
		case 3:
			b := parseNum(p.toks[g.first+2].norm)
			if p.toks[g.first+1].low != "of" || !a.pure() || !b.pure() {
				continue
			}
			p.res.EpisodeTotal = b.n
			p.addEpisode(Episode{Start: a.n, End: a.n, Marker: MarkerOf, Width: a.width}, g.first, g.first+2, "episode_of")
		}
	}
}

// ruleYear reads a free-standing year after the title: "Title.2019.1080p".
func (p *parser) ruleYear() {
	if p.res.Year != 0 {
		return
	}
	first := p.firstFree()
	pick := -1
	for i := range p.toks {
		if !p.free(i) || i == first || first < 0 || !yearLike(parseNum(p.toks[i].norm)) {
			continue
		}
		if p.primary >= 0 && i > p.primary {
			break
		}
		if p.followOK(i) && !isRangeSep(p.toks[i].pre) {
			pick = i
		}
	}
	if pick >= 0 {
		p.res.Year, _ = strconv.Atoi(p.toks[pick].norm)
		p.mark(pick, ClassYear, "year_free")
	}
}

func isTechClass(c Class) bool {
	switch c {
	case ClassResolution, ClassSource, ClassService, ClassVideoCodec, ClassBitDepth, ClassHDR,
		ClassAudioCodec, ClassAudioChannels, ClassAudioFlag, ClassSubtitleFlag, ClassLanguage,
		ClassFlag, ClassVersion, ClassContainer:
		return true
	}
	return false
}

// ruleEpisodeBare reads an unmarked number after the title: "Title 001",
// "Naruto.103.v4", "Title 91-102". The number may equally be part of the
// title ("Mob Psycho 100"), so weak evidence is reported as an ambiguity.
func (p *parser) ruleEpisodeBare() {
	first := p.firstFree()
	if p.primary >= 0 || p.res.KindIndex > 0 || first < 0 {
		return
	}
	limit := len(p.toks)
	for i, t := range p.toks {
		if t.group < 0 && t.used && isTechClass(t.class) {
			limit = i
			break
		}
	}
	tier1, tier2 := -1, -1
	for i := first + 1; i < limit; i++ {
		t := &p.toks[i]
		if !p.free(i) || isDashSep(t.pre) || isRangeSep(t.pre) {
			continue
		}
		n := parseNum(t.norm)
		if !n.ok {
			continue
		}
		if p.sameSeq(i - 1) {
			switch p.toks[i-1].low {
			case "no", "nr", "number", "num":
				continue
			}
		}
		end, _ := p.rangeEnd(i)
		switch {
		case p.followOK(end):
			tier1 = i
		case tier2 >= 0:
		case n.padded() && n.frac == "" && p.toks[end+1].pre != "-":
			tier2 = i
		case p.dotted && n.width >= 3 && !yearLike(n):
			tier2 = i
		}
	}
	take := func(i int) {
		n := parseNum(p.toks[i].norm)
		ep := Episode{Start: n.n, End: n.n, Marker: MarkerNone, Width: n.width, Fraction: n.frac}
		last, b := p.rangeEnd(i)
		if last > i {
			ep.End, n.ver = b.n, b.ver
		}
		p.setVersion(n.ver)
		p.addEpisode(ep, i, last, "episode_bare")
	}
	if tier1 < 0 {
		if tier2 >= 0 {
			p.amb("title/episodes", "episode "+p.toks[tier2].norm+" (bare number inside the name)", "number is part of the title")
			take(tier2)
		}
		return
	}
	n := parseNum(p.toks[tier1].norm)
	end, _ := p.rangeEnd(tier1)
	sure := n.padded() || n.ver > 0 || n.frac == ".5" || end > tier1 ||
		(p.sameSeq(end) && p.toks[end+1].used && p.toks[end+1].class == ClassVersion)
	switch {
	case sure:
		take(tier1)
	case n.frac != "":
		// "12B" without padding is not a number we trust.
	case n.width >= 2 && p.hasExt:
		p.amb("title/episodes", "episode "+p.toks[tier1].norm+" (bare number after the title)", "number is part of the title")
		take(tier1)
	case n.width >= 2 || p.hasExt:
		p.amb("title/episodes", "number "+p.toks[tier1].norm+" is part of the title", "episode "+p.toks[tier1].norm)
	}
}

// ruleEpisodeLeading reads names that start with their number: "052.mkv",
// "01 - Pilot.mkv", "[Keroro].148.[Xvid.mp3]".
func (p *parser) ruleEpisodeLeading() {
	i := p.firstFree()
	if p.primary >= 0 || p.res.KindIndex > 0 || i < 0 {
		return
	}
	n := parseNum(p.toks[i].norm)
	if !n.ok || (n.frac != "" && !n.padded() && n.frac != ".5") {
		return
	}
	end, b := p.rangeEnd(i)
	sole := true
	for j := end + 1; j < len(p.toks); j++ {
		if p.free(j) && p.toks[j].def == nil {
			sole = false
		}
	}
	take := func(ambiguous bool) {
		ep := Episode{Start: n.n, End: n.n, Marker: MarkerNone, Width: n.width, Fraction: n.frac}
		if end > i {
			ep.End, n.ver = b.n, b.ver
		}
		if ambiguous {
			p.amb("title/episodes", "episode "+p.toks[i].norm+" (number at the start of the name)", "number is the title")
		}
		p.setVersion(n.ver)
		p.addEpisode(ep, i, end, "episode_leading")
	}
	sure := n.padded() || end > i || n.ver > 0
	switch {
	case sole && yearLike(n) && !p.hasExt:
		// A folder called "2019" is not an episode.
	case sole && (sure || p.hasExt):
		take(p.lead >= 0 && !sure)
	case sole:
		p.amb("title/episodes", "number "+p.toks[i].norm+" is the title", "episode "+p.toks[i].norm)
	case !p.sameSeq(end):
	case isDashSep(p.toks[end+1].pre) && (sure || p.hasExt) && (p.lead < 0 || sure):
		take(!sure)
	case !p.dotted && strings.HasPrefix(p.toks[end+1].pre, ".") && sure:
		take(false)
	case sure && p.hasExt && p.lead < 0 && isSoftSep(p.toks[end+1].pre):
		take(true)
	}
}

// ruleWeakKeywords applies keywords that double as ordinary words, now that
// the episode and the first technical token are known. Words right after the
// episode number are an episode title unless every one of them is a keyword.
func (p *parser) ruleWeakKeywords() {
	anchor := len(p.base) + 1
	for _, t := range p.toks {
		if t.group < 0 && t.used && t.start < anchor {
			anchor = t.start
		}
		if t.group >= 0 && t.group != p.lead && t.used && p.groups[t.group].start < anchor {
			anchor = p.groups[t.group].start
		}
	}
	// "Extras", "Batch": a folder or file named by nothing but a release flag.
	if only := p.firstFree(); only >= 0 && p.toks[only].def != nil && p.toks[only].def.class == ClassFlag {
		sole := true
		for i := range p.toks {
			if i != only && p.free(i) {
				sole = false
			}
		}
		if sole {
			p.applyDef(only, p.toks[only].def, "keyword_alone")
		}
	}
	for a := 0; a < len(p.toks); a++ {
		if !p.free(a) {
			continue
		}
		b := a
		for p.sameSeq(b) && p.free(b+1) {
			b++
		}
		if p.toks[a].start > anchor {
			afterEp := p.primary >= 0 && a == p.epTail+1
			all := true
			for i := a; i <= b; i++ {
				if p.toks[i].def == nil {
					all = false
				}
			}
			switch {
			case afterEp && !all:
				// "- 12 END Title": only the END glued to the number counts.
				if d := p.toks[a].def; d != nil && (d.val == "END" || d.val == "FINAL") && !isDashSep(p.toks[a].pre) {
					p.applyDef(a, d, "flag_after_episode")
				}
				// "E060.CUSTOM.MULTi.1080p": keywords that close the episode
				// title, right before the technical tail.
				for i := b; i > a && p.sameSeq(i) && p.toks[i+1].used; i-- {
					d := p.toks[i].def
					if d == nil || d.lvl != lvlWeak || d.class == ClassEpisodeKind {
						break
					}
					p.applyDef(i, d, "keyword_weak")
				}
			default:
				for i := a; i <= b; i++ {
					if d := p.toks[i].def; d != nil && !p.toks[i].used {
						p.applyDef(i, d, "keyword_weak")
					}
				}
			}
		}
		a = b
	}
}

// ruleTrailingGroup reads the scene-style group at the end: "x264-JySzE",
// "[x264]-JySzE", "H.264 -NanDesuKa (FUNi)".
func (p *parser) ruleTrailingGroup() {
	lastFree := -1
	for i, t := range p.toks {
		if t.group < 0 {
			lastFree = i
		}
	}
	for s := lastFree; s > 0; s-- {
		t := &p.toks[s]
		if !p.free(s) || !strings.HasSuffix(t.pre, "-") || isDashSep(t.pre) || parseNum(t.norm).ok {
			continue
		}
		prev := &p.toks[s-1]
		prevTech := prev.group < 0 && !t.afterClose
		switch {
		case prev.used:
			prevTech = prevTech && (isTechClass(prev.class) || prev.class == ClassEpisode || prev.class == ClassEpisodeRange)
		default: // a weak keyword that ruleWeakKeywords has yet to apply
			prevTech = prevTech && prev.def != nil && prev.def.class != ClassEpisodeKind
		}
		if !prevTech && !t.afterClose {
			continue
		}
		e := s
		for p.sameSeq(e) && p.free(e+1) && p.toks[e+1].pre == "-" {
			e++
		}
		if e == s && t.def != nil {
			continue // "x264-DUAL" is a tag, "-Buzz-Subs" is a name
		}
		codec := prev.class == ClassVideoCodec || prev.class == ClassAudioCodec || prev.class == ClassAudioChannels
		if e != lastFree && !(prevTech && codec) {
			continue
		}
		name := p.base[t.start:p.toks[e].end]
		if p.res.ReleaseGroup == "" {
			p.res.ReleaseGroup = name
		} else if p.res.ReleaseGroup != name {
			// "[Uploader] Title ... x264-GROUP": the leading bracket wins.
			p.amb("release_group", p.res.ReleaseGroup, name)
		}
		p.claimSpan(s, e, ClassReleaseGroup, "group_trailing")
		return
	}
}

// claimSpan claims tokens a..b for class and records them as one token.
func (p *parser) claimSpan(a, b int, class Class, rule string) {
	for i := a; i <= b; i++ {
		p.toks[i].used, p.toks[i].class, p.toks[i].def = true, class, nil
	}
	p.emit(class, rule, p.toks[a].start, p.toks[b].end)
}

// ruleTitle assembles the title, alternate titles, native title and episode
// title from the words no other rule claimed.
func (p *parser) ruleTitle() {
	r := p.res
	plain := func(i int) bool { return i < len(p.toks) && !p.toks[i].used }

	// The title is the first run of unclaimed free words before the episode.
	a := p.firstFree()
	if a >= 0 && (p.primary < 0 || a < p.primary) {
		b := a
		for b+1 < len(p.toks) {
			if p.sameSeq(b) && p.free(b+1) {
				b++
				continue
			}
			// "Evangelion 1.0 You Are [Not] Alone": a bracketed word inside the title.
			n := &p.toks[b+1]
			if n.group < 0 || n.group == p.lead || p.groups[n.group].open != '[' {
				break
			}
			g := p.groups[n.group]
			after := g.first + g.n
			ok := after < len(p.toks) && p.free(after) && p.toks[after].afterClose && isSoftSep(p.toks[after].pre) && p.toks[after].def == nil
			for i := g.first; ok && i < g.first+g.n; i++ {
				if p.toks[i].used || p.toks[i].def != nil || parseNum(p.toks[i].norm).ok {
					ok = false
				}
			}
			if !ok {
				break
			}
			b = after
		}
		// Keywords at the end of the title are technical: "Title Complete".
		for b > a && p.toks[b].def != nil && p.toks[b].def.lvl == lvlWeak && p.toks[b].def.class != ClassEpisodeKind {
			p.applyDef(b, p.toks[b].def, "keyword_title_end")
			b--
		}
		// Split "Title A / Title B" and "Title A | Title B".
		type part struct{ a, b int }
		parts := []part{{a, a}}
		for i := a + 1; i <= b; i++ {
			pre := p.toks[i].pre
			if sep := strings.TrimSpace(pre); (sep == "/" || sep == "|") && len(pre) >= 3 && p.toks[i].group < 0 && p.toks[i-1].group < 0 {
				parts = append(parts, part{i, i})
			} else {
				parts[len(parts)-1].b = i
			}
		}
		// Split a part that holds a CJK title next to a Latin one.
		var split []part
		for _, pt := range parts {
			k := pt.a
			for k <= pt.b && hasCJK(p.toks[k].text) {
				k++
			}
			m := pt.b
			for m >= pt.a && hasCJK(p.toks[m].text) {
				m--
			}
			rest := func(x, y int) bool { // tokens x..y hold no CJK
				for i := x; i <= y; i++ {
					if hasCJK(p.toks[i].text) {
						return false
					}
				}
				return true
			}
			switch {
			case k > pt.a && k <= pt.b && rest(k, pt.b):
				split = append(split, part{pt.a, k - 1}, part{k, pt.b})
			case m < pt.b && m >= pt.a && rest(pt.a, m):
				split = append(split, part{pt.a, m}, part{m + 1, pt.b})
			default:
				split = append(split, pt)
			}
		}
		for _, pt := range split {
			text := p.spanText(pt.a, pt.b)
			native := hasCJK(text) && !hasLatin(text)
			switch {
			case native && r.NativeTitle == "":
				r.NativeTitle = text
				p.claimSpan(pt.a, pt.b, ClassTitleNative, "title_native")
			case !native && r.Title == "":
				r.Title = text
				p.romanHint(pt.a, pt.b)
				p.claimSpan(pt.a, pt.b, ClassTitle, "title")
			default:
				r.AltTitles = append(r.AltTitles, text)
				p.claimSpan(pt.a, pt.b, ClassTitleAlt, "title_alt")
			}
		}
	}

	// Words right after the episode number are the episode title.
	if p.primary >= 0 && p.toks[p.primary].group < 0 {
		if a := p.epTail + 1; a < len(p.toks) && p.free(a) {
			b := a
			for p.sameSeq(b) && p.free(b+1) {
				b++
			}
			r.EpisodeTitle = p.spanText(a, b)
			p.claimSpan(a, b, ClassEpisodeTitle, "episode_title")
		}
	}

	// Parenthesised words are an alternate title: "Title (Other Name) - 03".
	for gi, g := range p.groups {
		if g.used || gi == p.lead || (g.open != '(' && g.open != '「' && g.open != '『') {
			continue
		}
		for a := g.first; a >= 0 && a < g.first+g.n; a++ {
			if !plain(a) || p.toks[a].def != nil {
				continue
			}
			b := a
			for b+1 < g.first+g.n && plain(b+1) && p.toks[b+1].def == nil && !strings.Contains(p.toks[b+1].pre, ",") {
				b++
			}
			text := p.spanText(a, b)
			whole := a == g.first && b == g.first+g.n-1
			if (b > a || (whole && g.open != '(')) && !parseNum(p.toks[a].norm).ok {
				switch {
				case hasCJK(text) && !hasLatin(text) && r.NativeTitle == "":
					r.NativeTitle = text
					p.claimSpan(a, b, ClassTitleNative, "title_native_bracket")
				case NormalizeTitle(text) == NormalizeTitle(r.Title):
					p.claimSpan(a, b, ClassTitleAlt, "title_alt_bracket")
				default:
					r.AltTitles = append(r.AltTitles, text)
					p.claimSpan(a, b, ClassTitleAlt, "title_alt_bracket")
				}
			}
			a = b
		}
	}

	// "[Group][Title][01][1080p]": the title is itself in brackets.
	if r.Title == "" && r.NativeTitle == "" {
		for gi, g := range p.groups {
			if g.used || gi == p.lead || g.n == 0 || (g.open != '[' && g.open != '【') {
				continue
			}
			a := g.first
			if !plain(a) || p.toks[a].def != nil || parseNum(p.toks[a].norm).ok {
				continue
			}
			b := a
			for b+1 < g.first+g.n && plain(b+1) {
				b++
			}
			text := p.spanText(a, b)
			if hasCJK(text) && !hasLatin(text) {
				r.NativeTitle = text
				p.claimSpan(a, b, ClassTitleNative, "title_bracket")
			} else {
				r.Title = text
				p.claimSpan(a, b, ClassTitle, "title_bracket")
			}
			break
		}
	}
	// "[Keroro].148.[Xvid.mp3]": no title anywhere, so the leading bracket
	// was the title rather than a release group.
	if r.Title == "" && r.NativeTitle == "" && p.lead >= 0 && (len(r.Episodes) > 0 || r.KindIndex > 0) {
		r.Title, r.ReleaseGroup = r.ReleaseGroup, ""
		for i := range r.Tokens {
			if r.Tokens[i].Rule == "group_leading" {
				r.Tokens[i].Class, r.Tokens[i].Rule = ClassTitle, "title_leading_bracket"
			}
		}
		p.amb("title/release_group", "title "+strconv.Quote(r.Title), "release group "+strconv.Quote(r.Title))
		p.lead = -1
	}
	if r.Title == "" {
		r.Title = r.NativeTitle
	}
}

// romanHint records a Roman numeral that ends a title or sits before a
// spaced dash. It is a hint only and stays in the title.
func (p *parser) romanHint(a, b int) {
	for i := a + 1; i <= b; i++ {
		if i != b && !isDashSep(p.toks[i+1].pre) {
			continue
		}
		if n, ok := romanNumerals[p.toks[i].norm]; ok && p.res.SeasonHint == 0 {
			p.res.SeasonHint = n
			p.emit(ClassSeason, "season_roman_hint", p.toks[i].start, p.toks[i].end)
		}
	}
}

// ruleUnknown keeps everything left over, with spans, for debugging.
func (p *parser) ruleUnknown() {
	for a := 0; a < len(p.toks); a++ {
		if p.toks[a].used {
			continue
		}
		b := a
		for p.sameSeq(b) && !p.toks[b+1].used {
			b++
		}
		p.res.Unknown = append(p.res.Unknown, p.base[p.toks[a].start:p.toks[b].end])
		p.claimSpan(a, b, ClassUnknown, "unknown")
		a = b
	}
}
