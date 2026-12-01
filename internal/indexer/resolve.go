package indexer

import (
	"context"
	"fmt"
	"sort"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/release"
)

// MaxBatchRange is the longest episode range a release title may name.
const MaxBatchRange = 2000

// Resolution is a release placed on AniDB episode coordinates.
type Resolution struct {
	// Coverage is the set of episodes the release holds; empty when it
	// could not be resolved.
	Coverage   []domain.EpisodeRef `json:"coverage"`
	Confidence float64             `json:"confidence"`
	// AID is the anime the release resolves to, 0 when unknown or several.
	AID int `json:"aid"`
	// OffTarget is true when the release belongs to another anime than the
	// one the search was for.
	OffTarget bool `json:"off_target"`
	// Assumed is true when the title names no episode and the coverage is
	// taken to be every regular episode of the anime (a batch).
	Assumed bool   `json:"coverage_assumed"`
	Reason  string `json:"reason,omitempty"`
	Summary string `json:"summary"`
}

// Resolve places a release on AniDB coordinates with the same machinery
// that identifies files. The release title is one origin of evidence; the
// search context, when there is one, is another.
//
// A title that names no episode resolves only when it is a batch of exactly
// one candidate anime; its coverage is then every regular episode the
// datasets know, marked Assumed.
func Resolve(r *release.Release, sc *identify.Context, ix *mapping.Index, titles *identify.TitleIndex) Resolution {
	in := identify.Input{Release: r.Parsed, HasRelease: true, Size: r.Size, Context: sc}
	// Every confidence is kept: the quality decision and a person looking
	// at an interactive search judge it, not a threshold here.
	res := identify.Identify(in, ix, titles, identify.Options{MaxRange: MaxBatchRange, AutoThreshold: 0.01})
	out := Resolution{Coverage: []domain.EpisodeRef{}, Summary: res.Summary, Reason: res.Reason}
	other := func(aids []int) bool {
		if sc == nil || sc.AID == 0 || len(aids) == 0 {
			return false
		}
		for _, a := range aids {
			if a == sc.AID {
				return false
			}
		}
		return true
	}
	if res.Status == identify.StatusAuto && len(res.Refs) > 0 {
		out.Coverage, out.Confidence = res.Refs, res.Confidence
		aids := map[int]bool{}
		for _, ref := range res.Refs {
			aids[ref.AID] = true
		}
		if len(aids) == 1 {
			out.AID = res.Refs[0].AID
		}
		list := make([]int, 0, len(aids))
		for a := range aids {
			list = append(list, a)
		}
		out.OffTarget = other(list)
		return out
	}
	match := titles.Lookup(r.Parsed.Title)
	out.OffTarget = other(match.AIDs)
	if res.Reason != identify.ReasonNoNumber || len(r.Parsed.Episodes) > 0 || r.Parsed.EpisodeKind != "" {
		return out
	}
	if !(r.Attrs.Batch.Value || r.Attrs.Complete.Value || r.Files > 1 || r.Parsed.HasSeason) {
		return out
	}
	// A batch without numbers. Which anime?
	aid := 0
	switch {
	case sc != nil && has(match.AIDs, sc.AID):
		aid = sc.AID
	case len(match.AIDs) == 1:
		aid = match.AIDs[0]
	default:
		return out
	}
	if r.Parsed.HasSeason && r.Parsed.Season > 1 {
		// "S02" names a provider season. It resolves only when that season
		// is exactly one AniDB anime.
		aid = seasonAnime(ix, aid, r.Parsed.Season)
		if aid == 0 {
			out.Reason = "season_batch_unmapped"
			return out
		}
	}
	rec, ok := ix.Anime(aid)
	last := rec.Last[domain.KindRegular]
	if !ok || last < 1 {
		out.Reason = "batch_of_unknown_length"
		return out
	}
	for n := 1; n <= last; n++ {
		out.Coverage = append(out.Coverage, domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n})
	}
	out.AID, out.Confidence, out.Assumed, out.Reason = aid, 0.50, true, "batch_without_numbers"
	out.OffTarget = other([]int{aid})
	out.Summary = fmt.Sprintf("the title names no episode and is marked as a batch: taken to hold regular episodes 1-%d of aid %d", last, aid)
	return out
}

