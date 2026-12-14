package acquire

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // Decypharr names a season part by an MD5; nothing here relies on it being secure
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/release"
)

// qbit speaks the qBittorrent Web API v2. With decypharr set it is the
// Decypharr torrent adapter, whose behaviour differs from qBittorrent's in
// ways the research lists (section 1 and section 5):
//
//   - The add is synchronous and is the cache check: 404 with code
//     torrent_not_cached means the debrid cache does not hold the torrent.
//   - A category is mandatory.
//   - "hashes" is read as a repeated parameter and never split on "|".
//   - Completion is state pausedUP with progress 1; completion_on is 0.
//   - torrents/delete removes the queue entry, and with deleteFiles=true
//     also Decypharr's symlink folder. It never touches the debrid account.
//     Only the REST route with removeFromDebrid=true does.
//   - Unless skip_multi_season is set, a pack whose files span several
//     seasons is split into one entry per season, each with its own ID and
//     symlink folder, and the entry of the pack itself gets no folder. The
//     parts are found by their IDs (seasonPartID) and reported as
//     Status.Parts.
type qbit struct {
	cfg       Config
	http      *netguard.Client
	slow      *netguard.Client
	decypharr bool

	mu  sync.Mutex
	sid string // plain qBittorrent session cookie
}

func (b *qbit) Kind() string { return b.cfg.Kind }

func (b *qbit) Capabilities() Capabilities {
	if b.decypharr {
		return Capabilities{Protocols: []string{ProtoTorrent}, Submit: true, ManifestAPI: true, ManifestFullPaths: false, ManifestMayBeFiltered: true,
			CacheProbe: CacheProbeBySubmit, IdempotentSubmit: true, RemoveContent: true, SymlinkTree: true, RepairHealth: true}
	}
	return Capabilities{Protocols: []string{ProtoTorrent}, Submit: true, ManifestAPI: true, ManifestFullPaths: true, FileSelection: true,
		CacheProbe: CacheProbeNone, IdempotentSubmit: true, RemoveContent: true}
}

// auth puts the credential on a request. Decypharr gets the API token as a
// bearer token on every request and no login: its SID cookie holds the
// password in recoverable form (research, section 1).
func (b *qbit) auth(req *http.Request) {
	if b.decypharr {
		if b.cfg.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+b.cfg.Secret)
		}
		return
	}
	b.mu.Lock()
	sid := b.sid
	b.mu.Unlock()
	if sid != "" {
		req.AddCookie(&http.Cookie{Name: "SID", Value: sid})
	}
	// qBittorrent checks Referer or Origin against its own host.
	req.Header.Set("Referer", b.cfg.BaseURL)
}

// login is the plain qBittorrent login.
func (b *qbit) login(ctx context.Context) error {
	if b.decypharr || b.cfg.Username == "" {
		return nil
	}
	form := url.Values{"username": {b.cfg.Username}, "password": {b.cfg.Secret}}
	res, err := b.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.cfg.BaseURL+"/api/v2/auth/login", strings.NewReader(form.Encode()))
		if err != nil {
			return nil, errors.New("the backend URL is not valid")
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", b.cfg.BaseURL)
		return req, nil
	})
	if e := classify(res, err); e != nil {
		return e
	}
	for _, line := range res.Header.Values("Set-Cookie") {
		if strings.HasPrefix(line, "SID=") {
			v := strings.TrimPrefix(strings.SplitN(line, ";", 2)[0], "SID=")
			b.mu.Lock()
			b.sid = v
			b.mu.Unlock()
			return nil
		}
	}
	return fmt.Errorf("%w: the login gave no session", ErrAuth)
}

