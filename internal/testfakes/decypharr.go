package testfakes

import (
	"crypto/md5" //nolint:gosec // Decypharr's season-part IDs are MD5s
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Tree is the part of a filesystem the Decypharr fake writes to: its own
// symlink folder and the mount it would expose. fsmeta.MemFS satisfies it.
// The fake changing these is the backend's behaviour, not Kura's.
type Tree interface {
	AddDir(path string) error
	AddFile(path string, size int64) error
	AddSymlink(path, target string) error
	Remove(path string) error
}

// FakeFile is one file of a provider torrent or NZB.
type FakeFile struct {
	Name string
	Size int64
}

type fakeContent struct {
	name   string
	cached bool
	fail   bool
	// lastError, when set, makes the entry end in state error with this
	// text in the REST queue listing's last_error.
	lastError string
	files     []FakeFile
	// parts, when set, are the seasons Decypharr splits the pack into.
	parts []FakePart
}

// FakePart is one season of a pack Decypharr splits: the name of its entry
// and the base names of the files that go into it.
type FakePart struct {
	Season int
	Name   string
	Files  []string
}

type fakeEntry struct {
	id       string // info hash or nzo_id
	usenet   bool
	name     string
	category string
	state    string // downloading, pausedUP, error
	// lastError is what GET /api/torrents reports as last_error.
	lastError string
	files     []FakeFile
	// linked is true once the symlink folder exists.
	linked bool
	// split marks a pack split into season parts: it gets no folder.
	split bool
	// mountName is the folder on the mount the entry's files are in, when
	// not its own name: a season part's files stay in the pack's folder.
	mountName string
}

// Decypharr is a fake of Decypharr's qBittorrent-compatible API, its
// SABnzbd-compatible API and the one REST route Kura uses, written from
// docs/research/acquisition-and-storage.md, sections 1 to 5:
//
//   - torrents/add is synchronous and is the cache check: 404 with code
//     torrent_not_cached unless DownloadUncached is set;
//   - a category is mandatory;
//   - "hashes" is read as a repeated parameter and not split on "|";
//   - completion is pausedUP with progress 1, completion_on is always 0;
//   - symlinks are flat under <download_folder>/<category>/<name>/ and
//     point into <mount>/__all__/<name>/;
//   - there is one entry per info hash;
//   - a pack given SplitSeasons is split, on completion, into one entry
//     per season with the ID MD5("<hash>-<season>") and its own folder;
//     the pack's entry is complete and gets no folder (skip_multi_season
//     off, as a running Decypharr did on 2026-12-05);
//   - a qBittorrent or SABnzbd delete never touches the provider; only
//     DELETE /api/torrents/...?removeFromDebrid=true does, and it answers
//     500 when there is no queue entry for the hash (Queue.Delete fails
//     first, as a running Decypharr did on 2026-12-05);
//     DELETE /api/browse/torrents/{hash} deletes the library entry and the
//     provider torrent, and answers 500 when there is no library entry;
//   - GET /api/torrents?search= lists queue entries with last_error;
//   - a torrent add answers 502 provider_error for what the provider does
//     not have, and a SABnzbd add that added nothing answers 500 with
//     status false and an error that quotes the URL.
type Decypharr struct {
	Server *httptest.Server
	Token  string
	// DownloadDir and MountDir are the paths the fake writes to in Tree.
	DownloadDir string
	MountDir    string
	// LinkMountDir, when set, is where Decypharr itself sees the mount:
	// its symlinks point there instead of at MountDir, as when Kura and
	// Decypharr run in containers that mount the same FUSE path at
	// different places.
	LinkMountDir string
	// DownloadUncached makes an uncached add start a download instead of
	// answering 404.
	DownloadUncached bool
	// HoldLinks delays the symlink folder of a completed entry until
	// ReleaseLinks is called, as when Decypharr still waits for the mount.
	HoldLinks bool
	// ZeroProgress makes an unfinished download report no progress at all,
	// as a torrent without a seeder does.
	ZeroProgress bool
	// ListStatus, when not 0, is the status torrents/info answers to a
	// listing (a request without hashes) instead of the list.
	ListStatus int
	// AddStatus, when not 0, is the status torrents/add answers, with an
	// empty body, instead of doing anything (a proxy, a wrong base URL).
	AddStatus int
	// DownStatus, when not 0, is the status every authorized request is
	// answered with, as by a proxy in front of a Decypharr that is down.
	DownStatus int
	// Starting makes every listing empty, as Decypharr's is for a moment
	// after it starts, before it has loaded its queue.
	Starting bool
	// UsenetAsync keeps an added NZB downloading until Finish, as a real
	// download does; without it the add completes at once.
	UsenetAsync bool

	tree Tree
	mu   sync.Mutex
	// content is what the provider has, by info hash or NZB URL.
	content map[string]*fakeContent
	queue   map[string]*fakeEntry
	library map[string]bool // provider-side entries, by id
	seq     int

	// Broken is what GET /api/repair/health reports: info hash -> the
	// names of the broken files (none means the report names no file).
	// HealthStatus, when not 0, is the status the route answers instead;
	// HealthWrapped wraps the list in an object. HealthCalls counts the
	// requests, HealthWrites any request to a repair route that is not a GET.
	Broken        map[string][]string
	HealthStatus  int
	HealthWrapped bool
	HealthCalls   int
	HealthWrites  int
	// EntryStatus overrides the state GET /api/repair/health/{name} gives
	// an entry, by info hash (repairing, unknown, stale, ...). CheckHeals
	// makes POST /api/repair/health/{name}/check clear the entry's broken
	// files; ReaddHeals makes an add of a broken hash clear them, as a
	// provider handing out a fresh copy would. HealthChecks counts the
	// check requests, EntryReads the per-entry reads.
	EntryStatus  map[string]string
	CheckHeals   bool
	ReaddHeals   bool
	HealthChecks int
	EntryReads   int

	// FileKeys maps the SHA-256 (hex) of an uploaded .torrent or .nzb to
	// the content it stands for: an info hash given to Torrent, or a key
	// given to NZB. The fake does not read the files themselves.
	FileKeys map[string]string
	// Uploads counts the files received, by kind ("torrent", "nzb").
	Uploads map[string]int

	// Counters, read by tests.
	Adds          map[string]int // by info hash or URL
	QueueDeletes  int
	DebridRemoves []string
	ConfigCalls   int
	Unauthorized  int
	mountPaths    map[string]int64
}

// NewDecypharr starts the fake.
func NewDecypharr(token string, tree Tree, downloadDir, mountDir string) *Decypharr {
	d := &Decypharr{Token: token, DownloadDir: downloadDir, MountDir: mountDir, tree: tree, content: map[string]*fakeContent{},
		queue: map[string]*fakeEntry{}, library: map[string]bool{}, Adds: map[string]int{}, mountPaths: map[string]int64{}, Broken: map[string][]string{},
		EntryStatus: map[string]string{},
		FileKeys:    map[string]string{}, Uploads: map[string]int{}}
	d.Server = httptest.NewServer(http.HandlerFunc(d.serve))
	_ = tree.AddDir(path.Join(mountDir, "__all__"))
	_ = tree.AddFile(path.Join(mountDir, "version.txt"), 6)
	_ = tree.AddDir(downloadDir)
	return d
}

// Close stops the fake.
func (d *Decypharr) Close() { d.Server.Close() }

// Torrent tells the fake what the provider has for an info hash.
func (d *Decypharr) Torrent(infoHash, name string, cached bool, files ...FakeFile) {
	d.mu.Lock()
	d.content[strings.ToLower(infoHash)] = &fakeContent{name: name, cached: cached, files: files}
	d.mu.Unlock()
}

// SplitSeasons makes the fake split a torrent given to Torrent into season
// parts when it completes.
func (d *Decypharr) SplitSeasons(infoHash string, parts ...FakePart) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.content[strings.ToLower(infoHash)]; c != nil {
		c.parts = parts
	}
}

