package acquire

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/testfakes"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

const token = "decypharr-token-0123456789"

func hash(c byte) string { return strings.Repeat(string(c), 40) }

func magnet(h string) string { return "magnet:?xt=urn:btih:" + h }

type fakeRig struct {
	mem  *fsmeta.MemFS
	fake *testfakes.Decypharr
}

func newFake(t *testing.T) fakeRig {
	t.Helper()
	mem := fsmeta.NewMemFS()
	if err := mem.Mount("/mnt/debrid", 7); err != nil {
		t.Fatal(err)
	}
	f := testfakes.NewDecypharr(token, mem, "/downloads", "/mnt/debrid")
	t.Cleanup(f.Close)
	return fakeRig{mem: mem, fake: f}
}

func backend(t *testing.T, r fakeRig, kind, secret string) Backend {
	t.Helper()
	cfg := Config{ID: 1, Name: "decypharr", Kind: kind, BaseURL: r.fake.Server.URL, Secret: secret, Category: "kura", DownloadDir: "/downloads"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	b, err := New(cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecypharrTorrent(t *testing.T) {
	r := newFake(t)
	ctx := context.Background()
	b := backend(t, r, KindDecypharrTorrent, token)
	r.fake.Torrent(hash('a'), "[G] Kura no Shiro - 03 [1080p].mkv", true, testfakes.FakeFile{Name: "[G] Kura no Shiro - 03 [1080p].mkv", Size: 700})
	r.fake.Torrent(hash('b'), "uncached", false, testfakes.FakeFile{Name: "x.mkv", Size: 1})
	blocked := hash('c')
	r.fake.NZB(blocked, "", true) // content marked "fail": the provider blocks it

	if v, err := b.Ping(ctx); err != nil || v != "v4.3.2" {
		t.Fatalf("ping %q %v", v, err)
	}
	if caps := b.Capabilities(); caps.CacheProbe != CacheProbeBySubmit || caps.ManifestFullPaths || !caps.ManifestMayBeFiltered || !caps.SymlinkTree || caps.FileSelection {
		t.Errorf("capabilities %+v", caps)
	}
	// The add is the cache check.
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: hash('b'), Magnet: magnet(hash('b'))}, "kura"); !errors.Is(err, ErrNotCached) {
		t.Fatalf("uncached add: %v", err)
	}
	if r.fake.QueueLen() != 0 {
		t.Error("a cache miss left a queue entry")
	}
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: blocked, Magnet: magnet(blocked)}, "kura"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("blocked add: %v", err)
	}
	// A provider_error is the provider refusing this release for now; a
	// status without Decypharr's code is the route, not the release.
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: hash('d'), Magnet: magnet(hash('d'))}, "kura"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a provider_error is a refusal: %v", err)
	}
	for _, c := range []struct {
		status int
		want   error
	}{{404, ErrUnavailable}, {502, ErrBusy}, {202, ErrUnavailable}, {302, ErrUnavailable}} {
		r.fake.AddStatus = c.status
		job, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: hash('a'), Magnet: magnet(hash('a'))}, "kura")
		if !errors.Is(err, c.want) || errors.Is(err, ErrNotCached) || job != "" {
			t.Errorf("add answered %d without a code: job %q, %v; want %v", c.status, job, err, c.want)
		}
	}
	r.fake.AddStatus = 0
	// A category is mandatory; Kura refuses before the backend has to.
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: hash('a'), Magnet: magnet(hash('a'))}, ""); !errors.Is(err, ErrInvalidRelease) {
		t.Fatalf("add without a category: %v", err)
	}
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, Magnet: "magnet:?dn=nothing"}, "kura"); !errors.Is(err, ErrInvalidRelease) {
		t.Fatalf("add without a hash: %v", err)
	}
	id, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: strings.ToUpper(hash('a')), Magnet: magnet(hash('a'))}, "kura")
	if err != nil || id != JobID(hash('a')) {
		t.Fatalf("submit: %q %v", id, err)
	}
	// Idempotent: the same hash again is a no-op at the backend.
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: hash('a'), Magnet: magnet(hash('a'))}, "kura"); err != nil || r.fake.QueueLen() != 1 {
		t.Fatalf("second submit: %v, queue %d", err, r.fake.QueueLen())
	}
	st, err := b.Status(ctx, id)
	if err != nil || st.State != StateComplete || st.Progress != 1 || st.ContentHint != "/decypharr/downloads/kura/[G] Kura no Shiro - 03 [1080p]" {
		t.Fatalf("status %+v %v", st, err)
	}
	if st, err := b.Status(ctx, JobID(hash('9'))); err != nil || st.State != StateGone {
		t.Fatalf("unknown hash: %+v %v", st, err)
	}
	list, err := b.List(ctx, "kura")
	if err != nil || len(list) != 1 || list[0].ID != id {
		t.Fatalf("list %+v %v", list, err)
	}
	if other, _ := b.List(ctx, "sonarr"); len(other) != 0 {
		t.Errorf("another category lists %v", other)
	}
	files, err := b.Manifest(ctx, id)
	if err != nil || !reflect.DeepEqual(files, []File{{Name: "[G] Kura no Shiro - 03 [1080p].mkv", Size: 700}}) {
		t.Fatalf("manifest %+v %v", files, err)
	}
	// The symlink folder is flat under <download>/<category>/<name>/ and
	// read with ReadDir, Readlink and Stat only.
	targets, err := ResolveFolder(ctx, r.mem, "/downloads/kura/[G] Kura no Shiro - 03 [1080p]", nil)
	if err != nil || len(targets) != 1 || targets[0].Path != "/mnt/debrid/__all__/[G] Kura no Shiro - 03 [1080p].mkv/[G] Kura no Shiro - 03 [1080p].mkv" || targets[0].Size != 700 {
		t.Fatalf("targets %+v %v", targets, err)
	}
	if err := CheckManifest(targets, files); err != nil {
		t.Fatal(err)
	}
	if err := CheckManifest(targets, []File{{Name: "dir/[G] Kura no Shiro - 03 [1080p].mkv", Size: 701}}); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("size mismatch: %v", err)
	}
	if v := r.mem.Violations(); len(v) != 0 {
		t.Fatalf("content was opened: %v", v)
	}

	// "hashes" is a repeated parameter. Decypharr does not split "a|b", so
	// a joined value would match nothing.
	r.fake.Torrent(hash('f'), "second", true, testfakes.FakeFile{Name: "second.mkv", Size: 5})
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: hash('f'), Magnet: magnet(hash('f'))}, "kura"); err != nil {
		t.Fatal(err)
	}
	qb := b.(*qbit)
	if two, err := qb.info(ctx, "", hash('a'), hash('f')); err != nil || len(two) != 2 {
		t.Fatalf("two hashes as two parameters: %d %v", len(two), err)
	}
	if joined, err := qb.info(ctx, "", hash('a')+"|"+hash('f')); err != nil || len(joined) != 0 {
		t.Fatalf("the fake must not split on |, like Decypharr: %d %v", len(joined), err)
	}
	if err := b.Cancel(ctx, JobID(hash('f'))); err != nil || r.fake.QueueLen() != 1 {
		t.Fatalf("cancel: %v, queue %d", err, r.fake.QueueLen())
	}

	// Forget: the queue entry and Decypharr's symlink folder go; the
	// provider entry and the mount folder stay.
	if err := b.Forget(ctx, id); err != nil {
		t.Fatal(err)
	}
	if r.fake.QueueLen() != 0 || len(r.fake.DebridRemoves) != 0 || len(r.fake.MountPaths()) != 2 {
		t.Fatalf("after forget: queue %d, debrid removes %v, mount %v", r.fake.QueueLen(), r.fake.DebridRemoves, r.fake.MountPaths())
	}
	if _, err := ResolveFolder(ctx, r.mem, "/downloads/kura/[G] Kura no Shiro - 03 [1080p]", nil); !errors.Is(err, ErrNotReady) {
		t.Fatalf("the symlink folder should be gone: %v", err)
	}
	if _, err := b.Manifest(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("manifest after forget: %v", err)
	}
	// Remove is the only call that touches the provider, and it is the REST
	// route, not a qBittorrent delete.
	if err := b.Remove(ctx, id, "kura"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.fake.DebridRemoves, []string{hash('a')}) || len(r.fake.MountPaths()) != 1 {
		t.Fatalf("after remove: %v %v", r.fake.DebridRemoves, r.fake.MountPaths())
	}

	bad := backend(t, r, KindDecypharrTorrent, "wrong-token-wrong-token")
	if _, err := bad.Ping(ctx); !errors.Is(err, ErrAuth) {
		t.Fatalf("a wrong token: %v", err)
	}
}