// call sends one request, logging in once when a plain qBittorrent answers
// 403.
func (b *qbit) call(ctx context.Context, c *netguard.Client, method, path string, body func() (string, []byte)) (netguard.Response, error) {
	do := func() (netguard.Response, error) {
		return c.Do(ctx, func(ctx context.Context) (*http.Request, error) {
			var rd *bytes.Reader
			ct := ""
			if body != nil {
				var raw []byte
				ct, raw = body()
				rd = bytes.NewReader(raw)
			} else {
				rd = bytes.NewReader(nil)
			}
			req, err := http.NewRequestWithContext(ctx, method, b.cfg.BaseURL+path, rd)
			if err != nil {
				return nil, errors.New("the backend URL is not valid")
			}
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			b.auth(req)
			return req, nil
		})
	}
	res, err := do()
	if err == nil && res.Status == http.StatusForbidden && !b.decypharr && b.cfg.Username != "" {
		if lerr := b.login(ctx); lerr != nil {
			return res, lerr
		}
		res, err = do()
	}
	return res, err
}

func (b *qbit) Ping(ctx context.Context) (string, error) {
	// app/version needs no credential on Decypharr, so the token is checked
	// with an authenticated route as well.
	res, err := b.call(ctx, b.http, http.MethodGet, "/api/v2/app/version", nil)
	if e := classify(res, err); e != nil {
		return "", e
	}
	version := strings.TrimSpace(string(res.Body))
	if _, err := b.List(ctx, b.cfg.Category); err != nil {
		return version, err
	}
	return version, nil
}

type decypharrError struct {
	Error     string `json:"error"`
	Code      string `json:"code"`
	Retryable bool   `json:"retryable"`
	Permanent bool   `json:"permanent"`
}

func (b *qbit) Submit(ctx context.Context, p Payload, category string) (JobID, error) {
	hash := release.NormalizeInfoHash(p.InfoHash)
	if hash == "" && p.Magnet != "" {
		hash = release.InfoHashFromMagnet(p.Magnet)
	}
	if hash == "" {
		// Without the hash Kura could not find the job again.
		return "", fmt.Errorf("%w: a torrent needs an info hash", ErrInvalidRelease)
	}
	if category == "" {
		return "", fmt.Errorf("%w: a category is required", ErrInvalidRelease)
	}
	var body func() (string, []byte)
	switch {
	case len(p.TorrentFile) > 0:
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("category", category)
		fw, err := mw.CreateFormFile("torrents", hash+".torrent")
		if err != nil {
			return "", err
		}
		_, _ = fw.Write(p.TorrentFile)
		_ = mw.Close()
		ct, raw := mw.FormDataContentType(), buf.Bytes()
		body = func() (string, []byte) { return ct, raw }
	case p.Magnet != "":
		form := url.Values{"urls": {p.Magnet}, "category": {category}}.Encode()
		body = func() (string, []byte) { return "application/x-www-form-urlencoded", []byte(form) }
	default:
		return "", fmt.Errorf("%w: neither a magnet nor a torrent file", ErrInvalidRelease)
	}
	res, err := b.call(ctx, b.slow, http.MethodPost, "/api/v2/torrents/add", body)
	if err != nil && res.Status == 0 {
		return "", classify(res, err)
	}
	var de decypharrError
	_ = json.Unmarshal(res.Body, &de)
	// Only the code says what a refusal means. A 404 without it is a
	// wrong base URL or a proxy, not a cache miss, and a 502 without it is
	// a proxy in front of a backend that is down. The codes are the
	// backend's own words and hold no part of the release.
	switch {
	case res.Status == http.StatusOK:
		if !b.decypharr && strings.HasPrefix(strings.TrimSpace(string(res.Body)), "Fails") {
			return "", fmt.Errorf("%w: the client refused the torrent", ErrInvalidRelease)
		}
		return JobID(hash), nil
	case res.Status == http.StatusNotFound && de.Code == "torrent_not_cached":
		return "", ErrNotCached
	case res.Status == http.StatusUnavailableForLegalReasons:
		return "", fmt.Errorf("%w: %s", ErrBlocked, safeCode(de.Code))
	case res.Status == http.StatusBadRequest:
		return "", fmt.Errorf("%w: %s", ErrInvalidRelease, safeCode(de.Code))
	case res.Status == http.StatusBadGateway && de.Code == "provider_error":
		return "", fmt.Errorf("%w: %s", ErrRefused, de.Code)
	case res.Status == http.StatusNotFound:
		return "", fmt.Errorf("%w: the add answered HTTP 404 without a code; check the base URL", ErrUnavailable)
	}
	if e := classify(res, err); e != nil {
		return "", e
	}
	// A 2xx other than 200, or a redirect: not an answer to an add.
	return "", fmt.Errorf("%w: the add answered HTTP %d", ErrUnavailable, res.Status)
}

