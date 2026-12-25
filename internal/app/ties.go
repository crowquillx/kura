package app

import (
	"context"
	"sort"

	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store"
)

// maxTieCandidates bounds how many anime one run asks the metadata sources
// about on behalf of ties. The refresh job has its own batch and time
// budget; this keeps a library full of ties from queueing hundreds.
const maxTieCandidates = 20

// TieCandidates lists the AniDB anime that are candidates of a review and
// that Kura has not asked the metadata sources about (or whose last attempt
// failed and is due again): the Review page shows a person their episode
// titles and air dates. assets are the files of reviews with reason
// ambiguous_anime among them, whose identification could change once the
// titles are known.
func (a *App) TieCandidates(ctx context.Context) (aids []int, assets []int64, err error) {
	rows, err := a.Store.ReadDB().QueryContext(ctx, `SELECT DISTINCT i.asset_id, i.reason, CAST(json_extract(r.value, '$.aid') AS INTEGER)
		FROM identifications i JOIN identification_evidence ev ON ev.identification_id = i.id,
		     json_each(ev.candidates) c, json_each(c.value, '$.refs') r
		WHERE i.current = 1 AND i.manual = 0 AND i.status = 'review'
		ORDER BY 1, 3`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	byAID := map[int][]int64{}
	for rows.Next() {
		var asset, aid int64
		var reason string
		if err := rows.Scan(&asset, &reason, &aid); err != nil {
			return nil, nil, err
		}
		if aid <= 0 {
			continue
		}
		var tied []int64
		if reason == identify.ReasonAmbiguousAnime {
			tied = []int64{asset}
		}
		byAID[int(aid)] = append(byAID[int(aid)], tied...)
	}
	if err := rows.Err(); err != nil || len(byAID) == 0 {
		return nil, nil, err
	}
	states, err := a.Store.Q().ListMetadataState(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := a.Store.Now()
	asked := map[int]bool{}
	for _, s := range states {
		// A failed attempt is tried again when it is due; an answered one
		// is not asked again for the tie's sake.
		if s.Error == "" || s.NextAt > now {
			asked[int(s.Aid)] = true
		}
	}
	// A library anime's metadata is refreshed without this; only a tie
	// hurries it.
	lib, err := a.LibraryAIDs(ctx)
	if err != nil {
		return nil, nil, err
	}
	inLibrary := map[int]bool{}
	for _, aid := range lib {
		inLibrary[aid] = true
	}
	seen := map[int64]bool{}
	for aid, tied := range byAID {
		if !asked[aid] && (len(tied) > 0 || !inLibrary[aid]) {
			aids = append(aids, aid)
		}
	}
	sort.Ints(aids)
	if len(aids) > maxTieCandidates {
		aids = aids[:maxTieCandidates]
	}
	for _, aid := range aids {
		for _, id := range byAID[aid] {
			if !seen[id] {
				seen[id] = true
				assets = append(assets, id)
			}
		}
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i] < assets[j] })
	return aids, assets, nil
}

// metadataForTies queues one metadata refresh for the candidates of open
// reviews, to be followed by a re-identification of the files that tie
// between anime. It goes through the ordinary metadata_refresh job: the same
// polite clients, cache, batch and time budget. It does nothing when no
// metadata source may be asked.
func (a *App) metadataForTies(ctx context.Context) {
	if al, az := a.MetadataSources(ctx); !al && !az {
		return
	}
	aids, assets, err := a.TieCandidates(ctx)
	if err != nil {
		a.Log.Error("list the candidates of open reviews", "error", err)
		return
	}
	if len(aids) == 0 {
		return
	}
	if _, _, err := a.enqueue(ctx, KindMetadataRefresh, KindMetadataRefresh+":ties", metadataPayload{AIDs: aids, Reidentify: assets},
		store.EnqueueOptions{MaxAttempts: 1}); err != nil {
		a.Log.Error("queue metadata for the candidates of open reviews", "error", err)
	}
}

// afterTieMetadata rebuilds the title index and queues the re-identification
// a tie refresh asked for.
func (a *App) afterTieMetadata(ctx context.Context, assets []int64) {
	a.RefreshTitles(ctx)
	if len(assets) == 0 {
		return
	}
	if _, _, err := a.EnqueueIdentifyRerunScope(ctx, importer.Scope{AssetIDs: assets}); err != nil {
		a.Log.Error("queue the re-identification after a tie refresh", "error", err)
	}
}
