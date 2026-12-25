package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/artwork"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/tmdb"
	"github.com/crowquillx/kura/internal/worker"
)

// Settings of the metadata sources that need no account.
const (
	SettingAniListEnabled     = "metadata.anilist.enabled"
	SettingAniZipEnabled      = "metadata.anizip.enabled"
	SettingMetadataImages     = "metadata.images"
	SettingEpisodeThumbnails  = "metadata.episode_thumbnails"
	SettingFranchiseRelations = "metadata.franchise_relations"
	// SettingSourceOrder is the order the metadata sources are read in:
	// for each field the first source in the list that has a value
	// supplies it (ADR 0023).
	SettingSourceOrder = "metadata.source_order"
)

// Names of the metadata sources in SettingSourceOrder.
const (
	MetaSourceAniZip  = "anizip"
	MetaSourceAniList = "anilist"
	MetaSourceAniDB   = "anidb"
)

// DefaultSourceOrder puts ani.zip first and AniDB last: AniDB fills what
// the other two leave empty.
var DefaultSourceOrder = []string{MetaSourceAniZip, MetaSourceAniList, MetaSourceAniDB}

// DefaultFranchiseRelations are the AniList relation types that tie two
// anime into one franchise. They are the counterparts of the AniDB types in
// FranchiseRelations, which in turn are what Shoko's automatic grouping
// keeps when it leaves out "same setting", "character" and "other" (that
// default is from recollection of Shoko's settings; the plugin Kura mirrors
// reads Shoko's groups and never sees a relation type). SPIN_OFF, CHARACTER
// and OTHER are left out: on AniList they connect works that share a world
// or a cast member.
var DefaultFranchiseRelations = []string{"PREQUEL", "SEQUEL", "PARENT", "SIDE_STORY", "ALTERNATIVE", "SUMMARY", "COMPILATION"}

// Provenance names of the sources.
const (
	SourceAniDB   = "anidb"
	SourceAniList = "anilist"
	SourceAniZip  = "ani.zip"
	SourceDataset = "dataset"
)

// Job kinds of this file.
const (
	KindMetadataRefresh = "metadata_refresh"
	KindMetadataImages  = "metadata_images"
)

const (
	// MetadataRefreshInterval is how often the scheduler looks for anime
	// whose metadata is due.
	MetadataRefreshInterval = 30 * time.Minute
	MetadataImagesInterval  = 15 * time.Minute
	// metadataBatch bounds one scheduled run.
	metadataBatch = 40
	// metadataBudget bounds the time a run that a publish waits for may
	// take: a publish never waits longer than this on metadata.
	metadataBudget = 3 * time.Minute
	imagesBudget   = 4 * time.Minute
	// An airing anime is refreshed daily, and soon after its next episode
	// airs when that comes first, but never inside the twelve hours in
	// which AniList's and ani.zip's clients answer from their cache
	// whatever is asked (anilist.MinAge, anizip.MinAge).
	airingRefreshAge   = 24 * time.Hour
	airingRefreshFloor = 12 * time.Hour
	airedRefreshAfter  = 2 * time.Hour
	finishedRefreshAge = 30 * 24 * time.Hour
	failedRefreshAge   = 6 * time.Hour
	imageMaxAttempts   = 3
)

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: SettingAniListEnabled, Type: "bool", Default: true,
			Description: "Ask AniList's public GraphQL API (graphql.anilist.co, no account) for titles, descriptions, dates, covers, genres, studios and the relations that group anime into franchises. Off sends nothing; what is already stored stays in use."},
		SettingDef{Key: SettingAniZipEnabled, Type: "bool", Default: true,
			Description: "Ask ani.zip (api.ani.zip) for episode titles, air dates, overviews and stills. It is an unofficial, undocumented community service with no published terms. Off sends nothing; what is already stored stays in use."},
		SettingDef{Key: SettingSourceOrder, Type: "source_list", Default: DefaultSourceOrder,
			Description: "The order the metadata sources (anizip, anilist, anidb) are read in, for titles, descriptions, dates, images and everything about an episode: for each field the first source in the list that has a value supplies it, so a later source fills only what the earlier ones leave empty. A source left out is read after the ones named. Tags come from AniDB whatever the order. With anizip ahead of anidb, the AniDB metadata backfill takes the anime ani.zip already covers last. It takes effect at the next publish or metadata refresh; images a new order prefers are queued for download at once."},
		SettingDef{Key: SettingMetadataImages, Type: "bool", Default: true,
			Description: "Download posters, backdrops and banners named by the metadata sources into Kura's image cache and publish them as regular files."},
		SettingDef{Key: SettingEpisodeThumbnails, Type: "bool", Default: true,
			Description: "Also download a still for each episode the library holds and publish it as <episode>-thumb.<ext>. Needs metadata.images."},
		SettingDef{Key: SettingFranchiseRelations, Type: "word_list", Default: DefaultFranchiseRelations,
			Description: "AniList relation types that put two anime into one franchise. Anime already placed in a show stay there when this changes."},
	)
	JobKinds = append(JobKinds, KindMetadataImages, KindMetadataRefresh)
	sort.Strings(JobKinds)
}

// MetadataServices names the services the metadata clients talk to. The
// zero value is "none": every client is then disabled, whatever the
// settings say. The command line passes DefaultMetadataServices; tests pass
// the addresses of their fakes or nothing.
type MetadataServices struct {
	AniListEndpoint string
	// AniListAuthorizeURL and AniListTokenURL are AniList's OAuth
	// endpoints, for the account integration. Empty, no account can be
	// connected.
	AniListAuthorizeURL string
	AniListTokenURL     string
	AniZipURL           string
	// AniZipFilesURL is ani.zip's file-record API. Empty, the file channel
	// is off whatever the settings say; set, the setting
	// metadata.anizip.files_url may name another host.
	AniZipFilesURL string
	// ImageHosts is the allow-list of image hosts; nil means
	// artwork.DefaultHosts.
	ImageHosts []string
	// Tune adjusts the clients as they are built. Tests use it to remove
	// rate-limit waits and to trust a fake's certificate.
	Tune func(*anilist.Client, *anizip.Client, *artwork.Cache)
	// TMDBURL is TMDB's API and TMDBImageBase its image host (empty means
	// tmdb.DefaultImageBase). Empty TMDBURL, TMDB is never asked, whatever
	// the settings say; it is also off until an operator enters a key.
	TMDBURL       string
	TMDBImageBase string
	// TuneTMDB adjusts the TMDB client as it is built.
	TuneTMDB func(*tmdb.Client)
}

// DefaultMetadataServices are the real services.
func DefaultMetadataServices() MetadataServices {
	return MetadataServices{AniListEndpoint: anilist.DefaultEndpoint, AniListAuthorizeURL: anilist.DefaultAuthorizeURL, AniListTokenURL: anilist.DefaultTokenURL,
		AniZipURL: anizip.DefaultBaseURL, AniZipFilesURL: anizip.DefaultFilesURL, TMDBURL: tmdb.DefaultBaseURL}
}

type metaClients struct {
	anilist *anilist.Client
	anizip  *anizip.Client
	images  *artwork.Cache
}

type metaState struct {
	once    sync.Once
	clients *metaClients
	// swept is the image settings (sourceOrder, images, stills) the last
	// QueueMissingImages ran under; "" before the first run.
	sweptMu sync.Mutex
	swept   string
}

