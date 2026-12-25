package app

import (
	"context"
	"hash/maphash"

	"github.com/crowquillx/kura/internal/anilist"
)

// relations is what the franchise walk reads of the stored metadata: how
// AniList ties anime to each other, and which AniList records an AniDB
// anime is.
type relations struct {
	ties  map[int][]anilist.Tie // by AniList ID; every stored record has an entry
	links map[int][]int         // AniDB ID -> AniList IDs
}

// relations returns the relations of records that are already decoded.
func (ext *externalMeta) relations() relations {
	rel := relations{ties: make(map[int][]anilist.Tie, len(ext.media)), links: ext.links}
	for id, m := range ext.media {
		rel.ties[id] = m.Ties()
	}
	return rel
}

// tieIndex holds the ties of every stored AniList record, each with a hash
// of the body it was read from. It is never changed: loadRelations replaces
// it.
type tieIndex struct {
	rows map[int64]knownTies
	ties map[int][]anilist.Tie
}

type knownTies struct {
	sum  uint64
	id   int // the record's own ID, 0 when it could not be read
	ties []anilist.Tie
}

var tieSeed = maphash.MakeSeed()

// loadRelations reads the relations. A franchise can run through anime the
// library does not hold, and a tie may be stated by either side only, so
// the walk needs every record, on every page that names a franchise. The
// bodies are read each time and decoded only when they changed: a body is
// compared by its hash, not by its fetch time, so no write to the table, by
// this process or another, goes unseen. What is kept is a few ties per
// stored record, and a record that is gone leaves with the next call.
func (a *App) loadRelations(ctx context.Context) (relations, error) {
	q := a.Store.R()
	rows, err := q.ListAniListMedia(ctx)
	if err != nil {
		return relations{}, err
	}
	old := a.ties.Load()
	if old == nil {
		old = &tieIndex{ties: map[int][]anilist.Tie{}}
	}
	sums, same := make([]uint64, len(rows)), len(rows) == len(old.rows)
	for i, r := range rows {
		sums[i] = maphash.String(tieSeed, r.Body)
		have, ok := old.rows[r.ID]
		same = same && ok && have.sum == sums[i]
	}
	idx := old
	if !same {
		idx = &tieIndex{rows: make(map[int64]knownTies, len(rows)), ties: make(map[int][]anilist.Tie, len(rows))}
		for i, r := range rows {
			row, ok := old.rows[r.ID]
			if !ok || row.sum != sums[i] {
				row = knownTies{sum: sums[i]}
				if m, err := anilist.Decode([]byte(r.Body)); err == nil && m.ID > 0 {
					row.id, row.ties = m.ID, m.Ties()
				}
			}
			idx.rows[r.ID] = row
			if row.id > 0 {
				idx.ties[row.id] = row.ties
			}
		}
		a.ties.Store(idx)
	}
	states, err := q.ListMetadataState(ctx)
	if err != nil {
		return relations{}, err
	}
	rel := relations{ties: idx.ties, links: map[int][]int{}}
	for _, s := range states {
		if ids := decodeIDs(s.AnilistIds); len(ids) > 0 {
			rel.links[int(s.Aid)] = ids
		}
	}
	return rel, nil
}
