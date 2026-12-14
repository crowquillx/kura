package acquire

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"

	"github.com/crowquillx/kura/internal/testfakes"
)

func TestParseNZBKeepsPostOrder(t *testing.T) {
	doc := testfakes.NZBDoc("Pack",
		testfakes.FakeFile{Name: "c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8.mkv", Size: 30},
		testfakes.FakeFile{Size: 5}, // a subject that quotes no name
		testfakes.FakeFile{Name: "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6.mkv", Size: 10},
		testfakes.FakeFile{Name: "b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7.mkv", Size: 20})
	m, err := ParseNZB(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := []NZBFile{
		{Name: "c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8.mkv", Size: 30, Index: 0},
		{Name: "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6.mkv", Size: 10, Index: 2},
		{Name: "b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7.mkv", Size: 20, Index: 3},
	}
	if !reflect.DeepEqual(m.Posted, want) || m.FileCount != 4 || m.Files[0].Name != want[1].Name {
		t.Fatalf("posted %+v, files %+v, count %d", m.Posted, m.Files, m.FileCount)
	}
}

func TestObfuscatedPack(t *testing.T) {
	f := func(names ...string) []NZBFile {
		out := make([]NZBFile, len(names))
		for i, n := range names {
			out[i] = NZBFile{Name: n, Size: 100, Index: i}
		}
		return out
	}
	cases := []struct {
		name  string
		files []NZBFile
		want  bool
	}{
		{"two scrambled videos", f("5f4dcc3b5aa765d61d8327deb882cf99.mkv", "6f4dcc3b5aa765d61d8327deb882cf98.mkv"), true},
		{"a scrambled pack with par2 and nfo", f("a8f7d6e5c4b3a2f1e0d9c8b7.mkv", "b8f7d6e5c4b3a2f1e0d9c8b7.mkv", "c8f7d6e5c4b3a2f1e0d9c8b7.mkv",
			"a8f7d6e5c4b3a2f1e0d9c8b7.par2", "a8f7d6e5c4b3a2f1e0d9c8b7.vol00+01.par2", "release.nfo"), true},
		{"mixed letters and digits", f("Xk29fLq83Zp01Rt7.mp4", "Yb17gMw42Ac58Nd3.mp4"), true},
		{"in a folder", f("folder/5f4dcc3b5aa765d61d8327deb882cf99.mkv", "folder/6f4dcc3b5aa765d61d8327deb882cf98.mkv"), true},
		{"one scrambled video: not a pack", f("5f4dcc3b5aa765d61d8327deb882cf99.mkv", "5f4dcc3b5aa765d61d8327deb882cf99.par2"), false},
		{"one scrambled among named episodes", f("[Grp] Kura no Shiro - 01 [1080p].mkv", "[Grp] Kura no Shiro - 02 [1080p].mkv",
			"5f4dcc3b5aa765d61d8327deb882cf99.mkv"), false},
		{"named episodes", f("[Grp] Kura no Shiro - 01 [1080p].mkv", "[Grp] Kura no Shiro - 02 [1080p].mkv"), false},
		{"a RAR set", f("5f4dcc3b5aa765d61d8327deb882cf99.part01.rar", "5f4dcc3b5aa765d61d8327deb882cf99.part02.rar",
			"5f4dcc3b5aa765d61d8327deb882cf99.par2"), false},
		{"7z and zip volumes", f("5f4dcc3b5aa765d61d8327deb882cf99.7z.001", "5f4dcc3b5aa765d61d8327deb882cf99.7z.002", "6f4dcc3b5aa765d61d8327deb882cf98.zip"), false},
		{"scrambled par2 files only", f("5f4dcc3b5aa765d61d8327deb882cf99.par2", "6f4dcc3b5aa765d61d8327deb882cf98.par2"), false},
		{"short names are not scrambled", f("ep01.mkv", "ep02.mkv"), false},
		{"nothing named", nil, false},
	}
	for _, c := range cases {
		if got := ObfuscatedPack(c.files); got != c.want {
			v, s := ObfuscatedVideos(c.files)
			t.Errorf("%s: %v, want %v (videos %d, scrambled %d)", c.name, got, c.want, v, s)
		}
	}
}

func TestIndexerRow(t *testing.T) {
	for in, want := range map[string]int64{"7": 7, "7:12": 7, "": 0, HandoffIndexer: 0, "x:1": 0, "0": 0, "-3": 0} {
		got, ok := indexerRow(in)
		if (want > 0) != ok || (ok && got != want) {
			t.Errorf("%q: %d %v, want %d", in, got, ok, want)
		}
	}
}

// TestDecypharrUsenetUpload: an NZB Kura fetched goes to the backend as a
// file (mode=addfile), not as the link.
func TestDecypharrUsenetUpload(t *testing.T) {
	r := newFake(t)
	ctx := context.Background()
	b := backend(t, r, KindDecypharrUsenet, token)
	link := "https://indexer.example/nzb/1?apikey=indexer-secret"
	doc := testfakes.NZBDoc("Kura.no.Shiro.S01E03", testfakes.FakeFile{Name: "Kura.no.Shiro.S01E03.mkv", Size: 800})
	sum := sha256.Sum256(doc)
	r.fake.FileKeys[hex.EncodeToString(sum[:])] = link
	r.fake.NZB(link, "Kura.no.Shiro.S01E03", false, testfakes.FakeFile{Name: "Kura.no.Shiro.S01E03.mkv", Size: 800})
	id, err := b.Submit(ctx, Payload{Protocol: ProtoUsenet, NZB: doc, Title: "Kura.no.Shiro.S01E03"}, "kura")
	if err != nil || id == "" {
		t.Fatalf("submit %q %v", id, err)
	}
	if r.fake.Uploads["nzb"] != 1 || r.fake.Adds[link] != 1 {
		t.Fatalf("uploads %v adds %v", r.fake.Uploads, r.fake.Adds)
	}
	if st, err := b.Status(ctx, id); err != nil || st.State != StateComplete {
		t.Fatalf("status %+v %v", st, err)
	}
}
