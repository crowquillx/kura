package extindex

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/testfakes"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func TestManifestEvidenceNeverVerifies(t *testing.T) {
	f := testfakes.NewAnimeTosho()
	t.Cleanup(f.Close)
	hash := strings.Repeat("a", 40)
	name := "[SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234].mkv"
	f.Set(hash, name, testfakes.AIDShiro, testfakes.IndexFile{Name: name, Size: 734003200, ED2K: "6B75DB9839C7A3D2B991A56C956DF33C", CRC32: "ABCD1234"})
	c := New(f.Server.URL, true)
	c.HTTP().Sleep = func(context.Context, time.Duration) error { return nil }
	ctx := context.Background()

	files, err := c.FilesByInfoHash(ctx, strings.ToUpper(hash))
	if err != nil || len(files) != 1 || files[0].Size != 734003200 || files[0].ED2K != "6B75DB9839C7A3D2B991A56C956DF33C" || files[0].CRC32 != "ABCD1234" {
		t.Fatalf("files %+v err %v", files, err)
	}
	if _, err := c.FilesByInfoHash(ctx, hash); err != nil || f.Requests != 1 {
		t.Errorf("cache: %d requests, err %v", f.Requests, err)
	}
	if got, err := c.FilesByInfoHash(ctx, strings.Repeat("b", 40)); err != nil || got != nil {
		t.Errorf("an unknown hash: %v %v", got, err)
	}
	if _, err := c.AniDBFile(ctx, files[0].ED2K, files[0].Size); !errors.Is(err, ErrAniDBLookupUnavailable) {
		t.Errorf("AniDBFile: %v", err)
	}

	tor, _ := c.Torrent(ctx, hash)
	if len(tor.Manifest("/x/"+name, 734003201)) != 0 || len(tor.Manifest("other.mkv", 734003200)) != 0 {
		t.Error("a file of another size or name gave manifest evidence")
	}
	if m := tor.BySize(734003200); len(m) != 1 || m[0].Name != name || m[0].ED2K == "" || m[0].MatchedBy != identify.MatchedBySize {
		t.Errorf("by size %+v", m)
	}
	if len(tor.BySize(734003201)) != 0 {
		t.Error("a size the torrent has no file of gave entries")
	}
	manifest := tor.Manifest("/downloads/kura/x/"+name, 734003200)
	if len(manifest) != 1 || manifest[0].ED2K == "" || manifest[0].AIDs[0] != testfakes.AIDShiro {
		t.Fatalf("manifest %+v", manifest)
	}
	// The evidence raises confidence and records the hash; the tier stays
	// "inferred" and nothing is content-verified.
	ix, titles := testfakes.Index()
	in := identify.Input{Release: parse.Parse(name), HasRelease: true, Size: 734003200, Manifest: manifest}
	res := identify.Identify(in, ix, titles, identify.Options{})
	if res.Status != identify.StatusAuto || res.Tier != domain.TierInferred || res.Confidence != identify.ConfManifest {
		t.Fatalf("status %q tier %q confidence %.2f: %s", res.Status, res.Tier, res.Confidence, res.Summary)
	}
	recorded := false
	for _, e := range res.Evidence {
		if e.Kind == identify.KindManifestMatch && e.Detail["ed2k_from_index"] == "6B75DB9839C7A3D2B991A56C956DF33C" {
			recorded = true
		}
		if e.Kind == identify.KindAniDBFile {
			t.Error("a manifest produced anidb_file evidence")
		}
	}
	if !recorded {
		t.Error("the ED2K from the index was not recorded")
	}
}

func TestUnavailable(t *testing.T) {
	c := New("http://127.0.0.1:1", true)
	c.HTTP().Sleep = func(context.Context, time.Duration) error { return nil }
	if _, err := c.Torrent(context.Background(), strings.Repeat("a", 40)); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err %v", err)
	}
	if _, err := c.Torrent(context.Background(), "<redacted>"); err == nil {
		t.Error("a non-hash was accepted")
	}
}
