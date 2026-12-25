package identify

import (
	"reflect"
	"testing"

	"github.com/crowquillx/kura/internal/domain"
)

func TestTitleSearch(t *testing.T) {
	rec := func(aid int, titles ...string) domain.AnimeRecord {
		r := domain.AnimeRecord{AID: aid}
		for _, v := range titles {
			r.Titles = append(r.Titles, domain.Title{Type: "main", Value: v})
		}
		return r
	}
	ix := NewTitleIndexMeta([]domain.AnimeRecord{
		rec(1, "Black Clover"),
		rec(2, "Black Clover (2017)"),
		rec(3, "Black Clover: Mahou Tei no Ken"),
		rec(4, "Shingeki no Kyojin"),
		rec(5, "Clover"),
		rec(6, "Blackjack"),
	}, map[int][]domain.Title{
		4: {{Lang: "en", Type: "official", Value: "Attack on Titan"}, {Type: "short", Value: "AoT"}},
	}, nil)
	type hit struct {
		aid  int
		rank int
	}
	cases := []struct {
		q    string
		want []hit
	}{
		{"Black Clover", []hit{{1, 0}, {2, 1}, {3, 2}}},
		{"black", []hit{{1, 2}, {2, 2}, {3, 2}, {6, 3}}},
		{"clover black", []hit{{1, 3}, {2, 3}, {3, 3}}},
		{"attack on titan", []hit{{4, 0}}},
		{"titan", []hit{{4, 3}}},
		{"over", []hit{{5, 4}, {1, 4}, {2, 4}, {3, 4}}},
		// Two letters match only at the start of a word; short titles are
		// not indexed from the richer sources.
		{"cl", []hit{{5, 3}, {1, 3}, {2, 3}, {3, 3}}},
		{"ov", nil},
		{"aot", nil},
		{"b", nil},
		{"", nil},
	}
	for _, c := range cases {
		var got []hit
		for _, h := range ix.Search(c.q, 0) {
			got = append(got, hit{h.AID, h.Rank})
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("Search(%q) = %v, want %v", c.q, got, c.want)
		}
	}
	if got := ix.Search("black", 2); len(got) != 2 {
		t.Errorf("limit not applied: %v", got)
	}
	if got := ix.Search("Attack on Titan", 1); got[0].Title != "Attack on Titan" {
		t.Errorf("title as written = %q", got[0].Title)
	}
	var nilIndex *TitleIndex
	if nilIndex.Search("black", 0) != nil {
		t.Error("a nil index found something")
	}
}
