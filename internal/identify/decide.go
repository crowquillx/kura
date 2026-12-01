package identify

import (
	"fmt"
	"math"
	"path"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
)

func (e *Evidence) has(key string) (Reading, bool) {
	for _, r := range e.Readings {
		if refsKey(r.Refs) == key {
			return r, true
		}
	}
	return Reading{}, false
}

func (e *Evidence) label() string {
	name := e.Provenance
	if i := strings.IndexByte(name, ':'); i >= 0 {
		name = name[:i] + " " + path.Base(name[i+1:])
	}
	return fmt.Sprintf("%s %s [%s]", e.Kind, e.written, name)
}

// decide applies the decision rule documented in README.md.
func (d *identifier) decide() Result {
	var resolved, unresolved []*Evidence
	for i := range d.ev {
		e := &d.ev[i]
		if !e.positional {
			continue
		}
		if len(e.Readings) > 0 {
			resolved = append(resolved, e)
		} else {
			unresolved = append(unresolved, e)
		}
	}

	// Every episode set any evidence could mean, with who supports it.
	refsOf := map[string][]domain.EpisodeRef{}
	support := map[string][]string{}
	for _, e := range resolved {
		for _, r := range e.Readings {
			k := refsKey(r.Refs)
			refsOf[k] = r.Refs
			support[k] = append(support[k], e.label())
		}
	}
	keys := make([]string, 0, len(refsOf))
	for k := range refsOf {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return refLess(refsOf[keys[i]], refsOf[keys[j]]) })
	var cands []Candidate
	for _, k := range keys {
		cands = append(cands, Candidate{Refs: refsOf[k], SupportedBy: support[k]})
	}

	review := func(reason, summary string) Result {
		for i := range d.ev {
			if d.ev[i].Verdict == "" {
				d.ev[i].Verdict = VerdictNeutral
			}
		}
		return Result{Status: StatusReview, Tier: domain.TierWeak, Reason: reason, Summary: summary, Candidates: cands, Evidence: d.ev}
	}
	listCands := func() string {
		var parts []string
		for _, c := range cands {
			parts = append(parts, fmt.Sprintf("%s per %s", RefsLabel(c.Refs), strings.Join(c.SupportedBy, ", ")))
		}
		return strings.Join(parts, "; ")
	}

	// An AniDB file record for the exact size and hash outranks every name.
	if x := d.in.External; x != nil && len(x.Refs) > 0 {
		refs := normRefs(append([]domain.EpisodeRef(nil), x.Refs...))
		key := refsKey(refs)
		d.ev = append(d.ev, Evidence{Kind: KindExternalFile, Provenance: x.Provider, Verdict: VerdictSupports, Weight: 1,
			Detail:   map[string]any{"fid": x.FID, "ed2k": x.ED2K, "size": x.Size, "note": "hash supplied by an external index; Kura did not read the file"},
			Readings: []Reading{{Via: "anidb_file_record", Refs: refs}}})
		d.verdicts(key, refs)
		return Result{Status: StatusAuto, Tier: domain.TierVerified, Confidence: ConfVerified, Refs: refs, Candidates: cands, Evidence: d.ev,
			Summary: fmt.Sprintf("%s: AniDB file record %d matches the exact size and the ED2K hash from %s", RefsLabel(refs), x.FID, x.Provider)}
	}

	if len(resolved) == 0 {
		switch {
		case len(unresolved) > 0 && len(d.cand) > 0:
			var w []string
			for _, e := range unresolved {
				w = append(w, e.label())
			}
			return review(ReasonUnmapped, "numbers were found but none resolves to a real AniDB episode: "+strings.Join(w, ", "))
		case len(d.cand) == 0:
			return review(ReasonNoAnime, "no ID tag, match rule or title match names an anime")
		default:
			return review(ReasonNoNumber, fmt.Sprintf("candidate anime %v, but no name carries a usable episode number", d.cand))
		}
	}

	// Consensus: the episode sets every resolved positional evidence allows.
	consensus := map[string]bool{}
	for _, r := range resolved[0].Readings {
		consensus[refsKey(r.Refs)] = true
	}
	for _, e := range resolved[1:] {
		for k := range consensus {
			if _, ok := e.has(k); !ok {
				delete(consensus, k)
			}
		}
	}
	note := ""
	if len(consensus) == 0 {
		if k, refs, ok := d.unionOfLinks(resolved); ok {
			consensus[k] = true
			refsOf[k] = refs
			note = "; several links, one per episode, together match the range in the release name"
		}
	}
	if len(consensus) == 0 {
		for _, e := range resolved {
			e.Verdict = VerdictConflicts
		}
		return review(ReasonPositionalConflict, "names disagree: "+listCands())
	}
	left := make([]string, 0, len(consensus))
	for k := range consensus {
		left = append(left, k)
	}
	sort.Slice(left, func(i, j int) bool { return refLess(refsOf[left[i]], refsOf[left[j]]) })
	if len(left) > 1 && len(d.titleAIDs) > 0 {
		var byTitle []string
		for _, k := range left {
			all := true
			for _, a := range aidsOf(refsOf[k]) {
				all = all && d.titleAIDs[a]
			}
			if all {
				byTitle = append(byTitle, k)
			}
		}
		if len(byTitle) == 1 {
			left = byTitle
			note += "; the title match broke a tie between anime"
		}
	}
	if len(left) > 1 {
		aids := map[int]bool{}
		for _, k := range left {
			for _, a := range aidsOf(refsOf[k]) {
				aids[a] = true
			}
		}
		reason, what := ReasonAmbiguousEpisode, "several readings inside one anime"
		if len(aids) > 1 {
			reason, what = ReasonAmbiguousAnime, fmt.Sprintf("candidates span anime %v and nothing breaks the tie", sortedKeys(aids))
		}
		return review(reason, what+": "+listCands())
	}

	key := left[0]
	refs := refsOf[key]
	origins := map[string]bool{}
	// The dataset rating of the segment used. When several lookups reach
	// the same episodes, the best-rated one counts: a solid segment, or a
	// reading that needs no mapping at all, confirms a doubtful one.
	pen, penConf := math.Inf(1), ""
	var said []string
	for _, e := range resolved {
		origins[e.origin] = true
		said = append(said, e.Kind+" "+e.written)
		if r, ok := e.has(key); ok {
			if p := penalty(r.MappingConfidence); p < pen {
				pen, penConf = p, r.MappingConfidence
			}
		}
	}
	conf, basis := ConfSingle, "one name only"
	if len(origins) >= 2 {
		conf, basis = ConfAgreed, "library link and release name agree"
	}
	summary := fmt.Sprintf("%s: %s (%s) → %.2f", RefsLabel(refs), basis, strings.Join(said, ", "), conf)
	if pen > 0 && !math.IsInf(pen, 1) {
		conf -= pen
		summary += fmt.Sprintf(", minus %.2f because the best mapping segment used is rated %q → %.2f", pen, penConf, conf)
	}
	if len(unresolved) > 0 {
		var w []string
		for _, e := range unresolved {
			w = append(w, e.Kind+" "+e.written)
		}
		summary += "; not resolvable and not counted: " + strings.Join(w, ", ")
	}
	summary += note
	conf = math.Round(conf*100) / 100
	d.verdicts(key, refs)
	res := Result{Status: StatusAuto, Tier: domain.TierInferred, Confidence: conf, Refs: refs, Candidates: cands, Evidence: d.ev, Summary: summary}

	// A file the release name calls NCOP, SP, OVA and the like is never
	// applied to a regular episode of a TV series without a person.
	if k := d.namedRelease().EpisodeKind; k != "" {
		for _, r := range refs {
			a, _ := d.ix.Anime(r.AID)
			if r.Kind == domain.KindRegular && (a.Type == "" || a.Type == "TV") {
				res.Status, res.Tier, res.Refs, res.Reason = StatusReview, domain.TierWeak, nil, ReasonSpecialKind
				res.Summary = fmt.Sprintf("the release name marks this file as %s, but the evidence points at regular %s; ", k, RefsLabel(refs)) + summary
				return res
			}
		}
	}
	if conf < d.opt.AutoThreshold {
		res.Status, res.Refs, res.Reason = StatusReview, nil, ReasonBelowThreshold
		res.Summary = fmt.Sprintf("confidence %.2f is below the auto threshold %.2f; ", conf, d.opt.AutoThreshold) + summary
	}
	return res
}

