package api

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/crowquillx/kura/internal/store/db"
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

// takesGzip makes a request that of a current browser.
var takesGzip = withHeader("Accept-Encoding", "gzip, deflate, br, zstd")

// raw sends a request as the harness client's user without unpacking the
// answer or asking for compression on its own.
func (h *harness) raw(method, path string, opts ...reqOpt) response {
	h.t.Helper()
	c := rawClient()
	c.Jar = h.client.Jar
	return h.doWith(c, method, path, nil, opts...)
}

// serveRoute serves one made-up route through the server's own wrapper.
func (h *harness) serveRoute(rt Route) string {
	h.t.Helper()
	rt.Path = "/test"
	ts := httptest.NewServer(h.srv.wrap(rt))
	h.t.Cleanup(ts.Close)
	return ts.URL
}

func fetch(t *testing.T, method, url string, opts ...reqOpt) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range opts {
		o(req)
	}
	res, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, b
}

// TestUncompressedRoutes pins the routes whose answers are never
// compressed (docs/security.md, "Compressed answers"). A new route about a
// credential belongs among them.
func TestUncompressedRoutes(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	var got []string
	for _, rt := range h.srv.Routes() {
		if rt.Method != "GET" {
			if rt.compresses() || rt.NoCompress {
				t.Errorf("%s %s: only a GET is marked or compressed", rt.Method, rt.Path)
			}
			continue
		}
		if rt.compresses() {
			for _, p := range []string{"/settings", "/auth", "/setup", "/indexers", "/backends", "/arr-sources", "/webhooks", "/backups/", "/events/stream"} {
				if strings.HasPrefix(rt.Path, p) {
					t.Errorf("GET %s is about a credential or a stream and is compressed", rt.Path)
				}
			}
			continue
		}
		got = append(got, rt.Path)
	}
	want := []string{"/acquisitions/{id}", "/arr-sources", "/arr-sources/{id}", "/auth/api-keys", "/auth/me", "/backends", "/backends/{id}", "/backends/{id}/capabilities",
		"/backups/{name}", "/blocklist", "/events/stream", "/indexers", "/indexers/{id}", "/indexers/{id}/capabilities", "/settings", "/settings/anidb", "/settings/anilist",
		"/settings/media-server", "/settings/seadex", "/settings/tmdb", "/setup/status", "/webhooks", "/webhooks/kinds", "/webhooks/{id}", "/webhooks/{id}/deliveries"}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("uncompressed GET routes:\n got  %v\n want %v", got, want)
	}
}

