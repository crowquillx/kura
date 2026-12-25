package indexer

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/parse"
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

// Signs that a release is another work of the same name, such as a
// live-action series. None of them reads content.
const (
	// ReasonEpisodeCount: the title names no episode and states a number of
	// episodes ("全10集", "10 Episodes") that is not the anime's.
	ReasonEpisodeCount = "episode_count_mismatch"
	// ReasonOtherWork: a web release in 2160p, HDR, Dolby Vision or Atmos
	// of an anime that first aired before NativeUHDWebYear. A streaming
	// service has no such master of an old television anime; it has one of
	// its own recent series of the same name.
	ReasonOtherWork = "likely_other_work"
	// ReasonWebBatch: a release that is not from a disc, whose title names
	// no episode and which was taken to be the whole run, that neither
	// SeaDex nor a known anime group vouches for (WebBatchPolicy).
	ReasonWebBatch = "batch_unvouched"
	// NativeUHDWebYear: anime that first aired before this year have no
	// native UHD, HDR or Atmos web master.
	NativeUHDWebYear = 2015
	// ConfOtherWork is the confidence a result is lowered to by
	// ReasonOtherWork and ReasonWebBatch: below the default
	// acquire.min_confidence, so a person decides.
	ConfOtherWork = ConfBatchAssumed
)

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
	// SeriesAID is the anime of the series' first season when the title
	// names a later one: the year in the title may be that anime's.
	SeriesAID int `json:"-"`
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
		return sc != nil && sc.AID != 0 && len(aids) > 0 && !slices.Contains(aids, sc.AID)
	}
	if res.Status == identify.StatusAuto && len(res.Refs) > 0 {
		out.Coverage, out.Confidence = res.Refs, res.Confidence
		var aids []int
		for _, ref := range res.Refs {
			if !slices.Contains(aids, ref.AID) {
				aids = append(aids, ref.AID)
			}
		}
		if len(aids) == 1 {
			out.AID = res.Refs[0].AID
		}
		out.OffTarget = other(aids)
		if out.AID != 0 && !out.OffTarget {
			otherWork(&out, r, animeYear(ix, titles, sc, out.AID))
		}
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
	case sc != nil && slices.Contains(match.AIDs, sc.AID):
		aid = sc.AID
	case len(match.AIDs) == 1:
		aid = match.AIDs[0]
	default:
		return out
	}
	first, season := aid, aid
	if r.Parsed.HasSeason && r.Parsed.Season > 1 {
		// "S02" names a provider season. It resolves only when that season
		// is exactly one AniDB anime.
		season = seasonAnime(ix, aid, r.Parsed.Season)
		if a := seasonAnime(ix, aid, 1); a != 0 {
			first = a
		}
		out.SeriesAID = first
	}
	// A year in the title that is not the anime's names another work of the
	// same name: a remake, a live-action series. The title of a later season
	// may carry the year the series began or the season's own.
	if y, ay := r.Parsed.Year, animeYear(ix, titles, sc, first); otherYear(y, ay) && !sameYear(y, animeYear(ix, titles, sc, season)) {
		out.Reason = ReasonYearMismatch
		out.Summary = fmt.Sprintf("the title names no episode and carries the year %d; aid %d first aired in %d, so it is not taken to be a batch of it", y, first, ay)
		return out
	}
	if aid = season; aid == 0 {
		out.Reason = "season_batch_unmapped"
		return out
	}
	rec, ok := ix.Anime(aid)
	last := rec.Last[domain.KindRegular]
	if last == 0 && sc != nil && sc.AID == aid && sc.Episodes > 0 {
		// The datasets do not know the length; the search does.
		last, ok = sc.Episodes, true
	}
	// A title that names volumes or discs holds those and not the run,
	// unless it also says "complete", names a season or has several files.
	if r.Parsed.Volume > 0 && !r.Attrs.Complete.Value && r.Files <= 1 && !r.Parsed.HasSeason {
		return out
	}
	// A number of episodes in the title that is not the anime's names
	// another work, or a part. The anime's specials may be counted in.
	held := last
	if n := r.Parsed.StatedEpisodes; n > 0 && ok && last > 0 {
		if n < last || n > last+rec.Last[domain.KindSpecial] {
			out.Reason = ReasonEpisodeCount
			out.Summary = fmt.Sprintf("the title names no episode and states %d episodes; aid %d has %d regular episodes, so it is not taken to be a batch of it", n, aid, last)
			return out
		}
		// The anime's own count is as good as the word "complete".
		held, marked = n, true
	}
	// The size, when the indexer gave one, is evidence by itself: divided
	// by the episodes it must be what one episode can weigh.
	plausible := held > 0 && r.Size > 0 && r.Size/int64(held) >= MinEpisodeBytes && r.Size/int64(held) <= MaxEpisodeBytes
	if !marked {
		// Nothing says "batch". The size may: only for an anime of several
		// episodes.
		if !ok || last < 2 || !plausible {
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
	if !out.OffTarget {
		otherWork(&out, r, animeYear(ix, titles, sc, aid))
	}
	return out
}

// BatchMarked reports whether something marks a release as a batch: a
// batch, complete or season word in its title, or more than one file.
func BatchMarked(r *release.Release) bool {
	return r.Attrs.Batch.Value || r.Attrs.Complete.Value || r.Files > 1 || r.Parsed.HasSeason
}

// uhdWebSigns lists what a release name states that an old television anime
// has no web master of: 2160p, HDR, Dolby Vision, Atmos.
func uhdWebSigns(r *release.Release) []string {
	var signs []string
	if r.Attrs.Resolution.Value >= 2160 {
		signs = append(signs, fmt.Sprintf("%dp", r.Attrs.Resolution.Value))
	}
	signs = append(signs, r.Attrs.HDR.Value...)
	for _, t := range r.Parsed.Tokens {
		if t.Class == parse.ClassAudioCodec && strings.EqualFold(t.Text, "atmos") {
			signs = append(signs, "Atmos")
			break
		}
	}
	return signs
}

// otherWork lowers the confidence of a resolved release that is probably
// another work of the same name: a web release in 2160p, HDR, Dolby Vision
// or Atmos of an anime that first aired before NativeUHDWebYear. It needs
// the anime's year; with none known it does nothing. The result keeps its
// coverage, so a person can still take it from an interactive search.
func otherWork(out *Resolution, r *release.Release, year int) {
	if year <= 0 || year >= NativeUHDWebYear || r.Attrs.Source.Value != release.SourceWeb || len(out.Coverage) == 0 {
		return
	}
	signs := uhdWebSigns(r)
	if len(signs) == 0 {
		return
	}
	if out.Reason == ReasonOtherWork {
		return // said already
	}
	out.Confidence = min(out.Confidence, ConfOtherWork)
	out.Reason = ReasonOtherWork
	out.Summary += fmt.Sprintf("; a web release in %s of an anime that first aired in %d is probably another work of the same name", strings.Join(signs, ", "), year)
}

// sameYear reports whether a title's year is the year an anime first aired,
// give or take one; otherYear, whether it is not. Neither holds when one of
// them is unknown (0).
func sameYear(y, aired int) bool {
	return y > 0 && aired > 0 && y-aired <= 1 && aired-y <= 1
}

func otherYear(y, aired int) bool {
	return y > 0 && aired > 0 && !sameYear(y, aired)
}

// Recheck applies the guards that need the anime's year to a result that
// was resolved without one: the year guard of a title without numbers, and
// otherWork. year is the year the anime the result resolves to first aired;
// 0 changes nothing. seriesYear is that of res.SeriesAID, 0 when unknown.
// It is for a caller that knows the years from stored metadata when the
// title index did not, and it is harmless to repeat.
func Recheck(res *Resolution, r *release.Release, year, seriesYear int) {
	if year <= 0 || len(res.Coverage) == 0 {
		return
	}
	if y := r.Parsed.Year; res.Assumed && otherYear(y, year) && !sameYear(y, seriesYear) {
		res.Coverage, res.Confidence, res.Assumed = []domain.EpisodeRef{}, 0, false
		res.Reason = ReasonYearMismatch
		res.Summary = fmt.Sprintf("the title names no episode and carries the year %d; the anime first aired in %d, so it is not taken to be a batch of it", y, year)
		return
	}
	otherWork(res, r, year)
}

// WebBatchPolicy caps the confidence of a release that was taken to be the
// whole run of an anime on the strength of its title alone and that does
// not come from a disc. Nothing in
// "Title.S01.1080p.NF.WEB-DL.DDP5.1.H.264-GROUP" tells an anime from a
// live-action series of the same name, so somebody has to vouch for it.
//
// It applies to a web release, and to a release of unknown source under a
// scene-style name (parse.Result.SceneStyle: no bracket group at its start,
// which is how live-action television is named; anime groups write
// "[Group] Title ..."):
//
//   - SeaDex lists it: no cap.
//   - A scene-style name: no cap only with a batch marker and a group the
//     profile's tiers know.
//   - An anime-style name: no cap with a batch marker or a known group.
//
// Everything else is capped at ConfOtherWork with ReasonWebBatch. A Blu-ray,
// DVD or TV release, and one whose title names its episodes, is not touched.
func WebBatchPolicy(res *Resolution, r *release.Release, knownGroup, seadex bool) {
	if !res.Assumed || len(res.Coverage) == 0 || res.Confidence <= ConfOtherWork || seadex {
		return
	}
	marked, scene := BatchMarked(r), r.Parsed.SceneStyle()
	source := r.Attrs.Source.Value
	if source != release.SourceWeb && !(scene && source == release.SourceNone) {
		return
	}
	if (scene && marked && knownGroup) || (!scene && (marked || knownGroup)) {
		return
	}
	what := "a web release"
	if source == release.SourceNone {
		what = "a release of unknown source"
	}
	style := "an anime-style name with neither a batch marker nor a group the profile knows"
	if scene {
		style = "a scene-style name, as live-action television is named, without both a batch marker and a group the profile knows"
	}
	res.Confidence = ConfOtherWork
	res.Reason = ReasonWebBatch
	res.Summary += "; " + what + " taken to be the whole run from " + style + ": a person decides"
}

// animeYear is the year an anime first aired: the dataset record's, else
// what a metadata source stored, else what the search knows about the anime
// it is for; 0 when none states one.
func animeYear(ix *mapping.Index, titles *identify.TitleIndex, sc *identify.Context, aid int) int {
	if rec, ok := ix.Anime(aid); ok && rec.Year > 0 {
		return rec.Year
	}
	if y := titles.Year(aid); y > 0 {
		return y
	}
	if sc != nil && sc.AID == aid {
		return sc.Year
	}
	return 0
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
	if !slices.Contains(cur.Queries, query) {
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
