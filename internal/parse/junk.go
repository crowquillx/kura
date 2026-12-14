package parse

import (
	"regexp"
	"strings"
)

// Site junk: text a tracker or a scraper site wraps around a release name.
// It says nothing about the release, and when it is left in it becomes part
// of the title ("www.UIndex.org - Cowboy Bebop") or the release group
// ("rartv"). Only the fixed shapes below are removed; anything else at the
// start or the end of a name, a real group tag in particular, is kept.
//
// Leading banners:
//
//	www.<host> - Title          a www host name followed by a dash
//	[www.host.tld]Title         a bracket that holds nothing but a host name
//	[host.tld]Title             the same without "www", for a known ending
//	【… www.host.tld …】Title    a lenticular block that contains a host name
//
// A lenticular block without a host name is kept: fansub groups write their
// name that way, and so do some titles.
//
// Trailing tags, before the file extension:
//
//	…-GROUP[rartv]              a bracket that holds a known tracker tag
//	… [host.tld]                a bracket that holds nothing but a host name
//	… www.host.tld              a bare www host name
const (
	hostLabel = `[a-z0-9][a-z0-9-]*`
	// siteTLDs are the endings a host name without "www." must have. Endings
	// that are also language codes or common words in release names (it, es,
	// de, fr, in, is) are left out.
	siteTLDs  = `com|org|net|to|me|cc|tv|io|mx|ws|se|re|eu|info|xyz|lt|ag|nz|st|li|pw|ch|ru|pl|moe|top`
	wwwHost   = `www\.` + hostLabel + `(?:\.` + hostLabel + `)*\.[a-z]{2,}`
	plainHost = hostLabel + `(?:\.` + hostLabel + `)*\.(?:` + siteTLDs + `)`
	anyHost   = `(?:` + wwwHost + `|` + plainHost + `)`
	// trackerTags are the tags public trackers append to a release name.
	trackerTags = `rartv|rarbg|eztv|eztv re|eztvx|ettv|tgx|torrentgalaxy|yts|1337x|glodls|limetorrents`
)

var (
	leadWWW       = regexp.MustCompile(`(?i)^\s*` + wwwHost + `[\s._]*-[\s._]*`)
	leadBracket   = regexp.MustCompile(`(?i)^\s*\[\s*` + anyHost + `\s*\][\s._-]*`)
	leadLenticule = regexp.MustCompile(`^\s*【([^【】]*)】[\s._-]*`)
	hostInside    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9.-])` + anyHost + `(?:$|[^a-z0-9.-])`)
	trailBracket  = regexp.MustCompile(`(?i)[\s._-]*\[\s*(?:` + trackerTags + `|` + anyHost + `)\s*\]\s*$`)
	trailWWW      = regexp.MustCompile(`(?i)[\s._-]+` + wwwHost + `\s*$`)
)

// junkSpans returns how many bytes at the start of s are a site banner and
// the offset at which trailing tracker tags begin. With nothing to remove it
// returns 0 and len(s). It never removes the whole name.
func junkSpans(s string) (lead, trail int) {
	trail = len(s)
	for range 3 {
		rest := s[lead:trail]
		n := 0
		if m := leadWWW.FindStringIndex(rest); m != nil {
			n = m[1]
		} else if m := leadBracket.FindStringIndex(rest); m != nil {
			n = m[1]
		} else if m := leadLenticule.FindStringSubmatchIndex(rest); m != nil && hostInside.MatchString(rest[m[2]:m[3]]) {
			n = m[1]
		}
		if n == 0 || strings.TrimSpace(rest[n:]) == "" {
			break
		}
		lead += n
	}
	for range 3 {
		rest := s[lead:trail]
		m := trailBracket.FindStringIndex(rest)
		if m == nil {
			m = trailWWW.FindStringIndex(rest)
		}
		if m == nil || strings.TrimSpace(rest[:m[0]]) == "" {
			break
		}
		trail = lead + m[0]
	}
	return lead, trail
}

// StripSiteJunk returns a release name without leading site banners and
// trailing tracker tags; a file extension after a trailing tag is kept.
// Parse does the same internally, so this is for showing a name to a person.
func StripSiteJunk(name string) string {
	base, ext := name, ""
	if i := strings.LastIndexByte(name, '.'); i > 0 && i < len(name)-1 && containers[strings.ToLower(name[i+1:])] {
		base, ext = name[:i], name[i:]
	}
	lead, trail := junkSpans(base)
	if lead == 0 && trail == len(base) {
		return name
	}
	return strings.TrimSpace(base[lead:trail]) + ext
}

// ruleSiteJunk blanks site banners and tracker tags in the text the
// tokenizer reads, and records each as an info token. Blanking keeps every
// byte offset, so the tokens of the rest of the name still index Raw.
func (p *parser) ruleSiteJunk() {
	lead, trail := junkSpans(p.base)
	if lead == 0 && trail == len(p.base) {
		return
	}
	b := []byte(p.base)
	// A dotted name stays dotted: the tokenizer decides that by counting.
	pad := byte(' ')
	if !strings.ContainsAny(p.base[lead:trail], " \t") {
		pad = '.'
	}
	blank := func(from, to int, rule string) {
		s, e := from, to
		for s < e && isJunkPad(b[s]) {
			s++
		}
		for e > s && isJunkPad(b[e-1]) {
			e--
		}
		if s < e {
			p.emit(ClassInfo, rule, s, e)
		}
		for i := from; i < to; i++ {
			b[i] = pad
		}
	}
	if lead > 0 {
		blank(0, lead, "site_banner")
	}
	if trail < len(b) {
		blank(trail, len(b), "tracker_tag")
	}
	p.base = string(b)
}

func isJunkPad(c byte) bool { return c == ' ' || c == '\t' || c == '.' || c == '_' || c == '-' }