// TestCompressedAnswersAreTheSame asks every GET route twice, by a client
// that takes gzip and by one that sends no Accept-Encoding, and compares:
// the same status, the same bytes, and gzip exactly where it belongs. It
// also looks for every stored secret in every compressed answer.
func TestCompressedAnswersAreTheSame(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	lib, _ := h.addRoots()
	for range 3 {
		h.runJob(fmt.Sprintf("/storage/roots/%d/scan", int64(lib)), nil)
	}
	const secret = "canary-secret-5bd1e995"
	h.want(h.do("POST", "/indexers", M{"name": "ix", "kind": "torznab", "base_url": "http://127.0.0.1:1", "api_key": secret, "enabled": false}), 201)
	h.want(h.do("POST", "/backends", M{"name": "be", "kind": "decypharr-torrent", "base_url": "http://127.0.0.1:1", "secret": secret, "download_dir": "/downloads", "enabled": false}), 201)
	h.want(h.do("POST", "/arr-sources", M{"name": "arr", "kind": "sonarr", "base_url": "http://127.0.0.1:1", "api_key": secret}), 201)
	h.want(h.do("POST", "/webhooks", M{"name": "hook", "url": "http://127.0.0.1:1/" + secret, "secret": secret, "enabled": false}), 201)
	def := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	h.want(h.do("POST", "/quality-profiles", M{"name": "default", "document": def.Body["document"]}), 201)
	compatKey := h.want(h.do("POST", "/auth/api-keys", M{"name": "seerr", "scopes": []string{ScopeSonarrCompat}}), 201).Body["key"].(string)
	session := ""
	base, _ := url.Parse(h.ts.URL)
	for _, c := range h.client.Jar.Cookies(base) {
		session = c.Value
	}
	if session == "" {
		t.Fatal("no session")
	}

	query := map[string]string{"/mapping/lookup": "?aid=239&kind=R&number=103&provider=tvdb&ordering=aired", "/episodes/resolve": "?tvdb=78857&season=3&episode=20",
		"/series/lookup": "?term=tvdb:78857", "/episode": "?seriesId=1", "/movie/lookup": "?term=tmdb:1", "/movie/lookup/tmdb": "?tmdbId=1"}
	compressed, compat := 0, 0
	for _, rt := range h.srv.Routes() {
		if rt.Method != "GET" || rt.Path == "/events/stream" || strings.HasSuffix(rt.Path, "/capabilities") {
			continue // the stream does not end; the capabilities ask another server
		}
		path := rt.Path
		for strings.Contains(path, "{") {
			i, j := strings.Index(path, "{"), strings.Index(path, "}")
			path = path[:i] + "1" + path[j+1:]
		}
		for suffix, q := range query {
			if strings.HasSuffix(rt.Path, suffix) {
				path += q
			}
		}
		var opts []reqOpt
		if rt.SonarrCompat {
			opts = append(opts, withHeader(apiKeyHeader, compatKey))
		}
		// Two answers without compression first: one that changes from
		// request to request (a clock, a counter) is not compared by bytes.
		first := h.raw("GET", path, opts...)
		gz := h.raw("GET", path, append(opts, takesGzip)...)
		second := h.raw("GET", path, opts...)
		if first.Header.Get("Content-Encoding") != "" || second.Header.Get("Content-Encoding") != "" {
			t.Errorf("GET %s is compressed for a client that did not ask", path)
		}
		if gz.Status != first.Status {
			t.Errorf("GET %s: %d with gzip, %d without", path, gz.Status, first.Status)
		}
		isJSON := strings.HasPrefix(first.Header.Get("Content-Type"), "application/json")
		steady := bytes.Equal(first.Raw, second.Raw)
		body := gz.Raw
		if gz.Header.Get("Content-Encoding") == "gzip" {
			compressed++
			if rt.SonarrCompat {
				compat++
			}
			body = gunzip(t, gz.Raw)
			if !rt.compresses() || !isJSON || first.Status != 200 || len(body) < minCompress {
				t.Errorf("GET %s is compressed: %d, %d bytes, %s", path, gz.Status, len(body), first.Header.Get("Content-Type"))
			}
			if n, _ := strconv.Atoi(gz.Header.Get("Content-Length")); n != len(gz.Raw) {
				t.Errorf("GET %s: Content-Length %q for %d bytes", path, gz.Header.Get("Content-Length"), len(gz.Raw))
			}
			for _, s := range []string{secret, session, compatKey, adminPass} {
				if bytes.Contains(body, []byte(s)) {
					t.Errorf("the compressed answer of GET %s holds a secret", path)
				}
			}
		} else if rt.compresses() && isJSON && first.Status == 200 && len(first.Raw) >= minCompress && len(second.Raw) >= minCompress {
			t.Errorf("GET %s has %d bytes and is not compressed", path, len(first.Raw))
		}
		if steady && !bytes.Equal(body, first.Raw) {
			t.Errorf("GET %s: the answers differ:\n%s\n%s", path, first.Raw, body)
		}
		if v := gz.Header.Get("Vary"); v != first.Header.Get("Vary") || (v == "Accept-Encoding") != (rt.compresses() && isJSON && first.Status == 200) {
			t.Errorf("GET %s: Vary %q", path, v)
		}
	}
	if compressed < 10 || compat < 1 {
		t.Errorf("only %d compressed answers, %d of the Sonarr-compatible API: the comparison shows little", compressed, compat)
	}

	// Behind a proxy that compresses as well, whether or not it passes the
	// client's Accept-Encoding on.
	want := h.want(h.raw("GET", "/quality-profiles/default"), 200).Raw
	for _, hide := range []bool{false, true} {
		ts := compressingProxy(t, h.ts.URL, hide)
		c := rawClient()
		c.Jar = h.client.Jar // cookies ignore the port
		res, err := http.NewRequest("GET", ts.URL+Prefix+"/quality-profiles/default", nil)
		h.must(err)
		takesGzip(res)
		out, err := c.Do(res)
		h.must(err)
		b, err := io.ReadAll(out.Body)
		h.must(err)
		out.Body.Close()
		if out.Header.Get("Content-Encoding") != "gzip" || !bytes.Equal(gunzip(t, b), want) {
			t.Errorf("behind a proxy (hide %v): %d %v", hide, out.StatusCode, out.Header)
		}
	}
}

