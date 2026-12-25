package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/store/db"
)

// TestReloadConcurrent edits overrides from several goroutines while a
// dataset update runs and readers look: no edit is lost, every generation a
// reader sees is whole, and the last one is what a full load gives.
func TestReloadConcurrent(t *testing.T) {
	a, ctx := open(t), context.Background()
	importFixtures(t, a)
	if err := a.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("..", "mapping", "testdata", "anime-lists.xml"))
	if err != nil {
		t.Fatal(err)
	}
	newer := filepath.Join(t.TempDir(), "newer.xml")
	if err := os.WriteFile(newer, []byte(strings.Replace(string(b), "</anime-list>", `<anime anidbid="999998" tvdbid="2" defaulttvdbseason="1"><name>Extra</name></anime></anime-list>`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}

	const editors, edits = 8, 24
	// Editor g's n-th override places one episode of an anime of its own.
	external := func(g, n int) string { return fmt.Sprintf("%d", 1000*(g+1)+n) }
	seen := func(g, n int) bool {
		data, _, err := a.Data(ctx)
		return err == nil && len(data.Index.FromProvider("tvdb", external(g, n), 1, 1)) == 1
	}
	stop := make(chan struct{})
	var editing, reading sync.WaitGroup
	for range 2 {
		reading.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				data, titles, err := a.Data(ctx)
				if err != nil || titles == nil {
					t.Errorf("a reader got no data: %v", err)
					return
				}
				verified := 0
				for i := range data.Effective.Segments {
					es := &data.Effective.Segments[i]
					if es.Confidence != mapping.ConfVerified {
						continue
					}
					verified++
					if len(data.Index.FromProvider(es.Provider, es.ExternalID, es.Season, es.TgtStart)) != 1 {
						t.Errorf("the index lacks the override on aid %d its own data holds", es.AID)
						return
					}
				}
				if verified != data.Effective.Stats["confidence."+mapping.ConfVerified] {
					t.Errorf("%d override segments, the statistics say %d", verified, data.Effective.Stats["confidence."+mapping.ConfVerified])
					return
				}
			}
		})
	}
	for g := range editors {
		editing.Go(func() {
			last := int64(0)
			for n := range edits {
				segs, _ := json.Marshal([]domain.Segment{{Kind: "R", SrcStart: 1, SrcEnd: 1, ObjKind: mapping.ObjSeries, ExternalID: external(g, n),
					Ordering: mapping.OrderingAired, Season: 1, HasSeason: true, TgtStart: 1, TgtEnd: 1, SrcPerStep: 1, TgtPerStep: 1}})
				id, err := a.Store.Q().InsertMappingOverride(ctx, db.InsertMappingOverrideParams{Action: "add", AnidbAid: int64(500_000 + g), Kind: "R",
					Provider: "tvdb", Segments: string(segs), Reason: "test", CreatedAt: a.Store.Now()})
				if err == nil && n%3 == 2 { // and take the one before away
					_, err = a.Store.Q().DeleteMappingOverride(ctx, last)
				}
				if err == nil {
					err = a.Reload(ctx)
				}
				if err != nil {
					t.Errorf("editor %d: %v", g, err)
					return
				}
				if !seen(g, n) {
					t.Errorf("editor %d: edit %d is not in the index after its reload", g, n)
				}
				if n%3 == 2 && seen(g, n-1) {
					t.Errorf("editor %d: edit %d is still in the index after its removal", g, n-1)
				}
				last = id
			}
		})
	}
	editing.Go(func() {
		if _, err := a.Datasets().ImportFile(ctx, "anime-lists", newer); err != nil {
			t.Error(err)
			return
		}
		if err := a.Reload(ctx); err != nil {
			t.Error(err)
			return
		}
		a.RefreshTitles(ctx)
		if data, _, _ := a.Data(ctx); data != nil {
			if _, ok := data.Index.Anime(999998); !ok {
				t.Error("the updated dataset is not in the index after its reload")
			}
		}
	})
	editing.Wait()
	close(stop)
	reading.Wait()

	got, _, err := a.Data(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want, err := a.Datasets().Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != want.Version || !reflect.DeepEqual(got.Effective.Segments, want.Effective.Segments) || !reflect.DeepEqual(got.Index, want.Index) {
		t.Error("the last generation is not what a full load gives")
	}
	if n := got.Effective.Stats["confidence."+mapping.ConfVerified]; n != editors*(edits-edits/3) {
		t.Errorf("%d overrides in the index, want %d", n, editors*(edits-edits/3))
	}
}
