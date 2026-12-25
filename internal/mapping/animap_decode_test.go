package mapping

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// TestAnimapElementErrors puts damaged rows between two good ones and
// compares ParseAnimap with the plain rule: read the element as raw JSON,
// which fails the whole file, then unmarshal it, which skips the row.
func TestAnimapElementErrors(t *testing.T) {
	const row = `{"anidb_id":7,"type":"TV","tvdb_id":70,"mal_ids":[1,2],"last":{"regular":3},"episodes_listed":true,` +
		`"episodes":[{"kind":"regular","start":1,"end":2,"anidb_episode_ids":[8,9],"tvdb":[{"season":1,"episode":1,"episode_ids":[4,5]}],"tmdb_movies":[6]}]}`
	elements := []string{row, "null", "5", `"x"`, "[]", "{}", "true", `{"anidb_id":"7"}`, `{"anidb_id":7.5}`, `{"anidb_id":1e99}`, `{"anidb_id":7,"episodes":[{"start":"1"}]}`,
		`{"anidb_id":7,"last":[]}`, `{"anidb_id":7,"anidb_id":"x"}`, `{"anidb_id":7,`, `{"anidb_id":7]`, "}", "{\"type\":\"\x01\"}", "{\"type\":\"\xff\"}", "\x00", "nul"}
	r := rand.New(rand.NewSource(1))
	for range 3000 {
		b := []byte(row)
		switch at := r.Intn(len(b)); r.Intn(3) {
		case 0:
			b[at] = `{}[]",:0x-.`[r.Intn(11)]
		case 1:
			b = slices.Delete(b, at, min(len(b), at+1+r.Intn(12)))
		case 2:
			b = slices.Insert(b, at, []byte([]string{`"`, "null", "[1]", "{}", "1.5"}[r.Intn(5)])...)
		}
		elements = append(elements, string(b))
	}
	skipped, refused := 0, 0
	for _, e := range elements {
		doc := `{"version":2,"anime":[{"anidb_id":1},` + e + `,{"anidb_id":2}]}`
		ds, err := ParseAnimap(strings.NewReader(doc))

		var raw json.RawMessage
		dec := json.NewDecoder(strings.NewReader(doc))
		for range 5 { // up to the array and into it
			if _, err := dec.Token(); err != nil {
				t.Fatal(err)
			}
		}
		if err := dec.Decode(&raw); err != nil {
			t.Fatal(err)
		}
		if broken := dec.Decode(&raw); broken != nil {
			refused++
			if want := fmt.Sprintf("animap: anime[1]: %v", broken); err == nil || err.Error() != want {
				t.Errorf("%q: error %v, want %s", e, err, want)
			}
			continue
		}
		if string(raw) != strings.TrimSpace(e) {
			continue // the damage ends the row early; what follows is another element
		}
		if err != nil {
			t.Errorf("%q: %v, but the element is valid JSON", e, err)
			continue
		}
		var a amAnime
		if mismatch := json.Unmarshal(raw, &a); mismatch != nil {
			skipped++
			if want := fmt.Sprintf("anime[1] skipped: %v", mismatch); !slices.Contains(ds.Warnings, want) {
				t.Errorf("%q: warnings %q, want %q", e, ds.Warnings, want)
			}
			if len(ds.Anime) != 2 {
				t.Errorf("%q: %d anime, want the two good rows alone", e, len(ds.Anime))
			}
		}
		if n := len(ds.Anime); n < 2 || ds.Anime[0].AID != 1 {
			t.Errorf("%q: the good rows were not both read: %+v", e, ds.Anime)
		}
	}
	if skipped < 20 || refused < 100 {
		t.Errorf("%d rows skipped and %d files refused: too few to compare", skipped, refused)
	}
}
