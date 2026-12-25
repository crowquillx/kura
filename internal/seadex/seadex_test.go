package seadex

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/testfakes"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func hash(c byte) string { return strings.Repeat(string(c), 40) }

func setup(t *testing.T) (*testfakes.SeaDex, *Client) {
	t.Helper()
	f := testfakes.NewSeaDex()
	t.Cleanup(f.Close)
	c := New(Config{Enabled: true, BaseURL: f.Server.URL}, true)
	c.HTTP().Sleep = func(context.Context, time.Duration) error { return nil }
	f.Set(testfakes.AniListShiro,
		testfakes.SeaDexTorrent{InfoHash: strings.ToUpper(hash('c')), Tracker: "Nyaa", Group: "Kulot", IsBest: true,
			Files: map[string]int64{"[Kulot] Kura no Shiro - 01 [BD 1080p].mkv": 1001, "[Kulot] Kura no Shiro - 02 [BD 1080p].mkv": 1002}},
		testfakes.SeaDexTorrent{InfoHash: "<redacted>", Tracker: "AB", Group: "Kulot", IsBest: true,
			Files: map[string]int64{"[Kulot] Kura no Shiro - 01 [BD 1080p].mkv": 1001, "[Kulot] Kura no Shiro - 02 [BD 1080p].mkv": 1002}},
		testfakes.SeaDexTorrent{InfoHash: hash('a'), Tracker: "Nyaa", Group: "SubsPlease", IsBest: false,
			Files: map[string]int64{"[SubsPlease] Kura no Shiro - 03 (1080p).mkv": 3003}})
	return f, c
}

func TestEntryAndMarks(t *testing.T) {
	f, c := setup(t)
	ix, _ := testfakes.Index()
	ctx := context.Background()
	l, err := c.ForAnime(ctx, ix, testfakes.AIDShiro)
	if err != nil || !l.Listed() || len(l.Entries) != 1 || len(l.Entries[0].Torrents) != 3 {
		t.Fatalf("listing %+v err %v", l, err)
	}
	if tr := l.Entries[0].Torrents[1]; !tr.Redacted || tr.InfoHash != "" || len(tr.Files) != 2 {
		t.Errorf("redacted record %+v", tr)
	}
	cases := []struct {
		name  string
		hash  string
		files []File
		want  string
	}{
		{"best by info hash, whatever the case", hash('c'), nil, MarkBest},
		{"alternative by info hash", strings.ToUpper(hash('a')), nil, MarkAlt},
		{"unknown hash and no files", hash('9'), nil, ""},
		{"a redacted record matches by the exact file list", "", []File{{"[Kulot] Kura no Shiro - 02 [BD 1080p].mkv", 1002}, {"[Kulot] Kura no Shiro - 01 [BD 1080p].mkv", 1001}}, MarkBest},
		{"a redacted record matches by the file list whatever the release's hash", hash('9'), []File{{"[Kulot] Kura no Shiro - 01 [BD 1080p].mkv", 1001}, {"[Kulot] Kura no Shiro - 02 [BD 1080p].mkv", 1002}}, MarkBest},
		{"one byte off is not a match", "", []File{{"[Kulot] Kura no Shiro - 01 [BD 1080p].mkv", 1001}, {"[Kulot] Kura no Shiro - 02 [BD 1080p].mkv", 1003}}, ""},
		{"a subset of the file list is not a match", "", []File{{"[Kulot] Kura no Shiro - 01 [BD 1080p].mkv", 1001}}, ""},
	}
	for _, k := range cases {
		if got := l.Mark(k.hash, k.files); got != k.want {
			t.Errorf("%s: %q, want %q", k.name, got, k.want)
		}
	}
	single := release.Release{Title: "[SubsPlease] Kura no Shiro - 03 (1080p).mkv", Size: 3003, Files: 1}
	if l.MarkRelease(&single) != MarkAlt {
		t.Error("a single-file release whose title is its file name matches by name and size")
	}
	single.InfoHash = hash('9')
	if got := l.MarkRelease(&single); got != "" {
		t.Errorf("the same file under another known info hash is marked %q", got)
	}
	// Manifest evidence: exact base name and size, under the anime.
	m := l.Manifest("", "/downloads/kura/x/[Kulot] Kura no Shiro - 01 [BD 1080p].mkv", 1001)
	if len(m) != 1 || m[0].Provider != "seadex" || m[0].AIDs[0] != testfakes.AIDShiro || m[0].Size != 1001 || !strings.Contains(m[0].Note, "best") {
		t.Errorf("manifest %+v", m)
	}
	if len(l.Manifest("", "[Kulot] Kura no Shiro - 01 [BD 1080p].mkv", 1000)) != 0 {
		t.Error("a file of another size gave manifest evidence")
	}
	if len(l.Manifest(hash('a'), "[Kulot] Kura no Shiro - 01 [BD 1080p].mkv", 1001)) != 1 {
		t.Error("with another known hash, only the redacted record may still match")
	}

	// By size alone, for an obfuscated file: every record, whatever its
	// hash; one entry per name, the same file on two trackers counted once.
	if m := l.BySize(1002); len(m) != 1 || m[0].Name != "[Kulot] Kura no Shiro - 02 [BD 1080p].mkv" || m[0].MatchedBy != identify.MatchedBySize ||
		m[0].AIDs[0] != testfakes.AIDShiro || !strings.Contains(m[0].Note, "best") {
		t.Errorf("by size %+v", m)
	}
	if m := l.BySize(3003); len(m) != 1 || !strings.Contains(m[0].Note, "alt") {
		t.Errorf("by size, another record %+v", m)
	}
	if len(l.BySize(1000)) != 0 || len(l.BySize(0)) != 0 {
		t.Error("a size no file has gave entries")
	}

	// Cached: no second request. Polite: a User-Agent that names Kura.
	before := len(f.Requests)
	if _, err := c.ForAnime(ctx, ix, testfakes.AIDShiro); err != nil || len(f.Requests) != before {
		t.Errorf("cache not used: %d requests, err %v", len(f.Requests)-before, err)
	}
	if !strings.Contains(f.Agents[0], "kura") || !strings.Contains(f.Requests[0], "expand=trs") {
		t.Errorf("request %q agent %q", f.Requests[0], f.Agents[0])
	}
	// An anime SeaDex does not list, and one with no AniList link at all.
	if l, err := c.ForAnime(ctx, ix, testfakes.AIDShiroZoku); err != nil || l.Listed() {
		t.Errorf("unlisted anime: %+v %v", l, err)
	}
	if l, err := c.ForAnime(ctx, ix, testfakes.AIDNagai); err != nil || len(l.Entries) != 0 {
		t.Errorf("anime without an AniList link: %+v %v", l, err)
	}
}

