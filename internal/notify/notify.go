// Package notify turns rows of Kura's event log into outbound webhook
// messages and sends them.
//
// It is pure apart from Sender: FromEvent maps an event to the messages it
// stands for, keeping only fields a receiver may see; Merge folds a burst
// into one message; Body and Discord render a message; Sign authenticates
// a body. The application decides which webhook gets what, stores the
// delivery log and schedules retries.
package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// Version is the version of the payload: the meaning of the envelope
// fields. A change that removes or re-purposes one makes "v2".
const Version = "v1"

// The formats of a webhook.
const (
	FormatGeneric = "generic"
	FormatDiscord = "discord"
)

// The kinds of message.
const (
	KindAnimeAdded        = "anime.added"
	KindEpisodeAvailable  = "episode.available"
	KindEpisodeUpgraded   = "episode.upgraded"
	KindMediaUnavailable  = "media.unavailable"
	KindAcquisitionFailed = "acquisition.failed"
	KindEntryChanged      = "library.entry_changed"
	KindEntryRemoved      = "library.entry_removed"
	KindImportCompleted   = "import.completed"
	KindReviewNeeded      = "review.needed"
	KindOwnershipConflict = "ownership.conflict"
	// KindTest is sent by a test and by nothing else; no filter holds it.
	KindTest = "test"
)