// SeasonPartID is the ID Decypharr gives one season part of a pack.
func SeasonPartID(infoHash string, season int) string {
	sum := md5.Sum([]byte(fmt.Sprintf("%s-%d", strings.ToLower(infoHash), season))) //nolint:gosec // an identifier
	return hex.EncodeToString(sum[:])
}

// TorrentFails makes an add of the info hash end in state error, with the
// text Decypharr would report as last_error.
func (d *Decypharr) TorrentFails(infoHash, name, lastError string) {
	d.mu.Lock()
	d.content[strings.ToLower(infoHash)] = &fakeContent{name: name, cached: true, lastError: lastError}
	d.mu.Unlock()
}

// AddAs adds a torrent as another manager would, in its own category: the
// entry and its symlink folder are under that category.
func (d *Decypharr) AddAs(infoHash, category string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	hash := strings.ToLower(infoHash)
	c := d.content[hash]
	if c == nil || d.queue[hash] != nil {
		return
	}
	e := &fakeEntry{id: hash, name: c.name, category: category, state: "downloading", files: c.files}
	d.queue[hash] = e
	d.complete(e)
}

// NZB tells the fake what an NZB URL holds. fail makes its processing end
// in a failed history entry.
func (d *Decypharr) NZB(url, name string, fail bool, files ...FakeFile) {
	d.mu.Lock()
	d.content[url] = &fakeContent{name: name, cached: true, fail: fail, files: files}
	d.mu.Unlock()
}