type anilistCache struct{ st *store.Store }

func (c anilistCache) Get(ctx context.Context, id int) (anilist.Entry, bool, error) {
	r, err := c.st.Q().GetAniListMedia(ctx, int64(id))
	if errors.Is(err, sql.ErrNoRows) {
		return anilist.Entry{}, false, nil
	}
	if err != nil {
		return anilist.Entry{}, false, err
	}
	at, err := store.ParseTime(r.FetchedAt)
	if err != nil {
		return anilist.Entry{}, false, nil
	}
	return anilist.Entry{ID: id, FetchedAt: at, NotFound: r.NotFound != 0, Body: []byte(r.Body)}, true, nil
}

func (c anilistCache) Put(ctx context.Context, e anilist.Entry) error {
	body := string(e.Body)
	if body == "" {
		body = "{}"
	}
	return c.st.Q().UpsertAniListMedia(ctx, db.UpsertAniListMediaParams{ID: int64(e.ID), FetchedAt: store.FormatTime(e.FetchedAt), NotFound: store.Bool(e.NotFound), Body: body})
}

type anizipCache struct{ st *store.Store }

func (c anizipCache) Get(ctx context.Context, aid int) (anizip.Entry, bool, error) {
	r, err := c.st.Q().GetAniZipCache(ctx, int64(aid))
	if errors.Is(err, sql.ErrNoRows) {
		return anizip.Entry{}, false, nil
	}
	if err != nil {
		return anizip.Entry{}, false, err
	}
	at, err := store.ParseTime(r.FetchedAt)
	if err != nil {
		return anizip.Entry{}, false, nil
	}
	return anizip.Entry{AID: aid, FetchedAt: at, NotFound: r.NotFound != 0, Finished: r.Finished != 0, Body: []byte(r.Body)}, true, nil
}

func (c anizipCache) Put(ctx context.Context, e anizip.Entry) error {
	body := string(e.Body)
	if body == "" {
		body = "{}"
	}
	return c.st.Q().UpsertAniZipCache(ctx, db.UpsertAniZipCacheParams{Aid: int64(e.AID), FetchedAt: store.FormatTime(e.FetchedAt),
		NotFound: store.Bool(e.NotFound), Finished: store.Bool(e.Finished), Body: body})
}

// metaClients builds the metadata clients once. Whether a client may send
// anything is decided per call from the settings.
func (a *App) metaClients(ctx context.Context) *metaClients {
	a.meta.once.Do(func() {
		svc := a.opts.Metadata
		allowPrivate := a.SettingBool(ctx, SettingAllowPrivate)
		count := func(integration string) func(int, error) {
			return func(status int, err error) {
				outcome := "ok"
				if err != nil || status >= 400 || status == 0 {
					outcome = "error"
				}
				a.CountOutbound(integration, outcome)
			}
		}
		c := &metaClients{
			anilist: anilist.New(anilist.Config{Endpoint: svc.AniListEndpoint, AllowPrivate: allowPrivate, OnRequest: count("anilist")}, anilistCache{a.Store}),
			anizip:  anizip.New(anizip.Config{BaseURL: svc.AniZipURL, AllowPrivate: allowPrivate, OnRequest: count("anizip")}, anizipCache{a.Store}),
			images: artwork.New(artwork.Config{Dir: filepath.Join(a.DataDir, "images"), Hosts: svc.ImageHosts, AllowPrivate: allowPrivate,
				OnRequest: count("images")}),
		}
		clock := a.Store.Clock
		c.anilist.HTTP.Now, c.anizip.HTTP.Now = clock, clock
		if svc.Tune != nil {
			svc.Tune(c.anilist, c.anizip, c.images)
		}
		a.meta.clients = c
	})
	return a.meta.clients
}

// MetadataSources reports which sources may be asked now.
func (a *App) MetadataSources(ctx context.Context) (aniList, aniZip bool) {
	c := a.metaClients(ctx)
	return c.anilist.Enabled() && a.SettingBool(ctx, SettingAniListEnabled), c.anizip.Enabled() && a.SettingBool(ctx, SettingAniZipEnabled)
}

// franchiseRelations reads the relation types that form a franchise.
func (a *App) franchiseRelations(ctx context.Context) map[string]bool {
	list, _ := a.settingValue(ctx, SettingFranchiseRelations).([]string)
	out := map[string]bool{}
	for _, r := range list {
		out[strings.ToUpper(r)] = true
	}
	return out
}