// safeCode keeps an error code that is one word, which is all a backend's
// code ever is; anything else is not repeated.
func safeCode(code string) string {
	if code == "" || len(code) > 40 || strings.IndexFunc(code, func(r rune) bool { return !(r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) >= 0 {
		return "no code"
	}
	return code
}

type qbitTorrent struct {
	Hash        string  `json:"hash"`
	Name        string  `json:"name"`
	Size        int64   `json:"size"`
	Progress    float64 `json:"progress"`
	State       string  `json:"state"`
	Category    string  `json:"category"`
	ContentPath string  `json:"content_path"`
}

func (b *qbit) status(t qbitTorrent) Status {
	st := Status{ID: JobID(strings.ToLower(t.Hash)), Progress: t.Progress, Size: t.Size, Name: t.Name, Category: t.Category, ContentHint: t.ContentPath}
	switch t.State {
	case "pausedUP":
		// Decypharr: complete, action finished. completion_on is always 0.
		st.State = StateProcessing
		if t.Progress >= 1 {
			st.State = StateComplete
		}
	case "uploading", "stalledUP", "stoppedUP", "queuedUP", "forcedUP", "checkingUP":
		st.State = StateProcessing
		if !b.decypharr && t.Progress >= 1 {
			st.State = StateComplete
		}
	case "error", "missingFiles":
		st.State, st.Error = StateFailed, "the backend reports state "+t.State
	case "queuedDL":
		st.State = StateQueued
	default:
		st.State = StateDownloading
	}
	return st
}

// info lists torrents. Each hash is its own "hashes" parameter: Decypharr
// does not split "a|b" and would match nothing.
func (b *qbit) info(ctx context.Context, category string, hashes ...string) ([]qbitTorrent, error) {
	q := url.Values{}
	if category != "" {
		q.Set("category", category)
	}
	for _, h := range hashes {
		q.Add("hashes", h)
	}
	res, err := b.call(ctx, b.http, http.MethodGet, "/api/v2/torrents/info?"+q.Encode(), nil)
	if e := classify(res, err); e != nil {
		return nil, e
	}
	var list []qbitTorrent
	if err := json.Unmarshal(res.Body, &list); err != nil {
		return nil, fmt.Errorf("%w: the torrent list is not the expected JSON", ErrUnavailable)
	}
	return list, nil
}

func (b *qbit) Status(ctx context.Context, id JobID) (Status, error) {
	list, err := b.info(ctx, "", string(id))
	if err != nil {
		return Status{}, err
	}
	for _, t := range list {
		if strings.EqualFold(t.Hash, string(id)) {
			st := b.status(t)
			switch {
			case b.decypharr && st.State == StateComplete:
				return b.withParts(ctx, st)
			case b.decypharr && st.State == StateFailed:
				if why := b.lastError(ctx, id); why != "" {
					st.Error = why
				}
			}
			return st, nil
		}
	}
	return Status{ID: id, State: StateGone}, nil
}

// lastError reads why Decypharr failed an entry: the qBittorrent route
// says only "error", and the text is in the REST queue listing
// (research, section 1, torrents/info). "" when it cannot be read.
func (b *qbit) lastError(ctx context.Context, id JobID) string {
	q := url.Values{"search": {string(id)}, "limit": {"10"}}
	res, err := b.call(ctx, b.http, http.MethodGet, "/api/torrents?"+q.Encode(), nil)
	if classify(res, err) != nil {
		return ""
	}
	var page struct {
		Torrents []struct {
			InfoHash  string `json:"info_hash"`
			LastError string `json:"last_error"`
		} `json:"torrents"`
	}
	if json.Unmarshal(res.Body, &page) != nil {
		return ""
	}
	for _, t := range page.Torrents {
		if strings.EqualFold(t.InfoHash, string(id)) {
			return cleanBackendText(t.LastError)
		}
	}
	return ""
}

// cleanBackendText makes a backend's free text safe to keep and show: one
// line, at most 300 bytes, and no word that could be a link, a magnet or a
// path with a query (a provider's error may quote the URL it called).
func cleanBackendText(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		lw := strings.ToLower(w)
		if strings.Contains(lw, "://") || strings.HasPrefix(lw, "magnet:") || strings.Contains(lw, "apikey") || strings.Contains(lw, "token") || strings.Contains(w, "?") {
			words[i] = "[redacted]"
		}
	}
	out := strings.Join(words, " ")
	if len(out) > 300 {
		out = out[:300]
	}
	return out
}

// maxSeasonPart is the highest season Decypharr reads from a file name
// (extractSeason accepts 1 to 99). Season 0 is asked for as well: it costs
// nothing, and a specials folder would be one.
const maxSeasonPart = 99

// seasonPartID is the ID Decypharr gives the entry of one season of a pack
// it splits: the hexadecimal MD5 of "<info hash>-<season>", the season
// without padding (generateSeasonHash in pkg/manager/multiseason.go, v2.7.2;
// checked against the four parts a running Decypharr made of one pack on
// 2026-12-05).
func seasonPartID(hash string, season int) string {
	sum := md5.Sum([]byte(fmt.Sprintf("%s-%d", strings.ToLower(hash), season))) //nolint:gosec // an identifier, not a security measure
	return fmt.Sprintf("%x", sum)
}

// seasonPartIDs lists every ID a season part of the job may have.
func seasonPartIDs(id JobID) []string {
	out := make([]string, 0, maxSeasonPart+1)
	for s := 0; s <= maxSeasonPart; s++ {
		out = append(out, seasonPartID(string(id), s))
	}
	return out
}

// withParts adds the season parts of a completed Decypharr entry. The pack
// is complete only when every part is: Decypharr marks the pack complete
// as soon as it has split it, and builds each part's folder afterwards.
func (b *qbit) withParts(ctx context.Context, st Status) (Status, error) {
	list, err := b.info(ctx, "", seasonPartIDs(st.ID)...)
	if err != nil {
		return Status{}, err
	}
	want := map[string]bool{}
	for _, h := range seasonPartIDs(st.ID) {
		want[h] = true
	}
	var size, done float64
	for _, t := range list {
		if !want[strings.ToLower(t.Hash)] {
			continue
		}
		p := b.status(t)
		st.Parts = append(st.Parts, p)
		size += float64(p.Size)
		done += float64(p.Size) * p.Progress
	}
	if len(st.Parts) == 0 {
		return st, nil
	}
	sort.Slice(st.Parts, func(i, j int) bool { return st.Parts[i].Name < st.Parts[j].Name })
	for _, p := range st.Parts {
		switch {
		case p.State == StateFailed:
			st.State, st.Error = StateFailed, "season part "+p.Name+": "+p.Error
			return st, nil
		case p.State != StateComplete:
			st.State = StateProcessing
		}
	}
	if st.State != StateComplete && size > 0 {
		st.Progress = done / size
	}
	return st, nil
}

func (b *qbit) List(ctx context.Context, category string) ([]Status, error) {
	list, err := b.info(ctx, category)
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(list))
	for _, t := range list {
		if category == "" || t.Category == category {
			out = append(out, b.status(t))
		}
	}
	return out, nil
}