// KindInfo describes a kind for the settings screen.
type KindInfo struct {
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

var kinds = []KindInfo{
	{KindAnimeAdded, "Anime added", "An anime entered the library, or a monitor was created for it."},
	{KindEpisodeAvailable, "Episode available", "A publish created the library entry of an episode."},
	{KindEpisodeUpgraded, "Episode upgraded", "A publish pointed an episode's library entry at another file."},
	{KindMediaUnavailable, "Media unavailable", "A file went missing, its mount became unavailable, or a backend reported its content broken."},
	{KindAcquisitionFailed, "Acquisition failed", "An acquisition gave up."},
	{KindEntryChanged, "Library entry changed", "A publish created, retargeted or moved entries of an anime."},
	{KindEntryRemoved, "Library entry removed", "A publish removed entries of an anime."},
	{KindImportCompleted, "Import completed", "A scan or an acquisition imported files."},
	{KindReviewNeeded, "Review needed", "Files were sent to the review queue."},
	{KindOwnershipConflict, "Ownership conflict", "A library anime belongs to a franchise a reference library holds."},
}

// Kinds lists the kinds a webhook can filter on.
func Kinds() []KindInfo { return append([]KindInfo(nil), kinds...) }

// ValidKind reports whether kind can be in a filter.
func ValidKind(kind string) bool {
	for _, k := range kinds {
		if k.Kind == kind {
			return true
		}
	}
	return false
}

func titleOf(kind string) string {
	for _, k := range kinds {
		if k.Kind == kind {
			return k.Title
		}
	}
	if kind == KindTest {
		return "Test message"
	}
	return kind
}

// Notification is one message an event stands for, before it is addressed
// to a webhook.
type Notification struct {
	Kind string
	// Subject is what a burst is about: "aid:<n>" for one anime, another
	// stable word for events without one. Events of one Kind and Subject
	// inside the window become one message.
	Subject string
	Data    map[string]any
}

// maxPaths bounds the library paths one message lists.
const maxPaths = 5

// safeString reports whether a string may leave Kura inside a message: it
// is not an absolute path, not a URL and not a magnet link, and it is of a
// bounded length. Data is built from named fields only; this is the second
// line, for a field that one day carries more than its name promises.
func safeString(s string) bool {
	if len(s) > 500 || strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\\`) || strings.Contains(s, "://") || strings.HasPrefix(strings.ToLower(s), "magnet:") {
		return false
	}
	if len(s) > 2 && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return false
	}
	return true
}

// relPath reports whether p is a path relative to a library root.
func relPath(p string) bool {
	if p == "" || !safeString(p) || path.IsAbs(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

// pick copies the named fields of src that are numbers, booleans or safe
// strings. Anything else, and every field not named, stays behind.
func pick(src map[string]any, names ...string) map[string]any {
	out := map[string]any{}
	for _, n := range names {
		switch v := src[n].(type) {
		case float64, bool:
			out[n] = v
		case string:
			if v != "" && safeString(v) {
				out[n] = v
			}
		}
	}
	return out
}

func paths(v any) []string {
	list, _ := v.([]any)
	out := []string{}
	for _, e := range list {
		if s, ok := e.(string); ok && relPath(s) && len(out) < maxPaths {
			out = append(out, s)
		}
	}
	return out
}

func num(v any) float64 { f, _ := v.(float64); return f }

func aidSubject(p map[string]any) string {
	if aid := num(p["aid"]); aid > 0 {
		return "aid:" + strconv.FormatInt(int64(aid), 10)
	}
	return ""
}

// FromEvent returns the messages an event stands for; none for an event
// that is of no interest outside. payload is the event's stored JSON.
func FromEvent(kind string, payload []byte) []Notification {
	var p map[string]any
	if err := json.Unmarshal(payload, &p); err != nil || p == nil {
		return nil
	}
	one := func(k, subject string, data map[string]any) []Notification {
		return []Notification{{Kind: k, Subject: subject, Data: data}}
	}
	switch kind {
	case "anime.added":
		d := pick(p, "aid", "anime_id", "title")
		d["reason"] = "in_library"
		return one(KindAnimeAdded, aidSubject(p), d)
	case "monitor.changed":
		if p["change"] != "created" {
			return nil
		}
		d := pick(p, "aid", "monitor_id", "mode", "title")
		d["reason"] = "monitored"
		return one(KindAnimeAdded, aidSubject(p), d)
	case "library.entry_changed":
		base := pick(p, "presentation", "aid", "anime_id", "title", "anime")
		var out []Notification
		all := maps.Clone(base)
		for _, f := range []string{"created", "retargeted", "moved"} {
			all[f] = num(p[f])
		}
		all["paths"] = paths(p["paths"])
		out = append(out, Notification{Kind: KindEntryChanged, Subject: aidSubject(p), Data: all})
		for _, part := range []struct{ field, kind string }{{"created", KindEpisodeAvailable}, {"retargeted", KindEpisodeUpgraded}} {
			if n := num(p[part.field]); n > 0 {
				d := maps.Clone(base)
				d["episodes"], d["paths"] = n, paths(p[part.field+"_paths"])
				out = append(out, Notification{Kind: part.kind, Subject: aidSubject(p), Data: d})
			}
		}
		return out
	case "library.entry_removed":
		d := pick(p, "presentation", "aid", "anime_id", "title", "anime", "removed")
		d["paths"] = paths(p["paths"])
		return one(KindEntryRemoved, aidSubject(p), d)
	case "asset.changed":
		to, _ := p["to"].(string)
		if to != "missing" && to != "mount_unavailable" {
			return nil
		}
		return one(KindMediaUnavailable, "state:"+to, map[string]any{"state": to, "assets": float64(1)})
	case "asset.backend_broken":
		d := pick(p, "acquisition_id", "backend_id", "reason")
		d["state"], d["assets"] = "backend_reports_broken", float64(1)
		return one(KindMediaUnavailable, fmt.Sprintf("acquisition:%d", int64(num(p["acquisition_id"]))), d)
	case "acquisition.transition":
		to, _ := p["to"].(string)
		d := pick(p, "acquisition_id", "aid", "title", "cause", "from")
		switch to {
		case "failed":
			return one(KindAcquisitionFailed, aidSubject(p), d)
		case "temporarily_unavailable", "mount_unavailable", "permanently_removed":
			d["state"] = to
			return one(KindMediaUnavailable, aidSubject(p), d)
		}
		return nil
	case "scan.completed":
		var out []Notification
		review := 0.0
		if by, ok := p["by_status"].(map[string]any); ok {
			review = num(by["review"])
		}
		if num(p["assets_new"]) > 0 || num(p["identifications_created"]) > 0 {
			d := pick(p, "root", "assets_new", "assets_changed", "identifications_created")
			d["source"], d["review"] = "scan", review
			out = append(out, Notification{Kind: KindImportCompleted, Subject: "root:" + fmt.Sprint(d["root"]), Data: d})
		}
		if review > 0 {
			d := pick(p, "root")
			d["source"], d["review"] = "scan", review
			out = append(out, Notification{Kind: KindReviewNeeded, Subject: "root:" + fmt.Sprint(d["root"]), Data: d})
		}
		return out
	case "acquisition.imported":
		d := pick(p, "acquisition_id", "aid", "assets", "identified", "review")
		d["source"] = "acquisition"
		out := []Notification{{Kind: KindImportCompleted, Subject: aidSubject(p), Data: d}}
		if num(p["review"]) > 0 {
			r := pick(p, "acquisition_id", "aid", "review")
			r["source"] = "acquisition"
			out = append(out, Notification{Kind: KindReviewNeeded, Subject: aidSubject(p), Data: r})
		}
		return out
	case "identification.reopened":
		d := pick(p, "asset_id")
		d["source"], d["review"] = "reopened", float64(1)
		return one(KindReviewNeeded, "reopened", d)
	case "ownership.conflict":
		return one(KindOwnershipConflict, aidSubject(p), pick(p, "aid", "anime_id", "title", "root", "show_folder", "season_folder", "via_aid", "relation", "assets"))
	}
	return nil
}

// summed are the fields Merge adds up; every other field keeps the value
// of the first event of the burst.
var summed = map[string]bool{"created": true, "retargeted": true, "moved": true, "removed": true, "episodes": true, "assets": true,
	"assets_new": true, "assets_changed": true, "identifications_created": true, "identified": true, "review": true}

// Merge folds the data of a later event of a burst into the message's
// data: counters are added, path lists joined up to a bound, and the rest
// is kept as the first event had it.
func Merge(into, more map[string]any) map[string]any {
	if into == nil {
		into = map[string]any{}
	}
	for k, v := range more {
		switch {
		case summed[k]:
			into[k] = num(into[k]) + num(v)
		case k == "paths":
			have := toStrings(into[k])
			seen := map[string]bool{}
			for _, p := range have {
				seen[p] = true
			}
			for _, p := range toStrings(v) {
				if !seen[p] && len(have) < maxPaths {
					have, seen[p] = append(have, p), true
				}
			}
			into[k] = have
		default:
			if _, ok := into[k]; !ok {
				into[k] = v
			}
		}
	}
	return into
}

func toStrings(v any) []string {
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		out := []string{}
		for _, e := range l {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return []string{}
}

// Message is the envelope of version v1.
type Message struct {
	Version string `json:"version"`
	// ID is the ID of the first event of the message in Kura's event log.
	// It is the same on every retry: a receiver that has seen it has seen
	// the message.
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	// Timestamp is the time of the first event, RFC 3339 in UTC.
	Timestamp string `json:"timestamp"`
	// Count is how many events of this kind and subject the message
	// stands for; LastEventID is the last of them.
	Count       int64          `json:"count"`
	LastEventID int64          `json:"last_event_id"`
	Data        map[string]any `json:"data"`
}

// Body renders a message for a generic receiver.
func Body(m Message) ([]byte, error) {
	m.Version = Version
	if m.Data == nil {
		m.Data = map[string]any{}
	}
	return json.Marshal(m)
}

// SignatureHeader carries the signature of a generic message.
const SignatureHeader = "X-Kura-Signature"

// Sign returns the value of the signature header: "sha256=" and the
// lowercase hex HMAC-SHA256 of the raw body under the webhook's secret.
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// Verify checks a signature header value in constant time. Receivers do
// the same; Kura uses it in tests.
func Verify(secret string, body []byte, header string) bool {
	return hmac.Equal([]byte(Sign(secret, body)), []byte(header))
}

var fieldLabels = []struct{ key, label string }{
	{"aid", "AniDB ID"}, {"presentation", "Presentation"}, {"root", "Storage root"}, {"episodes", "Episodes"},
	{"created", "Created"}, {"retargeted", "Retargeted"}, {"moved", "Moved"}, {"removed", "Removed"},
	{"state", "State"}, {"cause", "Cause"}, {"reason", "Reason"}, {"mode", "Mode"}, {"source", "Source"},
	{"assets", "Files"}, {"assets_new", "New files"}, {"identified", "Identified"}, {"review", "In review"},
	{"relation", "Relation"}, {"show_folder", "Held as"}, {"acquisition_id", "Acquisition"},
}

var colours = map[string]int{KindAnimeAdded: 0x3b82f6, KindEpisodeAvailable: 0x22c55e, KindEpisodeUpgraded: 0x14b8a6, KindMediaUnavailable: 0xef4444,
	KindAcquisitionFailed: 0xef4444, KindEntryChanged: 0x64748b, KindEntryRemoved: 0xf59e0b, KindImportCompleted: 0x22c55e, KindReviewNeeded: 0xf59e0b,
	KindOwnershipConflict: 0xf59e0b, KindTest: 0x64748b}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func show(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

// headline is a message's title, with the number of events when it stands
// for more than one.
func headline(m Message) string {
	title := titleOf(m.Kind)
	if m.Count > 1 {
		title = fmt.Sprintf("%s (%d)", title, m.Count)
	}
	return title
}

type shortField struct{ label, value string }

// shortFields are the at most eight labelled fields a rendered message
// shows. A zero number is left out.
func shortFields(m Message) []shortField {
	var out []shortField
	for _, f := range fieldLabels {
		v, ok := m.Data[f.key]
		if !ok || len(out) >= 8 {
			continue
		}
		if n, isNum := v.(float64); isNum && n == 0 {
			continue
		}
		if s := show(v); s != "" {
			out = append(out, shortField{f.label, clip(s, 200)})
		}
	}
	return out
}

// Discord renders a message as one compact embed for a Discord webhook:
// a title, the anime's title when there is one, a few short fields and at
// most five library-relative paths. It carries nothing a generic message
// does not, and mentions are switched off.
func Discord(m Message) ([]byte, error) {
	embed := map[string]any{"title": clip(headline(m), 256), "color": colours[m.Kind], "footer": map[string]any{"text": fmt.Sprintf("Kura · %s · event %d", Version, m.ID)}}
	if t, err := time.Parse(time.RFC3339Nano, m.Timestamp); err == nil {
		embed["timestamp"] = t.UTC().Format(time.RFC3339)
	}
	var desc []string
	if t, _ := m.Data["title"].(string); t != "" {
		desc = append(desc, "**"+clip(t, 200)+"**")
	}
	if ps := toStrings(m.Data["paths"]); len(ps) > 0 {
		sort.Strings(ps)
		desc = append(desc, "```\n"+clip(strings.ReplaceAll(strings.Join(ps, "\n"), "```", "'''"), 900)+"\n```")
	}
	if len(desc) > 0 {
		embed["description"] = strings.Join(desc, "\n")
	}
	fields := []map[string]any{}
	for _, f := range shortFields(m) {
		fields = append(fields, map[string]any{"name": f.label, "value": f.value, "inline": true})
	}
	embed["fields"] = fields
	return json.Marshal(map[string]any{"username": "Kura", "embeds": []any{embed}, "allowed_mentions": map[string]any{"parse": []string{}}})
}

