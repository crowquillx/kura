package acquire

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // BitTorrent v1 names a torrent by the SHA-1 of its info dictionary
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The files a person hands over: a .torrent or an .nzb. Both are untrusted
// input, read here to name the release, size it and list its files, and
// then passed to the backend unchanged. Neither parser panics on bad
// input; both have fuzz tests.

// MaxHandFile is the largest .torrent or .nzb accepted.
const MaxHandFile = 16 << 20

// maxListedFiles bounds the file list kept from one release.
const maxListedFiles = 5000

// ErrBadFile reports a .torrent or .nzb that cannot be read.
var ErrBadFile = errors.New("not a readable file")

// TorrentMeta is what a .torrent says about itself.
type TorrentMeta struct {
	InfoHash string
	Name     string
	Size     int64
	Files    []File
	// FileCount is the number of files, which may exceed len(Files).
	FileCount int
	Trackers  []string
	Private   bool
}

// Magnet is a magnet link for the torrent: its v1 info hash, its name and
// its trackers.
func (t TorrentMeta) Magnet() string {
	v := url.Values{}
	v.Set("dn", t.Name)
	for _, tr := range t.Trackers {
		v.Add("tr", tr)
	}
	return "magnet:?xt=urn:btih:" + t.InfoHash + "&" + v.Encode()
}

// ParseTorrent reads a .torrent: the v1 info hash (SHA-1 of the bencoded
// info dictionary as it stands in the file), the name, the files and the
// trackers. A v2-only torrent has no v1 hash and is refused.
func ParseTorrent(data []byte) (TorrentMeta, error) {
	var t TorrentMeta
	if len(data) == 0 || len(data) > MaxHandFile {
		return t, fmt.Errorf("%w: a .torrent of %d bytes", ErrBadFile, len(data))
	}
	d := &bdec{b: data}
	top, spans, err := d.topDict()
	if err != nil {
		return t, fmt.Errorf("%w: %v", ErrBadFile, err)
	}
	span, ok := spans["info"]
	info, isDict := top["info"].(map[string]any)
	if !ok || !isDict {
		return t, fmt.Errorf("%w: no info dictionary", ErrBadFile)
	}
	if _, v1 := info["pieces"]; !v1 {
		return t, fmt.Errorf("%w: a BitTorrent v2-only torrent has no v1 info hash", ErrBadFile)
	}
	sum := sha1.Sum(data[span[0]:span[1]]) //nolint:gosec // the v1 info hash is SHA-1 by definition
	t.InfoHash = hex.EncodeToString(sum[:])
	t.Name = cleanName(bstr(info["name.utf-8"]))
	if t.Name == "" {
		t.Name = cleanName(bstr(info["name"]))
	}
	t.Private = bint(info["private"]) == 1
	if files, ok := info["files"].([]any); ok {
		for _, f := range files {
			fm, ok := f.(map[string]any)
			if !ok {
				continue
			}
			size := bint(fm["length"])
			if size < 0 {
				return t, fmt.Errorf("%w: a negative file length", ErrBadFile)
			}
			if size > math.MaxInt64-t.Size {
				return t, fmt.Errorf("%w: the file lengths add up to too much", ErrBadFile)
			}
			parts, _ := fm["path.utf-8"].([]any)
			if len(parts) == 0 {
				parts, _ = fm["path"].([]any)
			}
			var names []string
			for _, p := range parts {
				if s := cleanName(bstr(p)); s != "" {
					names = append(names, s)
				}
			}
			t.Size += size
			t.FileCount++
			if len(names) > 0 && len(t.Files) < maxListedFiles {
				t.Files = append(t.Files, File{Name: path.Join(names...), Size: size})
			}
		}
	} else {
		size := bint(info["length"])
		if size < 0 {
			return t, fmt.Errorf("%w: a negative file length", ErrBadFile)
		}
		t.Size, t.FileCount = size, 1
		t.Files = []File{{Name: t.Name, Size: size}}
	}
	seen := map[string]bool{}
	addTracker := func(v any) {
		s := strings.TrimSpace(bstr(v))
		if s != "" && !seen[s] && len(t.Trackers) < 50 {
			seen[s] = true
			t.Trackers = append(t.Trackers, s)
		}
	}
	addTracker(top["announce"])
	if tiers, ok := top["announce-list"].([]any); ok {
		for _, tier := range tiers {
			if list, ok := tier.([]any); ok {
				for _, v := range list {
					addTracker(v)
				}
			}
		}
	}
	sort.Slice(t.Files, func(i, j int) bool { return t.Files[i].Name < t.Files[j].Name })
	return t, nil
}

// cleanName keeps a name to one line of printable text.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

func bstr(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return ""
}

func bint(v any) int64 {
	if n, ok := v.(int64); ok {
		return n
	}
	return 0
}

// bdec is a bencode decoder for untrusted input: byte strings, integers,
// lists and dictionaries, at most maxDepth deep.
type bdec struct {
	b     []byte
	i     int
	depth int
}

const maxDepth = 64

