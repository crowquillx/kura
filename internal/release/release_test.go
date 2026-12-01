package release

import (
	"testing"

	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func TestNormalize(t *testing.T) {
	cases := []struct {
		name string
		in   Release
		want func(t *testing.T, r Release)
	}{
		{"hash from magnet, nyaa id, parsed attrs", Release{Title: " [SubsPlease] Kura no Shiro - 03 (1080p) [ABCD1234].mkv ",
			Magnet: "magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&dn=x", InfoURL: "https://nyaa.si/view/1776125"},
			func(t *testing.T, r Release) {
				if r.InfoHash != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || r.SourceIDs["nyaa"] != "1776125" || r.Protocol != Torrent {
					t.Errorf("got hash %q ids %v protocol %q", r.InfoHash, r.SourceIDs, r.Protocol)
				}
				if r.Attrs.Resolution.Value != 1080 || r.Attrs.Resolution.Provenance != Parsed || r.Attrs.Group.Value != "SubsPlease" {
					t.Errorf("attrs %+v", r.Attrs)
				}
				if r.Attrs.AudioLanguages.Provenance != Inferred || !r.Attrs.AudioLanguages.Has("ja") {
					t.Errorf("audio %+v: Japanese must be inferred, not parsed", r.Attrs.AudioLanguages)
				}
				if r.Attrs.SubtitleFormat.Provenance != Unknown {
					t.Errorf("subtitle format %+v: nothing states it", r.Attrs.SubtitleFormat)
				}
				if r.Key() != "btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
					t.Errorf("key %q", r.Key())
				}
			}},
		{"magnet built from a bare hash", Release{Title: "x", InfoHash: "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"},
			func(t *testing.T, r Release) {
				if r.Magnet != "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb&dn=x" {
					t.Errorf("magnet %q", r.Magnet)
				}
			}},
		{"russian dub is parsed, and dub only", Release{Title: "[AniLibria] Kura no Shiro - 03 [WEBRip 1080p] [RUS Dub]"},
			func(t *testing.T, r Release) {
				a := r.Attrs
				if !a.AudioLanguages.Has("ru") || a.AudioLanguages.Has("ja") || a.AudioLanguages.Provenance != Parsed || !a.DubOnly.Value {
					t.Errorf("audio %+v dub %+v", a.AudioLanguages, a.DubOnly)
				}
				if a.SourceTier() != "webrip" {
					t.Errorf("source tier %q", a.SourceTier())
				}
			}},
		{"remux, dual audio, batch by range", Release{Title: "[Group] Kura no Shiro (01-04) 1080p BluRay REMUX AVC FLAC 2.0 Dual-Audio"},
			func(t *testing.T, r Release) {
				a := r.Attrs
				if a.SourceTier() != "bd_remux" || !a.DualAudio.Value || !a.Batch.Value || a.AudioCodec.Value != "FLAC" || a.VideoCodec.Value != "H.264" {
					t.Errorf("attrs %+v", a)
				}
				if a.AudioLanguages.Provenance != Inferred {
					t.Errorf("the second language of a dual-audio release is inferred: %+v", a.AudioLanguages)
				}
			}},
		{"files count declares a batch", Release{Title: "[Group] Kura no Shiro [BD 1080p]", Files: 12},
			func(t *testing.T, r Release) {
				if !r.Attrs.Batch.Value || r.Attrs.Batch.Provenance != Declared {
					t.Errorf("batch %+v", r.Attrs.Batch)
				}
			}},
		{"no hash: key from title, size and indexer", Release{Title: "Some  Show - 01", Protocol: Usenet, Size: 10, IndexerID: "7", GUID: "g1"},
			func(t *testing.T, r Release) {
				if r.Key() != "t:some show - 01|10|7" || r.Magnet != "" {
					t.Errorf("key %q magnet %q", r.Key(), r.Magnet)
				}
				if k := r.BlockKeys(); len(k) != 1 || k[0] != "guid:7:g1" {
					t.Errorf("block keys %v", k)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := c.in
			r.Normalize()
			c.want(t, r)
		})
	}
}

func TestInfoHashForms(t *testing.T) {
	// The base32 form of twenty 0xAA bytes.
	if got := NormalizeInfoHash("VKVKVKVKVKVKVKVKVKVKVKVKVKVKVKVK"); got != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("base32: %q", got)
	}
	for _, bad := range []string{"", "<redacted>", "abc", "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"} {
		if NormalizeInfoHash(bad) != "" {
			t.Errorf("%q accepted", bad)
		}
	}
	if NyaaID("https://example.org/view/5", "/torrents.php?id=1") != "" {
		t.Error("a non-nyaa URL gave an ID")
	}
}

func TestDeclareOutranksParse(t *testing.T) {
	r := Release{Title: "[G] Show - 01 [1080p]"}
	r.Normalize()
	r.Declare([]string{"Japanese, English"}, []string{"eng"}, "newznab attr")
	if r.Attrs.AudioLanguages.Provenance != Declared || !r.Attrs.AudioLanguages.Has("en") || !r.Attrs.SubtitleLanguages.Has("en") {
		t.Errorf("%+v %+v", r.Attrs.AudioLanguages, r.Attrs.SubtitleLanguages)
	}
	if !Declared.Known() || !Parsed.Known() || Inferred.Known() || Unknown.Known() {
		t.Error("Known is wrong")
	}
}
