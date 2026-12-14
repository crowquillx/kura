package acquire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/netguard"
)

// sab speaks the SABnzbd API. With decypharr set it is the Decypharr usenet
// adapter (research, section 3): the API is under /sabnzbd/api, every
// answer is JSON, get_files exists, and a history delete removes the queue
// entry and Decypharr's symlink folder but not the stored NZB entry.
//
// It never calls mode=get_config or mode=config: on Decypharr those return
// every usenet provider's username and password in clear text.
type sab struct {
	cfg       Config
	http      *netguard.Client
	slow      *netguard.Client
	decypharr bool
}

func (b *sab) Kind() string { return b.cfg.Kind }

func (b *sab) Capabilities() Capabilities {
	return Capabilities{Protocols: []string{ProtoUsenet}, Submit: true, ManifestAPI: b.decypharr, ManifestFullPaths: false,
		CacheProbe: CacheProbeNone, IdempotentSubmit: false, RemoveContent: true, SymlinkTree: b.decypharr}
}

// endpoint returns the API URL. A base URL that already ends in /api is
// used as it is.
func (b *sab) endpoint() string {
	switch {
	case strings.HasSuffix(b.cfg.BaseURL, "/api"):
		return b.cfg.BaseURL
	case b.decypharr:
		return b.cfg.BaseURL + "/sabnzbd/api"
	}
	return b.cfg.BaseURL + "/api"
}

func (b *sab) call(ctx context.Context, c *netguard.Client, method string, q url.Values, body func() (string, []byte), dst any) error {
	if m := q.Get("mode"); m == "get_config" || m == "config" || m == "set_config" {
		// A guard against a future mistake, not a code path.
		return fmt.Errorf("%w: Kura never reads a backend's configuration", ErrUnsupported)
	}
	q.Set("apikey", b.cfg.Secret)
	q.Set("output", "json")
	target := b.endpoint() + "?" + q.Encode()
	res, err := c.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		rd := bytes.NewReader(nil)
		ct := ""
		if body != nil {
			var raw []byte
			ct, raw = body()
			rd = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, rd)
		if err != nil {
			return nil, errors.New("the backend URL is not valid")
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		return req, nil
	})
	// SABnzbd reports a refused key in the body with HTTP 200 or 403, and
	// Decypharr an add that added nothing with status false and HTTP 500
	// (writeError in pkg/server/sabnzbd/handlers.go, v2.7.2). The error
	// text is never kept: Decypharr's quotes the NZB URL, indexer key and
	// all.
	var probe struct {
		Status *bool  `json:"status"`
		Error  string `json:"error"`
	}
	refused := len(res.Body) > 0 && json.Unmarshal(res.Body, &probe) == nil && probe.Status != nil && !*probe.Status
	add := q.Get("mode") == "addurl" || q.Get("mode") == "addfile"
	switch {
	case refused && strings.Contains(strings.ToLower(probe.Error), "api key"):
		return fmt.Errorf("%w: %s", ErrAuth, "the API key was refused")
	case refused && add && (res.Status == http.StatusOK || res.Status == http.StatusInternalServerError):
		return fmt.Errorf("%w: the backend added nothing (HTTP %d)", ErrRefused, res.Status)
	}
	if e := classify(res, err); e != nil {
		return e
	}
	if refused {
		return fmt.Errorf("%w: the backend refused the request", ErrUnavailable)
	}
	if dst == nil {
		return nil
	}
	if err := json.Unmarshal(res.Body, dst); err != nil {
		return fmt.Errorf("%w: the answer is not the expected JSON", ErrUnavailable)
	}
	return nil
}

func (b *sab) Ping(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	if err := b.call(ctx, b.http, http.MethodGet, url.Values{"mode": {"version"}}, nil, &v); err != nil {
		return "", err
	}
	// version may be answered without a key; the queue is not.
	if _, err := b.queue(ctx, ""); err != nil {
		return v.Version, err
	}
	return v.Version, nil
}

func (b *sab) Submit(ctx context.Context, p Payload, category string) (JobID, error) {
	if category == "" {
		return "", fmt.Errorf("%w: a category is required", ErrInvalidRelease)
	}
	var out struct {
		Status bool     `json:"status"`
		IDs    []string `json:"nzo_ids"`
	}
	var err error
	switch {
	case len(p.NZB) > 0:
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		name := p.Title
		if name == "" {
			name = "release"
		}
		fw, cerr := mw.CreateFormFile("name", name+".nzb")
		if cerr != nil {
			return "", cerr
		}
		_, _ = fw.Write(p.NZB)
		_ = mw.Close()
		ct, raw := mw.FormDataContentType(), buf.Bytes()
		err = b.call(ctx, b.slow, http.MethodPost, url.Values{"mode": {"addfile"}, "cat": {category}, "nzbname": {p.Title}},
			func() (string, []byte) { return ct, raw }, &out)
	case p.URL != "":
		err = b.call(ctx, b.slow, http.MethodPost, url.Values{"mode": {"addurl"}, "name": {p.URL}, "cat": {category}, "nzbname": {p.Title}}, nil, &out)
	default:
		return "", fmt.Errorf("%w: neither an NZB nor a URL", ErrInvalidRelease)
	}
	if err != nil {
		return "", err
	}
	if len(out.IDs) == 0 || out.IDs[0] == "" {
		return "", fmt.Errorf("%w: the backend gave no nzo_id", ErrUnavailable)
	}
	return JobID(out.IDs[0]), nil
}