// CheckURL accepts an absolute http or https URL with a host and without
// credentials or a fragment, and returns its host. A query is allowed: a
// Discord webhook takes ?thread_id=, and a receiver may put a token there,
// which is why the whole URL is stored sealed. The error never quotes the
// URL.
func CheckURL(raw string) (host string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	switch {
	case err != nil:
		return "", errors.New("the URL is not valid")
	case u.Scheme != "http" && u.Scheme != "https":
		return "", errors.New("the URL must use http or https")
	case u.Hostname() == "":
		return "", errors.New("the URL needs a host")
	case u.User != nil:
		return "", errors.New("the URL must not contain credentials")
	case u.Fragment != "":
		return "", errors.New("the URL must not contain a fragment")
	case len(raw) > 2000:
		return "", errors.New("the URL is too long")
	}
	return u.Host, nil
}

// Target is where a message goes. URL, Secret and Recipient are stored
// sealed; what each means depends on the format (FormatSpec).
type Target struct {
	Format string
	URL    string
	Secret string
	// Recipient is the Pushover user or group key, or the Telegram chat.
	Recipient string
	// Priority is the format's priority option; nil is its default.
	Priority *int
}

// Sender sends messages. HTTP must be built on netguard.NewHTTPClient, and
// must not retry (Retries below zero): the delivery log owns retries.
type Sender struct {
	HTTP *netguard.Client
}

