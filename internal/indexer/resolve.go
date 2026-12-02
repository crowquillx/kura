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

// What a release whose title names no episode needs to be read as the
// whole run of an anime.
const (
	// MinEpisodeBytes and MaxEpisodeBytes bound what one regular episode
	// can weigh: from a small 480p encode to a Blu-ray remux with several
	// lossless audio tracks.
	MinEpisodeBytes = 80 << 20
	MaxEpisodeBytes = 15 << 30
	// WholeRunFactor: a release at least this many times MaxEpisodeBytes
	// cannot be one episode, an extra or a single disc of a short series.
	WholeRunFactor = 3
	// ConfBatchAssumed is the confidence of an assumed batch that one sign
	// supports; it is below the default acquire.min_confidence, so a person
	// decides. ConfBatchSized is that of one whose size fits the run and
	// that a marker or its sheer size also supports.
	ConfBatchAssumed = 0.50
	ConfBatchSized   = 0.75
)

// ReasonYearMismatch: the title names no episode and carries a year that is
// not the year of the anime its title matches.
const ReasonYearMismatch = "year_mismatch"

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
// datasets know, marked Assumed. It is a batch when something marks it as
// one (a batch, complete or season word, more than one file) or, for an
// anime of several episodes, when its size divided by the episode count is
// what an episode can weigh. A year in the title that contradicts the
// anime's stops the assumption.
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
	// A title without numbers. Which anime?
	marked := r.Attrs.Batch.Value || r.Attrs.Complete.Value || r.Files > 1 || r.Parsed.HasSeason
	aid := 0
	switch {
	case sc != nil && has(match.AIDs, sc.AID):
		aid = sc.AID
	case len(match.AIDs) == 1:
		aid = match.AIDs[0]
	default:
		return out
	}
	// A year in the title that is not the anime's names another work of the
	// same name: a remake, a live-action series.
	if y, ay := r.Parsed.Year, animeYear(ix, titles, aid); y > 0 && ay > 0 && (y-ay > 1 || ay-y > 1) {
		out.Reason = ReasonYearMismatch
		out.Summary = fmt.Sprintf("the title names no episode and carries the year %d; aid %d first aired in %d, so it is not taken to be a batch of it", y, aid, ay)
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
	// The size, when the indexer gave one, is evidence by itself: divided
	// by the regular episodes it must be what one episode can weigh.
	plausible := last > 0 && r.Size > 0 && r.Size/int64(last) >= MinEpisodeBytes && r.Size/int64(last) <= MaxEpisodeBytes
	if !marked {
		// Nothing says "batch". The size may: only for an anime of several
		// episodes, and not for a title that names one volume or disc.
		if !ok || last < 2 || !plausible || r.Parsed.Volume > 0 {
			return out
		}
	}
	if !ok || last < 1 {
		out.Reason = "batch_of_unknown_length"
		return out
	}
	for n := 1; n <= last; n++ {
		out.Coverage = append(out.Coverage, domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n})
	}
	// Two independent signs make the batch reading good enough to grab: a
	// plausible size, and either a batch marker or a size no single episode
	// reaches.
	large := r.Size >= WholeRunFactor*MaxEpisodeBytes
	conf := ConfBatchAssumed
	if plausible && (marked || large) {
		conf = ConfBatchSized
	}
	out.AID, out.Confidence, out.Assumed, out.Reason = aid, conf, true, "batch_without_numbers"
	out.OffTarget = other([]int{aid})
	per := "the indexer gave no size"
	if r.Size > 0 {
		per = fmt.Sprintf("%.0f MB per episode", float64(r.Size)/float64(last)/(1<<20))
		if !plausible {
			per += fmt.Sprintf(", outside the plausible %d MB to %d GB", MinEpisodeBytes>>20, MaxEpisodeBytes>>30)
		}
	}
	var why string
	switch {
	case marked && conf == ConfBatchSized:
		why = "it is marked as a batch and its size fits the whole run (" + per + ")"
	case marked:
		why = "it is marked as a batch; the size does not confirm it (" + per + ")"
	case conf == ConfBatchSized:
		why = fmt.Sprintf("nothing marks it as a batch, but its size fits the whole run (%s) and is more than %d times what one episode can weigh", per, WholeRunFactor)
	default:
		why = "nothing marks it as a batch; only its size fits the whole run (" + per + ")"
	}
	out.Summary = fmt.Sprintf("the title names no episode: taken to hold regular episodes 1-%d of aid %d, because %s", last, aid, why)
	return out
}

// animeYear is the year an anime first aired: the dataset record's, else
// what a metadata source stored; 0 when neither states one.
func animeYear(ix *mapping.Index, titles *identify.TitleIndex, aid int) int {
	if rec, ok := ix.Anime(aid); ok && rec.Year > 0 {
		return rec.Year
	}
	return titles.Year(aid)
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
