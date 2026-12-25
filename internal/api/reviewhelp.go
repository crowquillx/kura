package api

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/store/db"
)

// What a person needs to tell the candidates of a review apart: the
// episode's title, air date and AniDB ID, and other episodes of the same
// franchise the file could be. All of it is read from what Kura has
// stored; nothing here sends a request, and nothing here is evidence.

const (
	// maxSuggestions bounds the list of other possibilities.
	maxSuggestions = 6
	// maxSuggestPool bounds the anime considered for it.
	maxSuggestPool = 60
	// maxSuggestNumbers is the longest run of episodes one suggestion names.
	maxSuggestNumbers = 26
)

// Why an episode set is suggested.
const (
	suggestTitle  = "episode_title" // the file name holds the episode's title
	suggestNumber = "same_number"   // the number in the name, in another anime of the franchise
	suggestSingle = "only_episode"  // the anime has one episode
)

// suggestion is an episode set a person might mean that no evidence names.
type suggestion struct {
	Refs   []domain.EpisodeRef `json:"refs"`
	Label  string              `json:"label"`
	Reason string              `json:"reason"`
}

// suggestInput is everything suggestEpisodes reads.
type suggestInput struct {
	name  string // the file's base name
	rel   parse.Result
	pool  []int // anime to consider, the ones the evidence names first
	index *mapping.Index
	meta  map[int]*library.Meta
	taken []candidate
}