func TestDecypharrUsenet(t *testing.T) {
	r := newFake(t)
	ctx := context.Background()
	b := backend(t, r, KindDecypharrUsenet, token)
	good, bad := "https://indexer.example/nzb/1?apikey=indexer-secret", "https://indexer.example/nzb/2?apikey=indexer-secret"
	r.fake.NZB(good, "Kura.no.Shiro.S01E03.1080p.WEB-DL-VARYG", false, testfakes.FakeFile{Name: "Kura.no.Shiro.S01E03.1080p.WEB-DL-VARYG.mkv", Size: 800})
	r.fake.NZB(bad, "Broken.Release", true)

	if v, err := b.Ping(ctx); err != nil || v != "4.5.0" {
		t.Fatalf("ping %q %v", v, err)
	}
	if caps := b.Capabilities(); caps.IdempotentSubmit || !caps.ManifestAPI || caps.CacheProbe != CacheProbeNone {
		t.Errorf("capabilities %+v", caps)
	}
	id, err := b.Submit(ctx, Payload{Protocol: ProtoUsenet, URL: good, Title: "Kura.no.Shiro.S01E03.1080p.WEB-DL-VARYG"}, "kura")
	if err != nil || id == "" {
		t.Fatalf("submit %q %v", id, err)
	}
	st, err := b.Status(ctx, id)
	if err != nil || st.State != StateComplete || st.Name != "Kura.no.Shiro.S01E03.1080p.WEB-DL-VARYG" {
		t.Fatalf("status %+v %v", st, err)
	}
	files, err := b.Manifest(ctx, id)
	if err != nil || len(files) != 1 || files[0].Size != 800 {
		t.Fatalf("manifest %+v %v (bytes is a string on the wire)", files, err)
	}
	failed, err := b.Submit(ctx, Payload{Protocol: ProtoUsenet, URL: bad, Title: "Broken.Release"}, "kura")
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := b.Status(ctx, failed); st.State != StateFailed || st.Error != "segments missing" {
		t.Fatalf("failed job: %+v", st)
	}
	if list, err := b.List(ctx, "kura"); err != nil || len(list) != 2 {
		t.Fatalf("list %+v %v", list, err)
	}
	if st, _ := b.Status(ctx, "nope"); st.State != StateGone {
		t.Fatalf("unknown job: %+v", st)
	}
	if err := b.Forget(ctx, id); err != nil || r.fake.QueueLen() != 1 || len(r.fake.DebridRemoves) != 0 {
		t.Fatalf("forget: %v queue %d removes %v", err, r.fake.QueueLen(), r.fake.DebridRemoves)
	}
	// get_config returns every usenet provider's password on Decypharr.
	if r.fake.ConfigCalls != 0 {
		t.Fatalf("get_config was called %d times", r.fake.ConfigCalls)
	}
	s := b.(*sab)
	if err := s.call(ctx, s.http, "GET", map[string][]string{"mode": {"get_config"}}, nil, nil); !errors.Is(err, ErrUnsupported) || r.fake.ConfigCalls != 0 {
		t.Fatalf("the guard let get_config through: %v, calls %d", err, r.fake.ConfigCalls)
	}
	wrong := backend(t, r, KindDecypharrUsenet, "wrong-token-wrong-token")
	if _, err := wrong.Ping(ctx); !errors.Is(err, ErrAuth) {
		t.Fatalf("a wrong key: %v", err)
	}
	// An add that added nothing is a refusal of the release: HTTP 500 with
	// status false, and an error that quotes the URL with its indexer key,
	// which Kura does not repeat.
	unknown := "https://indexer.example/nzb/3?apikey=indexer-secret"
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoUsenet, URL: unknown, Title: "Unknown"}, "kura"); !errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "indexer") {
		t.Fatalf("an add that added nothing: %v", err)
	}
	// A real download is in the queue first and in the history after.
	r.fake.UsenetAsync = true
	slow, err := b.Submit(ctx, Payload{Protocol: ProtoUsenet, URL: good, Title: "Kura.no.Shiro.S01E03.1080p.WEB-DL-VARYG"}, "kura")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := b.Status(ctx, slow); err != nil || st.State != StateDownloading {
		t.Fatalf("downloading: %+v %v", st, err)
	}
	r.fake.Finish(string(slow))
	if st, err := b.Status(ctx, slow); err != nil || st.State != StateComplete {
		t.Fatalf("finished: %+v %v", st, err)
	}
	// An error must not carry the request URL: it holds the API key.
	dead, _ := New(Config{Kind: KindSABnzbd, Name: "dead", BaseURL: "http://127.0.0.1:1", Secret: "sab-secret-key", Category: "kura", DownloadDir: "/d"}, true)
	if _, err := dead.Ping(ctx); err == nil || strings.Contains(err.Error(), "sab-secret-key") || strings.Contains(err.Error(), "apikey") {
		t.Fatalf("error leaks the key: %v", err)
	}
}

