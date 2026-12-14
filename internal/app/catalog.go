package app

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/mapping"
)

// The catalogue search is how a person finds an anime to add: by any title
// Kura knows, by an AniDB ID or address, and, when asked, by AniList's own
// search, whose answers are turned into AniDB anime through the mapping
// datasets. It never decides anything: it lists, and the person chooses.

const (
	// catalogMemoAge is how long the answer to one AniList search is
	// reused; the records themselves stay in the SQL cache much longer.
	catalogMemoAge = 10 * time.Minute
	// catalogMemoSize bounds the remembered searches.
	catalogMemoSize = 200
	// catalogOnlineLimit is how many results one AniList search asks for.
	catalogOnlineLimit = 15
	// rankOnline is the rank of an AniList result whose titles do not
	// match the query by the local rules: AniList found it by a title Kura
	// was not given.
	rankOnline = 5
)

// CatalogHit is one AniDB anime a catalogue search found.
type CatalogHit struct {
	AID int `json:"aid"`
	// Title is the title that matched, as its source wrote it.
	Title string `json:"matched_title"`
	// Rank orders the hits: 0 is the whole title, 5 an AniList result no
	// title Kura knows matches (identify.TitleHit has the ranks below).
	Rank int `json:"rank"`
	// Via is "id" (an AniDB ID or address), "title" (Kura's own titles) or
	// "anilist" (AniList's search).
	Via       string `json:"via"`
	AniListID int    `json:"anilist_id,omitempty"`
}

// CatalogUnmapped is an AniList result the mapping datasets tie to no
// AniDB anime. Kura cannot add it: everything it does is in AniDB terms.
type CatalogUnmapped struct {
	AniListID int    `json:"anilist_id"`
	Title     string `json:"title"`
	Format    string `json:"format"`
	Year      int    `json:"year"`
}

// CatalogResult is the answer to a catalogue search.
type CatalogResult struct {
	Hits []CatalogHit `json:"-"`
	// Online is "not_asked", "disabled" (AniList is switched off),
	// "fetched", "remembered" (the same search was answered within ten
	// minutes) or "error".
	Online      string            `json:"state"`
	OnlineError string            `json:"error,omitempty"`
	Unmapped    []CatalogUnmapped `json:"unmapped"`
}

type catalogMemo struct {
	mu sync.Mutex
	m  map[string]catalogMemoEntry
}

type catalogMemoEntry struct {
	at  time.Time
	ids []int
}

// anidbAddress matches an AniDB anime address or a bare AID.
var anidbAddress = regexp.MustCompile(`^(?:https?://)?(?:www\.)?anidb\.net/(?:anime/|a|perl-bin/animedb\.pl\?show=anime&aid=)(\d{1,7})\b|^(\d{1,7})$`)

// anilistAddress matches an AniList anime address.
var anilistAddress = regexp.MustCompile(`^(?:https?://)?(?:www\.)?anilist\.co/anime/(\d{1,7})\b`)

// SearchCatalog finds AniDB anime for a text a person typed. online asks
// AniList as well, through its polite client; its records go to the SQL
// cache, and the same search within ten minutes is not sent again.
func (a *App) SearchCatalog(ctx context.Context, text string, online bool, limit int) (CatalogResult, error) {
	res := CatalogResult{Online: "not_asked", Unmapped: []CatalogUnmapped{}}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	data, titles, err := a.Data(ctx)
	if err != nil {
		return res, err
	}
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > 200 {
		text = string(r[:200])
	}
	best := map[int]CatalogHit{}
	keep := func(h CatalogHit) {
		if old, ok := best[h.AID]; ok && old.Rank <= h.Rank {
			if old.AniListID == 0 {
				old.AniListID = h.AniListID
				best[h.AID] = old
			}
			return
		}
		best[h.AID] = h
	}
	mainTitle := func(aid int) string {
		if rec, ok := data.Index.Anime(aid); ok {
			for _, t := range rec.Titles {
				if t.Type == "main" {
					return t.Value
				}
			}
			if len(rec.Titles) > 0 {
				return rec.Titles[0].Value
			}
		}
		return ""
	}

	// An address or an ID names one anime and nothing else is searched.
	if m := anidbAddress.FindStringSubmatch(text); m != nil {
		id := m[1] + m[2]
		if aid, err := strconv.Atoi(id); err == nil && aid > 0 {
			if _, ok := data.Index.Anime(aid); ok {
				res.Hits = []CatalogHit{{AID: aid, Title: mainTitle(aid), Via: "id"}}
			}
		}
		return res, nil
	}
	if m := anilistAddress.FindStringSubmatch(text); m != nil {
		id, _ := strconv.Atoi(m[1])
		for _, aid := range data.Index.AnimeByExternalKind("anilist", mapping.ObjAnime, strconv.Itoa(id)) {
			keep(CatalogHit{AID: aid, Title: mainTitle(aid), Via: "id", AniListID: id})
		}
		res.Hits = sortHits(best, limit)
		return res, nil
	}

	for _, h := range titles.Search(text, limit) {
		keep(CatalogHit{AID: h.AID, Title: h.Title, Rank: h.Rank, Via: "title"})
	}
	if online {
		media, state, err := a.searchAniList(ctx, text)
		res.Online = state
		if err != nil {
			res.OnlineError = err.Error()
		}
		// AniList's titles are ranked by the same rules as Kura's own, so
		// that an exact English title AniList knows ranks with one Kura
		// knows.
		var recs []domain.AnimeRecord
		byAniList := map[int][]int{}
		for _, m := range media {
			aids := data.Index.AnimeByExternalKind("anilist", mapping.ObjAnime, strconv.Itoa(m.ID))
			if len(aids) == 0 {
				res.Unmapped = append(res.Unmapped, CatalogUnmapped{AniListID: m.ID, Title: aniListTitle(m), Format: m.Format, Year: m.StartDate.Year})
				continue
			}
			byAniList[m.ID] = aids
			recs = append(recs, domain.AnimeRecord{AID: m.ID, Titles: aniListTitles(m)})
		}
		ranked := map[int]identify.TitleHit{}
		for _, h := range identify.NewTitleIndex(recs).Search(text, 0) {
			ranked[h.AID] = h
		}
		for _, m := range media {
			for _, aid := range byAniList[m.ID] {
				h := CatalogHit{AID: aid, Title: aniListTitle(m), Rank: rankOnline, Via: "anilist", AniListID: m.ID}
				if r, ok := ranked[m.ID]; ok {
					h.Title, h.Rank = r.Title, r.Rank
				}
				keep(h)
			}
		}
	}
	res.Hits = sortHits(best, limit)
	return res, nil
}