func (b *qbit) Manifest(ctx context.Context, id JobID) ([]File, error) {
	res, err := b.call(ctx, b.http, http.MethodGet, "/api/v2/torrents/files?"+url.Values{"hash": {string(id)}}.Encode(), nil)
	if res.Status == http.StatusNotFound {
		return nil, ErrNotFound // Decypharr: the queue entry is gone
	}
	if e := classify(res, err); e != nil {
		return nil, e
	}
	var list []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal(res.Body, &list); err != nil {
		return nil, fmt.Errorf("%w: the file list is not the expected JSON", ErrUnavailable)
	}
	out := make([]File, 0, len(list))
	for _, f := range list {
		out = append(out, File{Name: f.Name, Size: f.Size})
	}
	return sortFiles(out), nil
}

// delete removes the job's queue entry. On Decypharr the entries of the
// season parts it may have split the job into go with it: they and their
// symlink folders belong to the job. An ID that matches nothing is ignored.
func (b *qbit) delete(ctx context.Context, id JobID, deleteFiles bool) error {
	hashes := []string{string(id)}
	if b.decypharr {
		hashes = append(hashes, seasonPartIDs(id)...)
	}
	form := url.Values{"hashes": hashes, "deleteFiles": {fmt.Sprint(deleteFiles)}}.Encode()
	res, err := b.call(ctx, b.http, http.MethodPost, "/api/v2/torrents/delete", func() (string, []byte) {
		return "application/x-www-form-urlencoded", []byte(form)
	})
	return classify(res, err)
}