func TestManualAndValidation(t *testing.T) {
	ctx := context.Background()
	mem := fsmeta.NewMemFS()
	for _, f := range []string{"/media/manual/Show/Season 1/Show - 01.mkv", "/media/manual/Show/Show - 02.mkv", "/media/manual/Show/readme.txt", "/media/manual/Show/.hidden/x.mkv"} {
		if err := mem.AddFile(f, 10); err != nil {
			t.Fatal(err)
		}
	}
	b, err := New(Config{Kind: KindManual, Name: "manual", DownloadDir: "/media/manual"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if caps := b.Capabilities(); caps.Submit || caps.RemoveContent {
		t.Errorf("a manual directory takes no submissions and no removals: %+v", caps)
	}
	if _, err := b.Submit(ctx, Payload{}, "x"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("submit: %v", err)
	}
	if err := b.Remove(ctx, "Show", ""); !errors.Is(err, ErrUnsupported) {
		t.Errorf("remove: %v", err)
	}
	st, _ := b.Status(ctx, "Show")
	targets, err := ResolveFolder(ctx, mem, st.ContentHint, nil)
	if err != nil || len(targets) != 2 || targets[0].LinkPath != "" || targets[0].Path != "/media/manual/Show/Season 1/Show - 01.mkv" {
		t.Fatalf("targets %+v %v", targets, err)
	}
	cases := []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"decypharr needs a category", Config{Kind: KindDecypharrTorrent, Name: "d", BaseURL: "http://d.example", Secret: "s", DownloadDir: "/d"}, false},
		{"decypharr needs a token", Config{Kind: KindDecypharrTorrent, Name: "d", BaseURL: "http://d.example", Category: "kura", DownloadDir: "/d"}, false},
		{"a download dir is needed", Config{Kind: KindQBittorrent, Name: "q", BaseURL: "http://q.example", Category: "kura"}, false},
		{"no credentials in the URL", Config{Kind: KindQBittorrent, Name: "q", BaseURL: "http://u:p@q.example", Category: "kura", DownloadDir: "/d"}, false},
		{"unknown kind", Config{Kind: "rtorrent", Name: "r"}, false},
		{"manual needs only a directory", Config{Kind: KindManual, Name: "m", DownloadDir: "/m"}, true},
		{"plain qbittorrent without a login", Config{Kind: KindQBittorrent, Name: "q", BaseURL: "http://q.example", Category: "kura", DownloadDir: "/d"}, true},
	}
	for _, c := range cases {
		if err := c.cfg.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestStateMachine(t *testing.T) {
	// The chain the specification names, and the two side states.
	chain := []string{StPending, StSearching, StSubmitted, StProcessing, StAvailable}
	for i := 0; i+1 < len(chain); i++ {
		if !CanTransition(chain[i], chain[i+1]) {
			t.Errorf("%s -> %s must be allowed", chain[i], chain[i+1])
		}
	}
	for _, to := range []string{StTempUnavailable, StMountUnavailable, StAuthFailure, StPermanentlyRemoved, StReplacementPending, StRetired} {
		if !CanTransition(StAvailable, to) {
			t.Errorf("available -> %s must be allowed", to)
		}
	}
	// permanently_removed is not terminal: the files may come back, or
	// other files take its episodes over.
	for _, c := range [][2]string{{StSearching, StNotCached}, {StNotCached, StSearching}, {StNotCached, StSubmitted}, {StNotCached, StFailed}, {StFailed, StPending},
		{StPermanentlyRemoved, StAvailable}, {StPermanentlyRemoved, StRetired}} {
		if !CanTransition(c[0], c[1]) {
			t.Errorf("%s -> %s must be allowed", c[0], c[1])
		}
	}
	for _, c := range [][2]string{{StPending, StAvailable}, {StRetired, StAvailable}, {StPermanentlyRemoved, StTempUnavailable}, {StPermanentlyRemoved, StPending},
		{StMountUnavailable, StPermanentlyRemoved}, {StAvailable, StPending}} {
		if CanTransition(c[0], c[1]) {
			t.Errorf("%s -> %s must not be allowed", c[0], c[1])
		}
	}
	for _, s := range States {
		if _, ok := transitions[s]; !ok {
			t.Errorf("state %s has no entry in the machine", s)
		}
		if InFlight(s) != (s == StPending || s == StSearching || s == StSubmitted || s == StProcessing || s == StNotCached) {
			t.Errorf("InFlight(%s) is wrong", s)
		}
	}
}

// TestResolveFolderMapsTargets: Decypharr writes its links in its own
// namespace. The target is mapped into Kura's before it is stat'ed, as the
// library importer does; a Stat of the link would follow the unmapped
// target in Kura's namespace.
func TestResolveFolderMapsTargets(t *testing.T) {
	ctx := context.Background()
	mem := fsmeta.NewMemFS()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(mem.Mount("/mnt/debrid", 7))
	must(mem.AddFile("/mnt/debrid/__all__/Show/Show - 01.mkv", 700))
	// Decypharr sees the mount at /data/debrid.
	must(mem.AddSymlink("/downloads/kura/Show/Show - 01.mkv", "/data/debrid/__all__/Show/Show - 01.mkv"))
	// In Kura's namespace something else happens to be at the unmapped
	// path: following the link there would read the wrong size.
	must(mem.AddFile("/data/debrid/__all__/Show/Show - 01.mkv", 3))
	pm, err := fsmeta.NewPathMap(fsmeta.Mapping{From: "/data/debrid", To: "/mnt/debrid"})
	must(err)
	mapped := func(p string) string {
		if q, err := pm.Forward(p); err == nil {
			return q
		}
		return p
	}
	cases := []struct {
		name     string
		mapTo    func(string) string
		wantSize int64
		wantErr  error
	}{
		{"mapped", mapped, 700, nil},
		{"no map: the target as written", nil, 3, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ResolveFolder(ctx, mem, "/downloads/kura/Show", c.mapTo)
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err %v", err)
			}
			if len(got) != 1 || got[0].Size != c.wantSize || got[0].Path != "/data/debrid/__all__/Show/Show - 01.mkv" || got[0].LinkPath != "/downloads/kura/Show/Show - 01.mkv" {
				t.Fatalf("targets %+v", got)
			}
		})
	}
	// The mapped target is gone: not ready, whatever the unmapped path holds.
	must(mem.Remove("/mnt/debrid/__all__/Show"))
	if _, err := ResolveFolder(ctx, mem, "/downloads/kura/Show", mapped); !errors.Is(err, ErrNotReady) {
		t.Fatalf("mapped target gone: %v", err)
	}
	if v := mem.Violations(); len(v) != 0 {
		t.Fatalf("content was opened: %v", v)
	}
}