// animeLinks returns the AniList IDs an AniDB anime is tied to: from the
// mapping datasets, else what ani.zip said (stored in metadata_state).
func animeLinks(data *datasets.Loaded, aid int) []int {
	if data == nil {
		return nil
	}
	var ids []int
	seen := map[int]bool{}
	for _, l := range data.Index.Links(aid) {
		if l.Provider != "anilist" {
			continue
		}
		if id, err := strconv.Atoi(l.ExternalID); err == nil && id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	return ids
}

func decodeIDs(raw string) []int {
	var ids []int
	_ = json.Unmarshal([]byte(raw), &ids)
	return ids
}

// anilistStatus maps AniList's status to the three words the sidecars use.
func anilistStatus(s string) string {
	switch s {
	case "FINISHED", "CANCELLED":
		return "Ended"
	case "RELEASING", "HIATUS":
		return "Continuing"
	case "NOT_YET_RELEASED":
		return "Upcoming"
	}
	return ""
}

func anilistFacts(m *anilist.Media) library.Facts {
	f := library.Facts{Source: SourceAniList, Titles: map[string]string{"en": m.Title.English, "x-jat": m.Title.Romaji, "ja": m.Title.Native},
		Plot: library.StripHTML(m.Description), StartDate: m.StartDate.String(), EndDate: m.EndDate.String(), Status: anilistStatus(m.Status),
		Genres: m.Genres, PosterURL: m.CoverImage.ExtraLarge, BannerURL: m.BannerImage}
	if f.PosterURL == "" {
		f.PosterURL = m.CoverImage.Large
	}
	for _, s := range m.Studios.Nodes {
		if s.Name != "" {
			f.Studios = append(f.Studios, s.Name)
		}
	}
	score := m.AverageScore
	if score == 0 {
		score = m.MeanScore
	}
	f.Rating = float64(score) / 10
	return f
}

func anizipFacts(m *anizip.Mapping) library.Facts {
	f := library.Facts{Source: SourceAniZip, Titles: m.Titles, PosterURL: m.Image("Poster"), FanartURL: m.Image("Fanart"), BannerURL: m.Image("Banner"), LogoURL: m.Image("Clearlogo"),
		Episodes: map[library.EpisodeKey]library.EpisodeFacts{}}
	for _, e := range m.Episodes {
		f.Episodes[library.EpisodeKey{Kind: domain.EpKind(e.Kind), Number: e.Number}] = library.EpisodeFacts{EID: e.AniDBEID, Titles: e.Titles,
			AirDate: e.AirDate, Plot: library.StripHTML(e.Overview), Runtime: e.Runtime, ThumbURL: e.Image}
	}
	return f
}

// externalMeta is the stored AniList and ani.zip data, read once.
type externalMeta struct {
	media  map[int]*anilist.Media  // by AniList ID
	zip    map[int]*anizip.Mapping // by AniDB ID
	links  map[int][]int           // AniDB ID -> AniList IDs
	states map[int]db.MetadataState
	// tmdb holds the stored TMDB series by ID, and tmdbc builds their
	// image URLs; tmdbc is nil when no TMDB data is read.
	tmdb  map[int]*tmdb.Series
	tmdbc *tmdb.Client
}

// loadExternal reads everything the metadata sources have stored. It sends
// nothing.
func (a *App) loadExternal(ctx context.Context) (*externalMeta, error) {
	q := a.Store.Q()
	ext := &externalMeta{media: map[int]*anilist.Media{}, zip: map[int]*anizip.Mapping{}, links: map[int][]int{}, states: map[int]db.MetadataState{}}
	rows, err := q.ListAniListMedia(ctx)
	if err != nil {
		return nil, err
	}
	ext.addAniList(rows)
	zrows, err := q.ListAniZipCache(ctx)
	if err != nil {
		return nil, err
	}
	ext.addAniZip(zrows)
	if ext.tmdb, err = a.loadTMDB(ctx); err != nil {
		return nil, err
	}
	if len(ext.tmdb) > 0 {
		ext.tmdbc = a.tmdbClient(ctx)
	}
	states, err := q.ListMetadataState(ctx)
	if err != nil {
		return nil, err
	}
	ext.addStates(states)
	return ext, nil
}

// loadExternalOf is loadExternal for some anime: it reads and decodes only
// what the sources have stored for them. A page that shows one anime, or
// fifty, does not pay for the whole library. layers answers for these
// anime as it does after loadExternal.
func (a *App) loadExternalOf(ctx context.Context, data *datasets.Loaded, aids []int) (*externalMeta, error) {
	q, list := a.Store.R(), store.JSONList(aids)
	ext := &externalMeta{media: map[int]*anilist.Media{}, zip: map[int]*anizip.Mapping{}, links: map[int][]int{}, states: map[int]db.MetadataState{}}
	states, err := q.ListMetadataStateIn(ctx, list)
	if err != nil {
		return nil, err
	}
	ext.addStates(states)
	zrows, err := q.ListAniZipCacheIn(ctx, list)
	if err != nil {
		return nil, err
	}
	ext.addAniZip(zrows)
	var media, series []int
	for _, aid := range aids {
		media = append(media, ext.linksOf(data, aid)...)
		if id, _ := tmdbTarget(data, aid); id > 0 {
			series = append(series, id)
		}
	}
	rows, err := q.ListAniListMediaIn(ctx, store.JSONList(media))
	if err != nil {
		return nil, err
	}
	ext.addAniList(rows)
	srows, err := q.ListTMDBSeriesIn(ctx, store.JSONList(series))
	if err != nil {
		return nil, err
	}
	if ext.tmdb = parseTMDB(srows); len(ext.tmdb) > 0 {
		ext.tmdbc = a.tmdbClient(ctx)
	}
	return ext, nil
}

func (ext *externalMeta) addAniList(rows []db.AnilistMedium) {
	for _, r := range rows {
		if m, err := anilist.Decode([]byte(r.Body)); err == nil && m.ID > 0 {
			ext.media[m.ID] = m
		}
	}
}

func (ext *externalMeta) addAniZip(rows []db.AnizipCache) {
	for _, r := range rows {
		if m, err := anizip.Parse([]byte(r.Body)); err == nil {
			ext.zip[int(r.Aid)] = m
		}
	}
}

func (ext *externalMeta) addStates(rows []db.MetadataState) {
	for _, s := range rows {
		ext.states[int(s.Aid)] = s
		if ids := decodeIDs(s.AnilistIds); len(ids) > 0 {
			ext.links[int(s.Aid)] = ids
		}
	}
}

// linksOf returns the AniList IDs of an anime: the stored resolution, else
// the datasets' links.
func (ext *externalMeta) linksOf(data *datasets.Loaded, aid int) []int {
	if ids := ext.links[aid]; len(ids) > 0 {
		return ids
	}
	return animeLinks(data, aid)
}

// primary picks the AniList record that stands for an AniDB anime when it
// is tied to several: the one that started first, then the lowest ID.
func (ext *externalMeta) primary(ids []int) *anilist.Media {
	var best *anilist.Media
	for _, id := range ids {
		m := ext.media[id]
		if m == nil {
			continue
		}
		if best == nil {
			best = m
			continue
		}
		a, b := m.StartDate.String(), best.StartDate.String()
		if (a != "" && (b == "" || a < b)) || (a == b && m.ID < best.ID) {
			best = m
		}
	}
	return best
}

// sourceOrder reads the order of the metadata sources. Every source is in
// the result: one the setting leaves out follows the ones it names.
func (a *App) sourceOrder(ctx context.Context) []string {
	list, _ := a.settingValue(ctx, SettingSourceOrder).([]string)
	return completeSourceOrder(list)
}

func completeSourceOrder(list []string) []string {
	out := make([]string, 0, len(DefaultSourceOrder))
	seen := map[string]bool{}
	for _, s := range append(append([]string(nil), list...), DefaultSourceOrder...) {
		if !seen[s] && (s == MetaSourceAniZip || s == MetaSourceAniList || s == MetaSourceAniDB) {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// sourceAhead reports whether source a is read before source b.
func sourceAhead(order []string, a, b string) bool {
	for _, s := range order {
		switch s {
		case a:
			return true
		case b:
			return false
		}
	}
	return false
}

// orderLayers puts what AniList and ani.zip say about one anime where the
// source order wants it relative to AniDB's stored metadata: before holds
// the sources read ahead of AniDB, after the ones read behind it. A source
// that says nothing (nil) is left out.
func orderLayers(order []string, aniList *anilist.Media, zip *anizip.Mapping) (before, after []library.Facts) {
	dst := &before
	for _, s := range order {
		switch s {
		case MetaSourceAniDB:
			dst = &after
		case MetaSourceAniList:
			if aniList != nil {
				*dst = append(*dst, anilistFacts(aniList))
			}
		case MetaSourceAniZip:
			if zip != nil {
				*dst = append(*dst, anizipFacts(zip))
			}
		}
	}
	return before, after
}

// layers returns what AniList and ani.zip say about one anime, split
// around AniDB's place in the source order, and TMDB's season posters
// last: no other source has them.
func (ext *externalMeta) layers(data *datasets.Loaded, aid int, order []string) (before, after []library.Facts) {
	before, after = orderLayers(order, ext.primary(ext.linksOf(data, aid)), ext.zip[aid])
	if ext.tmdbc != nil {
		if f, ok := tmdbFacts(ext.tmdbc, data, ext.tmdb, aid); ok {
			after = append(after, f)
		}
	}
	return before, after
}

// mergeExternal merges the stored AniList and ani.zip data into the
// planner's inputs, in the order of metadata.source_order (ani.zip, AniList,
// AniDB unless the operator changed it): per field the first source that
// has a value supplies it. The dataset title is last, whatever the order.
// An anime no source knows keeps a nil Meta.
func (a *App) mergeExternal(ctx context.Context, in *library.Inputs, data *datasets.Loaded) (*externalMeta, error) {
	ext, err := a.loadExternal(ctx)
	if err != nil {
		return nil, err
	}
	order, err := library.TitleOrder(ctx, a.Store)
	if err != nil {
		return nil, err
	}
	sources := a.sourceOrder(ctx)
	for i := range in.Anime {
		an := &in.Anime[i]
		if an.AID == 0 {
			continue
		}
		before, after := ext.layers(data, an.AID, sources)
		if len(before)+len(after) == 0 {
			if an.Meta != nil {
				an.Meta = library.Merge(an.Meta, order)
			}
			continue
		}
		after = append(after, library.Facts{Source: SourceDataset, Titles: map[string]string{"x-jat": an.Title, "ja": an.OriginalTitle}})
		an.Meta = library.MergeOrdered(an.Meta, order, before, after)
	}
	return ext, nil
}

// MergedShows returns the merged metadata of every anime, by AniDB ID,
// without what ani.zip and TMDB say. For the plot, the dates, the status,
// the genres and the studios that is no loss: neither states any of them,
// and an anime only they describe is not in the result. ani.zip's replies
// hold every episode, and decoding them all takes a second or more on a
// large library. Only the reply of an anime nothing else is stored for is
// read, because an AniList record counts only for an anime Kura asked about.
func (a *App) MergedShows(ctx context.Context) (map[int]*library.Meta, error) {
	base, err := library.LoadMeta(ctx, a.Store)
	if err != nil {
		return nil, err
	}
	q := a.Store.R()
	ext := &externalMeta{media: map[int]*anilist.Media{}, zip: map[int]*anizip.Mapping{}, links: map[int][]int{}, states: map[int]db.MetadataState{}}
	rows, err := q.ListAniListMedia(ctx)
	if err != nil {
		return nil, err
	}
	ext.addAniList(rows)
	states, err := q.ListMetadataState(ctx)
	if err != nil {
		return nil, err
	}
	ext.addStates(states)
	zipped, err := q.ListAniZipAIDs(ctx)
	if err != nil {
		return nil, err
	}
	var only []int
	for _, aid := range zipped {
		if _, ok := ext.states[int(aid)]; !ok && base[int(aid)] == nil {
			only = append(only, int(aid))
		}
	}
	if len(only) > 0 {
		zrows, err := q.ListAniZipCacheIn(ctx, store.JSONList(only))
		if err != nil {
			return nil, err
		}
		ext.addAniZip(zrows)
	}
	return a.mergeAll(ctx, base, ext, a.dataOrNil(ctx))
}

// MergedMetaOf returns the merged metadata of the anime given, by AniDB ID,
// without images; an anime nothing is stored for is not in the result. It
// reads the stored AniDB, AniList, ani.zip and TMDB data of these anime and
// no others, and sends nothing. There is no function for the whole library
// on purpose: a request pays for what it shows.
func (a *App) MergedMetaOf(ctx context.Context, aids []int) (map[int]*library.Meta, error) {
	base, err := library.LoadMetaOf(ctx, a.Store, aids)
	if err != nil {
		return nil, err
	}
	data := a.dataOrNil(ctx)
	ext, err := a.loadExternalOf(ctx, data, aids)
	if err != nil {
		return nil, err
	}
	return a.mergeAll(ctx, base, ext, data)
}

// dataOrNil returns the loaded mapping datasets, nil when there are none.
func (a *App) dataOrNil(ctx context.Context) *datasets.Loaded {
	if d, _, err := a.Data(ctx); err == nil {
		return d
	}
	return nil
}

// mergeAll merges what was loaded, for every anime that has AniDB
// metadata, a metadata state or a reply of ani.zip.
func (a *App) mergeAll(ctx context.Context, base map[int]*library.Meta, ext *externalMeta, data *datasets.Loaded) (map[int]*library.Meta, error) {
	order, err := library.TitleOrder(ctx, a.Store)
	if err != nil {
		return nil, err
	}
	aids := map[int]bool{}
	for aid := range base {
		aids[aid] = true
	}
	for aid := range ext.states {
		aids[aid] = true
	}
	for aid := range ext.zip {
		aids[aid] = true
	}
	out := map[int]*library.Meta{}
	sources := a.sourceOrder(ctx)
	for aid := range aids {
		before, after := ext.layers(data, aid, sources)
		if m := library.MergeOrdered(base[aid], order, before, after); m != nil {
			out[aid] = m
		}
	}
	return out, nil
}

// cachedImages returns which of the URLs given are in the image cache.
func (a *App) cachedImages(ctx context.Context, urls []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(urls) == 0 {
		return out, nil
	}
	rows, err := a.Store.R().ListCachedImageURLsIn(ctx, store.JSONList(urls))
	if err != nil {
		return nil, err
	}
	for _, u := range rows {
		out[u] = true
	}
	return out, nil
}

// CachedPosters returns which poster URLs of the anime given are in the
// image cache, for FirstCachedPoster.
func (a *App) CachedPosters(ctx context.Context, merged map[int]*library.Meta) (map[string]bool, error) {
	var urls []string
	for _, m := range merged {
		if m != nil {
			urls = append(urls, posterURLs(m)...)
		}
	}
	return a.cachedImages(ctx, urls)
}

// addImages fills the images of the planner's inputs from the cache. Only
// files already downloaded are read. A still is loaded only for an episode
// the library has a file for.
func (a *App) addImages(ctx context.Context, in *library.Inputs) {
	if !a.SettingBool(ctx, SettingMetadataImages) {
		return
	}
	rows, err := a.Store.Q().ListMetadataImages(ctx)
	if err != nil || len(rows) == 0 {
		return
	}
	ext := map[string]string{}
	for _, r := range rows {
		if r.State == "ok" {
			ext[r.Url] = r.Ext
		}
	}
	cache := a.metaClients(ctx).images
	load := func(url string) library.Image {
		if e := ext[url]; url != "" && e != "" {
			if data, ok := cache.Load(url, e); ok {
				return library.Image{Data: data, Ext: e}
			}
		}
		return library.Image{}
	}
	thumbs := a.SettingBool(ctx, SettingEpisodeThumbnails)
	have := map[int64]map[library.EpisodeKey]bool{}
	for _, it := range in.Items {
		if have[it.AnimeID] == nil {
			have[it.AnimeID] = map[library.EpisodeKey]bool{}
		}
		have[it.AnimeID][library.EpisodeKey{Kind: it.Kind, Number: it.Number}] = true
	}
	for i := range in.Anime {
		m := in.Anime[i].Meta
		if m == nil {
			continue
		}
		// AniDB's poster, when it was read from its cache, gives way to
		// the poster of a source read ahead of AniDB once that one is
		// downloaded, and stands in for it until then. Without it, the
		// first poster the cache holds is used, preferred source first.
		if len(m.Poster) == 0 || m.Sources["poster"] != SourceAniDB {
			for _, u := range posterURLs(m) {
				if img := load(u); len(img.Data) > 0 {
					m.Poster, m.PosterExt = img.Data, img.Ext
					break
				}
			}
		}
		m.Fanart, m.Banner, m.Logo = load(m.FanartURL), load(m.BannerURL), load(m.LogoURL)
		m.SeasonPoster, m.SpecialsPoster = load(m.SeasonPosterURL), load(m.SpecialsPosterURL)
		if !thumbs {
			continue
		}
		for k := range have[in.Anime[i].ID] {
			if e, ok := m.Episodes[k]; ok && e.ThumbURL != "" {
				e.Thumb = load(e.ThumbURL)
				m.Episodes[k] = e
			}
		}
	}
}

// PosterOf returns the cached poster of an anime: the preferred source's
// when it is downloaded, else the first other source's that is.
func (a *App) PosterOf(ctx context.Context, aid int) (data []byte, ext string, ok bool) {
	im, err := a.imagesOf(ctx, aid)
	if err != nil {
		return nil, "", false
	}
	for _, u := range im.posters {
		if data, ext, ok = a.cachedImage(ctx, u); ok {
			return data, ext, true
		}
	}
	return nil, "", false
}

// SourceRefresh is the outcome of refreshing one anime.
type SourceRefresh struct {
	AID        int    `json:"aid"`
	AniListIDs []int  `json:"anilist_ids"`
	LinkSource string `json:"link_source,omitempty"`
	// AniZip and AniList are "fetched", "cached", "not_found", "disabled",
	// "no_link" or "error".
	AniZip  string `json:"ani_zip"`
	AniList string `json:"anilist"`
	// TMDB is "fetched", "cached", "not_found", "no_link", "disabled" or
	// "error": the series the anime's season posters come from.
	TMDB string `json:"tmdb"`
	// Related is how many AniList records the franchise walk holds.
	Related   int      `json:"related"`
	Truncated bool     `json:"walk_truncated,omitempty"`
	Changed   bool     `json:"changed"`
	Images    int      `json:"images_queued"`
	Errors    []string `json:"errors,omitempty"`
}

// RefreshMetadata asks ani.zip and AniList about one anime, walks its
// franchise on AniList, queues its images and records when it is due
// again. A source that is switched off or unreachable is skipped: the
// refresh succeeds with what the others gave, and an anime no source can be
// asked about is tried again in six hours.
func (a *App) RefreshMetadata(ctx context.Context, aid int, force bool) (SourceRefresh, error) {
	return a.refreshMetadata(ctx, aid, force, false)
}

// refreshMetadata is RefreshMetadata. own, without force, asks again for
// the anime's own records (ani.zip's reply and its AniList entries) even
// when the cache holds them for less than a day, and walks the rest of the
// franchise from the cache as usual. The clients still never ask inside
// twelve hours.
func (a *App) refreshMetadata(ctx context.Context, aid int, force, own bool) (SourceRefresh, error) {
	defer a.imgIdx.Store(nil)
	res := SourceRefresh{AID: aid, AniListIDs: []int{}, AniZip: "disabled", AniList: "disabled"}
	if aid <= 0 {
		return res, fmt.Errorf("invalid AniDB ID %d", aid)
	}
	c := a.metaClients(ctx)
	useAL, useAZ := a.MetadataSources(ctx)
	q := a.Store.Q()
	prev, err := q.GetMetadataState(ctx, int64(aid))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}
	failed, asked := 0, 0
	var zip *anizip.Mapping
	if useAZ {
		asked++
		r, err := c.anizip.Get(ctx, aid, force || own)
		zip = r.Mapping
		switch {
		case errors.Is(err, anizip.ErrNotFound):
			res.AniZip = "not_found"
		case err != nil:
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			res.AniZip, failed = "error", failed+1
			res.Errors = append(res.Errors, err.Error())
		case r.Cached:
			res.AniZip = "cached"
		default:
			res.AniZip = "fetched"
		}
	}
	var data *datasets.Loaded
	if d, _, err := a.Data(ctx); err == nil {
		data = d
	}
	ids, source := animeLinks(data, aid), "animap"
	if len(ids) == 0 && zip != nil && zip.AniListID > 0 {
		ids, source = []int{zip.AniListID}, SourceAniZip
	}
	if len(ids) == 0 {
		ids, source = decodeIDs(prev.AnilistIds), prev.LinkSource
	}
	if len(ids) == 0 {
		source = ""
	}
	res.AniListIDs, res.LinkSource = append(res.AniListIDs, ids...), source
	airing := false
	var self *anilist.Media
	switch {
	case useAL && len(ids) == 0:
		res.AniList = "no_link"
	case useAL:
		asked++
		if own && !force {
			// The walk below then finds them fresh in the cache. An error
			// is the walk's to report.
			_, _ = c.anilist.Media(ctx, ids, true)
		}
		found, truncated, err := c.anilist.Walk(ctx, ids, a.franchiseRelations(ctx), 0, force)
		res.Related, res.Truncated = len(found), truncated
		res.AniList = "fetched"
		if err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			res.AniList, failed = "error", failed+1
			res.Errors = append(res.Errors, err.Error())
		}
		ext := &externalMeta{media: found}
		if self = ext.primary(ids); self == nil && err == nil {
			res.AniList = "not_found"
		}
	}
	if self != nil {
		airing = !self.Finished()
	} else if zip != nil {
		for _, e := range zip.Episodes {
			if e.Kind == "R" && e.AirDate > a.Store.Clock().Add(-30*24*time.Hour).UTC().Format("2006-01-02") {
				airing = true
			}
		}
	}

	// TMDB is asked for season posters only, and its failure does not
	// count as a failed refresh: the other sources are what an anime
	// needs.
	res.TMDB, err = a.refreshTMDB(ctx, data, aid, force)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		res.Errors = append(res.Errors, err.Error())
	}

	// What the sidecars of this anime are rendered from, in the order the
	// sources are read in. The order is part of the hash below, so a refresh
	// after a change of metadata.source_order counts as a change.
	before, after := orderLayers(a.sourceOrder(ctx), self, zip)
	if res.TMDB == "fetched" || res.TMDB == "cached" {
		if series, err := a.loadTMDB(ctx); err == nil {
			if f, ok := tmdbFacts(a.tmdbClient(ctx), data, series, aid); ok {
				after = append(after, f)
			}
		}
	}
	layers := append(append([]library.Facts(nil), before...), after...)
	// fmt prints a map in key order, whatever the key type: the episode
	// maps have struct keys, which encoding/json refuses.
	h := sha256.New()
	fmt.Fprintf(h, "%v", layers)
	hash := hex.EncodeToString(h.Sum(nil))
	res.Changed = hash != prev.ContentHash && len(layers) > 0
	if n, err := a.queueImages(ctx, aid, layers); err != nil {
		return res, err
	} else {
		res.Images = n
	}

	now := a.Store.Clock()
	next := now.Add(finishedRefreshAge)
	if airing {
		next = airingRefreshAt(now, a.AiringSchedule(ctx, aid))
	}
	if asked == 0 || failed == asked {
		next = now.Add(failedRefreshAge)
	}
	st := db.UpsertMetadataStateParams{Aid: int64(aid), LinkSource: source, Airing: store.Bool(airing), RefreshedAt: store.FormatTime(now),
		NextAt: store.FormatTime(next), ContentHash: prev.ContentHash, ChangedAt: prev.ChangedAt, Error: strings.Join(res.Errors, "; ")}
	if len(st.Error) > 500 {
		st.Error = st.Error[:500]
	}
	b, _ := json.Marshal(res.AniListIDs)
	st.AnilistIds = string(b)
	if st.ChangedAt == "" {
		st.ChangedAt = st.RefreshedAt
	}
	if res.Changed {
		st.ContentHash, st.ChangedAt = hash, st.RefreshedAt
	}
	if err := q.UpsertMetadataState(ctx, st); err != nil {
		return res, err
	}
	return res, nil
}

// airingRefreshAt is when an airing anime is refreshed next: a day from
// now, or two hours after its next episode airs when that is sooner, and
// not before the twelve hours in which the clients would answer from
// their cache anyway.
func airingRefreshAt(now time.Time, s monitor.Schedule) time.Time {
	next := now.Add(airingRefreshAge)
	for _, e := range s.Episodes {
		at := e.AiredAt()
		if at.IsZero() || !at.After(now) {
			continue
		}
		if t := at.Add(airedRefreshAfter); t.Before(next) {
			next = t
		}
	}
	if floor := now.Add(airingRefreshFloor); next.Before(floor) {
		next = floor
	}
	return next
}

// queueImages records the images an anime's sidecars need, so that the
// image job downloads them. A still is queued only for an episode the
// library has a file for.
func (a *App) queueImages(ctx context.Context, aid int, layers []library.Facts) (int, error) {
	if !a.SettingBool(ctx, SettingMetadataImages) || len(layers) == 0 {
		return 0, nil
	}
	order, err := library.TitleOrder(ctx, a.Store)
	if err != nil {
		return 0, err
	}
	m := library.Merge(nil, order, layers...)
	if m == nil {
		return 0, nil
	}
	type want struct{ url, kind string }
	// One poster is downloaded: the preferred source's, or, when that one
	// failed for good or was refused, the next source's. A poster already
	// in the cache from another source stands in meanwhile (PosterOf).
	var wants []want
	for _, u := range posterURLs(m) {
		row, err := a.Store.Q().GetMetadataImage(ctx, u)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if err == nil && (row.State == "failed" || row.State == "refused") {
			continue
		}
		wants = append(wants, want{u, "poster"})
		if err != nil && a.metaClients(ctx).images.Check(u) != nil {
			continue // recorded as refused below; the next one is wanted
		}
		break
	}
	wants = append(wants, want{m.FanartURL, "fanart"}, want{m.BannerURL, "banner"}, want{m.LogoURL, "logo"},
		want{m.SeasonPosterURL, "season_poster"}, want{m.SpecialsPosterURL, "season_poster"})
	if a.SettingBool(ctx, SettingEpisodeThumbnails) {
		rows, err := a.Store.Q().ListPublishableEpisodesOfAID(ctx, sql.NullInt64{Int64: int64(aid), Valid: true})
		if err != nil {
			return 0, err
		}
		for _, r := range rows {
			if e, ok := m.Episodes[library.EpisodeKey{Kind: domain.EpKind(r.Kind), Number: int(r.Number)}]; ok {
				wants = append(wants, want{e.ThumbURL, "thumb"})
			}
		}
	}
	cache := a.metaClients(ctx).images
	n := 0
	now := a.Store.Now()
	for _, w := range wants {
		if w.url == "" {
			continue
		}
		if _, err := a.Store.Q().GetMetadataImage(ctx, w.url); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return n, err
		}
		if err := a.Store.Q().InsertMetadataImage(ctx, db.InsertMetadataImageParams{Url: w.url, Aid: int64(aid), Kind: w.kind, CreatedAt: now, UpdatedAt: now}); err != nil {
			return n, err
		}
		if err := cache.Check(w.url); err != nil {
			// A URL the rules refuse is recorded as such and never tried.
			if err := a.Store.Q().SetMetadataImage(ctx, db.SetMetadataImageParams{State: "refused", Error: err.Error(), UpdatedAt: now, Url: w.url}); err != nil {
				return n, err
			}
			continue
		}
		n++
	}
	return n, nil
}