func TestUnavailable(t *testing.T) {
	f, c := setup(t)
	f.Fail = 10
	if _, err := c.Entry(context.Background(), 5); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err %v", err)
	}
	cfg := Config{BaseURL: "ftp://x"}
	cfg.Normalize()
	if cfg.Validate() == nil {
		t.Error("a non-HTTP base URL was accepted")
	}
	var def Config
	def.Normalize()
	if def.BaseURL != DefaultBaseURL || def.Validate() != nil || def.Enabled {
		t.Errorf("defaults %+v", def)
	}
}

// TestRecord: the record of an info hash is the one that lists files, the
// best-marked when two share the hash; a redacted record is never returned.
func TestRecord(t *testing.T) {
	files := []File{{Name: "a - 01.mkv", Length: 10}}
	l := Listing{AID: 1, Entries: []Entry{{Found: true, Torrents: []Torrent{
		{InfoHash: hash('a'), Group: "alt", Files: files},
		{InfoHash: hash('a'), Group: "best", IsBest: true, Files: files},
		{InfoHash: hash('b'), Group: "empty", IsBest: true, Files: []File{}},
		{Redacted: true, Group: "private", IsBest: true, Files: files},
	}}}}
	if tr, ok := l.Record(strings.ToUpper(hash('a'))); !ok || tr.Group != "best" {
		t.Errorf("record %+v %v", tr, ok)
	}
	for _, h := range []string{hash('b'), hash('c'), "", "not a hash"} {
		if tr, ok := l.Record(h); ok {
			t.Errorf("%q: unexpected record %+v", h, tr)
		}
	}
}
