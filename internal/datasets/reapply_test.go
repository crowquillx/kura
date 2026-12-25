package datasets

import (
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/store/db"
)

// same compares two generations by everything a caller can see: the data, the
// version, and the index, which NewIndex builds from the data alone.
func same(t *testing.T, what string, got, want *Loaded) {
	t.Helper()
	for _, c := range []struct {
		name      string
		got, want any
	}{
		{"version", got.Version, want.Version},
		{"sources", got.Sources, want.Sources},
		{"segments", got.Effective.Segments, want.Effective.Segments},
		{"conflicts", got.Effective.Conflicts, want.Effective.Conflicts},
		{"anime", got.Effective.Anime, want.Effective.Anime},
		{"episodes", got.Effective.Episodes, want.Effective.Episodes},
		{"warnings", got.Effective.Warnings, want.Effective.Warnings},
		{"stats", got.Effective.Stats, want.Effective.Stats},
		{"episode IDs", got.EIDs, want.EIDs},
		{"index", got.Index, want.Index},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Fatalf("%s: the %s differ from a full load", what, c.name)
		}
	}
}

// TestReapplyOverrides changes the stored overrides at random and compares
// LoadFrom, always started from its own last result, with a full load.
func TestReapplyOverrides(t *testing.T) {
	ctx := context.Background()
	m := manager(t)
	for source, name := range map[string]string{"animap": "animap.json", "anime-lists": "anime-lists.xml"} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, fixture(t, name), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.ImportFile(ctx, source, path); err != nil {
			t.Fatal(err)
		}
	}
	prev, err := m.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The anime of the conflicts come first: an override on one of them must
	// leave the conflict as it is.
	var aids []int
	for _, c := range prev.Effective.Conflicts {
		aids = append(aids, c.AID)
	}
	if len(aids) == 0 {
		t.Fatal("the fixtures hold no conflict")
	}
	for _, a := range prev.Effective.Anime {
		aids = append(aids, a.AID)
	}
	aids = append(aids, 9_999_999) // in no dataset
	q, r := m.Store.Q(), rand.New(rand.NewSource(1))
	random := func() db.InsertMappingOverrideParams {
		aid := aids[r.Intn(len(aids))]
		p := db.InsertMappingOverrideParams{Action: []string{"replace", "add", "suppress"}[r.Intn(3)], AnidbAid: int64(aid),
			Kind: []string{"", "R", "S"}[r.Intn(3)], Provider: []string{"tvdb", "tmdb", "anilist"}[r.Intn(3)], Reason: "test", Segments: "[]", CreatedAt: m.Store.Now()}
		if r.Intn(3) > 0 { // otherwise every episode
			p.SrcStart = int64(1 + r.Intn(12))
			if r.Intn(3) > 0 {
				p.SrcEnd = p.SrcStart + int64(r.Intn(6))
			}
		}
		if p.Action != "suppress" {
			var segs []domain.Segment
			for i := 0; i <= r.Intn(3); i++ {
				s := domain.Segment{AID: aid, Kind: "R", SrcStart: 1 + r.Intn(9), Provider: p.Provider, ObjKind: mapping.ObjSeries, ExternalID: "78857",
					Ordering: mapping.OrderingAired, Season: r.Intn(3), HasSeason: true, TgtStart: 1, SrcPerStep: 1, TgtPerStep: 1}
				if r.Intn(2) == 0 {
					s.SrcEnd, s.TgtEnd = s.SrcStart+2, 3
				}
				if r.Intn(8) == 0 {
					s.AID++ // another anime's: ignored with a warning
				}
				segs = append(segs, s)
			}
			b, err := json.Marshal(segs)
			if err != nil {
				t.Fatal(err)
			}
			p.Segments = string(b)
		}
		return p
	}
	var ids []int64
	warned := 0
	for round := 0; round < 150; round++ {
		before := prev.Effective.Segments
		held := append([]mapping.EffectiveSegment(nil), before...)
		for n := r.Intn(4); n >= 0; n-- { // several changes at once
			switch k := r.Intn(10); {
			case round%50 == 49: // none is left
				for _, id := range ids {
					if _, err := q.DeleteMappingOverride(ctx, id); err != nil {
						t.Fatal(err)
					}
				}
				ids = nil
			case k < 4 && len(ids) > 0:
				i := r.Intn(len(ids))
				if _, err := q.DeleteMappingOverride(ctx, ids[i]); err != nil {
					t.Fatal(err)
				}
				ids = append(ids[:i], ids[i+1:]...)
			case k < 6 && len(ids) > 0: // changed, perhaps to another anime or disabled
				p := random()
				if _, err := q.UpdateMappingOverride(ctx, db.UpdateMappingOverrideParams{Action: p.Action, AnidbAid: p.AnidbAid, Kind: p.Kind, SrcStart: p.SrcStart, SrcEnd: p.SrcEnd,
					Provider: p.Provider, Segments: p.Segments, Reason: p.Reason, Enabled: int64(r.Intn(2)), ID: ids[r.Intn(len(ids))]}); err != nil {
					t.Fatal(err)
				}
			default:
				id, err := q.InsertMappingOverride(ctx, random())
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, id)
			}
		}
		got, err := m.LoadFrom(ctx, prev)
		if err != nil {
			t.Fatal(err)
		}
		want, err := m.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		same(t, "after an edit", got, want)
		if !reflect.DeepEqual(before, held) {
			t.Fatal("LoadFrom changed the generation it started from")
		}
		warned += len(got.Effective.Warnings)
		prev = got
	}
	if warned == 0 {
		t.Error("no override was ever ignored: the warnings were not compared")
	}

	// Nothing is parsed while the files are the same: they need not even be
	// readable. A changed file is parsed, on top of any generation.
	active, err := q.GetActiveDatasetImport(ctx, "anime-lists")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(m.Dir, "anime-lists", active.Sha256)
	if err := os.Rename(file, file+".away"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoadFrom(ctx, prev); err != nil {
		t.Errorf("the files were read again: %v", err)
	}
	if _, err := m.Load(ctx); err == nil {
		t.Error("a full load did not miss the file")
	}
	if err := os.Rename(file+".away", file); err != nil {
		t.Fatal(err)
	}
	newer := filepath.Join(t.TempDir(), "newer.xml")
	if err := os.WriteFile(newer, []byte(strings.Replace(string(fixture(t, "anime-lists.xml")), "</anime-list>",
		`<anime anidbid="999998" tvdbid="2" defaulttvdbseason="1"><name>Extra</name></anime></anime-list>`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := m.ImportFile(ctx, "anime-lists", newer); err != nil || res.Outcome != OutcomeActivated {
		t.Fatalf("newer file: %+v %v", res, err)
	}
	got, err := m.LoadFrom(ctx, prev)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Index.Anime(999998); !ok {
		t.Error("the newer file was not parsed")
	}
	want, err := m.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "after a dataset update", got, want)

	// An override that cannot be read is the error a full load gives.
	bad := random()
	bad.Segments = `{"not": "a list"}`
	if _, err := q.InsertMappingOverride(ctx, bad); err != nil {
		t.Fatal(err)
	}
	_, errFrom := m.LoadFrom(ctx, got)
	_, errFull := m.Load(ctx)
	if errFrom == nil || errFull == nil || errFrom.Error() != errFull.Error() {
		t.Errorf("unreadable override: %v, a full load says %v", errFrom, errFull)
	}
}