// QueueMissingImages queues, for every anime with stored metadata, the
// images its stored metadata names that were never queued. A refresh
// queues an anime's images as the sources were ordered at the time, so a
// change of metadata.source_order, or of metadata.images or
// metadata.episode_thumbnails, leaves images nobody asked for; this asks
// for them, from what is stored. It sends nothing.
func (a *App) QueueMissingImages(ctx context.Context) (int, error) {
	if !a.SettingBool(ctx, SettingMetadataImages) {
		return 0, nil
	}
	ext, err := a.loadExternal(ctx)
	if err != nil {
		return 0, err
	}
	var data *datasets.Loaded
	if d, _, derr := a.Data(ctx); derr == nil {
		data = d
	}
	aids := map[int]bool{}
	for aid := range ext.states {
		aids[aid] = true
	}
	for aid := range ext.zip {
		aids[aid] = true
	}
	list := make([]int, 0, len(aids))
	for aid := range aids {
		list = append(list, aid)
	}
	sort.Ints(list)
	return a.queueStoredImages(ctx, ext, data, list)
}

// queueStoredImages queues the images of the anime given from what the
// sources have stored.
func (a *App) queueStoredImages(ctx context.Context, ext *externalMeta, data *datasets.Loaded, list []int) (int, error) {
	order := a.sourceOrder(ctx)
	n := 0
	for _, aid := range list {
		before, after := ext.layers(data, aid, order)
		k, err := a.queueImages(ctx, aid, append(before, after...))
		if err != nil {
			return n, err
		}
		n += k
	}
	return n, nil
}

