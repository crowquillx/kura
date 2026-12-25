package library

import (
	"testing"

	"github.com/crowquillx/kura/internal/publish"
)

// An unreadable image keeps its published copy; what stands in for it is
// carried along for where there is none, in order.
func TestUnreadableImages(t *testing.T) {
	load := func() ([]byte, error) { return nil, nil }
	good := func(ext string) Image {
		return Image{Ext: ext, Load: load, Sum: publish.SumContent([]byte(ext)), Size: 3}
	}
	lost := func(ext string) Image { return Image{Ext: ext, Unreadable: true} }
	str := func(i Image) string {
		if !i.ok() {
			return ""
		}
		s, f := "", i.sidecar("A/poster", "k")
		for p := &f; p != nil; p = p.Else {
			if p.Key != "k" || p.Keep == (p.Load != nil || p.Content != nil) {
				t.Errorf("sidecar %+v", *p)
			}
			if p.Keep {
				s += "?"
			}
			s += p.RelPath[len("A/poster."):] + " "
		}
		return s
	}
	for _, c := range []struct {
		name string
		meta Meta
		want string
	}{
		{"nothing", Meta{}, ""},
		{"bytes only", Meta{Poster: []byte("x"), PosterExt: "jpg"}, "jpg "},
		{"cache before bytes", Meta{PosterImage: good("png"), Poster: []byte("x"), PosterExt: "jpg"}, "png "},
		{"lost, bytes stand in", Meta{PosterImage: lost("png"), Poster: []byte("x"), PosterExt: "jpg"}, "?png jpg "},
		{"lost alone", Meta{PosterImage: lost("png")}, "?png "},
		{"season first", Meta{SeasonPoster: good("webp"), PosterImage: good("png")}, "webp "},
		{"all lost", Meta{SeasonPoster: lost("webp"), PosterImage: lost("png").Or(lost("gif")), Poster: []byte("x"), PosterExt: "jpg"}, "?webp ?png ?gif jpg "},
	} {
		if got := str(c.meta.seasonPoster()); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
