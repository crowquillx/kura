package quality

import (
	"cmp"
	"fmt"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
)

// Costs of the batch optimiser. A release costs releaseCost to take (one
// provider add, one import, one media-server scan). Each episode it covers
// that the library already has as good or better costs needlessCost more: it
// would be replaced or duplicated for nothing.
const (
	releaseCost  = 10
	needlessCost = 4
	batchSwing   = 1 // batch preference: prefer takes this off a batch, avoid adds 5 times it
)

// Scored is a candidate with its decision and its verdict.
type Scored struct {
	Candidate Candidate `json:"-"`
	Decision  Decision  `json:"decision"`
	Verdict   Verdict   `json:"verdict"`
}

// Choice is one release the optimiser picked.
type Choice struct {
	// Index is the position of the release in the candidates passed in.
	Index int    `json:"index"`
	Key   string `json:"key"`
	// Covers are the wanted episodes assigned to this release.
	Covers   []domain.EpisodeRef `json:"covers"`
	Needless []domain.EpisodeRef `json:"needless"`
	Action   string              `json:"action"`
	Cost     int                 `json:"cost"`
	// Alternatives are the indexes of other accepted releases that could
	// take over every episode in Covers, best first. The engine falls back
	// to them when this release cannot be acquired.
	Alternatives []int  `json:"alternatives"`
	Reason       string `json:"reason"`
}

// Plan is the optimiser's answer.
type Plan struct {
	Scored []Scored `json:"-"`
	Chosen []Choice `json:"chosen"`
	// Uncovered are wanted episodes no accepted release covers.
	Uncovered   []domain.EpisodeRef `json:"uncovered"`
	Explanation []string            `json:"explanation"`
}