// sweepImages runs QueueMissingImages once per process and again whenever
// the settings that decide which images are wanted change.
func (a *App) sweepImages(ctx context.Context) {
	if !a.SettingBool(ctx, SettingMetadataImages) {
		return
	}
	key := fmt.Sprint(a.sourceOrder(ctx), a.SettingBool(ctx, SettingEpisodeThumbnails))
	a.meta.sweptMu.Lock()
	defer a.meta.sweptMu.Unlock()
	if a.meta.swept == key {
		return
	}
	n, err := a.QueueMissingImages(ctx)
	if err != nil {
		a.Log.Warn("images the metadata names were not queued", "error", err)
		return
	}
	if n > 0 {
		a.Log.Info("queued images the stored metadata names", "images", n)
	}
	a.meta.swept = key
}

// ImageDownloads is the outcome of one run of the image downloader.
type ImageDownloads struct {
	Downloaded int   `json:"downloaded"`
	Failed     int   `json:"failed"`
	Remaining  int64 `json:"remaining"`
	// AIDs are the anime that got a new image.
	AIDs []int `json:"aids"`
}

// DownloadImages downloads queued images: posters, backdrops and banners
// first, then stills, at most limit of them (0 means no limit) and at most
// maxThumbs stills (negative means no limit). A failure never blocks
// anything: the image is tried again on a later run, three times in all.
func (a *App) DownloadImages(ctx context.Context, limit, maxThumbs int, beat func(context.Context) error) (ImageDownloads, error) {
	defer a.imgIdx.Store(nil)
	res := ImageDownloads{AIDs: []int{}}
	if !a.SettingBool(ctx, SettingMetadataImages) {
		return res, nil
	}
	cache := a.metaClients(ctx).images
	q := a.Store.Q()
	tried := map[string]bool{}
	aids, lost := map[int]bool{}, map[int]bool{}
	thumbs := 0
	for limit <= 0 || res.Downloaded+res.Failed < limit {
		rows, err := q.ListPendingMetadataImages(ctx, 50)
		if err != nil {
			return res, err
		}
		progress := false
		for _, r := range rows {
			if tried[r.Url] || (r.Kind == "thumb" && maxThumbs >= 0 && thumbs >= maxThumbs) {
				continue
			}
			if limit > 0 && res.Downloaded+res.Failed >= limit {
				break
			}
			if err := ctx.Err(); err != nil {
				return res, err
			}
			tried[r.Url], progress = true, true
			if r.Kind == "thumb" {
				thumbs++
			}
			ext, size, err := cache.Fetch(ctx, r.Url)
			set := db.SetMetadataImageParams{State: "ok", Ext: ext, Size: size, UpdatedAt: a.Store.Now(), Url: r.Url}
			switch {
			case errors.Is(err, artwork.ErrRefused), errors.Is(err, artwork.ErrNotImage):
				set.State, set.Error = "refused", err.Error()
				res.Failed++
			case errors.Is(err, artwork.ErrDisabled):
				return res, nil
			case err != nil:
				if ctx.Err() != nil {
					return res, ctx.Err()
				}
				set.State, set.Error = "pending", err.Error()
				if r.Attempts+1 >= imageMaxAttempts {
					set.State = "failed"
				}
				res.Failed++
			default:
				res.Downloaded++
				aids[int(r.Aid)] = true
			}
			if len(set.Error) > 300 {
				set.Error = set.Error[:300]
			}
			if r.Kind == "poster" && (set.State == "failed" || set.State == "refused") {
				lost[int(r.Aid)] = true
			}
			if err := q.SetMetadataImage(ctx, set); err != nil {
				return res, err
			}
			if beat != nil {
				_ = beat(ctx)
			}
		}
		if !progress {
			break
		}
	}
	for aid := range aids {
		res.AIDs = append(res.AIDs, aid)
	}
	sort.Ints(res.AIDs)
	// A poster that failed for good gives way to the next source's.
	if len(lost) > 0 {
		list := make([]int, 0, len(lost))
		for aid := range lost {
			list = append(list, aid)
		}
		sort.Ints(list)
		data := a.dataOrNil(ctx)
		ext, err := a.loadExternalOf(ctx, data, list)
		if err != nil {
			return res, err
		}
		if _, err := a.queueStoredImages(ctx, ext, data, list); err != nil {
			return res, err
		}
	}
	n, err := q.CountPendingMetadataImages(ctx)
	res.Remaining = n
	return res, err
}