func sortHits(best map[int]CatalogHit, limit int) []CatalogHit {
	out := make([]CatalogHit, 0, len(best))
	for _, h := range best {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Rank != b.Rank {
			return a.Rank < b.Rank
		}
		if len(a.Title) != len(b.Title) {
			return len(a.Title) < len(b.Title)
		}
		return a.AID < b.AID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// searchAniList asks AniList, or remembers the answer of the same search
// asked within catalogMemoAge.
func (a *App) searchAniList(ctx context.Context, text string) ([]*anilist.Media, string, error) {
	if al, _ := a.MetadataSources(ctx); !al {
		return nil, "disabled", nil
	}
	key := strings.ToLower(strings.Join(strings.Fields(text), " "))
	// Two letters ask AniList for half its catalogue.
	if len([]rune(key)) < 3 {
		return nil, "not_asked", nil
	}
	c := a.metaClients(ctx).anilist
	now := a.Store.Clock()
	a.catalog.mu.Lock()
	e, ok := a.catalog.m[key]
	a.catalog.mu.Unlock()
	if ok && now.Sub(e.at) < catalogMemoAge {
		got, err := c.Media(ctx, e.ids, false)
		if err == nil {
			out := make([]*anilist.Media, 0, len(e.ids))
			for _, id := range e.ids {
				if m := got[id]; m != nil {
					out = append(out, m)
				}
			}
			return out, "remembered", nil
		}
	}
	media, err := c.Search(ctx, text, catalogOnlineLimit)
	if err != nil {
		if errors.Is(err, anilist.ErrDisabled) {
			return nil, "disabled", nil
		}
		if ctx.Err() != nil {
			return nil, "error", ctx.Err()
		}
		return media, "error", err
	}
	ids := make([]int, 0, len(media))
	for _, m := range media {
		ids = append(ids, m.ID)
	}
	a.catalog.mu.Lock()
	if a.catalog.m == nil {
		a.catalog.m = map[string]catalogMemoEntry{}
	}
	if len(a.catalog.m) >= catalogMemoSize {
		for k, v := range a.catalog.m {
			if now.Sub(v.at) >= catalogMemoAge || len(a.catalog.m) >= catalogMemoSize {
				delete(a.catalog.m, k)
			}
		}
	}
	a.catalog.m[key] = catalogMemoEntry{at: now, ids: ids}
	a.catalog.mu.Unlock()
	return media, "fetched", nil
}

func aniListTitle(m *anilist.Media) string {
	for _, v := range []string{m.Title.English, m.Title.Romaji, m.Title.Native} {
		if v != "" {
			return v
		}
	}
	return "AniList " + strconv.Itoa(m.ID)
}

func aniListTitles(m *anilist.Media) []domain.Title {
	var out []domain.Title
	for _, v := range append([]string{m.Title.English, m.Title.Romaji, m.Title.Native}, m.Synonyms...) {
		if v != "" {
			out = append(out, domain.Title{Type: "main", Value: v})
		}
	}
	return out
}