// TestEntryHealth: the per-entry health route is read into the states
// Decypharr names, anything else is unknown, an entry it does not know is
// unsupported, and the check route is the only write.
func TestEntryHealth(t *testing.T) {
	r := newFake(t)
	ctx := context.Background()
	b := backend(t, r, KindDecypharrTorrent, token)
	name := "[G] Kura no Shiro - 03 [1080p].mkv"
	r.fake.Torrent(hash('a'), name, true, testfakes.FakeFile{Name: name, Size: 700})
	if _, err := b.Submit(ctx, Payload{Protocol: ProtoTorrent, InfoHash: hash('a'), Magnet: magnet(hash('a'))}, "kura"); err != nil {
		t.Fatal(err)
	}
	hc := b.(HealthChecker)
	cases := []struct {
		broken   bool
		override string
		want     string
	}{
		{false, "", HealthHealthy},
		{true, "", HealthBroken},
		{true, "repairing", HealthRepairing},
		{true, "stale", HealthStale},
		{true, "unsupported", HealthUnsupported},
		{true, "unknown", HealthUnknown},
		{true, "something new", HealthUnknown},
	}
	for _, tc := range cases {
		r.fake.ClearBroken(hash('a'))
		if tc.broken {
			r.fake.SetBroken(hash('a'), name)
		}
		r.fake.SetEntryStatus(hash('a'), tc.override)
		got, err := hc.EntryHealth(ctx, name)
		if err != nil || got != tc.want {
			t.Errorf("broken %v, override %q: %q %v, want %q", tc.broken, tc.override, got, err, tc.want)
		}
	}
	if _, err := hc.EntryHealth(ctx, "an entry it does not know"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("unknown entry: %v", err)
	}
	r.fake.CheckHeals = true
	if err := hc.CheckEntry(ctx, name); err != nil {
		t.Fatal(err)
	}
	if checks, reads := r.fake.Checks(); checks != 1 || reads != len(cases)+1 {
		t.Errorf("checks %d, reads %d", checks, reads)
	}
	if _, writes := r.fake.Health(); writes != 0 || r.fake.ConfigCalls != 0 {
		t.Errorf("repair writes %d, config calls %d", writes, r.fake.ConfigCalls)
	}
}

