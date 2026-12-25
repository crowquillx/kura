package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// minCompress is the size in bytes below which nothing is compressed: it
// travels in one packet either way.
const minCompress = 1024

// acceptsGzip reads Accept-Encoding (RFC 9110, 12.5.3): gzip must be named,
// or covered by "*", with a quality above 0 and not below the one the
// client gives identity. Without the header, or with a quality that is not
// a number from 0 to 1, the answer is sent as it is.
func acceptsGzip(r *http.Request) bool {
	gz, star, identity := -1.0, -1.0, -1.0
	for _, part := range strings.Split(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		coding, params, _ := strings.Cut(part, ";")
		q := 1.0
		for _, p := range strings.Split(params, ";") {
			if name, v, ok := strings.Cut(p, "="); ok && strings.EqualFold(strings.TrimSpace(name), "q") {
				n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil || !(n >= 0 && n <= 1) {
					n = 0
				}
				q = n
			}
		}
		switch strings.ToLower(strings.TrimSpace(coding)) {
		case "gzip", "x-gzip":
			gz = max(gz, q)
		case "identity":
			identity = q
		case "*":
			star = q
		}
	}
	if gz < 0 {
		gz = star
	}
	return gz > 0 && gz >= identity
}

// uiFile is one file of the web interface with what is derived from its
// content. That is made at the first request for the file and kept: the
// files are embedded and never change while the server runs.
type uiFile struct {
	once sync.Once
	// etag is the entity tag of the file as it is, gzEtag the one of its
	// compressed form: two representations never share a strong tag.
	etag, gzEtag string
	// gz is the compressed form, nil for a file that is served as it is.
	gz []byte
}

// uiFiles lists the files of a built web interface by name. The map does
// not change afterwards, so requests read it without a lock.
func uiFiles(ui fs.FS) map[string]*uiFile {
	files := map[string]*uiFile{}
	if ui == nil {
		return files
	}
	_ = fs.WalkDir(ui, ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files[name] = &uiFile{}
		}
		return nil
	})
	return files
}

// compressibleFile reports whether a file is text by its extension. Images
// and fonts are compressed formats already.
func compressibleFile(name string) bool {
	switch path.Ext(name) {
	case ".js", ".mjs", ".css", ".html", ".svg", ".json", ".txt", ".webmanifest":
		return true
	}
	return false
}

func (f *uiFile) load(ui fs.FS, name string) {
	f.once.Do(func() {
		raw, err := fs.ReadFile(ui, name) //kura:allow-content-io reads a file of the embedded web interface, never media
		if err != nil {
			return
		}
		sum := sha256.Sum256(raw)
		tag := hex.EncodeToString(sum[:12])
		f.etag = `"` + tag + `"`
		if !compressibleFile(name) || len(raw) < minCompress {
			return
		}
		var out bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		if out.Len() < len(raw) {
			f.gz, f.gzEtag = bytes.Clone(out.Bytes()), `"`+tag+`-gz"`
		}
	})
}

// serveUIFile serves a file of the web interface, compressed when the file
// has a compressed form and the client takes it. Conditions and ranges are
// those of http.ServeContent, over the representation the client asked for.
func (s *Server) serveUIFile(w http.ResponseWriter, r *http.Request, name string) {
	asIs := func() {
		http.ServeFileFS(w, r, s.ui, name) //nolint:gosec // G703: name is index.html or a file listed from s.ui, which is an fs.FS without a way out
	}
	f := s.uiFiles[name]
	if f == nil || strings.HasSuffix(r.URL.Path, "/index.html") || strings.Contains(r.URL.Path, "..") {
		asIs() // no such file, a redirect or a refusal: an answer without the file
		return
	}
	f.load(s.ui, name)
	h := w.Header()
	if f.etag != "" {
		h.Set("ETag", f.etag)
	}
	if f.gz != nil {
		h.Add("Vary", "Accept-Encoding")
	}
	if f.gz == nil || !acceptsGzip(r) {
		asIs()
		return
	}
	h.Set("ETag", f.gzEtag)
	h.Set("Content-Encoding", "gzip")
	if r.Header.Get("If-Match") == "" {
		// ServeContent leaves the length out of an encoded answer. It is
		// not set where the answer may be a 412, which has no body.
		h.Set("Content-Length", strconv.Itoa(len(f.gz)))
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.gz))
}
