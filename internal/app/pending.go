package app

import (
	"context"
	"fmt"
	"time"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// SettingNewShowWait is how long a new anime whose relations no source has
// read yet may wait before a publish starts a show of its own for it (ADR
// 0032).
const SettingNewShowWait = "publish.new_show_wait_minutes"

func init() {
	SettingDefs = append(SettingDefs, SettingDef{Key: SettingNewShowWait, Type: "int", Default: 60, Min: 0, Max: 1440,
		Description: "Minutes a newly added anime whose relations no metadata source has read yet may wait before a publish gives it a show of its own (mode franchise). A stored show is never moved, so an OVA or film published before its relations are known would stay a show of its own instead of a season of its franchise. Its metadata is fetched at once and the publish follows; after this many minutes from the anime's arrival it is published as it stands. 0 never waits."})
}

// markPending sets library.Anime.Pending for every anime whose relations
// no source has read yet, within publish.new_show_wait_minutes of the
// arrival of its row. The relations are read by the AniList and ani.zip
// refresh (a metadata_state row), or, when neither may be asked, by
// AniDB's HTTP API (an anidb_anime row). With no source at all nothing is
// pending: there is nothing to wait for.
func (a *App) markPending(ctx context.Context, in *library.Inputs, ext *externalMeta) error {
	wait := time.Duration(a.SettingInt(ctx, SettingNewShowWait)) * time.Minute
	if wait <= 0 {
		return nil
	}
	var known func(aid int) bool
	if al, az := a.MetadataSources(ctx); al || az {
		known = func(aid int) bool {
			_, ok := ext.states[aid]
			return ok
		}
	} else {
		cfg, err := a.AniDBSettings(ctx)
		if err != nil {
			return err
		}
		if !cfg.HTTPConfigured() {
			return nil
		}
		rows, err := a.Store.Q().ListAniDBAnime(ctx)
		if err != nil {
			return err
		}
		have := map[int]bool{}
		for _, r := range rows {
			have[int(r.Aid)] = true
		}
		known = func(aid int) bool { return have[aid] }
	}
	now := a.Store.Clock()
	for i := range in.Anime {
		an := &in.Anime[i]
		if an.AID == 0 || known(an.AID) {
			continue
		}
		added, err := store.ParseTime(an.AddedAt)
		if err != nil {
			continue
		}
		an.Pending = now.Sub(added) < wait
	}
	return nil
}

// followDeferred makes sure the anime a publish did not place (they would
// have started a new show while their relations are unknown) are placed
// soon: it queues a metadata refresh of them that ends in a publish of the
// presentation, and a publish at the end of the wait, which places them
// whatever the sources said (this publish may itself be that one, so the
// next follows it). It logs and records what waits.
func (a *App) followDeferred(ctx context.Context, pres db.Presentation, deferred []library.DeferredAnime) error {
	if len(deferred) == 0 {
		return nil
	}
	aids := make([]int, 0, len(deferred))
	names := make([]string, 0, len(deferred))
	ids := map[int64]bool{}
	for _, d := range deferred {
		aids = append(aids, d.AID)
		names = append(names, d.Title)
		ids[d.AnimeID] = true
	}
	a.Log.Info("publish: new anime wait for their relations before they get a show", "presentation", pres.Name, "aids", aids)
	if err := a.Store.Emit(ctx, a.Store.Q(), "publish.new_show_deferred", map[string]any{"presentation": pres.Name, "aids": aids, "titles": names}); err != nil {
		return err
	}
	if al, az := a.MetadataSources(ctx); al || az {
		p := metadataPayload{AIDs: aids, PublishPresentation: pres.ID}
		if _, _, err := a.enqueue(ctx, KindMetadataRefresh, fmt.Sprintf("%s:deferred:%d", KindMetadataRefresh, pres.ID), p, store.EnqueueOptions{MaxAttempts: 1}); err != nil {
			return err
		}
	} else {
		for _, aid := range aids {
			if _, _, err := a.EnqueueMetadataRefresh(ctx, aid, false); err != nil {
				return err
			}
		}
	}
	// The publish at the end of the wait: the earliest deadline among them.
	wait := time.Duration(a.SettingInt(ctx, SettingNewShowWait)) * time.Minute
	rows, err := a.Store.Q().ListAnime(ctx)
	if err != nil {
		return err
	}
	now := a.Store.Clock()
	delay := wait
	for _, r := range rows {
		if !ids[r.ID] {
			continue
		}
		if added, err := store.ParseTime(r.CreatedAt); err == nil {
			delay = min(delay, added.Add(wait).Sub(now))
		}
	}
	delay = max(delay, 0) + 5*time.Second
	_, _, err = a.enqueue(ctx, KindPublish, fmt.Sprintf("%s:%d:deferred", KindPublish, pres.ID), publishPayload{PresentationID: pres.ID},
		store.EnqueueOptions{Delay: delay, FollowRunning: true})
	return err
}
