package api

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

// rawClient does not add Accept-Encoding and does not unpack an answer.
func rawClient() *http.Client {
	return &http.Client{Transport: &http.Transport{DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAcceptsGzip(t *testing.T) {
	for _, c := range []struct {
		header []string
		want   bool
	}{
		{nil, false}, {[]string{""}, false}, {[]string{"identity"}, false}, {[]string{"br, zstd"}, false},
		{[]string{"gzip"}, true}, {[]string{"GZIP"}, true}, {[]string{"x-gzip"}, true}, {[]string{"gzip, deflate, br, zstd"}, true},
		{[]string{"deflate , gzip ; q=0.5"}, true}, {[]string{"br", "gzip"}, true},
		{[]string{"gzip;q=0"}, false}, {[]string{"gzip; Q=0.000"}, false}, {[]string{"gzip;q=0, *"}, false}, {[]string{"*;q=1, gzip;q=0"}, false},
		{[]string{"gzip;q=0.001"}, true}, {[]string{"gzip;level=1;q=0"}, false},
		{[]string{"*"}, true}, {[]string{"*;q=0"}, false}, {[]string{"br, *;q=0.1"}, true}, {[]string{"gzip, *;q=0"}, true},
		{[]string{"identity;q=1, gzip;q=0.5"}, false}, {[]string{"identity;q=0.5, gzip;q=1.0"}, true}, {[]string{"identity;q=0, gzip"}, true},
		{[]string{"identity, *;q=0.5"}, false},
		{[]string{"gzip;q=abc"}, false}, {[]string{"gzip;q=NaN"}, false}, {[]string{"gzip;q=-1"}, false}, {[]string{"gzip;q=2"}, false}, {[]string{"gzip;q="}, false},
		{[]string{"gzipped"}, false}, {[]string{"not-gzip"}, false},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		for _, v := range c.header {
			r.Header.Add("Accept-Encoding", v)
		}
		if got := acceptsGzip(r); got != c.want {
			t.Errorf("Accept-Encoding %q: gzip %v, want %v", c.header, got, c.want)
		}
	}
}

// testUI is a small interface: a script, a page and a script too small to
// compress, and an image that would shrink but is a compressed type.
func testUI() fstest.MapFS {
	return fstest.MapFS{
		"index.html":      {Data: []byte("<!doctype html><title>Kura</title><!--" + strings.Repeat("page ", 400) + "-->")},
		"small.js":        {Data: []byte("let a = 1;")},
		"assets/app-1.js": {Data: []byte(strings.Repeat("export const answer = 42;\n", 2000))},
		"art.webp":        {Data: bytes.Repeat([]byte("RIFF"), 2000)},
		"font.woff2":      {Data: bytes.Repeat([]byte("wOF2"), 2000)},
	}
}

// TestStaticCompression holds every file of the interface against the file
// itself, for clients that take gzip and clients that do not.
func TestStaticCompression(t *testing.T) {
	ui := testUI()
	h := newHarness(t, harnessOptions{noStart: true, ui: ui})
	c := rawClient()
	get := func(method, path string, opts ...reqOpt) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, h.ts.URL+path, nil)
		h.must(err)
		for _, o := range opts {
			o(req)
		}
		res, err := c.Do(req)
		h.must(err)
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		h.must(err)
		return res, b
	}
	gz := withHeader("Accept-Encoding", "gzip")
	tags := map[string]string{}
	for _, f := range []struct {
		path, file, ct string
		compressed     bool
	}{
		{"/", "index.html", "text/html; charset=utf-8", true},
		{"/library/anything", "index.html", "text/html; charset=utf-8", true},
		{"/assets/app-1.js", "assets/app-1.js", "text/javascript; charset=utf-8", true},
		{"/small.js", "small.js", "text/javascript; charset=utf-8", false},
		{"/art.webp", "art.webp", "image/webp", false},
		{"/font.woff2", "font.woff2", "", false},
	} {
		want := ui[f.file].Data
		plain, body := get("GET", f.path)
		if plain.StatusCode != 200 || !bytes.Equal(body, want) || plain.Header.Get("Content-Encoding") != "" || plain.ContentLength != int64(len(want)) {
			t.Errorf("%s without Accept-Encoding: %d, encoding %q, length %d", f.path, plain.StatusCode, plain.Header.Get("Content-Encoding"), plain.ContentLength)
		}
		res, zbody := get("GET", f.path, gz)
		got := zbody
		if f.compressed {
			if res.Header.Get("Content-Encoding") != "gzip" || len(zbody) >= len(want) {
				t.Fatalf("%s is not compressed: %v", f.path, res.Header)
			}
			got = gunzip(t, zbody)
			if res.Header.Get("Vary") != "Accept-Encoding" || plain.Header.Get("Vary") != "Accept-Encoding" {
				t.Errorf("%s: Vary %q and %q", f.path, plain.Header.Get("Vary"), res.Header.Get("Vary"))
			}
			if res.Header.Get("ETag") == plain.Header.Get("ETag") {
				t.Errorf("%s: both representations have the tag %s", f.path, res.Header.Get("ETag"))
			}
		} else if res.Header.Get("Content-Encoding") != "" || res.Header.Get("Vary") != "" {
			t.Errorf("%s: headers %v on a file that has one representation", f.path, res.Header)
		}
		if res.StatusCode != 200 || !bytes.Equal(got, want) || res.ContentLength != int64(len(zbody)) {
			t.Errorf("%s: %d, %d bytes, length %d", f.path, res.StatusCode, len(got), res.ContentLength)
		}
		if ct := res.Header.Get("Content-Type"); ct != plain.Header.Get("Content-Type") || (f.ct != "" && ct != f.ct) {
			t.Errorf("%s: Content-Type %q and %q", f.path, plain.Header.Get("Content-Type"), ct)
		}
		if cc := res.Header.Get("Cache-Control"); cc != plain.Header.Get("Cache-Control") || (f.file == "index.html") != (cc == "no-cache") {
			t.Errorf("%s: Cache-Control %q", f.path, cc)
		}

		for _, v := range []struct {
			opt  reqOpt
			res  *http.Response
			body []byte
		}{{withHeader("Accept-Encoding", "identity"), plain, body}, {gz, res, zbody}} {
			tag := v.res.Header.Get("ETag")
			if tag == "" {
				t.Fatalf("%s has no ETag", f.path)
			}
			if owner, ok := tags[tag]; ok && owner != f.file+v.res.Header.Get("Content-Encoding") {
				t.Errorf("%s shares its tag with %s", f.path, owner)
			}
			tags[tag] = f.file + v.res.Header.Get("Content-Encoding")

			head, none := get("HEAD", f.path, v.opt)
			if head.StatusCode != 200 || len(none) != 0 {
				t.Errorf("HEAD %s: %d with %d bytes", f.path, head.StatusCode, len(none))
			}
			for _, k := range []string{"Content-Length", "Content-Type", "Content-Encoding", "ETag", "Vary", "Cache-Control"} {
				if head.Header.Get(k) != v.res.Header.Get(k) {
					t.Errorf("HEAD %s: %s is %q, GET has %q", f.path, k, head.Header.Get(k), v.res.Header.Get(k))
				}
			}
			for _, inm := range []string{tag, "W/" + tag, `"other", ` + tag, "*"} {
				nm, none := get("GET", f.path, v.opt, withHeader("If-None-Match", inm))
				if nm.StatusCode != 304 || len(none) != 0 || nm.Header.Get("ETag") != tag || nm.Header.Get("Content-Encoding") != "" || nm.Header.Get("Content-Length") != "" ||
					nm.Header.Get("Vary") != v.res.Header.Get("Vary") {
					t.Errorf("GET %s If-None-Match %s: %d %v", f.path, inm, nm.StatusCode, nm.Header)
				}
			}
			if st, b := get("GET", f.path, v.opt, withHeader("If-None-Match", `"other"`)); st.StatusCode != 200 || !bytes.Equal(b, v.body) {
				t.Errorf("GET %s with another tag: %d", f.path, st.StatusCode)
			}
			if st, b := get("GET", f.path, v.opt, withHeader("If-Match", tag)); st.StatusCode != 200 || !bytes.Equal(b, v.body) {
				t.Errorf("GET %s If-Match: %d", f.path, st.StatusCode)
			}
			if st, b := get("GET", f.path, v.opt, withHeader("If-Match", `"other"`)); st.StatusCode != 412 || len(b) != 0 {
				t.Errorf("GET %s If-Match another tag: %d with %d bytes", f.path, st.StatusCode, len(b))
			}
			// A range is one of the representation the client gets, so parts
			// fetched with the same headers fit together.
			first, a := get("GET", f.path, v.opt, withHeader("Range", "bytes=0-4"))
			rest, b := get("GET", f.path, v.opt, withHeader("Range", "bytes=5-"), withHeader("If-Range", tag))
			if first.StatusCode != 206 || rest.StatusCode != 206 || !bytes.Equal(append(a, b...), v.body) || first.ContentLength != 5 ||
				first.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-4/%d", len(v.body)) || first.Header.Get("Content-Encoding") != v.res.Header.Get("Content-Encoding") {
				t.Errorf("ranges of %s: %d %d %v", f.path, first.StatusCode, rest.StatusCode, first.Header)
			}
			if st, b := get("GET", f.path, v.opt, withHeader("Range", "bytes=5-"), withHeader("If-Range", `"other"`)); st.StatusCode != 200 || !bytes.Equal(b, v.body) {
				t.Errorf("a range of %s with an old If-Range: %d", f.path, st.StatusCode)
			}
			if st, _ := get("GET", f.path, v.opt, withHeader("Range", "bytes=9999999-")); st.StatusCode != 416 || st.Header.Get("Content-Encoding") != "" {
				t.Errorf("a range past the end of %s: %d %v", f.path, st.StatusCode, st.Header)
			}
		}
	}
	// A tag of one representation does not validate the other.
	js, _ := get("GET", "/assets/app-1.js", gz)
	if st, _ := get("GET", "/assets/app-1.js", withHeader("If-None-Match", js.Header.Get("ETag"))); st.StatusCode != 200 {
		t.Errorf("the compressed file's tag validated the plain one: %d", st.StatusCode)
	}
	if st, _ := get("GET", "/index.html", gz); st.StatusCode != 301 || st.Header.Get("Content-Encoding") != "" || st.Header.Get("Location") != "./" {
		t.Errorf("GET /index.html: %d %v", st.StatusCode, st.Header)
	}
	if st, _ := get("POST", "/", gz); st.StatusCode != 405 || st.Header.Get("Content-Encoding") != "" {
		t.Errorf("POST /: %d %v", st.StatusCode, st.Header)
	}
}