func refsID(refs []domain.EpisodeRef) string {
	parts := make([]string, len(refs))
	for i, r := range refs {
		parts[i] = fmt.Sprintf("%d:%s:%d", r.AID, r.Kind, r.Number)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// titleInName reports whether a file's name holds an episode's title. A
// title that says nothing ("Episode 3", a number, the show's own title)
// never counts.
func titleInName(title, name, showTitle string) bool {
	t := parse.NormalizeTitle(title)
	letters := 0
	for _, r := range t {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	if letters < 3 || strings.HasPrefix(t, "episode ") {
		return false
	}
	has := func(text string) bool { return strings.Contains(" "+parse.NormalizeTitle(text)+" ", " "+t+" ") }
	return has(name) && !has(showTitle)
}

// nameNumbers reads the episodes a release name writes and the kind of
// AniDB episode they are. regularOfNonTV is true when they can also be
// regular episodes of an anime that is not a TV series (an OVA's episode 2).
func nameNumbers(p parse.Result) (nums []int, kind domain.EpKind, regularOfNonTV bool) {
	if k, also, ok := identify.KindOf(p.EpisodeKind); ok {
		n := p.KindIndex
		if n == 0 && len(p.Episodes) > 0 && !p.Episodes[0].IsRange() {
			n = p.Episodes[0].Start
		}
		return []int{max(n, 1)}, k, also
	}
	for _, e := range p.Episodes {
		if e.Fraction != "" || e.Start < 1 || e.End-e.Start >= maxSuggestNumbers {
			return nil, "", false
		}
		for n := e.Start; n <= max(e.Start, e.End); n++ {
			nums = append(nums, n)
		}
	}
	if len(nums) > maxSuggestNumbers {
		return nil, "", false
	}
	return nums, domain.KindRegular, false
}

// suggestEpisodes lists episodes a file could be beyond its candidates,
// the likeliest first: ones whose title the file name holds, then the
// number the name writes in each anime of the pool, then anime with a
// single episode. Anime whose own title shares more words with the name
// come first. It decides nothing: a person does.
func suggestEpisodes(in suggestInput) []suggestion {
	type ranked struct {
		suggestion
		rank, pos int
		overlap   float64
	}
	seen := map[string]bool{}
	for _, c := range in.taken {
		seen[refsID(c.Refs)] = true
	}
	words := map[string]bool{}
	for _, w := range strings.Fields(parse.NormalizeTitle(in.rel.Title + " " + in.rel.EpisodeTitle)) {
		words[w] = true
	}
	nums, kind, regularOfNonTV := nameNumbers(in.rel)
	var out []ranked
	for pos, aid := range in.pool {
		rec, ok := in.index.Anime(aid)
		if !ok {
			continue
		}
		var overlap float64
		for _, t := range rec.Titles {
			tw := strings.Fields(parse.NormalizeTitle(t.Value))
			common := 0
			for _, w := range tw {
				if words[w] {
					common++
				}
			}
			if n := len(tw) + len(words); n > 0 {
				overlap = max(overlap, 2*float64(common)/float64(n))
			}
		}
		add := func(rank int, reason string, refs ...domain.EpisodeRef) {
			id := refsID(refs)
			if len(refs) == 0 || seen[id] {
				return
			}
			for _, r := range refs {
				// The confirm refuses an episode the datasets do not know.
				if last := rec.Last[r.Kind]; len(rec.Last) == 0 || r.Number < 1 || r.Number > last {
					return
				}
			}
			seen[id] = true
			out = append(out, ranked{suggestion{refs, identify.RefsLabel(refs), reason}, rank, pos, overlap})
		}
		if m := in.meta[aid]; m != nil {
			keys := make([]library.EpisodeKey, 0, len(m.Episodes))
			for k, e := range m.Episodes {
				if titleInName(e.Title, in.name, in.rel.Title) {
					keys = append(keys, k)
				}
			}
			sort.Slice(keys, func(i, j int) bool {
				if keys[i].Kind != keys[j].Kind {
					return keys[i].Kind < keys[j].Kind
				}
				return keys[i].Number < keys[j].Number
			})
			for _, k := range keys {
				add(0, suggestTitle, domain.EpisodeRef{AID: aid, Kind: k.Kind, Number: k.Number})
			}
		}
		run := func(k domain.EpKind) (refs []domain.EpisodeRef) {
			for _, n := range nums {
				refs = append(refs, domain.EpisodeRef{AID: aid, Kind: k, Number: n})
			}
			return refs
		}
		nonTV := rec.Type != "" && rec.Type != "TV"
		if len(nums) > 0 {
			if regularOfNonTV && nonTV {
				add(1, suggestNumber, run(domain.KindRegular)...)
			}
			add(1, suggestNumber, run(kind)...)
		}
		if rec.Last[domain.KindRegular] == 1 && (len(nums) == 0 || (regularOfNonTV && nonTV)) {
			add(2, suggestSingle, domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: 1})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.overlap != b.overlap {
			return a.overlap > b.overlap
		}
		return a.pos < b.pos
	})
	list := []suggestion{}
	for _, r := range out {
		if len(list) == maxSuggestions {
			break
		}
		list = append(list, r.suggestion)
	}
	return list
}

// evidenceAnime lists the anime an identification's evidence names: the
// candidates' first, then those of ID tags, title matches and the rest.
func evidenceAnime(evidence []db.IdentificationEvidence) []int {
	var aids []int
	seen := map[int]bool{}
	add := func(aid int) {
		if aid > 0 && !seen[aid] {
			seen[aid] = true
			aids = append(aids, aid)
		}
	}
	for _, c := range candidatesOf(evidence) {
		for _, ref := range c.Refs {
			add(ref.AID)
		}
	}
	for _, ev := range evidence {
		var d map[string]json.RawMessage
		if json.Unmarshal([]byte(ev.Detail), &d) != nil {
			continue
		}
		for _, key := range []string{"aid", "aids", "anime"} {
			var one int
			var many []int
			if json.Unmarshal(d[key], &one) == nil {
				add(one)
			} else if json.Unmarshal(d[key], &many) == nil {
				for _, a := range many {
					add(a)
				}
			}
		}
	}
	return aids
}

// reviewHelp adds to an answer of handleCandidates what tells the
// candidates apart: `refs` (one entry per episode a candidate or a
// suggestion names), `anime` (one per anime of those) and `suggestions`.
func (s *Server) reviewHelp(ctx context.Context, out M, ident db.Identification, evidence []db.IdentificationEvidence, named []int,
	data *datasets.Loaded, have map[domain.EpisodeRef]bool) error {
	q := s.app.Store.R()
	asset, err := q.GetAsset(ctx, ident.AssetID)
	if err != nil {
		return err
	}
	root, err := q.GetStorageRoot(ctx, asset.StorageRootID)
	if err != nil {
		return err
	}
	rel := parse.ParsePath(importer.ReleaseName(root, asset.RelPath))
	base := path.Base(asset.RelPath)
	base = strings.TrimSuffix(base, path.Ext(base))

	// The rest of the franchise: by stored relations, and by the TVDB
	// series the datasets put several anime under.
	franchises, err := s.app.FranchiseIDs(ctx)
	if err != nil {
		return err
	}
	pool := append([]int(nil), named...)
	inPool := map[int]bool{}
	groups := map[int]bool{}
	for _, aid := range named {
		inPool[aid] = true
		if g, ok := franchises[aid]; ok {
			groups[g] = true
		}
	}
	var mates []int
	for aid, g := range franchises {
		if groups[g] {
			mates = append(mates, aid)
		}
	}
	for _, aid := range named {
		for _, l := range data.Index.Links(aid) {
			if l.Provider == "tvdb" && l.ObjKind == mapping.ObjSeries {
				mates = append(mates, data.Index.AnimeByExternalKind(l.Provider, l.ObjKind, l.ExternalID)...)
			}
		}
	}
	sort.Ints(mates)
	for _, aid := range mates {
		if !inPool[aid] && len(pool) < maxSuggestPool {
			inPool[aid] = true
			pool = append(pool, aid)
		}
	}
	cands := candidatesOf(evidence)
	// The anime below are the pool's and the candidates'.
	asked := append([]int(nil), pool...)
	for _, c := range cands {
		for _, r := range c.Refs {
			asked = append(asked, r.AID)
		}
	}
	meta, err := s.app.MergedMetaOf(ctx, asked)
	if err != nil {
		return err
	}
	suggestions := suggestEpisodes(suggestInput{name: base, rel: rel, pool: pool, index: data.Index, meta: meta, taken: cands})

	var refs []domain.EpisodeRef
	wanted := map[domain.EpisodeRef]int{} // the AniDB episode ID, 0 while unknown
	wantedAnime := map[int]bool{}
	var aids []int
	collect := func(list []domain.EpisodeRef) {
		for _, r := range list {
			if _, dup := wanted[r]; !dup {
				wanted[r] = 0
				refs = append(refs, r)
			}
			if !wantedAnime[r.AID] {
				wantedAnime[r.AID] = true
				aids = append(aids, r.AID)
			}
		}
	}
	for _, c := range cands {
		collect(c.Refs)
	}
	for _, c := range suggestions {
		collect(c.Refs)
	}
	for _, e := range data.Effective.Episodes {
		if _, ok := wanted[e.Ref]; ok && e.EID > 0 {
			wanted[e.Ref] = e.EID
		}
	}
	refItems := []M{}
	for _, r := range refs {
		var e library.EpisodeMeta
		if m := meta[r.AID]; m != nil {
			e = m.Episodes[library.EpisodeKey{Kind: r.Kind, Number: r.Number}]
		}
		item := M{"aid": r.AID, "kind": r.Kind, "number": r.Number, "label": r.Label(), "title": optStr(e.Title), "air_date": optStr(e.AirDate),
			"length_minutes": nil, "anidb_eid": nil, "in_library": have[r], "title_in_name": titleInName(e.Title, base, rel.Title)}
		if e.Runtime > 0 {
			item["length_minutes"] = e.Runtime
		}
		if eid := e.EID; eid > 0 {
			item["anidb_eid"] = eid
		} else if eid := wanted[r]; eid > 0 {
			item["anidb_eid"] = eid
		}
		refItems = append(refItems, item)
	}
	cached, err := s.app.CachedPosters(ctx, meta)
	if err != nil {
		return err
	}
	animeItems := []M{}
	for _, aid := range aids {
		rec, _ := data.Index.Anime(aid)
		item := M{"aid": aid, "title": mainTitle(rec), "type": rec.Type, "year": rec.Year, "start_date": nil, "episode_count": nil, "poster_url": nil}
		if n := rec.Last[domain.KindRegular]; n > 0 {
			item["episode_count"] = n
		}
		if m := meta[aid]; m != nil {
			if m.Title != "" {
				item["title"] = m.Title
			}
			item["start_date"] = optStr(m.StartDate)
			if app.FirstCachedPoster(m, cached) != "" {
				item["poster_url"] = fmt.Sprintf("%s/catalog/%d/poster", Prefix, aid)
			}
		}
		animeItems = append(animeItems, item)
	}
	out["refs"], out["anime"], out["suggestions"] = refItems, animeItems, suggestions
	return nil
}

// mainTitle is an anime's main title in the datasets, else any title.
func mainTitle(rec domain.AnimeRecord) string {
	title := ""
	for _, t := range rec.Titles {
		if t.Type == "main" || title == "" {
			title = t.Value
		}
	}
	return title
}
