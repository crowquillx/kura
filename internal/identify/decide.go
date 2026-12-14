package identify

import (
	"fmt"
	"math"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/parse"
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
		d.hintEvidence(nil)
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

	if len(resolved) == 0 {
		switch {
		case len(unresolved) > 0 && len(d.cand) > 0:
			var w []string
			for _, e := range unresolved {
				w = append(w, e.label())
			}
			return review(ReasonUnmapped, "numbers were found but none resolves to a real AniDB episode: "+strings.Join(w, ", "))
		case len(d.cand) == 0 && d.title != "":
			// The name has a title and nothing knows it: most often a show
			// newer than the datasets. A person can confirm it as a
			// provisional anime.
			return review(ReasonUnknownAnime, fmt.Sprintf("the release title %q matches no anime in the datasets, and no ID tag or match rule names one", d.title))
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
	// A wrong library link is not a doubt about the file: when the release
	// name and at least one library link agree and only library links
	// dissent, the identity stands and the dissenting links are findings.
	var findings []SourceFinding
	agreeing := 0
	if len(consensus) == 0 {
		if k, f, n, ok := d.linkConflict(resolved, refsOf); ok {
			consensus[k] = true
			findings, agreeing = f, n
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
	// A name that states a season beside a plain number ("S2 - 02") is
	// read as the number inside the anime and as that season of the
	// provider series. When the two land in different anime, the title
	// names the franchise and the season names another anime of it: the
	// name contradicts itself, and no tie-breaker may pick the reading that
	// ignores the season. One may pick the reading that follows it: a
	// catalogue that files this exact file under that anime, a search made
	// for it, or, for a credit of the title's own season, the title.
	followers := d.seasonFollowers(resolved, left)
	seasonSplit := followers != nil
	follow := func(keys []string) bool {
		for _, k := range keys {
			if seasonSplit && !followers[k] {
				return false
			}
		}
		return true
	}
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
		if len(byTitle) == 1 && follow(byTitle) {
			if why, ok := d.titleTie(byTitle[0], left, refsOf, "index"); ok {
				left = byTitle
				note += "; " + why
			}
		}
	}
	if len(left) > 1 {
		// Second tie-breaker: the release title against the dataset titles of
		// the candidate anime themselves, as a subtitle of the series.
		if named := d.candidateTitles(left, refsOf); len(named) > 0 {
			var byTitle []string
			for _, k := range left {
				all := true
				for _, a := range aidsOf(refsOf[k]) {
					all = all && named[a]
				}
				if all {
					byTitle = append(byTitle, k)
				}
			}
			if len(byTitle) == 1 && follow(byTitle) {
				if why, ok := d.titleTie(byTitle[0], left, refsOf, "candidate"); ok {
					left = byTitle
					note += "; " + why
				}
			}
		}
	}
	if len(left) > 1 {
		// Third tie-breaker: what else is known about the anime. The search
		// that found the release, and a catalogue file list that holds this
		// exact file, each name an anime. They break a tie between anime
		// only: every reading inside the named anime stays, so two readings
		// in one anime are still ambiguous_episode.
		for _, hint := range d.animeHints() {
			var in []string
			for _, k := range left {
				all := true
				for _, a := range aidsOf(refsOf[k]) {
					all = all && hint.aids[a]
				}
				if all {
					in = append(in, k)
				}
			}
			if len(in) > 0 && len(in) < len(left) && follow(in) {
				left = in
				note += "; " + hint.what + " broke a tie between anime"
			}
			if len(left) == 1 {
				break
			}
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
			if seasonSplit {
				what = fmt.Sprintf("candidates span anime %v: the name states season %d, which the provider's numbering places in another anime than the one its title names", sortedKeys(aids), d.namedRelease().Season)
			}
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
		said = append(said, e.Kind+" "+e.written)
		if r, ok := e.has(key); ok {
			origins[e.origin] = true
			if p := penalty(r.MappingConfidence); p < pen {
				pen, penConf = p, r.MappingConfidence
			}
		}
	}
	conf, basis := ConfSingle, "one name only"
	if len(origins) >= 2 {
		conf, basis = ConfAgreed, "library link and release name agree"
	}
	if origins[originGrab] {
		// Only when no name gives an episode, so it is the only origin.
		// The search context is the same account and adds nothing.
		conf, basis = ConfGrab, "no name gives an episode; the acquisition is one video file and its grab covered exactly this episode"
	}
	if conf == ConfSingle && !origins[originGrab] {
		// One name only. A second account of the anime, from outside the
		// names, raises the confidence; it never names the episode.
		for _, hint := range d.animeHints() {
			all := true
			for _, a := range aidsOf(refs) {
				all = all && hint.aids[a]
			}
			if all && hint.conf > conf {
				conf, basis = hint.conf, "one name, and "+hint.what+" names the same anime"
			}
		}
	}
	if len(findings) > 0 {
		conf = ConfLinkConflict
		basis = fmt.Sprintf("the release name and %d library link(s) agree; %d other library link(s) point at this file under another episode", agreeing, len(findings))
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
	d.hintEvidence(refs)
	d.verdicts(key, refs)
	res := Result{Status: StatusAuto, Tier: domain.TierInferred, Confidence: conf, Refs: refs, Candidates: cands, Evidence: d.ev, Summary: summary}
	if len(findings) > 0 {
		for i := range findings {
			findings[i].Is = refs
		}
		res.Reason = ReasonSourceLinkConflict
	}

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
	if why, bad := d.sizeCheck(refs); bad {
		res.Evidence = d.ev
		res.Status, res.Tier, res.Refs, res.Reason = StatusReview, domain.TierWeak, nil, ReasonImplausibleRange
		res.Summary = why + "; " + summary
		return res
	}
	res.Evidence = d.ev
	if conf < d.opt.AutoThreshold {
		res.Status, res.Refs, res.Reason = StatusReview, nil, ReasonBelowThreshold
		res.Summary = fmt.Sprintf("confidence %.2f is below the auto threshold %.2f; ", conf, d.opt.AutoThreshold) + summary
		return res
	}
	res.SourceFindings = findings
	return res
}

// sizeCheck adds size_plausibility evidence for a claim of more than
// sizeCheckAbove regular episodes whose size is known. bad is true when the
// size per claimed episode is under the floor. Size is used for nothing
// else: it never supports a claim and never chooses between candidates.
func (d *identifier) sizeCheck(refs []domain.EpisodeRef) (why string, bad bool) {
	n := int64(0)
	for _, r := range refs {
		if r.Kind == domain.KindRegular {
			n++
		}
	}
	floor := d.opt.MinBytesPerEpisode
	if n <= sizeCheckAbove || d.in.Size <= 0 || floor <= 0 {
		return "", false
	}
	per := d.in.Size / n
	e := Evidence{Kind: KindSizePlausibility, Provenance: "size", Verdict: VerdictNeutral,
		Detail: map[string]any{"size": d.in.Size, "claimed_regular_episodes": n, "bytes_per_episode": per, "min_bytes_per_episode": floor,
			"note": "the size comes from file metadata; the content was not read"}}
	if per < floor {
		e.Verdict, e.Weight = VerdictConflicts, 1
		why = fmt.Sprintf("the names claim %d regular episodes but the file is %d bytes, %d per episode, under the floor of %d: too small to hold that range",
			n, d.in.Size, per, floor)
		bad = true
	}
	d.ev = append(d.ev, e)
	return why, bad
}

// linkConflict looks for the wrong-library-link case. Evidence is grouped by
// origin: each library link is one origin and the release name is one. An
// origin supports an episode set when every piece of its resolved evidence
// allows it. The case holds for a set that the release name and at least one
// library link support (two independent origins), while every origin that
// does not support it is a library link. Exactly one set must qualify;
// otherwise the caller reports a positional conflict.
//
// When the release name itself is the dissenter, nothing here applies: the
// file's own name is then in doubt, and that is a review.
func (d *identifier) linkConflict(resolved []*Evidence, refsOf map[string][]domain.EpisodeRef) (key string, findings []SourceFinding, agreeing int, ok bool) {
	type origin struct {
		key     string
		release bool
		sets    map[string]bool
	}
	var origins []*origin
	byKey := map[string]*origin{}
	for _, e := range resolved {
		o := byKey[e.originKey]
		if o == nil {
			o = &origin{key: e.originKey, release: e.origin == originRelease, sets: map[string]bool{}}
			for _, r := range e.Readings {
				o.sets[refsKey(r.Refs)] = true
			}
			byKey[e.originKey] = o
			origins = append(origins, o)
			continue
		}
		for k := range o.sets {
			if _, has := e.has(k); !has {
				delete(o.sets, k)
			}
		}
	}
	keys := make([]string, 0, len(refsOf))
	for k := range refsOf {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return refLess(refsOf[keys[i]], refsOf[keys[j]]) })
	found := 0
	for _, k := range keys {
		releaseAgrees, links, dissent := false, 0, []*origin(nil)
		for _, o := range origins {
			switch {
			case o.sets[k] && o.release:
				releaseAgrees = true
			case o.sets[k]:
				links++
			default:
				dissent = append(dissent, o)
			}
		}
		if !releaseAgrees || links == 0 || len(dissent) == 0 {
			continue
		}
		// releaseAgrees with one release origin means every dissenter is a
		// library link.
		found++
		key, agreeing, findings = k, links, nil
		for _, o := range dissent {
			f := SourceFinding{Kind: FindingWrongLink, Link: strings.TrimPrefix(o.key, "link:"), Claims: []domain.EpisodeRef{}}
			if len(o.sets) == 1 {
				for c := range o.sets {
					f.Claims = refsOf[c]
				}
			}
			findings = append(findings, f)
		}
	}
	if found != 1 {
		return "", nil, 0, false
	}
	return key, findings, agreeing, true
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
		case e.Kind == KindAniDBFile || e.Kind == KindMatchRule || e.Kind == KindReleaseTags:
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

// titleTie decides whether a title match on exactly one candidate of a tie
// between anime breaks the tie, and records it as title_match evidence whose
// origin is the release name.
//
// A year in the release name is supporting evidence only together with the
// title match: when it is the year of the anime the title names, the
// evidence says so. It never breaks a tie by itself. When the title names
// one candidate and the year in the same name is the year of another
// candidate and not of the named one, the name contradicts itself and the
// tie stays for a person.
func (d *identifier) titleTie(winner string, left []string, refsOf map[string][]domain.EpisodeRef, stage string) (string, bool) {
	rel := d.namedRelease()
	won := map[int]bool{}
	for _, a := range aidsOf(refsOf[winner]) {
		won[a] = true
	}
	tie := map[int]bool{}
	for _, k := range left {
		for _, a := range aidsOf(refsOf[k]) {
			tie[a] = true
		}
	}
	prov := "name:" + rel.Raw
	if d.in.HasRelease {
		prov = "release:" + rel.Raw
	}
	e := Evidence{Kind: KindTitleMatch, Provenance: prov, Verdict: VerdictNeutral, Weight: 0.5, originKey: originRelease,
		Detail: map[string]any{"title": d.title, "normalised": parse.NormalizeTitle(d.title), "stage": "tie_break", "matched_by": stage,
			"anime": sortedKeys(won), "tie": sortedKeys(tie)}}
	why := fmt.Sprintf("the title in the release name matches a title of exactly one candidate anime (%v) and broke the tie between anime %v", sortedKeys(won), sortedKeys(tie))
	if y := rel.Year; y > 0 {
		e.Detail["year"] = y
		own, other, known := true, false, true
		for a := range tie {
			ay := d.yearOf(a)
			switch {
			case won[a] && ay == 0:
				known, own = false, false
			case won[a]:
				own = own && ay == y
			case ay == y:
				other = true
			}
		}
		switch {
		case own:
			e.Detail["year_agrees"] = true
			why += fmt.Sprintf("; the year %d in the release name is that anime's", y)
		case known && other:
			e.Detail["year_agrees"] = false
			e.Detail["year_conflict"] = "the year in the release name is the year of another candidate, not of the anime the title names"
			d.ev = append(d.ev, e)
			return "", false
		default:
			e.Detail["year_agrees"] = false
		}
	}
	d.ev = append(d.ev, e)
	return why, true
}

// yearOf returns the year an anime first aired: the dataset record's, else
// what a metadata source stored.
func (d *identifier) yearOf(aid int) int {
	if rec, ok := d.ix.Anime(aid); ok && rec.Year > 0 {
		return rec.Year
	}
	return d.titles.Year(aid)
}

// candidateTitles is the title path for a tie between anime that the title
// index could not settle. It compares the release title with the dataset
// titles of the candidate anime only, and it also accepts a subtitle: the
// release title with the series title removed from its front or its end
// against a dataset title treated the same way. The series title is the
// title the library links carry. So "Show The Lost Chapter" under a "Show"
// link matches a candidate whose dataset title is "Show: The Lost Chapter"
// or just "The Lost Chapter".
//
// It uses the dataset titles and every other title stored for a candidate
// (TitleIndex.ExtraTitles). A film known by its romanised title alone, for
// which no metadata was fetched yet, is not matched by an English release
// title, and the tie then stays a review until the application has fetched
// the candidates' metadata. Nothing is guessed from word overlap.
func (d *identifier) candidateTitles(left []string, refsOf map[string][]domain.EpisodeRef) map[int]bool {
	if d.title == "" {
		return nil
	}
	release := parse.NormalizeTitle(d.title)
	if release == "" {
		return nil
	}
	var series []string
	for _, s := range d.in.Sources {
		if n := parse.NormalizeTitle(s.Parsed.Title); n != "" {
			series = append(series, n)
			if st, ok := StripWording(n); ok {
				series = append(series, st)
			}
		}
	}
	// forms lists a normalised title and what is left of it without a
	// series title at either end.
	forms := func(n string) []string {
		out := []string{n}
		for _, st := range series {
			if rest, ok := strings.CutPrefix(n, st+" "); ok && rest != "" {
				out = append(out, rest)
			}
			if rest, ok := strings.CutSuffix(n, " "+st); ok && rest != "" {
				out = append(out, rest)
			}
		}
		return out
	}
	want := map[string]bool{}
	for _, f := range forms(release) {
		want[f] = true
	}
	// A bare series title names every anime of the series and settles
	// nothing.
	for _, st := range series {
		delete(want, st)
	}
	if len(want) == 0 {
		return nil
	}
	named := map[int]bool{}
	matched := map[string]string{}
	seen := map[int]bool{}
	for _, k := range left {
		for _, aid := range aidsOf(refsOf[k]) {
			if seen[aid] {
				continue
			}
			seen[aid] = true
			rec, _ := d.ix.Anime(aid)
			// The dataset titles, then every other title stored for the
			// anime (AniDB, AniList, ani.zip: English, romanised, native,
			// synonyms).
			var titles []string
			for _, t := range rec.Titles {
				titles = append(titles, t.Value)
			}
			titles = append(titles, d.titles.ExtraTitles(aid)...)
			for _, value := range titles {
				n := parse.NormalizeTitle(value)
				if n == "" {
					continue
				}
				for _, f := range forms(n) {
					if want[f] && !named[aid] {
						named[aid] = true
						matched[fmt.Sprint(aid)] = value
					}
				}
			}
		}
	}
	if len(named) == 0 {
		return nil
	}
	d.ev = append(d.ev, Evidence{Kind: KindTitleMatch, Provenance: "candidates:" + d.namedRelease().Raw, Verdict: VerdictNeutral, Weight: 0.25,
		Detail: map[string]any{"title": d.title, "normalised": release, "stage": "candidate_subtitle", "anime": sortedKeys(named), "matched_titles": matched}})
	return named
}

// animeHint is an account of which anime a file belongs to that does not
// come from a name.
type animeHint struct {
	aids map[int]bool
	what string
	conf float64
}

// animeHints lists the hints of the input, strongest first: catalogue
// manifests whose size equals the file's, then the search context.
func (d *identifier) animeHints() []animeHint {
	var out []animeHint
	byProvider := map[string]map[int]bool{}
	var order []string
	for _, m := range d.in.Manifest {
		if m.Size <= 0 || m.Size != d.in.Size || len(m.AIDs) == 0 || m.MatchedBy == MatchedBySize {
			continue
		}
		if byProvider[m.Provider] == nil {
			byProvider[m.Provider] = map[int]bool{}
			order = append(order, m.Provider)
		}
		for _, a := range m.AIDs {
			byProvider[m.Provider][a] = true
		}
	}
	sort.Strings(order)
	for _, p := range order {
		out = append(out, animeHint{aids: byProvider[p], conf: ConfManifest,
			what: fmt.Sprintf("the %s file list, which holds a file of this exact name and size,", p)})
	}
	// Entries matched by size alone count only when their name was read in
	// place of the obfuscated one, and below an exact name-and-size match.
	bySize := map[string]map[int]bool{}
	var sizeOrder []string
	for _, m := range d.in.Manifest {
		if d.lent == nil || m.MatchedBy != MatchedBySize || m.Size != d.in.Size || len(m.AIDs) == 0 {
			continue
		}
		if bySize[m.Provider] == nil {
			bySize[m.Provider] = map[int]bool{}
			sizeOrder = append(sizeOrder, m.Provider)
		}
		for _, a := range m.AIDs {
			bySize[m.Provider][a] = true
		}
	}
	sort.Strings(sizeOrder)
	for _, p := range sizeOrder {
		out = append(out, animeHint{aids: bySize[p], conf: ConfManifestSize,
			what: fmt.Sprintf("the %s file list, whose only file of this exact size lent the name,", p)})
	}
	if c := d.in.Context; c != nil && c.AID > 0 {
		out = append(out, animeHint{aids: map[int]bool{c.AID: true}, conf: ConfContext, what: "the search that found the release"})
	}
	return out
}

// hintEvidence records the search context and the manifest entries as
// evidence, with a verdict relative to the decision.
func (d *identifier) hintEvidence(refs []domain.EpisodeRef) {
	in := func(aids map[int]bool) string {
		if len(refs) == 0 || len(aids) == 0 {
			return VerdictNeutral
		}
		for _, a := range aidsOf(refs) {
			if !aids[a] {
				return VerdictConflicts
			}
		}
		return VerdictSupports
	}
	for _, m := range d.in.Manifest {
		aids := map[int]bool{}
		for _, a := range m.AIDs {
			aids[a] = true
		}
		e := Evidence{Kind: KindManifestMatch, Provenance: m.Provider, Weight: 0.5, originKey: originManifest,
			Detail: map[string]any{"name": m.Name, "size": m.Size, "anime": m.AIDs,
				"note": "exact name and size in a published file list; not a check of the content"}}
		if m.Note != "" {
			e.Detail["catalogue_note"] = m.Note
		}
		if m.ED2K != "" {
			e.Detail["ed2k_from_index"] = m.ED2K
			e.Detail["ed2k_note"] = "recorded for a later AniDB file lookup; nothing was verified with it"
		}
		if m.CRC32 != "" {
			e.Detail["crc32_from_index"] = m.CRC32
		}
		if m.MatchedBy == MatchedBySize {
			e.Detail["matched_by"] = MatchedBySize
			e.Detail["note"] = "exact size alone: the file's own name is obfuscated, and this is the only file of this size in the anime's catalogue file lists and in the acquisition; not a check of the content"
			if d.lent != nil && m.Size == d.in.Size {
				e.Detail["name_lent"] = path.Base(d.lent.Name)
			}
		}
		switch {
		case m.Size <= 0 || m.Size != d.in.Size:
			e.Verdict = VerdictNeutral
			e.Detail["ignored"] = "the size differs from the file's"
		case m.MatchedBy == MatchedBySize && d.lent == nil:
			e.Verdict = VerdictNeutral
			e.Detail["ignored"] = "matched by size only, and the file's own name is readable or the catalogue names differ"
		default:
			e.Verdict = in(aids)
		}
		d.ev = append(d.ev, e)
	}
	if c := d.in.Context; c != nil && c.AID > 0 {
		d.ev = append(d.ev, Evidence{Kind: KindSearchContext, Provenance: "search", Weight: 0.25, originKey: originContext,
			Verdict: in(map[int]bool{c.AID: true}), Detail: map[string]any{"aid": c.AID, "wanted": len(c.Wanted),
				"note": "the anime the search query was for; it names no episode"}})
	}
}

// withAniDBFile combines what the names say with an AniDB file record that
// matched the file's exact size and an ED2K hash supplied by an index.
//
//   - The names gave no automatic claim (a review, a guess): the record
//     replaces it. Tier "verified".
//   - The names gave an automatic claim for the same episodes: the record
//     confirms it. Tier "verified".
//   - The names gave an automatic claim for other episodes: neither is
//     applied. Review, reason anidb_disagrees, with both shown. The record
//     is authoritative about the hash, and the hash is the index's word
//     about the torrent, not Kura's reading of the file: when two sources
//     that should agree do not, a person looks.
//   - A match rule said to ignore the file: it stays ignored. The rule is a
//     person's instruction.
//
// A manual decision never reaches this function: the caller does not
// identify an asset a person decided.
func withAniDBFile(names Result, x *ExternalMatch) Result {
	if names.Status == StatusIgnored {
		return names
	}
	refs := normRefs(append([]domain.EpisodeRef(nil), x.Refs...))
	key := refsKey(refs)
	pct := map[domain.EpisodeRef]int{}
	for _, e := range x.Episodes {
		pct[e.Ref] = e.Percent
	}
	var cover []Coverage
	partial := false
	for _, r := range refs {
		end := 100
		if p, ok := pct[r]; ok && p >= 1 && p < 100 {
			end, partial = p, true
		}
		cover = append(cover, Coverage{Ref: r, PercentStart: 0, PercentEnd: end})
	}
	detail := map[string]any{"fid": x.FID, "ed2k": x.ED2K, "size": x.Size, "label": x.label(), "content_verified": false,
		"note": "the AniDB file record matches this file's exact size and an ED2K hash supplied by an external index; Kura did not read the file"}
	if x.Label != "" && x.Label != LabelHashFromIndex {
		detail["note"] = "the AniDB file record, as " + x.Provider + " returned it, matches this file's exact size and an ED2K hash supplied by an external index; Kura did not read the file and did not ask AniDB"
	}
	if x.Deprecated {
		detail["deprecated"] = true
		detail["deprecated_note"] = "AniDB marks this file record as deprecated: a newer record replaced it"
	}
	if x.Version > 1 {
		detail["version"] = x.Version
	}
	if x.Group != "" {
		detail["group"] = x.Group
	}
	if partial {
		detail["coverage"] = cover
		detail["coverage_note"] = "percentages are AniDB's; it gives no position inside the episode"
	}
	ev := Evidence{Kind: KindAniDBFile, Provenance: x.Provider, Verdict: VerdictSupports, Weight: 1, Detail: detail,
		Readings: []Reading{{Via: "anidb_file_record", Refs: refs}}}
	evidence := append(append([]Evidence(nil), names.Evidence...), ev)
	last := len(evidence) - 1
	if names.Status == StatusAuto && refsKey(normRefs(append([]domain.EpisodeRef(nil), names.Refs...))) != key {
		evidence[last].Verdict, evidence[last].Weight = VerdictConflicts, 0
		for i := range evidence[:last] {
			if evidence[i].Verdict == VerdictSupports && len(evidence[i].Readings) > 0 {
				evidence[i].Verdict = VerdictNeutral
			}
		}
		cands := []Candidate{
			{Refs: names.Refs, SupportedBy: []string{"the names (" + string(names.Tier) + ")"}},
			{Refs: refs, SupportedBy: []string{fmt.Sprintf("AniDB file record %d (%s)", x.FID, x.label())}},
		}
		return Result{Status: StatusReview, Tier: domain.TierWeak, Reason: ReasonAniDBDisagrees, Candidates: cands, Evidence: evidence,
			Summary: fmt.Sprintf("the names say %s; AniDB file record %d, matched by exact size and a hash from %s, says %s",
				RefsLabel(names.Refs), x.FID, x.Provider, RefsLabel(refs))}
	}
	summary := fmt.Sprintf("%s: AniDB file record %d matches the exact size and the ED2K hash from %s (%s; content not read)",
		RefsLabel(refs), x.FID, x.Provider, x.label())
	if x.Deprecated {
		summary += "; AniDB marks the record as deprecated"
	}
	res := Result{Status: StatusAuto, Tier: domain.TierVerified, Confidence: ConfVerified, Refs: refs, Candidates: names.Candidates,
		Evidence: evidence, Coverage: cover, Summary: summary}
	if names.Status == StatusAuto {
		// The names agreed with the record, so what they found about the
		// library's links (a link that points at the wrong file) stands.
		res.Reason, res.SourceFindings = names.Reason, names.SourceFindings
	}
	return res
}

// seasonFollowers returns the candidates that follow a stated season when
// the release numbering states a season beside a number that is not SxxEyy
// and the candidates left differ in whether they follow it: some come from
// the provider's season reading, some only from reading the number inside
// an anime. It returns nil when there is no such split.
func (d *identifier) seasonFollowers(resolved []*Evidence, left []string) map[string]bool {
	if len(left) < 2 {
		return nil
	}
	followers := map[string]bool{}
	seasonal, other := false, false
	for _, k := range left {
		follows, read := false, false
		for _, e := range resolved {
			if e.Kind != KindReleaseNumbering {
				continue
			}
			if _, stated := e.Detail["season"]; !stated || e.Detail["marker"] == parse.MarkerSxxEyy {
				continue
			}
			if r, ok := e.has(k); ok {
				read = true
				if holders, ok := e.Detail["season_anime"].([]int); ok {
					// A credit or special: it follows the season when it
					// lies in the anime that holds that season.
					in := len(r.Refs) > 0
					for _, a := range aidsOf(r.Refs) {
						in = in && slices.Contains(holders, a)
					}
					follows = follows || in
					continue
				}
				follows = follows || strings.Contains(r.Via, "provider_season_episode")
			}
		}
		switch {
		case !read:
		case follows:
			seasonal = true
			followers[k] = true
		default:
			other = true
		}
	}
	if !seasonal || !other {
		return nil
	}
	return followers
}