// Cancel removes the queue entry of an unfinished job and what the backend
// built for it. On Decypharr the debrid account is not touched.
func (b *qbit) Cancel(ctx context.Context, id JobID) error { return b.delete(ctx, id, true) }

// Forget drops the job record and keeps the content. On Decypharr that is
// torrents/delete with deleteFiles=true: the queue entry and Decypharr's own
// symlink folder go, the library entry and the provider torrent stay. On a
// plain qBittorrent the files are the content, so deleteFiles is false.
func (b *qbit) Forget(ctx context.Context, id JobID) error { return b.delete(ctx, id, b.decypharr) }

// Remove deletes the content. On Decypharr that is an API call, never a
// filesystem operation in the mount: the REST queue route with
// removeFromDebrid=true while the queue entry exists, and the library
// route by info hash once it does not. The queue route answers 500 for a
// hash with no queue entry (Queue.Delete fails before anything is
// removed), which is what a cancel leaves (research, section 2; seen on a
// running Decypharr on 2026-12-05).
func (b *qbit) Remove(ctx context.Context, id JobID, category string) error {
	if !b.decypharr {
		return b.delete(ctx, id, true)
	}
	st, err := b.Status(ctx, id)
	if err != nil {
		return err
	}
	if st.State == StateGone {
		return decypharrRemoveLibrary(ctx, b.http, b.cfg, id)
	}
	if err := decypharrRemove(ctx, b.http, b.cfg, id, category); err != nil {
		return err
	}
	// The season parts' queue entries and folders would dangle: the
	// content they point at is gone.
	return b.delete(ctx, id, true)
}

// decypharrRemove calls DELETE /api/torrents/{category}/{hash}?removeFromDebrid=true.
func decypharrRemove(ctx context.Context, c *netguard.Client, cfg Config, id JobID, category string) error {
	if category == "" {
		category = cfg.Category
	}
	return decypharrDelete(ctx, c, cfg, "/api/torrents/"+url.PathEscape(category)+"/"+url.PathEscape(string(id))+"?removeFromDebrid=true")
}

// decypharrRemoveLibrary calls DELETE /api/browse/torrents/{hash}, which
// deletes the library entry of an info hash and its provider torrents
// (Manager.DeleteEntry with removePlacements, pkg/server/api_browse.go,
// v2.7.2). It answers 500 when there is no library entry, as when the job
// never finished: then nothing of it is left to remove, as far as the API
// can tell.
func decypharrRemoveLibrary(ctx context.Context, c *netguard.Client, cfg Config, id JobID) error {
	err := decypharrDelete(ctx, c, cfg, "/api/browse/torrents/"+url.PathEscape(string(id)))
	if errors.Is(err, ErrBusy) {
		return fmt.Errorf("%w: the backend holds no queue entry for the job and deleted no library entry by its hash", ErrNotFound)
	}
	return err
}

func decypharrDelete(ctx context.Context, c *netguard.Client, cfg Config, route string) error {
	target := cfg.BaseURL + route
	res, err := c.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, target, nil)
		if err != nil {
			return nil, errors.New("the backend URL is not valid")
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Secret)
		return req, nil
	})
	return classify(res, err)
}