// Finish completes a downloading entry.
func (d *Decypharr) Finish(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e := d.queue[id] // an nzo_id keeps its case
	if e == nil {
		e = d.queue[strings.ToLower(id)]
	}
	if e != nil && e.state == "downloading" {
		d.complete(e)
	}
}

// ReleaseLinks creates the symlink folders HoldLinks held back.
func (d *Decypharr) ReleaseLinks() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.HoldLinks = false
	for _, e := range d.queue {
		if e.state == "pausedUP" && !e.linked {
			d.link(e)
		}
	}
}

// ReleaseLink creates the symlink folder HoldLinks held back for one entry.
func (d *Decypharr) ReleaseLink(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := d.queue[strings.ToLower(id)]; e != nil && e.state == "pausedUP" && !e.linked {
		d.link(e)
	}
}

// MountPaths returns every file the fake put on the mount, with its size.
func (d *Decypharr) MountPaths() map[string]int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]int64, len(d.mountPaths))
	for k, v := range d.mountPaths {
		out[k] = v
	}
	return out
}

// Expire removes an entry at the provider: its folder leaves the mount and
// Decypharr's symlinks dangle (research, section 4).
func (d *Decypharr) Expire(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dropLibrary(strings.ToLower(id))
}

// Seed puts an entry on the mount that Kura's category does not hold, as
// content another client added; MountPaths lists it.
func (d *Decypharr) Seed(name string, files ...FakeFile) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, f := range files {
		p := path.Join(d.MountDir, "__all__", name, path.Base(f.Name))
		_ = d.tree.AddFile(p, f.Size)
		d.mountPaths[p] = f.Size
	}
}

// Restore puts an expired entry back on the mount, as when a provider
// outage ends: its folder reappears with its files, and Decypharr's
// symlinks resolve again.
func (d *Decypharr) Restore(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id = strings.ToLower(id)
	e := d.queue[id]
	if e == nil {
		return
	}
	d.library[id] = true
	for _, f := range e.files {
		p := path.Join(d.MountDir, "__all__", e.name, path.Base(f.Name))
		if _, ok := d.mountPaths[p]; !ok {
			_ = d.tree.AddFile(p, f.Size)
			d.mountPaths[p] = f.Size
		}
	}
}

// QueueLen returns the number of queue entries.
func (d *Decypharr) QueueLen() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.queue)
}

