package identify

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/release"
)

// KindFolderConsensus is evidence that comes from the other files of the
// same release folder: how many of them were identified under one reading
// of their own numbers, and how many of those their library links agree
// with. It is positional only through the file's own release name; by
// itself it names no episode.
const KindFolderConsensus = "folder_consensus"

// ReasonFolderConsensus is the reason of an automatic claim, not of a
// review: the file's single library link disagrees with the number in the
// file's own name, and the rest of its release folder shows that the name
// is right. The link is in Result.SourceFindings.
const ReasonFolderConsensus = "folder_consensus"

// ConfFolderConsensus is the confidence of such a claim: below a claim
// that a library link confirms (0.90, 0.95), above one name alone (0.70).
const ConfFolderConsensus = 0.85

// Defaults of the folder consensus.
const (
	DefaultFolderMinFiles     = 8
	DefaultFolderMinAgreement = 0.95
)

// FolderOptions tunes FolderConsensus.
type FolderOptions struct {
	// MinFiles is how many files of the folder must be identified under
	// the one reading. Setting "identify.folder_consensus_min_files"; 0
	// means DefaultFolderMinFiles, a negative value turns the rule off.
	MinFiles int
	// MinAgreement is the share of the files with library links whose
	// links must agree with that reading. Setting
	// "identify.folder_consensus_min_agreement"; 0 means
	// DefaultFolderMinAgreement.
	MinAgreement float64
	// AutoThreshold is the lowest confidence applied without review; a
	// threshold above ConfFolderConsensus turns the rule off.
	AutoThreshold float64
}

// reading names one interpretation of the numbers in a folder's file names:
// the number written, plus delta, is an episode of kind of anime aid. For
// "Title.103" read as episode 103 of the anime, delta is 0; for a series
// absolute number that lands in a later AniDB entry it is negative.
type folderReading struct {
	aid   int
	kind  domain.EpKind
	delta int
}

// folderMember is what the consensus needs to know about one file.
type folderMember struct {
	// number is the single number the file's own name carries; ok is false
	// for a range, a list, a kind marker (NCOP, SP, ...) and a name that
	// did not resolve.
	number int
	ok     bool
	// readings are the single-episode readings of the release name.
	readings map[folderReading]Reading
	// links holds, per library link, the episode sets that link allows.
	links []folderLink
}

type folderLink struct {
	path string
	sets map[string][]domain.EpisodeRef
}

func memberOf(res Result) folderMember {
	var m folderMember
	var release *Evidence
	releases := 0
	byLink := map[string]*folderLink{}
	var order []string
	for i := range res.Evidence {
		e := &res.Evidence[i]
		if !e.positional {
			continue
		}
		if e.origin == originRelease {
			releases++
			release = e
			continue
		}
		if e.origin != originLibrary || len(e.Readings) == 0 {
			continue
		}
		l := byLink[e.originKey]
		if l == nil {
			l = &folderLink{path: strings.TrimPrefix(e.originKey, "link:"), sets: map[string][]domain.EpisodeRef{}}
			for _, r := range e.Readings {
				l.sets[refsKey(r.Refs)] = r.Refs
			}
			byLink[e.originKey] = l
			order = append(order, e.originKey)
			continue
		}
		// A link supports only what every piece of its evidence allows.
		for k := range l.sets {
			if _, has := e.has(k); !has {
				delete(l.sets, k)
			}
		}
	}
	for _, k := range order {
		m.links = append(m.links, *byLink[k])
	}
	if releases != 1 || len(release.nums) != 1 {
		return m
	}
	m.number = release.nums[0]
	m.readings = map[folderReading]Reading{}
	for _, r := range release.Readings {
		if len(r.Refs) != 1 {
			continue
		}
		m.readings[folderReading{aid: r.Refs[0].AID, kind: r.Refs[0].Kind, delta: r.Refs[0].Number - m.number}] = r
	}
	m.ok = len(m.readings) > 0
	return m
}

// supports reports whether at least one library link of the file allows the
// episode set.
func (m folderMember) supports(key string) bool {
	for _, l := range m.links {
		if _, ok := l.sets[key]; ok {
			return true
		}
	}
	return false
}