type panicky struct{}

func (panicky) MarshalJSON() ([]byte, error) { panic("midway") }

// TestCompressionLeavesTheRestAlone runs made-up handlers through the
// server's wrapper: everything that is not a large JSON 200 is as it was.
func TestCompressionLeavesTheRestAlone(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	big := strings.Repeat("kura ", 2000)
	small := M{"a": 1}
	at := func(n int) M { return M{"s": strings.Repeat("x", n-len(`{"s":""}`)-1)} } // a body of n bytes with its newline
	for _, c := range []struct {
		name    string
		route   Route
		status  int
		gzip    bool
		body    string // the start of the body
		handler func(w http.ResponseWriter, r *http.Request) error
	}{
		{"large", Route{}, 200, true, `{"s":"kura `, func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 200, M{"s": big}) }},
		{"one kB", Route{}, 200, true, `{"s":"x`, func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 200, at(minCompress)) }},
		{"a byte less", Route{}, 200, false, `{"s":"x`, func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 200, at(minCompress-1)) }},
		{"small", Route{}, 200, false, `{"a":1}`, func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 200, small) }},
		{"marked", Route{NoCompress: true}, 200, false, `{"s":"kura `, func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 200, M{"s": big}) }},
		{"a stream", Route{Stream: true}, 200, false, `{"s":"kura `, func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 200, M{"s": big}) }},
		{"a POST", Route{Method: "POST"}, 200, false, `{"s":"kura `, func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 200, M{"s": big}) }},
		{"503 with a body", Route{}, 503, false, `{"s":"kura `, func(w http.ResponseWriter, _ *http.Request) error { return writeJSON(w, 503, M{"s": big}) }},
		{"no body", Route{}, 204, false, "", func(w http.ResponseWriter, _ *http.Request) error { w.WriteHeader(204); return nil }},
		{"not modified", Route{}, 304, false, "", func(w http.ResponseWriter, _ *http.Request) error { w.WriteHeader(304); return nil }},
		{"nothing written", Route{}, 200, false, "", func(http.ResponseWriter, *http.Request) error { return nil }},
		{"text", Route{}, 200, false, "kura ", func(w http.ResponseWriter, _ *http.Request) error { _, err := io.WriteString(w, big); return err }},
		{"an image", Route{}, 200, false, "kura ", func(w http.ResponseWriter, r *http.Request) error { return serveImage(w, r, []byte(big), "webp", "x") }},
		{"an error", Route{}, 422, false, `{"error":{"code":"validation_failed"`, func(http.ResponseWriter, *http.Request) error { return errField("f", big) }},
		{"an error after a body", Route{}, 200, true, `{"s":"kura `, func(w http.ResponseWriter, _ *http.Request) error {
			_ = writeJSON(w, 200, M{"s": big})
			return errors.New("too late")
		}},
		{"a panic", Route{}, 500, false, `{"error":{"code":"internal"`, func(http.ResponseWriter, *http.Request) error { panic("early") }},
		{"a panic while encoding", Route{}, 500, false, `{"error":{"code":"internal"`, func(w http.ResponseWriter, _ *http.Request) error {
			return writeJSON(w, 200, []any{big, panicky{}})
		}},
		{"a panic after a body", Route{}, 200, true, `{"s":"kura `, func(w http.ResponseWriter, _ *http.Request) error {
			_ = writeJSON(w, 200, M{"s": big})
			panic("late")
		}},
		{"a value JSON cannot hold", Route{}, 500, false, `{"error":{"code":"internal"`, func(w http.ResponseWriter, _ *http.Request) error {
			return writeJSON(w, 200, []any{big, func() {}})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rt := c.route
			if rt.Method == "" {
				rt.Method = "GET"
			}
			rt.handler = c.handler
			u := h.serveRoute(rt)
			res, b := fetch(t, rt.Method, u, takesGzip)
			if (res.Header.Get("Content-Encoding") == "gzip") != c.gzip {
				t.Fatalf("headers %v", res.Header)
			}
			if c.gzip {
				b = gunzip(t, b)
			}
			if res.StatusCode != c.status || !strings.HasPrefix(string(b), c.body) || (c.body == "") != (len(b) == 0) {
				t.Errorf("%d %.80s", res.StatusCode, b)
			}
			if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") && !json.Valid(b) {
				t.Errorf("not JSON: %.80s", b)
			}
			if rt.Method != "GET" {
				return
			}
			head, none := fetch(t, "HEAD", u, takesGzip)
			if head.StatusCode != c.status || len(none) != 0 || head.Header.Get("Content-Encoding") != res.Header.Get("Content-Encoding") {
				t.Errorf("HEAD: %d %v", head.StatusCode, head.Header)
			}
			if c.gzip && head.Header.Get("Content-Length") != res.Header.Get("Content-Length") {
				t.Errorf("HEAD: Content-Length %q, GET has %q", head.Header.Get("Content-Length"), res.Header.Get("Content-Length"))
			}
		})
	}
}

