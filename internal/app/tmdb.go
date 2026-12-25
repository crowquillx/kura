package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/tmdb"
)

// TMDB supplies season posters only (ADR 0029). It needs the operator's
// own API key and is off without one.
const (
	// SettingKeyTMDB holds TMDBSettings as one object; the key is sealed
	// and never returned.
	SettingKeyTMDB = "tmdb"
	UseTMDBKey     = "tmdb.api_key"
	// SourceTMDB is TMDB's provenance name.
	SourceTMDB = "tmdb"
	// tmdbRetention is how long a stored TMDB reply may be kept: TMDB's
	// terms allow no cache of its data longer than six months.
	tmdbRetention = 180 * 24 * time.Hour
)

// TMDBSettings is the TMDB configuration.
type TMDBSettings struct {
	// Enabled switches the requests; a key is needed as well. What is
	// stored stays in use when it is off.
	Enabled bool `json:"enabled"`
	// APIKey is the operator's v3 API key or v4 read access token.
	APIKey string `json:"api_key"`
}

// TMDBSettings reads the configuration with the key opened. Callers must
// not log or return APIKey.
func (a *App) TMDBSettings(ctx context.Context) (TMDBSettings, error) {
	cfg := TMDBSettings{Enabled: true}
	_, err := a.Store.Setting(ctx, SettingKeyTMDB, &cfg)
	cfg.APIKey = a.OpenSecret(UseTMDBKey, cfg.APIKey)
	return cfg, err
}

// SetTMDBSettings validates and stores the configuration. An empty APIKey
// keeps the stored one unless clear is set, which removes it. A key that
// starts to apply (new, changed, or switched on) queues a metadata refresh
// of the library, so that the season posters arrive without waiting for
// each anime's next refresh; every other source answers from its cache.
func (a *App) SetTMDBSettings(ctx context.Context, cfg TMDBSettings, clear bool) error {
	cur, err := a.TMDBSettings(ctx)
	if err != nil {
		return err
	}
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	switch {
	case clear && cfg.APIKey != "":
		return &ErrInvalidSetting{Key: SettingKeyTMDB, Reason: "a new key cannot be set and cleared at once"}
	case clear:
	case cfg.APIKey == "":
		cfg.APIKey = cur.APIKey
	case len(cfg.APIKey) > 1024 || strings.ContainsAny(cfg.APIKey, " \t\r\n\"'"):
		return &ErrInvalidSetting{Key: SettingKeyTMDB, Reason: "api_key: not a TMDB API key or read access token"}
	}
	starts := cfg.Enabled && cfg.APIKey != "" && (!cur.Enabled || cur.APIKey != cfg.APIKey)
	var old TMDBSettings
	if _, err := a.Store.Setting(ctx, SettingKeyTMDB, &old); err != nil {
		return err
	}
	if cfg.APIKey, err = a.resealSecret(UseTMDBKey, cfg.APIKey, old.APIKey, clear); err != nil {
		return err
	}
	if err := a.Store.SetSetting(ctx, SettingKeyTMDB, cfg); err != nil {
		return err
	}
	ev := map[string]any{"keys": []string{SettingKeyTMDB}}
	if clear {
		ev["cleared"] = []string{"api_key"}
	}
	if err := a.Store.Emit(ctx, a.Store.Q(), "settings.changed", ev); err != nil {
		return err
	}
	if starts && a.TMDBEnabled(ctx) {
		if _, err := a.EnqueueMetadataAll(ctx, false); err != nil && !errors.Is(err, ErrNoMetadataSource) {
			a.Log.Warn("library refresh for TMDB not queued", "error", err)
		}
	}
	return nil
}

type tmdbCache struct{ st *store.Store }

func (c tmdbCache) Get(ctx context.Context, id int) (tmdb.Entry, bool, error) {
	r, err := c.st.Q().GetTMDBSeries(ctx, int64(id))
	if errors.Is(err, sql.ErrNoRows) {
		return tmdb.Entry{}, false, nil
	}
	if err != nil {
		return tmdb.Entry{}, false, err
	}
	at, err := store.ParseTime(r.FetchedAt)
	if err != nil {
		return tmdb.Entry{}, false, nil
	}
	return tmdb.Entry{ID: id, FetchedAt: at, NotFound: r.NotFound != 0, Body: []byte(r.Body)}, true, nil
}

func (c tmdbCache) Put(ctx context.Context, e tmdb.Entry) error {
	body := string(e.Body)
	if body == "" {
		body = "{}"
	}
	return c.st.Q().UpsertTMDBSeries(ctx, db.UpsertTMDBSeriesParams{ID: int64(e.ID), FetchedAt: store.FormatTime(e.FetchedAt), NotFound: store.Bool(e.NotFound), Body: body})
}

// tmdbState holds the client, rebuilt when the key or the switch changes.
type tmdbState struct {
	mu     sync.Mutex
	stamp  string
	client *tmdb.Client
}

