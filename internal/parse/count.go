package parse

import (
	"regexp"
	"strconv"
)

// hanCount matches "全10集", "全26話" and "26话全": every episode, with the
// number of them.
var hanCount = regexp.MustCompile(`^(?:全(\d{1,4})[集话話]|(\d{1,4})[集话話]全)$`)

// ruleEpisodeCount reads a statement of how many episodes a release holds:
// "全10集" and "10 Episodes". It reports the number and decides nothing: a
// resolver that knows how long the anime is compares the two. "Episodes
// 1-26" is a range and is left to the episode rules, and so is the number
// of a season word ("Season 2 Episodes").
func (p *parser) ruleEpisodeCount() {
	for i := range p.toks {
		t := &p.toks[i]
		if t.used {
			continue
		}
		if m := hanCount.FindStringSubmatch(t.norm); m != nil {
			n, _ := strconv.Atoi(m[1] + m[2])
			if n > 0 {
				p.res.StatedEpisodes = n
				p.mark(i, ClassInfo, "episode_count")
			}
			continue
		}
		if t.low != "episodes" && t.low != "eps" {
			continue
		}
		if i == 0 || !p.sameSeq(i-1) || p.toks[i-1].used {
			continue
		}
		n := parseNum(p.toks[i-1].norm)
		if !n.pure() || n.n < 2 || n.n > 2000 || yearLike(n) {
			continue
		}
		if p.sameSeq(i) && parseNum(p.toks[i+1].norm).ok {
			continue // "Episodes 1-26"
		}
		if i >= 2 && p.sameSeq(i-2) {
			switch p.toks[i-2].low {
			case "season", "seasons", "saison", "staffel", "temporada", "part", "cour", "vol", "volume", "s":
				continue
			}
		}
		p.res.StatedEpisodes = n.n
		p.mark(i-1, ClassInfo, "episode_count")
		p.mark(i, ClassInfo, "episode_count")
	}
}