type sabSlot struct {
	ID          string `json:"nzo_id"`
	Name        string `json:"name"`
	Filename    string `json:"filename"`
	NZBName     string `json:"nzb_name"`
	Status      string `json:"status"`
	Category    string `json:"category"`
	Cat         string `json:"cat"`
	Storage     string `json:"storage"`
	FailMessage string `json:"fail_message"`
	Bytes       any    `json:"bytes"`
	Percentage  any    `json:"percentage"`
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func (s sabSlot) status(history bool) Status {
	st := Status{ID: JobID(s.ID), Name: s.Name, Size: int64(num(s.Bytes)), Category: s.Category, ContentHint: s.Storage}
	if st.Name == "" {
		st.Name = s.Filename
	}
	if st.Category == "" {
		st.Category = s.Cat
	}
	switch {
	case !history:
		st.State, st.Progress = StateDownloading, num(s.Percentage)/100
		if strings.EqualFold(s.Status, "Queued") {
			st.State = StateQueued
		}
	case strings.EqualFold(s.Status, "Completed"):
		st.State, st.Progress = StateComplete, 1
	case strings.EqualFold(s.Status, "Failed"):
		st.State, st.Error = StateFailed, s.FailMessage
	default:
		st.State = StateProcessing // SABnzbd post-processing stages
	}
	return st
}

func (b *sab) queue(ctx context.Context, ids string) ([]sabSlot, error) {
	q := url.Values{"mode": {"queue"}}
	if ids != "" {
		q.Set("nzo_ids", ids)
	}
	var out struct {
		Queue struct {
			Slots []sabSlot `json:"slots"`
		} `json:"queue"`
	}
	err := b.call(ctx, b.http, http.MethodGet, q, nil, &out)
	return out.Queue.Slots, err
}

func (b *sab) history(ctx context.Context, ids string) ([]sabSlot, error) {
	q := url.Values{"mode": {"history"}, "limit": {"1000"}}
	if ids != "" {
		q.Set("nzo_ids", ids)
	}
	var out struct {
		History struct {
			Slots []sabSlot `json:"slots"`
		} `json:"history"`
	}
	err := b.call(ctx, b.http, http.MethodGet, q, nil, &out)
	return out.History.Slots, err
}

// Status asks the queue first and the history second. A job moves from
// the queue to the history, never back, so in this order a job that moves
// between the two requests is found in the history; in the other order it
// would be in neither and look gone.
func (b *sab) Status(ctx context.Context, id JobID) (Status, error) {
	queue, err := b.queue(ctx, string(id))
	if err != nil {
		return Status{}, err
	}
	for _, s := range queue {
		if s.ID == string(id) {
			return s.status(false), nil
		}
	}
	hist, err := b.history(ctx, string(id))
	if err != nil {
		return Status{}, err
	}
	for _, s := range hist {
		if s.ID == string(id) {
			return s.status(true), nil
		}
	}
	return Status{ID: id, State: StateGone}, nil
}

func (b *sab) List(ctx context.Context, category string) ([]Status, error) {
	queue, err := b.queue(ctx, "")
	if err != nil {
		return nil, err
	}
	hist, err := b.history(ctx, "")
	if err != nil {
		return nil, err
	}
	// A first history page can repeat older failed jobs (Altmount): one
	// row per nzo_id.
	seen := map[JobID]bool{}
	var out []Status
	add := func(st Status) {
		if seen[st.ID] || (category != "" && st.Category != "" && st.Category != category) {
			return
		}
		seen[st.ID] = true
		out = append(out, st)
	}
	for _, s := range hist {
		add(s.status(true))
	}
	for _, s := range queue {
		add(s.status(false))
	}
	return out, nil
}

func (b *sab) Manifest(ctx context.Context, id JobID) ([]File, error) {
	if !b.decypharr {
		// Plain SABnzbd, Altmount and NZBDav have no usable get_files; the
		// file list is read from the completed folder instead.
		return nil, ErrUnsupported
	}
	var out struct {
		Files []struct {
			Filename string `json:"filename"`
			Bytes    any    `json:"bytes"`
		} `json:"files"`
	}
	if err := b.call(ctx, b.http, http.MethodGet, url.Values{"mode": {"get_files"}, "value": {string(id)}}, nil, &out); err != nil {
		return nil, err
	}
	files := make([]File, 0, len(out.Files))
	for _, f := range out.Files {
		files = append(files, File{Name: f.Filename, Size: int64(num(f.Bytes))})
	}
	return sortFiles(files), nil
}

func (b *sab) Cancel(ctx context.Context, id JobID) error {
	return b.call(ctx, b.http, http.MethodPost, url.Values{"mode": {"queue"}, "name": {"delete"}, "value": {string(id)}}, nil, nil)
}

// Forget deletes the history entry. On Decypharr that removes the queue
// entry and its symlink folder and keeps the stored entry; on a plain
// SABnzbd del_files stays off, so the files stay.
func (b *sab) Forget(ctx context.Context, id JobID) error {
	return b.call(ctx, b.http, http.MethodPost, url.Values{"mode": {"history"}, "name": {"delete"}, "value": {string(id)}}, nil, nil)
}

// Remove deletes the content: on Decypharr the REST queue route with
// removeFromDebrid=true, or the library route once the queue entry is gone
// (an NZB's library entry is keyed by its nzo_id, which Decypharr uses as
// its info hash; see qbit.Remove); a history delete with del_files=1
// elsewhere.
func (b *sab) Remove(ctx context.Context, id JobID, category string) error {
	if b.decypharr {
		st, err := b.Status(ctx, id)
		if err != nil {
			return err
		}
		if st.State == StateGone {
			return decypharrRemoveLibrary(ctx, b.http, b.cfg, id)
		}
		return decypharrRemove(ctx, b.http, b.cfg, id, category)
	}
	return b.call(ctx, b.http, http.MethodPost, url.Values{"mode": {"history"}, "name": {"delete"}, "value": {string(id)}, "del_files": {"1"}}, nil, nil)
}