func stem(name string) string {
	for _, ext := range []string{".mkv", ".mp4", ".avi", ".nzb"} {
		if strings.HasSuffix(strings.ToLower(name), ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}

func (d *Decypharr) linkDir(e *fakeEntry) string {
	return path.Join(d.DownloadDir, e.category, stem(e.name))
}

// complete puts the entry's files on the mount and, unless held, builds
// the symlink folder.
func (d *Decypharr) complete(e *fakeEntry) {
	if c := d.content[e.id]; c != nil && c.lastError != "" {
		e.state, e.lastError = "error", c.lastError
		return
	}
	e.state = "pausedUP"
	d.library[e.id] = true
	for _, f := range e.files {
		p := path.Join(d.MountDir, "__all__", e.name, path.Base(f.Name))
		if _, ok := d.mountPaths[p]; !ok {
			_ = d.tree.AddFile(p, f.Size)
			d.mountPaths[p] = f.Size
		}
	}
	if c := d.content[e.id]; c != nil && len(c.parts) > 0 && !e.usenet {
		e.split = true
		sizes := map[string]int64{}
		for _, f := range e.files {
			sizes[path.Base(f.Name)] = f.Size
		}
		for _, p := range c.parts {
			part := &fakeEntry{id: SeasonPartID(e.id, p.Season), name: p.Name, category: e.category, state: "pausedUP", mountName: e.name}
			for _, base := range p.Files {
				part.files = append(part.files, FakeFile{Name: base, Size: sizes[base]})
			}
			d.queue[part.id] = part
			d.library[part.id] = true
			if !d.HoldLinks {
				d.link(part)
			}
		}
		return
	}
	if !d.HoldLinks {
		d.link(e)
	}
}

func (d *Decypharr) link(e *fakeEntry) {
	if e.split {
		return
	}
	mount := d.MountDir
	if d.LinkMountDir != "" {
		mount = d.LinkMountDir
	}
	folder := e.name
	if e.mountName != "" {
		folder = e.mountName
	}
	for _, f := range e.files {
		base := path.Base(f.Name)
		_ = d.tree.AddSymlink(path.Join(d.linkDir(e), base), path.Join(mount, "__all__", folder, base))
	}
	e.linked = true
}

func (d *Decypharr) unlink(e *fakeEntry) {
	if e.linked {
		_ = d.tree.Remove(d.linkDir(e))
		e.linked = false
	}
}

func (d *Decypharr) dropLibrary(id string) {
	delete(d.library, id)
	for _, c := range d.content {
		_ = c
	}
	var name string
	if e := d.queue[id]; e != nil {
		name = e.name
	} else if c := d.content[id]; c != nil {
		name = c.name
	}
	if name == "" {
		return
	}
	dir := path.Join(d.MountDir, "__all__", name)
	_ = d.tree.Remove(dir)
	for p := range d.mountPaths {
		if strings.HasPrefix(p, dir+"/") {
			delete(d.mountPaths, p)
		}
	}
}

func (d *Decypharr) authorized(r *http.Request) bool {
	if h := r.Header.Get("Authorization"); h == "Bearer "+d.Token || h == "Token "+d.Token {
		return true
	}
	return r.URL.Query().Get("apikey") == d.Token
}

func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var btihRE = regexp.MustCompile(`(?i)urn:btih:([0-9a-f]{40})`)

func (d *Decypharr) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/version" {
		jsonOut(w, 200, map[string]string{"version": "v2.7.2", "channel": "fake"})
		return
	}
	if p == "/api/v2/app/version" {
		fmt.Fprint(w, "v4.3.2")
		return
	}
	if !d.authorized(r) {
		d.mu.Lock()
		d.Unauthorized++
		d.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_ = r.ParseMultipartForm(8 << 20)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.DownStatus != 0 {
		w.WriteHeader(d.DownStatus)
		return
	}
	switch {
	case strings.HasPrefix(p, "/api/repair/health/") && strings.HasSuffix(p, "/check") && r.Method == http.MethodPost:
		d.checkEntry(w, strings.TrimSuffix(strings.TrimPrefix(p, "/api/repair/health/"), "/check"))
	case strings.HasPrefix(p, "/api/repair/") && r.Method != http.MethodGet:
		// Kura reads the health report and asks for a check; anything
		// else (a repair, a fix, a clear) is a bug.
		d.HealthWrites++
		w.WriteHeader(http.StatusMethodNotAllowed)
	case p == "/api/repair/health":
		d.repairHealth(w, r)
	case strings.HasPrefix(p, "/api/repair/health/"):
		d.entryHealth(w, strings.TrimPrefix(p, "/api/repair/health/"))
	case p == "/api/v2/torrents/add" && r.Method == http.MethodPost:
		d.qbitAdd(w, r)
	case p == "/api/v2/torrents/info":
		d.qbitInfo(w, r)
	case p == "/api/v2/torrents/files":
		e := d.queue[strings.ToLower(r.Form.Get("hash"))]
		if e == nil || e.usenet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		out := []map[string]any{}
		for i, f := range e.files {
			out = append(out, map[string]any{"index": i, "name": path.Base(f.Name), "size": f.Size})
		}
		jsonOut(w, 200, out)
	case p == "/api/v2/torrents/delete" && r.Method == http.MethodPost:
		// r.Form["hashes"], not split on "|": an unmatched value is ignored
		// and the answer is still 200.
		for _, h := range r.Form["hashes"] {
			if e := d.queue[strings.ToLower(h)]; e != nil && !e.usenet {
				if r.Form.Get("deleteFiles") == "true" {
					d.unlink(e)
				}
				delete(d.queue, e.id)
				d.QueueDeletes++
			}
		}
		w.WriteHeader(200)
	case strings.HasPrefix(p, "/api/torrents/") && r.Method == http.MethodDelete:
		parts := strings.Split(strings.TrimPrefix(p, "/api/torrents/"), "/")
		id := strings.ToLower(parts[len(parts)-1])
		e := d.queue[id]
		if e == nil {
			// Queue.Delete reads the queue entry first and fails without it.
			http.Error(w, "Failed to delete entry from queue", http.StatusInternalServerError)
			return
		}
		d.unlink(e)
		if r.URL.Query().Get("removeFromDebrid") == "true" {
			// The library entry, or, for a job that never finished, the
			// provider torrent the queue entry names.
			d.dropLibrary(id)
			d.DebridRemoves = append(d.DebridRemoves, id)
		}
		delete(d.queue, id)
		w.WriteHeader(http.StatusOK)
	case strings.HasPrefix(p, "/api/browse/torrents/") && r.Method == http.MethodDelete:
		id := strings.ToLower(strings.TrimPrefix(p, "/api/browse/torrents/"))
		if !d.library[id] {
			http.Error(w, "Failed to delete entry", http.StatusInternalServerError)
			return
		}
		d.dropLibrary(id)
		d.DebridRemoves = append(d.DebridRemoves, id)
		jsonOut(w, 200, map[string]any{"success": true, "message": "Item deleted successfully"})
	case p == "/api/torrents" && r.Method == http.MethodGet:
		search := strings.ToLower(r.URL.Query().Get("search"))
		out := []map[string]any{}
		ids := make([]string, 0, len(d.queue))
		for id := range d.queue {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			e := d.queue[id]
			if d.Starting || (search != "" && !strings.Contains(strings.ToLower(e.name+" "+e.id), search)) {
				continue
			}
			out = append(out, map[string]any{"info_hash": e.id, "name": e.name, "category": e.category, "state": e.state, "last_error": e.lastError})
		}
		jsonOut(w, 200, map[string]any{"torrents": out, "total": len(out), "page": 1, "limit": 20})
	case p == "/sabnzbd/api":
		d.sab(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (d *Decypharr) qbitAdd(w http.ResponseWriter, r *http.Request) {
	if d.AddStatus != 0 {
		w.WriteHeader(d.AddStatus)
		return
	}
	category := r.Form.Get("category")
	if category == "" {
		jsonOut(w, 400, map[string]any{"error": "arr is required"})
		return
	}
	var hash string
	if key, ok := d.uploaded(r, "torrents", "torrent"); ok {
		hash = key
	} else {
		m := btihRE.FindStringSubmatch(r.Form.Get("urls"))
		if m == nil {
			jsonOut(w, 400, map[string]any{"error": "invalid magnet", "code": "invalid_magnet", "retryable": false, "permanent": true})
			return
		}
		hash = strings.ToLower(m[1])
	}
	d.Adds[hash]++
	if _, broken := d.Broken[hash]; broken && d.ReaddHeals && d.queue[hash] == nil {
		delete(d.Broken, hash)
	}
	if d.queue[hash] != nil {
		w.WriteHeader(200) // same hash already in the queue: nothing done
		return
	}
	c := d.content[hash]
	switch {
	case c == nil:
		jsonOut(w, 502, map[string]any{"error": "provider error", "code": "provider_error", "retryable": true, "permanent": false})
		return
	case c.fail:
		jsonOut(w, 451, map[string]any{"error": "blocked", "code": "torrent_blocked", "retryable": false, "permanent": true})
		return
	case !c.cached && !d.DownloadUncached:
		// The provider torrent was added and deleted again; nothing stays.
		jsonOut(w, 404, map[string]any{"error": "torrent not cached", "code": "torrent_not_cached", "retryable": true, "permanent": false})
		return
	}
	e := &fakeEntry{id: hash, name: c.name, category: category, state: "downloading", files: c.files}
	d.queue[hash] = e
	if c.cached {
		d.complete(e)
	}
	w.WriteHeader(200) // an empty body, where real qBittorrent says "Ok."
}

// uploaded reads the file of a multipart field and returns the content key
// its SHA-256 was registered under in FileKeys. ok is false without a file.
func (d *Decypharr) uploaded(r *http.Request, field, kind string) (key string, ok bool) {
	if r.MultipartForm == nil || len(r.MultipartForm.File[field]) == 0 {
		return "", false
	}
	f, err := r.MultipartForm.File[field][0].Open() //kura:allow-content-io opens an uploaded request part in a test fake, never media
	if err != nil {
		return "", true
	}
	defer f.Close()
	body, _ := io.ReadAll(f) //kura:allow-content-io reads an uploaded request part in a test fake, never media
	sum := sha256.Sum256(body)
	d.Uploads[kind]++
	return d.FileKeys[hex.EncodeToString(sum[:])], true
}

func (d *Decypharr) qbitInfo(w http.ResponseWriter, r *http.Request) {
	if d.ListStatus != 0 && len(r.Form["hashes"]) == 0 {
		w.WriteHeader(d.ListStatus)
		return
	}
	if d.Starting {
		jsonOut(w, 200, []any{})
		return
	}
	want := map[string]bool{}
	for _, h := range r.Form["hashes"] {
		want[strings.ToLower(h)] = true // "a|b" stays one value and matches nothing
	}
	category := r.Form.Get("category")
	out := []map[string]any{}
	ids := make([]string, 0, len(d.queue))
	for id := range d.queue {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := d.queue[id]
		if e.usenet || (len(want) > 0 && !want[id]) || (category != "" && e.category != category) {
			continue
		}
		progress, left := 0.4, int64(1)
		if d.ZeroProgress {
			progress = 0
		}
		if e.state == "pausedUP" {
			progress, left = 1, 0
		}
		var size int64
		for _, f := range e.files {
			size += f.Size
		}
		out = append(out, map[string]any{"hash": e.id, "name": e.name, "size": size, "progress": progress, "state": e.state, "category": e.category,
			"save_path": path.Join("/decypharr/downloads", e.category), "content_path": path.Join("/decypharr/downloads", e.category, stem(e.name)),
			"added_on": 1, "completion_on": 0, "amount_left": left, "debrid": "realdebrid", "debrid_id": ""})
	}
	jsonOut(w, 200, out)
}

func (d *Decypharr) sab(w http.ResponseWriter, r *http.Request) {
	q := r.Form
	slot := func(e *fakeEntry) map[string]any {
		var size int64
		for _, f := range e.files {
			size += f.Size
		}
		status := "Completed"
		if e.state == "error" {
			status = "Failed"
		}
		return map[string]any{"nzo_id": e.id, "name": e.name, "nzb_name": e.name + ".nzb", "category": e.category, "status": status,
			"fail_message": map[bool]string{true: "segments missing", false: ""}[e.state == "error"], "bytes": size,
			"storage": path.Join("/decypharr/downloads", e.category, stem(e.name)), "filename": e.name, "percentage": "40", "cat": e.category}
	}
	usenet := func(states ...string) []map[string]any {
		out := []map[string]any{}
		ids := make([]string, 0, len(d.queue))
		for id := range d.queue {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		filter := map[string]bool{}
		for _, id := range strings.Split(q.Get("nzo_ids"), ",") {
			if id != "" {
				filter[id] = true
			}
		}
		for _, id := range ids {
			e := d.queue[id]
			if d.Starting || !e.usenet || (len(filter) > 0 && !filter[id]) {
				continue
			}
			for _, s := range states {
				if e.state == s {
					out = append(out, slot(e))
				}
			}
		}
		return out
	}
	del := func() {
		for _, id := range strings.Split(q.Get("value"), ",") {
			if e := d.queue[id]; e != nil && e.usenet {
				d.unlink(e) // SAB deletes always remove the symlink folder
				delete(d.queue, id)
				d.QueueDeletes++
			}
		}
	}
	switch q.Get("mode") {
	case "version":
		jsonOut(w, 200, map[string]string{"version": "4.5.0"})
	case "get_config", "config":
		// The real one returns every usenet provider's username and
		// password here. Kura must never ask.
		d.ConfigCalls++
		jsonOut(w, 200, map[string]any{"config": map[string]any{"servers": []map[string]string{{"username": "provider-user", "password": "provider-password"}}}})
	case "addurl", "addfile":
		category := q.Get("cat")
		if category == "" {
			category = q.Get("category")
		}
		if category == "" {
			jsonOut(w, 200, map[string]any{"status": false, "error": "category is required"})
			return
		}
		ids := []string{}
		keys := strings.Split(q.Get("name"), "\n")
		if q.Get("mode") == "addfile" {
			key, _ := d.uploaded(r, "name", "nzb")
			keys = []string{key}
		}
		for _, u := range keys {
			d.Adds[u]++
			c := d.content[u]
			if c == nil {
				continue
			}
			d.seq++
			// Nothing deduplicates NZBs: the same URL twice is two entries.
			e := &fakeEntry{id: fmt.Sprintf("SABnzbd_nzo_%04d", d.seq), usenet: true, name: c.name, category: category, state: "downloading", files: c.files}
			d.queue[e.id] = e
			switch {
			case c.fail:
				e.state = "error"
			case !d.UsenetAsync:
				d.complete(e)
			}
			ids = append(ids, e.id)
		}
		if len(ids) == 0 {
			// writeError: HTTP 500, status false, and an error that quotes
			// the URL it could not add, indexer key and all.
			jsonOut(w, 500, map[string]any{"status": false, "error": "Failed to add " + q.Get("name") + ": failed to download NZB from URL"})
			return
		}
		jsonOut(w, 200, map[string]any{"status": true, "nzo_ids": ids})
	case "queue":
		if q.Get("name") == "delete" {
			del()
			jsonOut(w, 200, map[string]any{"status": true})
			return
		}
		jsonOut(w, 200, map[string]any{"queue": map[string]any{"slots": usenet("downloading")}})
	case "history":
		if q.Get("name") == "delete" {
			del()
			jsonOut(w, 200, map[string]any{"status": true})
			return
		}
		jsonOut(w, 200, map[string]any{"history": map[string]any{"slots": usenet("pausedUP", "error")}})
	case "get_files":
		e := d.queue[q.Get("value")]
		if e == nil || !e.usenet {
			jsonOut(w, 200, map[string]any{"files": []any{}})
			return
		}
		files := []map[string]any{}
		for _, f := range e.files {
			files = append(files, map[string]any{"filename": path.Base(f.Name), "bytes": fmt.Sprint(f.Size), "status": "finished"})
		}
		jsonOut(w, 200, map[string]any{"files": files})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// repairHealth answers GET /api/repair/health as the research describes
// Decypharr's EntryHealth (docs/research/acquisition-and-storage.md,
// "Repair"): entry_name, status, file_count, broken_count, broken_files
// with file_name, info_hash, reason and size, last_checked_at. The envelope
// is not in the research; the fake sends a bare list, or an object when
// HealthWrapped is set. Not validated against a running Decypharr.
func (d *Decypharr) repairHealth(w http.ResponseWriter, r *http.Request) {
	d.HealthCalls++
	if d.HealthStatus != 0 {
		w.WriteHeader(d.HealthStatus)
		return
	}
	hashes := make([]string, 0, len(d.Broken))
	for h := range d.Broken {
		hashes = append(hashes, h)
	}
	sort.Strings(hashes)
	list := []map[string]any{}
	for _, h := range hashes {
		name := h
		if e := d.queue[h]; e != nil {
			name = e.name
		}
		files := []map[string]any{}
		for _, f := range d.Broken[h] {
			files = append(files, map[string]any{"file_name": f, "info_hash": h, "reason": "hoster unavailable", "size": 1})
		}
		entry := map[string]any{"entry_name": name, "status": "broken", "file_count": len(files), "broken_count": len(files), "broken_files": files,
			"last_checked_at": "2026-12-01T00:00:00Z"}
		if len(files) == 0 {
			entry["info_hash"] = h
		}
		list = append(list, entry)
	}
	if r.URL.Query().Get("status") != "broken" {
		// Without the filter the route lists healthy entries too.
		list = append(list, map[string]any{"entry_name": "a healthy entry", "status": "healthy", "info_hash": strings.Repeat("f", 40)})
	}
	if d.HealthWrapped {
		jsonOut(w, 200, map[string]any{"entries": list})
		return
	}
	jsonOut(w, 200, list)
}

// entryOf returns the info hash of the entry with the given name, as the
// health routes name entries (the folder name, or the hash).
func (d *Decypharr) entryOf(raw string) (string, bool) {
	name, err := url.PathUnescape(raw)
	if err != nil {
		return "", false
	}
	for h, e := range d.queue {
		if e.name == name || h == name {
			return h, true
		}
	}
	if _, ok := d.Broken[name]; ok {
		return name, true
	}
	return "", false
}

// entryHealth answers GET /api/repair/health/{name} with one EntryHealth.
// The per-entry routes and the states (healthy, broken, repairing,
// unknown, stale, unsupported) are as Decypharr v2.7.2's repair guide
// (docs/src/content/docs/guides/repair.mdx in its repository) describes
// them, per the task that added them; the body is the fake's guess. Not
// validated against a running Decypharr.
func (d *Decypharr) entryHealth(w http.ResponseWriter, raw string) {
	d.EntryReads++
	h, ok := d.entryOf(raw)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	status := "healthy"
	if _, broken := d.Broken[h]; broken {
		status = "broken"
	}
	if s, ok := d.EntryStatus[h]; ok {
		status = s
	}
	name := h
	if e := d.queue[h]; e != nil {
		name = e.name
	}
	jsonOut(w, 200, map[string]any{"entry_name": name, "status": status, "info_hash": h, "last_checked_at": "2026-12-01T00:00:00Z"})
}

// checkEntry answers POST /api/repair/health/{name}/check.
func (d *Decypharr) checkEntry(w http.ResponseWriter, raw string) {
	d.HealthChecks++
	h, ok := d.entryOf(raw)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if d.CheckHeals {
		delete(d.Broken, h)
	}
	w.WriteHeader(http.StatusAccepted)
}

// SetEntryStatus makes GET /api/repair/health/{name} answer status for
// the entry of an info hash ("" removes the override).
func (d *Decypharr) SetEntryStatus(infoHash, status string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if status == "" {
		delete(d.EntryStatus, infoHash)
		return
	}
	d.EntryStatus[infoHash] = status
}

// Checks returns how many checks were asked for and per-entry reads made.
func (d *Decypharr) Checks() (checks, reads int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.HealthChecks, d.EntryReads
}

// SetBroken makes the repair health route report an entry as broken, with
// the given broken files (none: the entry as a whole).
func (d *Decypharr) SetBroken(infoHash string, files ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Broken[infoHash] = files
}

// ClearBroken makes the entry healthy again in the report.
func (d *Decypharr) ClearBroken(infoHash string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.Broken, infoHash)
}

// Health returns how often the health report was read and how many
// requests to a repair route were not a GET.
func (d *Decypharr) Health() (reads, writes int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.HealthCalls, d.HealthWrites
}

// SetHealthStatus makes the health route answer with an HTTP status (0:
// answer normally); wrapped wraps the list in an object.
func (d *Decypharr) SetHealthStatus(status int, wrapped bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.HealthStatus, d.HealthWrapped = status, wrapped
}