// unionOfLinks handles one file linked once per episode: every link agrees
// with itself on one episode set, the sets differ, and the release name
// names exactly their union.
func (d *identifier) unionOfLinks(resolved []*Evidence) (string, []domain.EpisodeRef, bool) {
	perLink := map[string]map[string][]domain.EpisodeRef{}
	var order []string
	var release []*Evidence
	for _, e := range resolved {
		if e.origin != originLibrary {
			release = append(release, e)
			continue
		}
		cur, seen := perLink[e.Provenance]
		next := map[string][]domain.EpisodeRef{}
		for _, r := range e.Readings {
			k := refsKey(r.Refs)
			if _, ok := cur[k]; ok || !seen {
				next[k] = r.Refs
			}
		}
		if !seen {
			order = append(order, e.Provenance)
		}
		perLink[e.Provenance] = next
	}
	if len(order) < 2 || len(release) == 0 {
		return "", nil, false
	}
	var union []domain.EpisodeRef
	conf := ""
	for _, p := range order {
		if len(perLink[p]) != 1 {
			return "", nil, false
		}
		for k, refs := range perLink[p] {
			union = append(union, refs...)
			best := mapping.ConfConflict
			for _, e := range resolved {
				if r, ok := e.has(k); ok && e.Provenance == p {
					best = betterConf(best, r.MappingConfidence)
				}
			}
			conf = worseConf(conf, best)
		}
	}
	union = normRefs(union)
	key := refsKey(union)
	for _, e := range release {
		if _, ok := e.has(key); !ok {
			return "", nil, false
		}
	}
	// The links now support the union; give them that reading.
	for _, e := range resolved {
		if e.origin == originLibrary {
			e.Readings = append(e.Readings, Reading{Via: "union_of_links", Refs: union, MappingConfidence: conf})
		}
	}
	return key, union, true
}