// TestFlushOnACompressedRoute: a handler that flushes and moves its
// deadline through http.ResponseController still can, and what it wrote
// arrives before it goes on.
func TestFlushOnACompressedRoute(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	more := make(chan struct{})
	u := h.serveRoute(Route{Method: "GET", handler: func(w http.ResponseWriter, _ *http.Request) error {
		rc := http.NewResponseController(w)
		if err := errors.Join(rc.SetWriteDeadline(time.Now().Add(time.Minute)), func() error { _, err := io.WriteString(w, "one\n"); return err }(), rc.Flush()); err != nil {
			t.Error(err)
		}
		<-more
		_, err := io.WriteString(w, "two\n")
		return err
	}})
	req, _ := http.NewRequest("GET", u, nil)
	takesGzip(req)
	res, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}, Timeout: 10 * time.Second}).Do(req)
	h.must(err)
	defer res.Body.Close()
	rd := bufio.NewReader(res.Body)
	if line, err := rd.ReadString('\n'); err != nil || line != "one\n" {
		t.Fatalf("%q %v", line, err)
	}
	close(more)
	if line, err := rd.ReadString('\n'); err != nil || line != "two\n" {
		t.Fatalf("%q %v", line, err)
	}
}

// TestEventStreamIsNotCompressed: one event reaches a client that takes
// gzip as it is, with nothing sent after it that could push it out: no
// heartbeat comes within the test.
func TestEventStreamIsNotCompressed(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true, heartbeat: time.Hour})
	h.setupAndLogin()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.ts.URL+Prefix+"/events/stream?format=named", nil)
	takesGzip(req)
	c := rawClient()
	c.Jar = h.client.Jar
	res, err := c.Do(req)
	h.must(err)
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	rd := bufio.NewReader(res.Body)
	until := func(prefix string) string {
		t.Helper()
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("waiting for %q: %v", prefix, err)
			}
			if strings.HasPrefix(line, prefix) {
				return line
			}
		}
	}
	until(": connected")
	h.must(h.rt.Store.Tx(h.ctx, func(q *db.Queries) error { return h.rt.Store.Emit(h.ctx, q, "test.single", M{"n": 1}) }))
	h.srv.hub.poke()
	until("event: test.single")
	if data := until("data: "); !strings.Contains(data, `"n":1`) {
		t.Errorf("data %q", data)
	}
	if line, err := rd.ReadString('\n'); err != nil || line != "\n" {
		t.Errorf("the event did not arrive whole: %q %v", line, err)
	}
}

// TestBackupIsNotCompressed downloads an archive with a client that takes
// gzip.
func TestBackupIsNotCompressed(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	h.runJob("/backups", M{})
	name := items(h.want(h.do("GET", "/backups", nil), 200))[0]["name"].(string)
	r := h.want(h.raw("GET", "/backups/"+name, takesGzip), 200)
	if r.Header.Get("Content-Encoding") != "" || r.Header.Get("Vary") != "" || r.Header.Get("Content-Length") != strconv.Itoa(len(r.Raw)) {
		t.Errorf("a backup of %d bytes: %v", len(r.Raw), r.Header)
	}
}