// topDict decodes the top-level dictionary and records where each of its
// values starts and ends in the input.
func (d *bdec) topDict() (map[string]any, map[string][2]int, error) {
	if d.i >= len(d.b) || d.b[d.i] != 'd' {
		return nil, nil, errors.New("does not start with a dictionary")
	}
	d.i++
	out, spans := map[string]any{}, map[string][2]int{}
	for {
		if d.i >= len(d.b) {
			return nil, nil, errors.New("unterminated dictionary")
		}
		if d.b[d.i] == 'e' {
			d.i++
			return out, spans, nil
		}
		k, err := d.str()
		if err != nil {
			return nil, nil, err
		}
		start := d.i
		v, err := d.value()
		if err != nil {
			return nil, nil, err
		}
		out[string(k)], spans[string(k)] = v, [2]int{start, d.i}
	}
}

func (d *bdec) value() (any, error) {
	if d.i >= len(d.b) {
		return nil, errors.New("truncated")
	}
	switch c := d.b[d.i]; {
	case c == 'i':
		end := bytes.IndexByte(d.b[d.i:], 'e')
		if end < 0 || end > 21 {
			return nil, errors.New("bad integer")
		}
		n, err := strconv.ParseInt(string(d.b[d.i+1:d.i+end]), 10, 64)
		if err != nil {
			return nil, errors.New("bad integer")
		}
		d.i += end + 1
		return n, nil
	case c >= '0' && c <= '9':
		return d.str()
	case c == 'l' || c == 'd':
		if d.depth++; d.depth > maxDepth {
			return nil, errors.New("nested too deep")
		}
		defer func() { d.depth-- }()
		d.i++
		var list []any
		dict := map[string]any{}
		for {
			if d.i >= len(d.b) {
				return nil, errors.New("unterminated container")
			}
			if d.b[d.i] == 'e' {
				d.i++
				if c == 'l' {
					return list, nil
				}
				return dict, nil
			}
			if c == 'd' {
				k, err := d.str()
				if err != nil {
					return nil, err
				}
				v, err := d.value()
				if err != nil {
					return nil, err
				}
				dict[string(k)] = v
				continue
			}
			v, err := d.value()
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
	}
	return nil, fmt.Errorf("unexpected byte %q", d.b[d.i])
}

func (d *bdec) str() ([]byte, error) {
	colon := bytes.IndexByte(d.b[d.i:], ':')
	if colon <= 0 || colon > 10 {
		return nil, errors.New("bad string length")
	}
	n, err := strconv.Atoi(string(d.b[d.i : d.i+colon]))
	if err != nil || n < 0 || d.i+colon+1+n > len(d.b) {
		return nil, errors.New("bad string length")
	}
	start := d.i + colon + 1
	d.i = start + n
	return d.b[start:d.i], nil
}

// NZBMeta is what an .nzb says about itself.
type NZBMeta struct {
	// Name is the name in the file's head, "" when it states none.
	Name string
	Size int64
	// Files are the named files, sorted by name.
	Files     []File
	FileCount int
	// Posted are the same files in the order the NZB lists them, which is
	// usually the order they were posted in.
	Posted []NZBFile
}

// NZBFile is one named file of an NZB, where the NZB lists it. It is the
// element of acquisitions.nzb_files.
type NZBFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	// Index is the position of the file among all the NZB's <file>
	// elements, from 0, counting the files whose subject quotes no name.
	Index int `json:"index"`
}

// subjectName is the file name a usenet subject quotes.
var subjectName = regexp.MustCompile(`"([^"]{1,300})"`)

// ParseNZB reads an .nzb: the name its head states, the files the
// subjects name and the size the segments add up to.
func ParseNZB(data []byte) (NZBMeta, error) {
	var m NZBMeta
	if len(data) == 0 || len(data) > MaxHandFile {
		return m, fmt.Errorf("%w: an .nzb of %d bytes", ErrBadFile, len(data))
	}
	var doc struct {
		XMLName xml.Name `xml:"nzb"`
		Meta    []struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"head>meta"`
		Files []struct {
			Subject  string `xml:"subject,attr"`
			Segments []struct {
				Bytes int64 `xml:"bytes,attr"`
			} `xml:"segments>segment"`
		} `xml:"file"`
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	if err := dec.Decode(&doc); err != nil {
		return m, fmt.Errorf("%w: %v", ErrBadFile, err)
	}
	if len(doc.Files) == 0 {
		return m, fmt.Errorf("%w: the .nzb lists no file", ErrBadFile)
	}
	for _, meta := range doc.Meta {
		if t := strings.ToLower(meta.Type); (t == "name" || t == "title") && m.Name == "" {
			m.Name = cleanName(meta.Value)
		}
	}
	for i, f := range doc.Files {
		var size int64
		for _, s := range f.Segments {
			if s.Bytes <= 0 {
				continue
			}
			if s.Bytes > math.MaxInt64-m.Size {
				return m, fmt.Errorf("%w: the segment sizes add up to too much", ErrBadFile)
			}
			size += s.Bytes
			m.Size += s.Bytes
		}
		m.FileCount++
		name := ""
		if sm := subjectName.FindStringSubmatch(f.Subject); sm != nil {
			name = cleanName(sm[1])
		}
		if name != "" && len(m.Files) < maxListedFiles {
			m.Files = append(m.Files, File{Name: name, Size: size})
			m.Posted = append(m.Posted, NZBFile{Name: name, Size: size, Index: i})
		}
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Name < m.Files[j].Name })
	return m, nil
}
