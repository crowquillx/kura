package anizip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// The file-record API of ani.zip: GET {base}/file/ed2k/{ED2K} answers with
// AniDB's record of the file that has that ED2K hash, or 404.
//
// What is known about it is little. A Shoko plugin uses it in place of
// AniDB's UDP FILE command, and that plugin's source calls it "a
// semi-private API". Kura's knowledge of the reply is three replies read by
// hand (two by ED2K in docs/research/anidb-identification.md, section 2.6,
// one by file ID on 2026-12-01), none of them with a relation, plus the
// field names the plugin reads from "relations". Nothing else is verified:
// not the terms, not a rate limit, not that the service will stay. This
// client has never been run against it. See docs/adr/0023.
const (
	// DefaultFilesURL is the host of the file-record API.
	DefaultFilesURL = "https://files.ani.zip"
	// FilesInterval is the least time between two requests.
	FilesInterval = time.Second
	// DefaultFilesDailyBudget is the most requests per UTC day unless the
	// operator sets another number.
	DefaultFilesDailyBudget = 500
	// MaxFilesBody caps a reply. The one reply seen is under 1 KiB.
	MaxFilesBody = 256 << 10
	// filesBackoffBase and filesBackoffCap bound the stop after a 429, a
	// 5xx, another refusal or a transport error; it doubles with each failure in a row. A
	// Retry-After header replaces the computed wait, within the same cap
	// and never below one minute.
	filesBackoffBase = 15 * time.Minute
	filesBackoffCap  = 24 * time.Hour
	filesBackoffMin  = time.Minute
)

// ErrFileNotFound reports a hash the file API has no record for.
var ErrFileNotFound = errors.New("ani.zip: no file record for this hash")

// ErrFileReply reports a 200 answer that is not a file record Kura can
// read.
var ErrFileReply = errors.New("ani.zip: unreadable file record")

// ErrFilesBudget reports that the daily budget of the file API is used up.
var ErrFilesBudget = errors.New("ani.zip: the daily budget of the file API is used up")

// FilesBackoffError reports that the file API is not asked now: it
// answered 429 or 5xx, or could not be reached, and Kura waits.
type FilesBackoffError struct {
	Until  time.Time
	Reason string
}

func (e *FilesBackoffError) Error() string {
	return fmt.Sprintf("ani.zip: the file API is not asked until %s (%s)", e.Until.UTC().Format(time.RFC3339), e.Reason)
}

// FileRelation is one further episode a file record covers, with the part
// of the episode the file holds, in percent.
type FileRelation struct {
	AnimeID      int `json:"anime_id"`
	EpisodeID    int `json:"episode_id"`
	StartPercent int `json:"start_percent"`
	EndPercent   int `json:"end_percent"`
}

// FileRecord is the part of a reply Kura keeps. The IDs are AniDB's: the
// file ID, the anime ID and the episode ID (the eid, not an episode
// number).
type FileRecord struct {
	ID        int            `json:"id"`
	AnimeID   int            `json:"anime_id"`
	EpisodeID int            `json:"episode_id"`
	FileSize  int64          `json:"file_size"`
	ED2K      string         `json:"ed2k"`
	CRC32     string         `json:"crc32,omitempty"`
	Version   int            `json:"version,omitempty"`
	Type      string         `json:"type,omitempty"`
	GroupID   int            `json:"group_id,omitempty"`
	GroupName string         `json:"group_name,omitempty"`
	GroupTag  string         `json:"group_tag,omitempty"`
	Relations []FileRelation `json:"relations,omitempty"`
}

// flexInt64 reads a whole number written as a number or as a string.
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		*f = flexInt64(n)
	}
	return nil
}

// flexPercent reads a percentage and keeps 0 to 100.
type flexPercent int

func (f *flexPercent) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if n, err := strconv.ParseFloat(s, 64); err == nil && n >= 0 && n <= 100 {
		*f = flexPercent(n + 0.5)
	}
	return nil
}