// TestSeasonPartID: Decypharr's ID for one season of a split pack is the
// MD5 of "<hash>-<season>", the season unpadded, the hash in lower case.
// The expected values were computed with md5sum.
// TestBackendText: a backend's free text is kept only without anything
// that could be a link, a magnet or a key, and a code only when it is one
// word.
func TestBackendText(t *testing.T) {
	for in, want := range map[string]string{
		"provider: torrent is dead":                         "provider: torrent is dead",
		"GET https://api.example/v4/x?apikey=secret failed": "GET [redacted] failed",
		"bad magnet:?xt=urn:btih:abc":                       "bad [redacted]",
		"line one\nline two":                                "line one line two",
		"token=abc rejected":                                "[redacted] rejected",
		strings.Repeat("x", 400):                            strings.Repeat("x", 300),
	} {
		if got := cleanBackendText(in); got != want {
			t.Errorf("cleanBackendText(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"torrent_blocked": "torrent_blocked", "": "no code", "a b": "no code", "https://x": "no code"} {
		if got := safeCode(in); got != want {
			t.Errorf("safeCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSeasonPartID(t *testing.T) {
	hash := strings.Repeat("c", 40)
	for _, tc := range []struct {
		hash   string
		season int
		want   string
	}{
		{hash, 0, "e56ccc0a5080c03036320ba29c1b7ccd"},
		{hash, 1, "ec27964c9838e340467db9db41424e6c"},
		{hash, 12, "db5445e4fd0477bbaaae894365374672"},
		{strings.ToUpper(hash), 1, "ec27964c9838e340467db9db41424e6c"},
	} {
		if got := seasonPartID(tc.hash, tc.season); got != tc.want {
			t.Errorf("seasonPartID(%s, %d) = %s, want %s", tc.hash, tc.season, got, tc.want)
		}
	}
	if ids := seasonPartIDs(JobID(hash)); len(ids) != maxSeasonPart+1 || ids[1] != "ec27964c9838e340467db9db41424e6c" {
		t.Errorf("seasonPartIDs: %d IDs", len(ids))
	}
}