// libraryAIDs lists the AniDB IDs of the anime the library holds a
// publishable file of.
func (a *App) libraryAIDs(ctx context.Context) ([]int, error) {
	rows, err := a.Store.Q().ListLibraryAIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(rows))
	for _, r := range rows {
		out = append(out, int(r.Int64))
	}
	return out, nil
}

// DueMetadata lists the library anime whose metadata was never fetched or
// is due again, never-fetched first.
func (a *App) DueMetadata(ctx context.Context) ([]int, error) {
	aids, err := a.libraryAIDs(ctx)
	if err != nil {
		return nil, err
	}
	return a.dueOf(ctx, aids)
}

// dueRefresh is DueMetadata with the monitored anime the library does not
// hold yet: their air dates decide when an episode is wanted.
func (a *App) dueRefresh(ctx context.Context) ([]int, error) {
	aids, err := a.libraryAIDs(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	for _, aid := range aids {
		seen[aid] = true
	}
	monitors, err := a.Store.Q().ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range monitors {
		if aid := int(m.AnidbAid); m.Enabled != 0 && m.Mode != monitor.ModeNone && !seen[aid] {
			seen[aid] = true
			aids = append(aids, aid)
		}
	}
	return a.dueOf(ctx, aids)
}

func (a *App) dueOf(ctx context.Context, aids []int) ([]int, error) {
	states, err := a.Store.Q().ListMetadataState(ctx)
	if err != nil {
		return nil, err
	}
	next := map[int]string{}
	for _, s := range states {
		next[int(s.Aid)] = s.NextAt
	}
	now := a.Store.Now()
	var fresh, due []int
	for _, aid := range aids {
		switch at, ok := next[aid]; {
		case !ok:
			fresh = append(fresh, aid)
		case at <= now:
			due = append(due, aid)
		}
	}
	return append(fresh, due...), nil
}

type metadataPayload struct {
	// AIDs are the anime to refresh; empty means every library anime that
	// is due.
	AIDs  []int `json:"aids,omitempty"`
	Force bool  `json:"force,omitempty"`
	// Publish queues a publish of every presentation when the run ends,
	// whatever it achieved: a scan sets it so that a new anime is published
	// with its metadata when the sources answer in time, and without it
	// when they do not.
	Publish bool `json:"publish,omitempty"`
	// PublishPresentation queues a publish of that presentation when the
	// run ends: a publish that held back new anime until their relations
	// are known sets it (followDeferred).
	PublishPresentation int64 `json:"publish_presentation,omitempty"`
	// Reidentify are assets to identify again when the run ends: the files
	// of a tie between anime whose candidates this run fetched titles for.
	Reidentify []int64 `json:"reidentify,omitempty"`
	// Continue queues a follow-up job for the anime of AIDs the time
	// budget did not reach: a library-wide refresh sets it.
	Continue bool `json:"continue,omitempty"`
}

// MetadataJobResult is the stored result of a metadata_refresh job.
type MetadataJobResult struct {
	Refreshed   []SourceRefresh `json:"refreshed"`
	Remaining   int             `json:"remaining"`
	Images      ImageDownloads  `json:"images"`
	Republished []string        `json:"media_server_dirs"`
	Stopped     string          `json:"stopped,omitempty"`
}

// EnqueueMetadata queues a refresh of one anime from AniList and ani.zip.
func (a *App) EnqueueMetadata(ctx context.Context, aid int, force bool) (int64, bool, error) {
	return a.enqueue(ctx, KindMetadataRefresh, fmt.Sprintf("%s:%d", KindMetadataRefresh, aid), metadataPayload{AIDs: []int{aid}, Force: force}, store.EnqueueOptions{MaxAttempts: 1})
}

// metadataBeforePublish queues a refresh of the library anime that have no
// metadata yet, to be followed by an automatic publish, and reports whether
// it did. It does nothing when no source may be asked or nothing is new:
// the caller then publishes at once.
func (a *App) metadataBeforePublish(ctx context.Context) (bool, error) {
	if al, az := a.MetadataSources(ctx); !al && !az {
		return false, nil
	}
	due, err := a.DueMetadata(ctx)
	if err != nil || len(due) == 0 {
		return false, err
	}
	_, _, err = a.enqueue(ctx, KindMetadataRefresh, KindMetadataRefresh, metadataPayload{Publish: true}, store.EnqueueOptions{MaxAttempts: 1})
	return err == nil, err
}

func (a *App) runMetadataRefresh(ctx context.Context, j worker.Job) (res any, err error) {
	var p metadataPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	out := MetadataJobResult{Refreshed: []SourceRefresh{}, Republished: []string{}}
	// New relations can put a library anime into a franchise a reference
	// library holds.
	defer a.refreshOwnershipLogged(context.WithoutCancel(ctx))
	if p.Publish {
		// The publish follows whatever happens here.
		defer func() {
			if perr := a.AutoPublish(context.WithoutCancel(ctx)); perr != nil && err == nil {
				err = perr
			}
		}()
	}
	if p.PublishPresentation > 0 {
		defer func() {
			if _, _, perr := a.EnqueuePublish(context.WithoutCancel(ctx), p.PublishPresentation, false); perr != nil && err == nil {
				err = perr
			}
		}()
	}
	aids := p.AIDs
	if len(aids) == 0 {
		if aids, err = a.dueRefresh(ctx); err != nil {
			return nil, err
		}
		if len(aids) > metadataBatch {
			out.Remaining = len(aids) - metadataBatch
			aids = aids[:metadataBatch]
		}
	}
	if al, az := a.MetadataSources(ctx); !al && !az {
		out.Stopped = "no metadata source is enabled"
		return out, nil
	}
	airing := map[int]bool{}
	if states, err := a.Store.Q().ListMetadataState(ctx); err == nil && len(p.AIDs) == 0 {
		for _, st := range states {
			airing[int(st.Aid)] = st.Airing != 0
		}
	}
	deadline := a.Store.Clock().Add(metadataBudget)
	var changed []int
	for i, aid := range aids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if a.Store.Clock().After(deadline) {
			out.Stopped = "time budget used"
			out.Remaining += len(aids) - i
			if p.Continue && len(p.AIDs) > 0 {
				rest := metadataPayload{AIDs: aids[i:], Force: p.Force, Continue: true}
				if _, _, err := a.enqueue(ctx, KindMetadataRefresh, fmt.Sprintf("%s:rest:%d", KindMetadataRefresh, aids[i]), rest, store.EnqueueOptions{MaxAttempts: 1}); err != nil {
					return nil, err
				}
			}
			break
		}
		// An airing anime that is due is asked again although its cached
		// reply is younger than a day: it is due because an episode aired.
		// The clients still answer from the cache inside twelve hours.
		r, err := a.refreshMetadata(ctx, aid, p.Force, airing[aid])
		if err != nil {
			return nil, err
		}
		out.Refreshed = append(out.Refreshed, r)
		if r.Changed {
			changed = append(changed, aid)
		}
		_ = j.Beat(ctx)
	}
	// Posters and backdrops now; stills are left to the image job, which
	// can take minutes for a long show.
	img, err := a.DownloadImages(ctx, 0, 0, j.Beat)
	if err != nil {
		a.Log.Warn("image download stopped", "error", err)
	}
	out.Images = img
	if img.Remaining > 0 {
		if _, _, err := a.enqueue(ctx, KindMetadataImages, KindMetadataImages, struct{}{}, store.EnqueueOptions{MaxAttempts: 1}); err != nil {
			return nil, err
		}
	}
	// New titles reach identification at once, and the files of a tie this
	// run was queued for are identified again.
	if len(changed) > 0 || len(p.Reidentify) > 0 {
		a.afterTieMetadata(ctx, p.Reidentify)
	}
	changed = append(changed, img.AIDs...)
	if len(changed) > 0 {
		dirs, err := a.PublishMetadata(ctx, changed)
		if err != nil {
			a.Log.Warn("sidecars not rewritten after a metadata refresh", "error", err)
		}
		out.Republished = append(out.Republished, dirs...)
	}
	return out, nil
}

