package acquire

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // the v1 info hash, computed independently of the parser
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// benc encodes a value the way a .torrent is written: dictionary keys
// sorted, strings length-prefixed. Tests build torrents with it.
func benc(v any) []byte {
	var b bytes.Buffer
	var enc func(v any)
	enc = func(v any) {
		switch x := v.(type) {
		case int:
			fmt.Fprintf(&b, "i%de", x)
		case int64:
			fmt.Fprintf(&b, "i%de", x)
		case string:
			fmt.Fprintf(&b, "%d:%s", len(x), x)
		case []any:
			b.WriteByte('l')
			for _, e := range x {
				enc(e)
			}
			b.WriteByte('e')
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			b.WriteByte('d')
			for _, k := range keys {
				enc(k)
				enc(x[k])
			}
			b.WriteByte('e')
		default:
			panic(fmt.Sprintf("benc: %T", v))
		}
	}
	enc(v)
	return b.Bytes()
}

// testTorrent builds a .torrent with the given info dictionary and returns
// it with its v1 info hash.
func testTorrent(info map[string]any, extra map[string]any) ([]byte, string) {
	top := map[string]any{"info": info}
	for k, v := range extra {
		top[k] = v
	}
	sum := sha1.Sum(benc(info)) //nolint:gosec // the v1 info hash
	return benc(top), hex.EncodeToString(sum[:])
}

// TestTorrentForHandoff is a multi-file .torrent for tests elsewhere in the
// package: three episodes of a batch.
func multiFileTorrent() ([]byte, string) {
	return testTorrent(map[string]any{
		"name":         "[Kulot] Kura no Shiro (01-03) [BD 1080p]",
		"piece length": 262144,
		"pieces":       strings.Repeat("x", 20),
		"files": []any{
			map[string]any{"length": 1_000_000_003, "path": []any{"[Kulot] Kura no Shiro - 03 [BD 1080p].mkv"}},
			map[string]any{"length": 1_000_000_001, "path": []any{"[Kulot] Kura no Shiro - 01 [BD 1080p].mkv"}},
			map[string]any{"length": 1_000_000_002, "path": []any{"Extras", "[Kulot] Kura no Shiro - 02 [BD 1080p].mkv"}},
		},
	}, map[string]any{"announce": "https://tracker.example/announce", "announce-list": []any{[]any{"https://tracker.example/announce", "udp://other.example:1337"}}})
}