func has[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// seasonAnime returns the one AniDB anime that provider season `season` of
// the series of anime aid maps to, or 0.
func seasonAnime(ix *mapping.Index, aid, season int) int {
	found := map[int]bool{}
	for _, l := range ix.Links(aid) {
		if l.Provider != "tvdb" || l.ObjKind != mapping.ObjSeries {
			continue
		}
		for _, m := range ix.FromProvider("tvdb", l.ExternalID, season, 1) {
			for _, ref := range m.Refs {
				found[ref.AID] = true
			}
		}
	}
	if len(found) != 1 {
		return 0
	}
	for a := range found {
		return a
	}
	return 0
}

// Result is one deduplicated search result.
type Result struct {
	Release    release.Release `json:"release"`
	Resolution Resolution      `json:"resolution"`
	// Queries are the query texts that returned it.
	Queries []string `json:"queries"`
}

// Failure is one query that an indexer could not answer.
type Failure struct {
	Indexer string `json:"indexer"`
	Query   string `json:"query"`
	Code    string `json:"code"`
	Detail  string `json:"detail"`
}

// Search sends every query to every client, deduplicates the results by
// release key and resolves each. An indexer that fails is reported and does
// not stop the others; an indexer that refused the credential or the
// address is not asked again in this search.
func Search(ctx context.Context, clients []*Client, queries []Query, sc *identify.Context, ix *mapping.Index, titles *identify.TitleIndex) ([]Result, []Failure, error) {
	byKey := map[string]*Result{}
	var order []string
	var failures []Failure
	dead := map[*Client]bool{}
	for _, q := range queries {
		for _, c := range clients {
			if dead[c] {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, failures, err
			}
			rs, err := c.Search(ctx, q)
			if err != nil {
				if ctx.Err() != nil {
					return nil, failures, ctx.Err()
				}
				f := Failure{Indexer: c.cfg.Name, Query: q.Text, Code: "unavailable", Detail: "the request did not complete"}
				if ie, ok := err.(*Error); ok {
					f.Code, f.Detail = ie.Code, ie.Detail
					dead[c] = ie.Code == "auth" || ie.Code == "blocked_address"
				}
				failures = append(failures, f)
				continue
			}
			for i := range rs {
				Merge(byKey, &order, rs[i], q.Text)
			}
		}
	}
	return Finish(byKey, order, sc, ix, titles), failures, nil
}

// Merge adds a release to a deduplicated set. Of two listings of one
// release the one that can be downloaded wins, and the larger seeder count
// is kept.
func Merge(byKey map[string]*Result, order *[]string, r release.Release, query string) {
	k := r.Key()
	cur := byKey[k]
	if cur == nil {
		byKey[k] = &Result{Release: r, Queries: []string{query}}
		*order = append(*order, k)
		return
	}
	if !has(cur.Queries, query) {
		cur.Queries = append(cur.Queries, query)
	}
	seeders := max(cur.Release.Seeders, r.Seeders)
	if !cur.Release.HasPayload() && r.HasPayload() {
		cur.Release = r
	} else {
		if cur.Release.Magnet == "" {
			cur.Release.Magnet = r.Magnet
		}
		if cur.Release.DownloadURL == "" {
			cur.Release.DownloadURL = r.DownloadURL
		}
	}
	cur.Release.Seeders = seeders
}

// Finish resolves a deduplicated set and returns it ordered by key.
func Finish(byKey map[string]*Result, order []string, sc *identify.Context, ix *mapping.Index, titles *identify.TitleIndex) []Result {
	sort.Strings(order)
	out := make([]Result, 0, len(order))
	for _, k := range order {
		res := byKey[k]
		res.Resolution = Resolve(&res.Release, sc, ix, titles)
		out = append(out, *res)
	}
	return out
}