// TestStaticCompressedOnce: requests that arrive together get one shared
// compressed form.
func TestStaticCompressedOnce(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true, ui: testUI()})
	f := h.srv.uiFiles["assets/app-1.js"]
	if f.gz != nil {
		t.Fatal("a file was compressed before anybody asked for it")
	}
	var wg sync.WaitGroup
	forms := make([]*byte, 16)
	for i := range forms {
		wg.Go(func() {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "http://localhost/assets/app-1.js", nil)
			r.Header.Set("Accept-Encoding", "gzip")
			h.srv.Handler().ServeHTTP(w, r)
			if w.Code != 200 || f.gz == nil || w.Body.Len() != len(f.gz) {
				t.Errorf("%d with %d bytes", w.Code, w.Body.Len())
				return
			}
			forms[i] = &f.gz[0]
		})
	}
	wg.Wait()
	for _, p := range forms {
		if p != forms[0] {
			t.Fatal("the file was compressed more than once")
		}
	}
}

// compressingProxy is a reverse proxy that compresses what is not
// compressed yet, as nginx, Caddy and Traefik do. With hide, it does not
// tell Kura that the client takes gzip.
func compressingProxy(t *testing.T, target string, hide bool) *httptest.Server {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	p := &httputil.ReverseProxy{
		Transport: &http.Transport{DisableCompression: true},
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			if hide {
				r.Out.Header.Del("Accept-Encoding")
			}
		},
		ModifyResponse: func(res *http.Response) error {
			if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "" || !acceptsGzip(res.Request) && !hide {
				return nil
			}
			raw, err := io.ReadAll(res.Body)
			if err != nil {
				return err
			}
			res.Body.Close()
			var b bytes.Buffer
			zw := gzip.NewWriter(&b)
			_, _ = zw.Write(raw)
			_ = zw.Close()
			res.Body = io.NopCloser(&b)
			res.ContentLength = int64(b.Len())
			res.Header.Set("Content-Length", strconv.Itoa(b.Len()))
			res.Header.Set("Content-Encoding", "gzip")
			if tag := res.Header.Get("ETag"); tag != "" {
				res.Header.Set("ETag", "W/"+tag)
			}
			return nil
		},
	}
	ts := httptest.NewServer(p)
	t.Cleanup(ts.Close)
	return ts
}

// TestStaticBehindACompressingProxy: a file is compressed once, whoever
// does it, and the tag the proxy hands out validates.
func TestStaticBehindACompressingProxy(t *testing.T) {
	ui := testUI()
	h := newHarness(t, harnessOptions{noStart: true, ui: ui})
	for _, hide := range []bool{false, true} {
		ts := compressingProxy(t, h.ts.URL, hide)
		tag := ""
		for _, want := range []int{200, 304} {
			req, _ := http.NewRequest("GET", ts.URL+"/assets/app-1.js", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			if tag != "" {
				req.Header.Set("If-None-Match", tag)
			}
			res, err := rawClient().Do(req)
			h.must(err)
			b, err := io.ReadAll(res.Body)
			h.must(err)
			res.Body.Close()
			if res.StatusCode != want {
				t.Fatalf("hide %v: %d, want %d", hide, res.StatusCode, want)
			}
			if want == 200 && !bytes.Equal(gunzip(t, b), ui["assets/app-1.js"].Data) {
				t.Errorf("hide %v: the file came out different", hide)
			}
			tag = res.Header.Get("ETag")
		}
	}
}