// Outcome is what one attempt came to.
type Outcome struct {
	// Status is the HTTP status, or 0 when no response arrived.
	Status int
	// Retry is false when another attempt cannot help: the receiver
	// refused the message as such (a 4xx other than 408 and 429), or the
	// address is one Kura does not send to.
	Retry bool
	// RetryAfter is the wait the receiver asked for, when it asked.
	RetryAfter time.Duration
	// Err is nil for a 2xx. Its text never holds the URL.
	Err error
}

// ErrNoSecret refuses to send an unsigned generic message.
var ErrNoSecret = errors.New("the webhook has no secret to sign with")

// Send makes one attempt. deliveryID names the attempt's row for the
// receiver's own log; the idempotency key is the message's event ID.
func (s *Sender) Send(ctx context.Context, t Target, m Message, deliveryID int64) Outcome {
	var body []byte
	var err error
	target, headers := t.URL, http.Header{"Content-Type": {"application/json"}}
	switch t.Format {
	case FormatDiscord:
		body, err = Discord(m)
	case FormatGeneric:
		if t.Secret == "" {
			return Outcome{Err: ErrNoSecret}
		}
		body, err = Body(m)
	default:
		if bad := CheckTarget(t); len(bad) > 0 {
			return Outcome{Err: fmt.Errorf("the %s settings are not complete: %s", t.Format, strings.Join(slices.Sorted(maps.Keys(bad)), ", "))}
		}
		target, body, headers, err = serviceRequest(t, m)
	}
	if err != nil {
		return Outcome{Err: err}
	}
	if _, err := CheckURL(target); err != nil {
		return Outcome{Err: err}
	}
	res, err := s.HTTP.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(string(body)))
		if err != nil {
			return nil, errors.New("the webhook URL is not valid")
		}
		for k, v := range headers {
			req.Header[k] = v
		}
		if t.Format == FormatGeneric {
			req.Header.Set("X-Kura-Event", m.Kind)
			req.Header.Set("X-Kura-Delivery", strconv.FormatInt(deliveryID, 10))
			req.Header.Set("Idempotency-Key", strconv.FormatInt(m.ID, 10))
			req.Header.Set(SignatureHeader, Sign(t.Secret, body))
		}
		return req, nil
	})
	out := Outcome{Status: res.Status}
	if d, ok := retryAfterOf(res.Header); ok {
		out.RetryAfter = d
	}
	switch {
	case err != nil && res.Status == 0:
		out.Err, out.Retry = netguard.Sanitize(err), !errors.Is(err, netguard.ErrBlockedAddress)
	case res.Status >= 200 && res.Status < 300:
	case res.Status == http.StatusRequestTimeout || res.Status == http.StatusTooManyRequests || res.Status >= 500:
		out.Err, out.Retry = fmt.Errorf("the receiver answered HTTP %d", res.Status), true
	default:
		out.Err = fmt.Errorf("the receiver answered HTTP %d", res.Status)
	}
	return out
}

func retryAfterOf(h http.Header) (time.Duration, bool) {
	if h == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(h.Get("Retry-After")), 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return time.Duration(n * float64(time.Second)), true
}

// Backoff is the wait before attempt number attempts+1: 30 s doubling to
// one hour, or what the receiver asked for when that is longer.
func Backoff(attempts int, asked time.Duration) time.Duration {
	d := 30 * time.Second << uint(min(max(attempts-1, 0), 7))
	if d > time.Hour {
		d = time.Hour
	}
	if asked > d {
		d = min(asked, 6*time.Hour)
	}
	return d
}

// MaxAttempts is how often a message is tried before it is marked failed.
const MaxAttempts = 8