// FolderConsensus looks at the first-pass results of every file of one
// release folder (the files that share a parent directory in a mount) and
// settles the files whose single library link contradicts their own name.
//
// The results must come straight from Identify, one per file, in a stable
// order; the returned slice has the same order, and a result the rule does
// not touch is returned unchanged.
//
// The rule fires for one reading of the folder's numbers (an anime, a kind
// and a constant offset) when all of this holds:
//
//   - every file of the folder whose name carries one usable number can be
//     read that way, and no file that was identified automatically was
//     identified as anything else: the folder's files do not disagree among
//     themselves;
//   - at least MinFiles files were identified automatically as exactly that
//     reading of their own number;
//   - of the files that have library links, at least MinAgreement have a
//     link that agrees with the reading;
//   - no other reading of the folder satisfies the same conditions.
//
// Then a file that went to review as a positional conflict, has exactly one
// library link, and whose link does not allow the reading is identified by
// its own name: status auto, tier inferred, confidence ConfFolderConsensus,
// reason folder_consensus, and the link is a wrong_link finding. A file
// whose name carries a range or a list is never touched.
//
// It is a pure function: no I/O, no clock, and the same input gives the
// same output.
func FolderConsensus(folder string, results []Result, opt FolderOptions) []Result {
	if opt.MinFiles == 0 {
		opt.MinFiles = DefaultFolderMinFiles
	}
	if opt.MinAgreement == 0 {
		opt.MinAgreement = DefaultFolderMinAgreement
	}
	if opt.AutoThreshold == 0 {
		opt.AutoThreshold = DefaultThreshold
	}
	out := append([]Result(nil), results...)
	if opt.MinFiles < 0 || len(results) < opt.MinFiles || ConfFolderConsensus < opt.AutoThreshold {
		return out
	}
	members := make([]folderMember, len(results))
	seen := map[folderReading]bool{}
	var all []folderReading
	anyTarget := false
	for i, res := range results {
		members[i] = memberOf(res)
		for r := range members[i].readings {
			if !seen[r] {
				seen[r] = true
				all = append(all, r)
			}
		}
		anyTarget = anyTarget || (res.Status == StatusReview && res.Reason == ReasonPositionalConflict && members[i].ok && len(members[i].links) == 1)
	}
	if !anyTarget {
		return out
	}
	slices.SortFunc(all, func(a, b folderReading) int {
		return cmp.Or(cmp.Compare(a.aid, b.aid), cmp.Compare(a.kind, b.kind), cmp.Compare(a.delta, b.delta))
	})
	type tally struct {
		reading                                            folderReading
		numbered, identified, linked, agreeing, dissenting int
		via                                                map[string]bool
	}
	var qualified []tally
	for _, fr := range all {
		t := tally{reading: fr, via: map[string]bool{}}
		holds := true
		for i, res := range results {
			m := members[i]
			if !m.ok {
				// Not a numbered single-episode name. An automatic claim on
				// it says nothing about the folder's numbering.
				continue
			}
			r, has := m.readings[fr]
			if !has {
				holds = false // a file of the folder cannot be read this way
				break
			}
			t.numbered++
			key := refsKey(r.Refs)
			if res.Status == StatusAuto {
				if refsKey(release.SortRefs(append([]domain.EpisodeRef(nil), res.Refs...))) != key {
					holds = false // identified as something else
					break
				}
				t.identified++
				t.via[r.Via] = true
			}
			if len(m.links) > 0 {
				t.linked++
				if m.supports(key) {
					t.agreeing++
				} else {
					t.dissenting++
				}
			}
		}
		if !holds || t.identified < opt.MinFiles || t.linked == 0 || float64(t.agreeing) < opt.MinAgreement*float64(t.linked) {
			continue
		}
		qualified = append(qualified, t)
	}
	if len(qualified) != 1 {
		return out // no consensus, or two readings that both fit
	}
	t := qualified[0]
	vias := make([]string, 0, len(t.via))
	for v := range t.via {
		vias = append(vias, v)
	}
	sort.Strings(vias)
	for i, res := range results {
		m := members[i]
		if res.Status != StatusReview || res.Reason != ReasonPositionalConflict || !m.ok || len(m.links) != 1 {
			continue
		}
		r := m.readings[t.reading]
		key := refsKey(r.Refs)
		if m.supports(key) {
			continue // the conflict is not between the link and this reading
		}
		link := m.links[0]
		finding := SourceFinding{Kind: FindingWrongLink, Link: link.path, Claims: []domain.EpisodeRef{}, Is: r.Refs}
		if len(link.sets) == 1 {
			for _, refs := range link.sets {
				finding.Claims = refs
			}
		}
		ev := make([]Evidence, len(res.Evidence), len(res.Evidence)+1)
		copy(ev, res.Evidence)
		for j := range ev {
			e := &ev[j]
			if !e.positional || len(e.Readings) == 0 {
				continue
			}
			e.Verdict, e.Weight = VerdictConflicts, 0
			if _, ok := e.has(key); ok {
				e.Verdict, e.Weight = VerdictSupports, 1
			}
		}
		share := float64(t.agreeing) / float64(t.linked)
		ev = append(ev, Evidence{Kind: KindFolderConsensus, Provenance: "folder:" + folder, Verdict: VerdictSupports, Weight: 1,
			Detail: map[string]any{
				"files": len(results), "numbered_files": t.numbered, "identified": t.identified, "with_library_links": t.linked,
				"links_agree": t.agreeing, "links_disagree": t.dissenting, "agreement": fmt.Sprintf("%.4f", share),
				"min_files": opt.MinFiles, "min_agreement": opt.MinAgreement,
				"reading": map[string]any{"aid": t.reading.aid, "kind": string(t.reading.kind), "offset": t.reading.delta, "via": vias},
				"note":    "the other files of the release folder were identified under this reading of their own numbers; nothing was read from any file",
			}})
		out[i] = Result{Status: StatusAuto, Tier: domain.TierInferred, Confidence: ConfFolderConsensus, Reason: ReasonFolderConsensus,
			Refs: r.Refs, Candidates: res.Candidates, Evidence: ev, SourceFindings: []SourceFinding{finding},
			Summary: fmt.Sprintf("%s: the release name says so and its single library link disagrees; %d of the folder's %d numbered files were identified under the same reading of their own numbers, and the library links of %d of %d agree with it (%.1f%%) → %.2f; the link is recorded as a wrong link",
				RefsLabel(r.Refs), t.identified, t.numbered, t.agreeing, t.linked, share*100, ConfFolderConsensus)}
	}
	return out
}