func refLess(a, b domain.EpisodeRef) bool {
	if a.AID != b.AID {
		return a.AID < b.AID
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return a.Number < b.Number
}

func sortRefs(l []domain.EpisodeRef) []domain.EpisodeRef {
	sort.Slice(l, func(i, j int) bool { return refLess(l[i], l[j]) })
	return l
}

func labels(l []domain.EpisodeRef) string {
	if len(l) == 0 {
		return "none"
	}
	var parts []string
	for i := 0; i < len(l); {
		j := i
		for j+1 < len(l) && l[j+1].AID == l[i].AID && l[j+1].Kind == l[i].Kind && l[j+1].Number == l[j].Number+1 {
			j++
		}
		s := l[i].Label()
		if j > i {
			s += "-" + l[j].Label()
		}
		parts = append(parts, s)
		i = j + 1
	}
	return strings.Join(parts, ",")
}

// wholeInstead looks for one release to take in place of a plan of several.
// It returns the release and the lowest score among the releases chosen so
// far. A release qualifies when it is accepted, is useful for every episode
// the chosen ones cover, has no needless episode, and is not a whole band
// below the lowest chosen score: the two are compared on the source band
// and the curated band above it, with resolution, group and preferences
// left out. A patchwork is only as good as its weakest part, and it wins
// only when even that part is a source rung better. The highest score
// qualifies first, then the lower cost, the
// smaller size and the key. A profile that avoids batches keeps its
// patchwork.
func wholeInstead(p Profile, cands []Candidate, scored []Scored, useful []map[domain.EpisodeRef]bool, chosen map[int][]domain.EpisodeRef, cost func(int) int) (best, floor int, ok bool) {
	if len(chosen) < 2 || p.Batch == BatchAvoid {
		return 0, 0, false
	}
	first, weakest := true, 0
	for i := range chosen {
		if s := scored[i].Decision.Score; first || s < floor {
			floor, weakest, first = s, i, false
		}
	}
	best = -1
	for i := range cands {
		if !scored[i].Decision.Accepted || len(scored[i].Verdict.Needless) > 0 {
			continue
		}
		si := scored[i].Decision.Score
		if wholeBelow(p, scored[i].Decision, scored[weakest].Decision) {
			continue
		}
		covers := true
		for _, refs := range chosen {
			for _, r := range refs {
				covers = covers && useful[i][r]
			}
		}
		if !covers {
			continue
		}
		if best >= 0 && cmp.Or(
			cmp.Compare(scored[best].Decision.Score, si),
			cmp.Compare(cost(i), cost(best)),
			cmp.Compare(cands[i].Size, cands[best].Size),
			cmp.Compare(cands[i].Key, cands[best].Key),
		) > 0 {
			continue
		}
		best = i
	}
	return best, floor, best >= 0
}

// wholeBelow reports whether a complete release is a whole band below the
// weakest release of a patchwork, so that the patchwork is kept.
//
// Under Kura's own model a band is a source rung, or a SeaDex mark. Under
// an arr-scored profile it is a lower quality item of the Sonarr profile,
// or, inside one item, a format score that is 1000 points or more lower:
// more than the whole spread of the group tiers of one source (the TRaSH
// anime tiers are 100 apart), less than a SeaDex format. The SeaDex pick of
// mode upgrade_target is above both.
func wholeBelow(p Profile, whole, weakest Decision) bool {
	if p.Arr == nil || whole.Arr == nil || weakest.Arr == nil {
		return rung(whole.Score) < rung(weakest.Score)
	}
	if w, l := whole.Score/pointsArrTarget, weakest.Score/pointsArrTarget; w != l {
		return w < l
	}
	if whole.Arr.QualityRank != weakest.Arr.QualityRank {
		return whole.Arr.QualityRank < weakest.Arr.QualityRank
	}
	return whole.Arr.FormatScore <= weakest.Arr.FormatScore-arrWholePoints
}

// rung is a score cut down to the source band and what is above it.
func rung(score int) int {
	if score < 0 {
		return -1
	}
	return score / stepSource
}

// Optimise chooses which releases to take.
//
// A release is a coverage set. For each candidate, Compare splits its
// coverage into useful episodes (wanted and missing, or a real upgrade) and
// needless ones (already owned as good or better). The optimiser then covers
// every wanted episode some accepted release is useful for, at the lowest
// total cost: releaseCost per release plus needlessCost per needless
// episode.
//
// Quality comes first within reason. For each episode the best score among
// the releases that cover it without any needless episode sets the bar (the
// best of all, when every release that covers it has some). A release may
// cover the episode only when its score is within ComparableMargin of that
// bar. Among comparable releases the cost decides, so one batch beats many
// singles, and a batch that would replace a complete collection to add one
// episode loses to the single.
//
// The cover is built greedily, cheapest cost per newly covered episode
// first. Ties go to the higher score, then to a group already chosen or
// already in the library, then to the wider coverage, the smaller size and
// the candidate key. A pass drops a chosen release whose episodes the
// other chosen ones cover. Greedy set cover is not always the optimum; it
// is deterministic and every step is explained.
//
// A last pass prefers one release to a patchwork: see wholeInstead.
func Optimise(p Profile, cands []Candidate, wanted []domain.EpisodeRef, have map[domain.EpisodeRef]Existing) Plan {
	p.Normalize()
	margin := p.Margin()
	want := map[domain.EpisodeRef]bool{}
	for _, w := range wanted {
		want[w] = true
	}
	plan := Plan{Scored: make([]Scored, len(cands)), Chosen: []Choice{}, Uncovered: []domain.EpisodeRef{}, Explanation: []string{}}
	useful := make([]map[domain.EpisodeRef]bool, len(cands))
	for i, c := range cands {
		d := Evaluate(p, c)
		v := Compare(p, c, d, want, have)
		plan.Scored[i] = Scored{Candidate: c, Decision: d, Verdict: v}
		useful[i] = map[domain.EpisodeRef]bool{}
		if d.Accepted {
			for _, r := range v.Grab {
				useful[i][r] = true
			}
			for _, r := range v.Upgrade {
				useful[i][r] = true
			}
		}
	}
	score := func(i int) int { return plan.Scored[i].Decision.Score }
	needless := func(i int) int { return len(plan.Scored[i].Verdict.Needless) }

	// The bar per episode.
	type bar struct {
		clean, any       int
		hasClean, hasAny bool
	}
	bars := map[domain.EpisodeRef]*bar{}
	for i := range cands {
		for r := range useful[i] {
			b := bars[r]
			if b == nil {
				b = &bar{}
				bars[r] = b
			}
			if !b.hasAny || score(i) > b.any {
				b.any, b.hasAny = score(i), true
			}
			if needless(i) == 0 && (!b.hasClean || score(i) > b.clean) {
				b.clean, b.hasClean = score(i), true
			}
		}
	}
	eligible := make([]map[domain.EpisodeRef]bool, len(cands))
	for i := range cands {
		eligible[i] = map[domain.EpisodeRef]bool{}
		for r := range useful[i] {
			b := bars[r]
			top := b.any
			if b.hasClean {
				top = b.clean
			}
			if score(i) >= top-margin {
				eligible[i][r] = true
			}
		}
	}
	cost := func(i int) int {
		c := releaseCost + needlessCost*needless(i)
		if len(cands[i].Coverage) > 1 {
			switch p.Batch {
			case BatchPrefer:
				c -= batchSwing
			case BatchAvoid:
				c += 5 * batchSwing
			}
		}
		return c
	}

	uncovered := map[domain.EpisodeRef]bool{}
	for r := range bars {
		uncovered[r] = true
	}
	for _, w := range wanted {
		if bars[w] == nil {
			plan.Uncovered = append(plan.Uncovered, w)
		}
	}
	sortRefs(plan.Uncovered)

	groups := map[string]bool{}
	for _, ex := range have {
		if ex.Group != "" {
			groups[normGroup(ex.Group)] = true
		}
	}
	chosen := map[int][]domain.EpisodeRef{}
	var order []int
	for len(uncovered) > 0 {
		best, bestGain := -1, 0
		for i := range cands {
			if _, done := chosen[i]; done {
				continue
			}
			gain := 0
			for r := range eligible[i] {
				if uncovered[r] {
					gain++
				}
			}
			if gain == 0 {
				continue
			}
			if best < 0 {
				best, bestGain = i, gain
				continue
			}
			// cost/gain, compared without division.
			l, r := cost(i)*bestGain, cost(best)*gain
			gi, gb := groups[normGroup(cands[i].Attrs.Group.Value)], groups[normGroup(cands[best].Attrs.Group.Value)]
			better := false
			switch {
			case l != r:
				better = l < r
			case score(i) != score(best):
				better = score(i) > score(best)
			case gi != gb:
				better = gi
			case gain != bestGain:
				better = gain > bestGain
			case cands[i].Size != cands[best].Size:
				better = cands[i].Size < cands[best].Size
			default:
				better = cands[i].Key < cands[best].Key
			}
			if better {
				best, bestGain = i, gain
			}
		}
		if best < 0 {
			break
		}
		var covers []domain.EpisodeRef
		for r := range eligible[best] {
			if uncovered[r] {
				covers = append(covers, r)
				delete(uncovered, r)
			}
		}
		chosen[best] = sortRefs(covers)
		order = append(order, best)
		if g := normGroup(cands[best].Attrs.Group.Value); g != "" {
			groups[g] = true
		}
	}

	// Drop a release whose episodes the other chosen ones cover.
	for k := len(order) - 1; k >= 0; k-- {
		i := order[k]
		redundant := true
		var takers []int
		for _, r := range chosen[i] {
			taker := -1
			for _, j := range order {
				if j != i && eligible[j][r] {
					if _, still := chosen[j]; still {
						taker = j
						break
					}
				}
			}
			if taker < 0 {
				redundant = false
				break
			}
			takers = append(takers, taker)
		}
		if redundant && len(order) > 1 {
			for n, r := range chosen[i] {
				chosen[takers[n]] = sortRefs(append(chosen[takers[n]], r))
			}
			delete(chosen, i)
			plan.Explanation = append(plan.Explanation, fmt.Sprintf("dropped %q: the other chosen releases cover its episodes", cands[i].Title))
		}
	}

	// One release instead of a patchwork. The bar is set per episode, so a
	// few releases that are a little better for a few episodes each can
	// keep a complete release out of all of them. When an accepted release
	// covers every episode the plan covers, replaces nothing needlessly,
	// and the weakest release of the patchwork is not a source rung above
	// it, that release is taken alone.
	if whole, floor, ok := wholeInstead(p, cands, plan.Scored, useful, chosen, cost); ok {
		var all []domain.EpisodeRef
		parts := 0
		for _, covers := range chosen {
			all = append(all, covers...)
			parts++
		}
		chosen = map[int][]domain.EpisodeRef{whole: sortRefs(all)}
		order = []int{whole}
		band := "a source rung"
		if p.Arr != nil {
			band = "a quality item or 1000 format points"
		}
		plan.Explanation = append(plan.Explanation, fmt.Sprintf("took %q whole instead of %d releases: it covers every episode they cover, and the weakest of them (score %d) is not %s above its score %d",
			cands[whole].Title, parts, floor, band, score(whole)))
	}

	for _, i := range order {
		covers, ok := chosen[i]
		if !ok {
			continue
		}
		v := plan.Scored[i].Verdict
		ch := Choice{Index: i, Key: cands[i].Key, Covers: covers, Needless: sortRefs(append([]domain.EpisodeRef{}, v.Needless...)),
			Action: v.Action, Cost: cost(i), Alternatives: []int{}}
		for j := range cands {
			if _, picked := chosen[j]; picked || j == i || !plan.Scored[j].Decision.Accepted {
				continue
			}
			all := true
			for _, r := range covers {
				all = all && useful[j][r]
			}
			if all {
				ch.Alternatives = append(ch.Alternatives, j)
			}
		}
		sort.SliceStable(ch.Alternatives, func(a, b int) bool {
			x, y := ch.Alternatives[a], ch.Alternatives[b]
			if score(x) != score(y) {
				return score(x) > score(y)
			}
			if cost(x) != cost(y) {
				return cost(x) < cost(y)
			}
			return cands[x].Key < cands[y].Key
		})
		ch.Reason = fmt.Sprintf("%s episode(s) %s at score %d, cost %d", v.Action, labels(covers), score(i), ch.Cost)
		if n := len(ch.Needless); n > 0 {
			ch.Reason += fmt.Sprintf(" (%d covered episode(s) are already as good in the library)", n)
		}
		plan.Chosen = append(plan.Chosen, ch)
		plan.Explanation = append(plan.Explanation, fmt.Sprintf("chose %q: %s", cands[i].Title, ch.Reason))
	}

	// Say why the notable losers lost.
	said := 0
	for i := range cands {
		if _, picked := chosen[i]; picked || len(useful[i]) == 0 || said >= 20 {
			continue
		}
		said++
		why := fmt.Sprintf("cost %d for %d useful episode(s)", cost(i), len(useful[i]))
		if n := needless(i); n > 0 {
			why += fmt.Sprintf("; it would needlessly replace or duplicate %d episode(s) the library already has as good or better", n)
		}
		if len(eligible[i]) < len(useful[i]) {
			why += fmt.Sprintf("; its score %d is more than %d below the best release for %d of them", score(i), margin, len(useful[i])-len(eligible[i]))
		}
		plan.Explanation = append(plan.Explanation, fmt.Sprintf("did not choose %q: %s", cands[i].Title, why))
	}
	if len(plan.Uncovered) > 0 {
		plan.Explanation = append(plan.Explanation, fmt.Sprintf("no accepted release covers episode(s) %s", labels(plan.Uncovered)))
	}
	return plan
}