func (a *App) runMetadataImages(ctx context.Context, j worker.Job) (any, error) {
	ctx2, cancel := context.WithTimeout(ctx, imagesBudget)
	defer cancel()
	res, err := a.DownloadImages(ctx2, 0, -1, j.Beat)
	if err != nil && ctx.Err() != nil {
		return nil, err
	}
	out := struct {
		ImageDownloads
		Republished []string `json:"media_server_dirs"`
	}{ImageDownloads: res, Republished: []string{}}
	if len(res.AIDs) > 0 {
		dirs, err := a.PublishMetadata(ctx, res.AIDs)
		if err != nil {
			a.Log.Warn("sidecars not rewritten after an image download", "error", err)
		}
		out.Republished = append(out.Republished, dirs...)
	}
	return out, nil
}

func (a *App) metadataHandlers() map[string]worker.Handler {
	return map[string]worker.Handler{KindMetadataRefresh: a.runMetadataRefresh, KindMetadataImages: a.runMetadataImages}
}

// metadataSchedules: a look for due anime every half hour while a source
// may be asked, and the image job while images are waiting.
func (a *App) metadataSchedules(ctx context.Context) []worker.Schedule {
	var out []worker.Schedule
	if al, az := a.MetadataSources(ctx); al || az {
		out = append(out, worker.Schedule{Kind: KindMetadataRefresh, DedupeKey: KindMetadataRefresh, Payload: metadataPayload{}, Every: MetadataRefreshInterval, MaxAttempts: 1})
	}
	if a.opts.Metadata.AniListEndpoint != "" || a.opts.Metadata.AniZipURL != "" {
		a.sweepImages(ctx)
	}
	if n, err := a.Store.Q().CountPendingMetadataImages(ctx); err == nil && n > 0 && a.SettingBool(ctx, SettingMetadataImages) && (a.opts.Metadata.AniListEndpoint != "" || a.opts.Metadata.AniZipURL != "") {
		out = append(out, worker.Schedule{Kind: KindMetadataImages, DedupeKey: KindMetadataImages, Payload: struct{}{}, Every: MetadataImagesInterval, MaxAttempts: 1})
	}
	return out
}