// tmdbClient returns the client for the stored configuration. Without a
// base URL in Options.Metadata, or without a key, or switched off, it is
// disabled and serves what is stored only.
func (a *App) tmdbClient(ctx context.Context) *tmdb.Client {
	cfg, _ := a.TMDBSettings(ctx)
	svc := a.opts.Metadata
	base, key := svc.TMDBURL, cfg.APIKey
	if !cfg.Enabled {
		key = ""
	}
	allow := a.SettingBool(ctx, SettingAllowPrivate)
	// The key is part of the stamp so that a new key takes effect; the
	// stamp is compared, never logged.
	stamp := fmt.Sprintf("%s|%s|%s|%v", base, svc.TMDBImageBase, key, allow)
	st := &a.tmdb
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.client != nil && st.stamp == stamp {
		return st.client
	}
	c := tmdb.New(tmdb.Config{BaseURL: base, ImageBase: svc.TMDBImageBase, Key: key, AllowPrivate: allow,
		OnRequest: func(status int, err error) {
			outcome := "ok"
			if err != nil || status >= 400 || status == 0 {
				outcome = "error"
			}
			a.CountOutbound("tmdb", outcome)
		}}, tmdbCache{a.Store})
	c.HTTP.Now = a.Store.Clock
	if svc.TuneTMDB != nil {
		svc.TuneTMDB(c)
	}
	st.client, st.stamp = c, stamp
	return c
}

// TMDBEnabled reports whether TMDB may be asked now.
func (a *App) TMDBEnabled(ctx context.Context) bool {
	return a.SettingBool(ctx, SettingMetadataImages) && a.tmdbClient(ctx).Enabled()
}

// tmdbTarget says which TMDB series an anime's posters come from: the
// series of the TMDB season that holds its first regular episode, else the
// series its links name. season is that TMDB season when it holds no other
// AniDB anime's regular episodes, and 0 otherwise: a season TMDB shares
// between AniDB anime has a poster that is not this anime's own.
func tmdbTarget(data *datasets.Loaded, aid int) (id, season int) {
	if data == nil || data.Index == nil {
		return 0, 0
	}
	series, s, shared, ok := data.Index.TMDBSeason(aid)
	if !ok {
		series, s = data.Index.TMDBSeries(aid), 0
	} else if shared {
		s = 0
	}
	id, err := strconv.Atoi(series)
	if err != nil || id <= 0 {
		return 0, 0
	}
	return id, s
}

// refreshTMDB asks TMDB about the series an anime's posters come from. It
// returns "fetched", "cached", "not_found", "no_link", "disabled" or
// "error"; an error is also returned for the refresh to record. Nothing is
// sent unless images are on and a key is set.
func (a *App) refreshTMDB(ctx context.Context, data *datasets.Loaded, aid int, force bool) (string, error) {
	if !a.SettingBool(ctx, SettingMetadataImages) {
		return "disabled", nil
	}
	c := a.tmdbClient(ctx)
	if !c.Enabled() {
		return "disabled", nil
	}
	id, _ := tmdbTarget(data, aid)
	if id == 0 {
		return "no_link", nil
	}
	r, err := c.Get(ctx, id, force)
	switch {
	case errors.Is(err, tmdb.ErrNotFound):
		return "not_found", nil
	case err != nil:
		return "error", err
	case r.Cached:
		return "cached", nil
	}
	return "fetched", nil
}

// loadTMDB reads every stored TMDB series. It sends nothing.
func (a *App) loadTMDB(ctx context.Context) (map[int]*tmdb.Series, error) {
	rows, err := a.Store.Q().ListTMDBSeries(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int]*tmdb.Series, len(rows))
	for _, r := range rows {
		if s, err := tmdb.Parse([]byte(r.Body)); err == nil {
			out[int(r.ID)] = s
		}
	}
	return out, nil
}

// tmdbFacts is what TMDB says about one anime: the poster of its own TMDB
// season, and the poster of the specials of its series. ok is false when
// TMDB says nothing about it.
func tmdbFacts(c *tmdb.Client, data *datasets.Loaded, series map[int]*tmdb.Series, aid int) (library.Facts, bool) {
	id, season := tmdbTarget(data, aid)
	s := series[id]
	if s == nil {
		return library.Facts{}, false
	}
	f := library.Facts{Source: SourceTMDB}
	if season > 0 {
		if x, ok := s.Season(season); ok {
			f.SeasonPosterURL = c.ImageURL(x.PosterPath, tmdb.PosterSize)
		}
	}
	if x, ok := s.Season(0); ok {
		f.SpecialsPosterURL = c.ImageURL(x.PosterPath, tmdb.PosterSize)
	}
	if f.SeasonPosterURL == "" && f.SpecialsPosterURL == "" {
		return library.Facts{}, false
	}
	return f, true
}

// pruneTMDB deletes stored TMDB replies older than TMDB's terms allow.
func (a *App) pruneTMDB(ctx context.Context) (int64, error) {
	return a.Store.Q().DeleteTMDBSeriesBefore(ctx, store.FormatTime(a.Store.Clock().Add(-tmdbRetention)))
}