// ParseFile reads a reply of the file API. It is tolerant in the way Parse
// is: a field of an unexpected type is read as empty and a relation that
// cannot be read is dropped. A body that is not a JSON object, or a record
// without a file ID, is an error.
func ParseFile(body []byte) (*FileRecord, error) {
	var raw struct {
		ID        flexInt    `json:"id"`
		AnimeID   flexInt    `json:"animeId"`
		EpisodeID flexInt    `json:"episodeId"`
		FileSize  flexInt64  `json:"fileSize"`
		ED2K      flexString `json:"ed2k"`
		CRC32     flexString `json:"crc32"`
		Version   flexInt    `json:"version"`
		Type      flexString `json:"type"`
		Group     struct {
			ID   flexInt    `json:"id"`
			Name flexString `json:"name"`
			Tag  flexString `json:"tag"`
		} `json:"group"`
		Relations []json.RawMessage `json:"relations"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("ani.zip: file reply is not the expected JSON: %w", err)
	}
	if raw.ID <= 0 {
		return nil, errors.New("ani.zip: file reply names no file ID")
	}
	rec := &FileRecord{ID: int(raw.ID), AnimeID: int(raw.AnimeID), EpisodeID: int(raw.EpisodeID), FileSize: int64(raw.FileSize),
		ED2K: strings.ToUpper(strings.TrimSpace(string(raw.ED2K))), CRC32: strings.ToUpper(strings.TrimSpace(string(raw.CRC32))), Version: int(raw.Version),
		Type: string(raw.Type), GroupID: int(raw.Group.ID), GroupName: string(raw.Group.Name), GroupTag: string(raw.Group.Tag)}
	for _, r := range raw.Relations {
		// The field names are the ones the Shoko plugin reads, in the
		// camelCase of the rest of the reply; the snake_case forms are
		// accepted because no reply with a relation was seen.
		var rel struct {
			AnimeID    flexInt      `json:"animeId"`
			AnimeID2   flexInt      `json:"anime_id"`
			EpisodeID  flexInt      `json:"episodeId"`
			EpisodeID2 flexInt      `json:"episode_id"`
			Start      *flexPercent `json:"startPercentage"`
			Start2     *flexPercent `json:"start_percentage"`
			End        *flexPercent `json:"endPercentage"`
			End2       *flexPercent `json:"end_percentage"`
		}
		if json.Unmarshal(r, &rel) != nil {
			continue
		}
		out := FileRelation{AnimeID: int(rel.AnimeID), EpisodeID: int(rel.EpisodeID), EndPercent: 100}
		if out.AnimeID == 0 {
			out.AnimeID = int(rel.AnimeID2)
		}
		if out.EpisodeID == 0 {
			out.EpisodeID = int(rel.EpisodeID2)
		}
		if out.EpisodeID == 0 {
			continue
		}
		for _, p := range []*flexPercent{rel.Start, rel.Start2} {
			if p != nil {
				out.StartPercent = int(*p)
				break
			}
		}
		for _, p := range []*flexPercent{rel.End, rel.End2} {
			if p != nil {
				out.EndPercent = int(*p)
				break
			}
		}
		if out.EndPercent <= out.StartPercent {
			// A range that says nothing: the whole episode.
			out.StartPercent, out.EndPercent = 0, 100
		}
		rec.Relations = append(rec.Relations, out)
	}
	return rec, nil
}

// FilesState persists the limiter state of the file API: one opaque value.
// The application keeps it in SQL, so a restart resets neither the budget
// nor a back-off.
type FilesState interface {
	LoadFilesState(ctx context.Context) ([]byte, error)
	SaveFilesState(ctx context.Context, value []byte) error
}

// FilesPeeker is a FilesState that can also read the state for a report
// without waiting for writes; Status then does not wait for a request under
// way either.
type FilesPeeker interface {
	PeekFilesState(ctx context.Context) ([]byte, error)
}

type filesState struct {
	Day           string    `json:"day"`
	Used          int       `json:"used"`
	LastAt        time.Time `json:"last_at"`
	BackoffUntil  time.Time `json:"backoff_until"`
	BackoffReason string    `json:"backoff_reason,omitempty"`
	Failures      int       `json:"failures,omitempty"`
}

// FilesStatus is the state of the file API's limiter.
type FilesStatus struct {
	MinIntervalSecs float64    `json:"min_interval_seconds"`
	DailyBudget     int        `json:"daily_budget"`
	UsedToday       int        `json:"used_today"`
	Day             string     `json:"day"`
	LastRequestAt   *time.Time `json:"last_request_at"`
	BackoffUntil    *time.Time `json:"backoff_until"`
	BackoffReason   string     `json:"backoff_reason,omitempty"`
}

// FilesConfig configures a Files client.
type FilesConfig struct {
	// BaseURL is the service; "" disables the client.
	BaseURL      string
	AllowPrivate bool
	// Version is Kura's version, sent in the User-Agent.
	Version string
	// DailyBudget is the most requests per UTC day; 0 means
	// DefaultFilesDailyBudget.
	DailyBudget int
	OnRequest   func(status int, err error)
}

// Files is the polite client of the file-record API. Every request passes,
// in this order: the back-off in force, the daily budget, and the spacing
// of one second. Nothing is retried inside a call. The state is read before
// every decision and stored after every change; a state that cannot be
// stored refuses the request.
type Files struct {
	cfg   FilesConfig
	state FilesState
	// HTTP performs the requests. Tests replace its clock and its sleep.
	HTTP *netguard.Client
	mu   sync.Mutex
}

// FilesUserAgent is what the client calls itself: Kura's own name and
// version, never another program's.
func FilesUserAgent(version string) string {
	if version = strings.TrimSpace(version); version == "" {
		version = "dev"
	}
	return "Kura/" + version + " (anime library manager; file record lookup)"
}

// NewFiles builds a client. state may be nil in tests of the parser only.
func NewFiles(cfg FilesConfig, state FilesState) *Files {
	if cfg.DailyBudget <= 0 {
		cfg.DailyBudget = DefaultFilesDailyBudget
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Files{cfg: cfg, state: state, HTTP: &netguard.Client{HTTP: netguard.NewHTTPClient(cfg.AllowPrivate, 30*time.Second),
		UserAgent: FilesUserAgent(cfg.Version), MinInterval: FilesInterval, MaxBody: MaxFilesBody, Retries: -1, OnAttempt: cfg.OnRequest}}
}

// Enabled reports whether the client may send requests.
func (c *Files) Enabled() bool { return c != nil && c.cfg.BaseURL != "" }

func (c *Files) now() time.Time {
	if c.HTTP.Now != nil {
		return c.HTTP.Now()
	}
	return time.Now()
}

func (c *Files) load(ctx context.Context) (filesState, error) {
	if c.state == nil {
		return filesState{}, nil
	}
	return readFilesState(ctx, c.state.LoadFilesState)
}

func (c *Files) stateForStatus(ctx context.Context) (filesState, error) {
	if p, ok := c.state.(FilesPeeker); ok {
		return readFilesState(ctx, p.PeekFilesState)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.load(ctx)
}

func readFilesState(ctx context.Context, read func(context.Context) ([]byte, error)) (filesState, error) {
	var st filesState
	b, err := read(ctx)
	if err != nil {
		return st, fmt.Errorf("ani.zip: read the file API's limiter state: %w", err)
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &st); err != nil {
			return st, fmt.Errorf("ani.zip: the stored limiter state of the file API is not readable: %w", err)
		}
	}
	return st, nil
}

func (c *Files) save(ctx context.Context, st filesState) error {
	if c.state == nil {
		return nil
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	// A cancelled request must still record what it did.
	if err := c.state.SaveFilesState(context.WithoutCancel(ctx), b); err != nil {
		return fmt.Errorf("ani.zip: store the file API's limiter state: %w", err)
	}
	return nil
}

// Status reports the limiter. It sends nothing.
func (c *Files) Status(ctx context.Context) (FilesStatus, error) {
	st, err := c.stateForStatus(ctx)
	if err != nil {
		return FilesStatus{}, err
	}
	now := c.now()
	out := FilesStatus{MinIntervalSecs: FilesInterval.Seconds(), DailyBudget: c.cfg.DailyBudget, Day: now.UTC().Format("2006-01-02")}
	if st.Day == out.Day {
		out.UsedToday = st.Used
	}
	if !st.LastAt.IsZero() {
		t := st.LastAt
		out.LastRequestAt = &t
	}
	if st.BackoffUntil.After(now) {
		t := st.BackoffUntil
		out.BackoffUntil, out.BackoffReason = &t, st.BackoffReason
	}
	return out, nil
}

// retryAfter reads a Retry-After header: seconds, or an HTTP date.
func retryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return t.Sub(now), true
	}
	return 0, false
}

// ByED2K returns the file record for an ED2K hash. The errors a caller
// handles: ErrDisabled, ErrFileNotFound (a 404), ErrFileReply (a 200 that
// is no record), ErrFilesBudget, and *FilesBackoffError both for a back-off
// in force (nothing was sent) and for the answer that started one: any
// status but 200 and 404, a reply over the size cap, or no reply.
func (c *Files) ByED2K(ctx context.Context, ed2k string) (*FileRecord, error) {
	ed2k = strings.ToUpper(strings.TrimSpace(ed2k))
	if len(ed2k) != 32 || strings.Trim(ed2k, "0123456789ABCDEF") != "" {
		return nil, errors.New("ani.zip: not an ED2K hash")
	}
	if !c.Enabled() {
		return nil, ErrDisabled
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st, err := c.load(ctx)
	if err != nil {
		return nil, err
	}
	now := c.now()
	if st.BackoffUntil.After(now) {
		return nil, &FilesBackoffError{Until: st.BackoffUntil, Reason: st.BackoffReason}
	}
	if day := now.UTC().Format("2006-01-02"); st.Day != day {
		st.Day, st.Used = day, 0
	}
	if st.Used >= c.cfg.DailyBudget {
		return nil, ErrFilesBudget
	}
	// Counted before it is sent: a request that fails was still a request.
	st.Used++
	st.LastAt = now
	if err := c.save(ctx, st); err != nil {
		return nil, err
	}
	res, err := c.HTTP.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.BaseURL+"/file/ed2k/"+ed2k, nil)
		if err != nil {
			return nil, errors.New("ani.zip: the base URL of the file API is not valid")
		}
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	fail := func(reason string, wait time.Duration, fixed bool) (*FileRecord, error) {
		if !fixed {
			wait = filesBackoffBase << uint(min(st.Failures, 10))
		}
		wait = max(filesBackoffMin, min(wait, filesBackoffCap))
		st.Failures++
		st.BackoffUntil, st.BackoffReason = c.now().Add(wait), reason
		if err := c.save(ctx, st); err != nil {
			return nil, err
		}
		return nil, &FilesBackoffError{Until: st.BackoffUntil, Reason: reason}
	}
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, netguard.ErrBlockedAddress):
		return nil, fmt.Errorf("ani.zip: %w", err)
	case res.Status == 0 || errors.Is(err, netguard.ErrBodyTooLarge):
		// The reason holds no error text: a transport error names the
		// address, and the reason is stored and shown.
		reason := "no answer"
		if errors.Is(err, netguard.ErrBodyTooLarge) {
			reason = "a reply over the size cap"
		}
		return fail(reason, 0, false)
	case res.Status != http.StatusOK && res.Status != http.StatusNotFound:
		// 429 and 5xx, and equally a 401 or a 403: an API its author calls
		// semi-private may close, and asking again at once would not help.
		wait, ok := retryAfter(res.Header, c.now())
		return fail(fmt.Sprintf("HTTP %d", res.Status), wait, ok)
	}
	if st.Failures > 0 {
		st.Failures = 0
		if err := c.save(ctx, st); err != nil {
			return nil, err
		}
	}
	if res.Status == http.StatusNotFound {
		return nil, ErrFileNotFound
	}
	rec, err := ParseFile(res.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFileReply, err)
	}
	return rec, nil
}