// LibraryAIDs lists the AniDB IDs of the anime the library holds a
// publishable file of.
func (a *App) LibraryAIDs(ctx context.Context) ([]int, error) { return a.libraryAIDs(ctx) }

// MetadataStatus is what the metadata sources hold.
type MetadataStatus struct {
	AniList           bool `json:"anilist_enabled"`
	AniZip            bool `json:"anizip_enabled"`
	Images            bool `json:"images_enabled"`
	EpisodeThumbnails bool `json:"episode_thumbnails_enabled"`
	LibraryAnime      int  `json:"library_anime"`
	WithMetadata      int  `json:"with_metadata"`
	Due               int  `json:"due"`
	// SourceOrder is the order the sources are read in.
	SourceOrder    []string         `json:"source_order"`
	AniListRecords int              `json:"anilist_records"`
	AniZipReplies  int              `json:"anizip_replies"`
	ImageStates    map[string]int64 `json:"images"`
}

// MetadataStatus reports what is stored and what is due.
func (a *App) MetadataStatus(ctx context.Context) (MetadataStatus, error) {
	var st MetadataStatus
	st.AniList, st.AniZip = a.MetadataSources(ctx)
	st.Images, st.EpisodeThumbnails = a.SettingBool(ctx, SettingMetadataImages), a.SettingBool(ctx, SettingEpisodeThumbnails)
	aids, err := a.libraryAIDs(ctx)
	if err != nil {
		return st, err
	}
	st.LibraryAnime = len(aids)
	due, err := a.DueMetadata(ctx)
	if err != nil {
		return st, err
	}
	st.Due = len(due)
	ext, err := a.loadExternal(ctx)
	if err != nil {
		return st, err
	}
	st.AniListRecords, st.AniZipReplies = len(ext.media), len(ext.zip)
	var data *datasets.Loaded
	if d, _, err := a.Data(ctx); err == nil {
		data = d
	}
	st.SourceOrder = a.sourceOrder(ctx)
	for _, aid := range aids {
		if before, after := ext.layers(data, aid, st.SourceOrder); len(before)+len(after) > 0 {
			st.WithMetadata++
		}
	}
	st.ImageStates = map[string]int64{}
	rows, err := a.Store.Q().ListMetadataImages(ctx)
	if err != nil {
		return st, err
	}
	for _, r := range rows {
		st.ImageStates[r.State]++
	}
	return st, nil
}