// TestCompressedAnswersToSlowClients: clients that read slowly, leave
// midway or read at once share the pools, and nobody gets another's bytes.
// Run it with -race.
func TestCompressedAnswersToSlowClients(t *testing.T) {
	h := newHarness(t, harnessOptions{noStart: true})
	// Random digits, so that the compressed answer is larger than the
	// socket buffers and the server has to wait for the client.
	body := func(n int) M {
		x := uint64(n)*0x9E3779B97F4A7C15 + 1 //nolint:gosec // a test pattern
		words := make([]string, 60_000)
		for i := range words {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			words[i] = strconv.FormatUint(x, 36)
		}
		return M{"n": n, "words": words}
	}
	bodies := make([]M, 4)
	want := make([][]byte, len(bodies))
	for n := range bodies {
		bodies[n] = body(n)
		want[n], _ = json.Marshal(bodies[n])
		want[n] = append(want[n], '\n')
	}
	u := h.serveRoute(Route{Method: "GET", handler: func(w http.ResponseWriter, r *http.Request) error {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		return writeJSON(w, 200, bodies[n])
	}})
	rounds := 24
	if raceEnabled {
		rounds = 12
	}
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Go(func() {
			n := i % len(bodies)
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s?n=%d", u, n), nil)
			takesGzip(req)
			res, err := rawClient().Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer res.Body.Close()
			switch i % 3 {
			case 0: // leaves midway
				_, _ = io.CopyN(io.Discard, res.Body, 10_000)
				return
			case 1: // reads slowly
				var got bytes.Buffer
				for {
					_, err := io.CopyN(&got, res.Body, 64<<10)
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Error(err)
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				if !bytes.Equal(gunzip(t, got.Bytes()), want[n]) {
					t.Errorf("a slow client got another body than %d", n)
				}
			default:
				b, err := io.ReadAll(res.Body)
				if err != nil {
					t.Error(err)
					return
				}
				if !bytes.Equal(gunzip(t, b), want[n]) {
					t.Errorf("a client got another body than %d", n)
				}
			}
		})
	}
	wg.Wait()
}

// blockedWriter is a client that does not take its answer until released.
type blockedWriter struct {
	*httptest.ResponseRecorder
	writing, release chan struct{}
}

func (b *blockedWriter) Write(p []byte) (int, error) {
	close(b.writing)
	<-b.release
	return b.ResponseRecorder.Write(p)
}

// TestABlockedClientKeepsItsBuffer: while one client blocks in the write,
// other requests use the pools, and its answer is still its own.
func TestABlockedClientKeepsItsBuffer(t *testing.T) {
	slow := &blockedWriter{ResponseRecorder: httptest.NewRecorder(), writing: make(chan struct{}), release: make(chan struct{})}
	value := func(s string) M { return M{"s": strings.Repeat(s, 5000)} }
	done := make(chan error)
	go func() { done <- writeGzipJSON(slow, value("slow")) }()
	<-slow.writing
	for range 50 {
		w := httptest.NewRecorder()
		if err := writeGzipJSON(w, value("fast")); err != nil || !strings.HasPrefix(string(gunzip(t, w.Body.Bytes())), `{"s":"fastfast`) {
			t.Fatalf("%v", err)
		}
	}
	close(slow.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := string(gunzip(t, slow.Body.Bytes())); got != `{"s":"`+strings.Repeat("slow", 5000)+"\"}\n" {
		t.Errorf("the blocked client got %.60s", got)
	}
}

// BenchmarkWriteJSON is the cost of one large list, as it is and compressed.
func BenchmarkWriteJSON(b *testing.B) {
	list := make([]M, 500)
	for i := range list {
		list[i] = M{"id": i, "aid": 1000 + i*7, "title": fmt.Sprintf("Kura Perf %d", i*7919%500), "kind": "TV", "episodes_available": i % 27, "episodes_missing": i % 3,
			"episode_count": 26, "monitored": i%4 == 0, "poster": fmt.Sprintf("/api/v1/anime/%d/poster", i), "updated_at": "2026-12-01T00:00:00Z"}
	}
	body := M{"items": list, "total": len(list)}
	for _, gz := range []bool{false, true} {
		b.Run(fmt.Sprintf("gzip=%v", gz), func(b *testing.B) {
			b.ReportAllocs()
			size := 0
			for b.Loop() {
				rec := httptest.NewRecorder()
				if err := writeJSON(&statusWriter{ResponseWriter: rec, compress: true, gzip: gz}, http.StatusOK, body); err != nil {
					b.Fatal(err)
				}
				size = rec.Body.Len()
			}
			b.ReportMetric(float64(size), "bytes")
		})
	}
}