// verdicts marks every piece of evidence against the chosen episode set.
func (d *identifier) verdicts(key string, refs []domain.EpisodeRef) {
	chosen := map[int]bool{}
	for _, a := range aidsOf(refs) {
		chosen[a] = true
	}
	for i := range d.ev {
		e := &d.ev[i]
		switch {
		case e.Kind == KindExternalFile || e.Kind == KindMatchRule || e.Kind == KindReleaseTags:
		case e.positional:
			e.Verdict, e.Weight = VerdictNeutral, 0
			if len(e.Readings) > 0 {
				e.Verdict = VerdictConflicts
				if _, ok := e.has(key); ok {
					e.Verdict, e.Weight = VerdictSupports, 1
				}
			}
		case e.Kind == KindIDTag || e.Kind == KindTitleMatch:
			e.Verdict = VerdictNeutral
			if aids, ok := e.Detail["anime"].([]int); ok {
				for _, a := range aids {
					if chosen[a] {
						e.Verdict = VerdictSupports
					}
				}
			}
		}
	}
}

func refLess(a, b []domain.EpisodeRef) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := a[i], b[i]
		if x.AID != y.AID {
			return x.AID < y.AID
		}
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		if x.Number != y.Number {
			return x.Number < y.Number
		}
	}
	return len(a) < len(b)
}