func TestParseTorrent(t *testing.T) {
	data, hash := multiFileTorrent()
	got, err := ParseTorrent(data)
	if err != nil {
		t.Fatal(err)
	}
	want := TorrentMeta{InfoHash: hash, Name: "[Kulot] Kura no Shiro (01-03) [BD 1080p]", Size: 3_000_000_006, FileCount: 3,
		Files: []File{
			{Name: "Extras/[Kulot] Kura no Shiro - 02 [BD 1080p].mkv", Size: 1_000_000_002},
			{Name: "[Kulot] Kura no Shiro - 01 [BD 1080p].mkv", Size: 1_000_000_001},
			{Name: "[Kulot] Kura no Shiro - 03 [BD 1080p].mkv", Size: 1_000_000_003},
		},
		Trackers: []string{"https://tracker.example/announce", "udp://other.example:1337"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if m := got.Magnet(); !strings.HasPrefix(m, "magnet:?xt=urn:btih:"+hash+"&") || !strings.Contains(m, "tr=udp%3A%2F%2Fother.example%3A1337") {
		t.Errorf("magnet: %s", m)
	}

	single, hash1 := testTorrent(map[string]any{"name": "[SubsPlease] Kura no Shiro - 05 (1080p) [ABCD1234].mkv", "length": 734003200, "pieces": strings.Repeat("y", 20), "private": 1}, nil)
	got, err = ParseTorrent(single)
	if err != nil || got.InfoHash != hash1 || got.FileCount != 1 || got.Size != 734003200 || !got.Private || len(got.Trackers) != 0 ||
		got.Files[0].Name != "[SubsPlease] Kura no Shiro - 05 (1080p) [ABCD1234].mkv" {
		t.Fatalf("single file: %+v, %v", got, err)
	}

	v2only, _ := testTorrent(map[string]any{"name": "x", "meta version": 2, "file tree": map[string]any{}}, nil)
	bad := map[string][]byte{
		"empty":         nil,
		"not bencode":   []byte("<html>"),
		"no info":       benc(map[string]any{"announce": "x"}),
		"truncated":     data[:len(data)/2],
		"v2 only":       v2only,
		"negative size": benc(map[string]any{"info": map[string]any{"name": "x", "length": -5, "pieces": "p"}}),
		"huge sizes": benc(map[string]any{"info": map[string]any{"name": "x", "pieces": "p", "files": []any{
			map[string]any{"length": math.MaxInt64, "path": []any{"a"}}, map[string]any{"length": math.MaxInt64, "path": []any{"b"}}}}}),
		"deep":        []byte("d4:info" + strings.Repeat("l", 200) + strings.Repeat("e", 200) + "e"),
		"huge string": []byte("d4:info99999999:xe"),
	}
	for name, b := range bad {
		if _, err := ParseTorrent(b); !errors.Is(err, ErrBadFile) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

const testNZB = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE nzb PUBLIC "-//newzBin//DTD NZB 1.1//EN" "http://www.newzbin.com/DTD/nzb/nzb-1.1.dtd">
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
 <head><meta type="name">[Kulot] Kura no Shiro - 04 [BD 1080p]</meta><meta type="category">Anime</meta></head>
 <file poster="p &lt;p@example.invalid&gt;" date="1700000000" subject="[1/2] - &quot;[Kulot] Kura no Shiro - 04 [BD 1080p].mkv&quot; yEnc (1/2)">
  <groups><group>alt.binaries.example</group></groups>
  <segments><segment bytes="700000" number="1">a@example.invalid</segment><segment bytes="300000" number="2">b@example.invalid</segment></segments>
 </file>
 <file poster="p" date="1700000000" subject="[2/2] - &quot;[Kulot] Kura no Shiro - 04 [BD 1080p].par2&quot; yEnc (1/1)">
  <segments><segment bytes="1000" number="1">c@example.invalid</segment></segments>
 </file>
</nzb>`

func TestParseNZB(t *testing.T) {
	got, err := ParseNZB([]byte(testNZB))
	if err != nil {
		t.Fatal(err)
	}
	want := NZBMeta{Name: "[Kulot] Kura no Shiro - 04 [BD 1080p]", Size: 1_001_000, FileCount: 2, Files: []File{
		{Name: "[Kulot] Kura no Shiro - 04 [BD 1080p].mkv", Size: 1_000_000},
		{Name: "[Kulot] Kura no Shiro - 04 [BD 1080p].par2", Size: 1000},
	}, Posted: []NZBFile{
		{Name: "[Kulot] Kura no Shiro - 04 [BD 1080p].mkv", Size: 1_000_000, Index: 0},
		{Name: "[Kulot] Kura no Shiro - 04 [BD 1080p].par2", Size: 1000, Index: 1},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	for name, b := range map[string]string{"empty": "", "html": "<html><body>no</body></html>", "no files": `<nzb><head></head></nzb>`, "broken": `<nzb><file subject="x"><segments>`,
		"huge file":  `<nzb><file><segments><segment bytes="9223372036854775807"/><segment bytes="1"/></segments></file></nzb>`,
		"huge files": `<nzb><file><segments><segment bytes="9223372036854775807"/></segments></file><file><segments><segment bytes="1"/></segments></file></nzb>`} {
		if _, err := ParseNZB([]byte(b)); !errors.Is(err, ErrBadFile) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func FuzzParseTorrent(f *testing.F) {
	data, _ := multiFileTorrent()
	f.Add(data)
	f.Add([]byte("d4:infod4:name1:x6:lengthi1e6:pieces1:pee"))
	f.Add([]byte("li1e"))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := ParseTorrent(b)
		if err == nil && (len(m.InfoHash) != 40 || m.Size < 0 || len(m.Files) > maxListedFiles) {
			t.Fatalf("accepted with %+v", m)
		}
	})
}

func FuzzParseNZB(f *testing.F) {
	f.Add([]byte(testNZB))
	f.Add([]byte(`<nzb><file subject="&quot;a.mkv&quot;"><segments><segment bytes="-4"/></segments></file></nzb>`))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := ParseNZB(b)
		if err == nil && (m.Size < 0 || m.FileCount == 0 || len(m.Posted) != len(m.Files)) {
			t.Fatalf("accepted with %+v", m)
		}
	})
}
