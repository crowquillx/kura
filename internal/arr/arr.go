// Package arr reads a quality profile and the custom formats of a Sonarr
// instance and turns them into the "arr" section of a Kura quality profile
// (ADR 0024), and reads its series and tags for an import into Kura's
// monitors. It only reads: two GET requests per sync, one for a connection
// test, three for an import preview.
//
// Radarr is not supported: its qualities carry a modifier next to the
// source, and its custom formats have specification types of their own.
package arr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
	"github.com/crowquillx/kura/internal/quality"
)

// KindSonarr is the only kind of instance there is.
const KindSonarr = "sonarr"

// Config describes one instance.
type Config struct {
	Name    string
	Kind    string
	BaseURL string
	// APIKey is sent in the X-Api-Key header, never in a URL.
	APIKey  string
	Timeout time.Duration
}

// Validate checks a configuration before it is stored.
func (c Config) Validate() error {
	if c.Kind != KindSonarr {
		return errors.New("kind must be sonarr")
	}
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name is required")
	}
	if err := netguard.CheckURL(c.BaseURL); err != nil {
		return err
	}
	if c.APIKey == "" {
		return errors.New("api_key is required")
	}
	return nil
}

// Error is a failure reported by an instance, or on the way to it. It
// never contains the API key.
type Error struct {
	Instance string
	// Code is "auth", "unavailable", "bad_response", "blocked_address" or
	// "not_found".
	Code   string
	Detail string
}

func (e *Error) Error() string { return fmt.Sprintf("arr %s: %s: %s", e.Instance, e.Code, e.Detail) }

// Client talks to one instance.
type Client struct {
	cfg  Config
	http *netguard.Client
}

// New builds a client. allowPrivate is the network.allow_private setting.
func New(cfg Config, allowPrivate bool) *Client {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Client{cfg: cfg, http: &netguard.Client{HTTP: netguard.NewHTTPClient(allowPrivate, cfg.Timeout), UserAgent: "kura (anime library manager)",
		MaxBody: 32 << 20, Retries: 2}}
}

// HTTP exposes the polite client so that callers can count attempts and
// tests can replace its sleep.
func (c *Client) HTTP() *netguard.Client { return c.http }

func (c *Client) fail(code, format string, args ...any) *Error {
	return &Error{Instance: c.cfg.Name, Code: code, Detail: fmt.Sprintf(format, args...)}
}

func (c *Client) get(ctx context.Context, path string, dst any) error {
	target := netguard.JoinURL(c.cfg.BaseURL, path)
	res, err := c.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, errors.New("the instance URL is not valid")
		}
		req.Header.Set("X-Api-Key", c.cfg.APIKey)
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	var se *netguard.StatusError
	switch {
	case errors.Is(err, netguard.ErrBlockedAddress):
		return c.fail("blocked_address", "the address is refused by the outbound rule (network.allow_private)")
	case errors.As(err, &se):
		return c.fail("unavailable", "HTTP %d after %d attempts", se.Status, res.Attempts)
	case errors.Is(err, netguard.ErrBodyTooLarge):
		return c.fail("bad_response", "the response is larger than the limit")
	case err != nil:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.fail("unavailable", "%v", err)
	}
	switch {
	case res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden:
		return c.fail("auth", "HTTP %d: the API key was refused", res.Status)
	case res.Status != http.StatusOK:
		return c.fail("bad_response", "HTTP %d from %s", res.Status, path)
	}
	if err := json.Unmarshal(res.Body, dst); err != nil {
		return c.fail("bad_response", "%s did not return the expected JSON", path)
	}
	return nil
}

// --- Sonarr's API shapes (v3 API, Sonarr v4) ---

// QualityProfile is an item of GET /api/v3/qualityprofile.
type QualityProfile struct {
	ID                    int           `json:"id"`
	Name                  string        `json:"name"`
	UpgradeAllowed        bool          `json:"upgradeAllowed"`
	Cutoff                int           `json:"cutoff"`
	MinFormatScore        int           `json:"minFormatScore"`
	CutoffFormatScore     int           `json:"cutoffFormatScore"`
	MinUpgradeFormatScore int           `json:"minUpgradeFormatScore"`
	Items                 []ProfileItem `json:"items"`
	FormatItems           []FormatItem  `json:"formatItems"`
}

// ProfileItem is a quality or a group of qualities.
type ProfileItem struct {
	ID      int           `json:"id"`
	Name    string        `json:"name"`
	Quality *QualityDef   `json:"quality"`
	Items   []ProfileItem `json:"items"`
	Allowed bool          `json:"allowed"`
}

// QualityDef is one of Sonarr's qualities.
type QualityDef struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Resolution int    `json:"resolution"`
}

// FormatItem is the score a profile gives a custom format.
type FormatItem struct {
	Format int    `json:"format"`
	Name   string `json:"name"`
	Score  int    `json:"score"`
}

// CustomFormat is an item of GET /api/v3/customformat.
type CustomFormat struct {
	ID             int             `json:"id"`
	Name           string          `json:"name"`
	Specifications []Specification `json:"specifications"`
}

// Specification is one condition of a custom format.
type Specification struct {
	Name           string  `json:"name"`
	Implementation string  `json:"implementation"`
	Negate         bool    `json:"negate"`
	Required       bool    `json:"required"`
	Fields         []Field `json:"fields"`
}

// Field is a named value of a specification.
type Field struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
}

func (s Specification) field(name string) (json.RawMessage, bool) {
	for _, f := range s.Fields {
		if f.Name == name {
			return f.Value, true
		}
	}
	return nil, false
}

// Profiles lists the quality profiles of the instance.
func (c *Client) Profiles(ctx context.Context) ([]QualityProfile, error) {
	var out []QualityProfile
	return out, c.get(ctx, "/api/v3/qualityprofile", &out)
}

// CustomFormats lists the custom formats of the instance.
func (c *Client) CustomFormats(ctx context.Context) ([]CustomFormat, error) {
	var out []CustomFormat
	return out, c.get(ctx, "/api/v3/customformat", &out)
}

// Series is an item of GET /api/v3/series, reduced to what an import reads.
// The series' path on Sonarr's disk is not read.
type Series struct {
	ID               int            `json:"id"`
	Title            string         `json:"title"`
	TVDBID           int            `json:"tvdbId"`
	Year             int            `json:"year"`
	SeriesType       string         `json:"seriesType"`
	Monitored        bool           `json:"monitored"`
	QualityProfileID int            `json:"qualityProfileId"`
	Tags             []int          `json:"tags"`
	Seasons          []SeriesSeason `json:"seasons"`
}

// SeriesSeason is one season of a series and whether Sonarr monitors it.
type SeriesSeason struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
}

// Tag is an item of GET /api/v3/tag.
type Tag struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}

// AllSeries lists the series of the instance. Read-only, like every call
// of this package.
func (c *Client) AllSeries(ctx context.Context) ([]Series, error) {
	var out []Series
	return out, c.get(ctx, "/api/v3/series", &out)
}

// Tags lists the tags of the instance.
func (c *Client) Tags(ctx context.Context) ([]Tag, error) {
	var out []Tag
	return out, c.get(ctx, "/api/v3/tag", &out)
}

// Status is what a connection test returns.
type Status struct {
	AppName  string   `json:"app_name"`
	Version  string   `json:"version"`
	Profiles []string `json:"profiles"`
}

// Test asks the instance who it is and which quality profiles it has.
func (c *Client) Test(ctx context.Context) (Status, error) {
	var sys struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if err := c.get(ctx, "/api/v3/system/status", &sys); err != nil {
		return Status{}, err
	}
	out := Status{AppName: sys.AppName, Version: sys.Version, Profiles: []string{}}
	if !strings.EqualFold(sys.AppName, "Sonarr") {
		return out, c.fail("bad_response", "the instance says it is %q, not Sonarr", sys.AppName)
	}
	profiles, err := c.Profiles(ctx)
	if err != nil {
		return out, err
	}
	for _, p := range profiles {
		out.Profiles = append(out.Profiles, p.Name)
	}
	return out, nil
}

// Pick finds a profile by its name (case does not matter) or its ID. An
// empty reference picks the only profile there is.
func Pick(profiles []QualityProfile, ref string) (QualityProfile, error) {
	ref = strings.TrimSpace(ref)
	names := make([]string, 0, len(profiles))
	for _, p := range profiles {
		names = append(names, fmt.Sprintf("%q (id %d)", p.Name, p.ID))
	}
	have := "the instance has: " + strings.Join(names, ", ")
	if ref == "" {
		if len(profiles) == 1 {
			return profiles[0], nil
		}
		return QualityProfile{}, fmt.Errorf("name the quality profile to take; %s", have)
	}
	for _, p := range profiles {
		if strings.EqualFold(p.Name, ref) {
			return p, nil
		}
	}
	if id, err := strconv.Atoi(ref); err == nil {
		for _, p := range profiles {
			if p.ID == id {
				return p, nil
			}
		}
	}
	return QualityProfile{}, fmt.Errorf("no quality profile %q; %s", ref, have)
}

// Fetch reads the named profile and every custom format, and builds the
// section. old may be nil; its SeaDex mapping is kept.
func (c *Client) Fetch(ctx context.Context, profileRef string, old *quality.Arr, now time.Time) (quality.Arr, error) {
	profiles, err := c.Profiles(ctx)
	if err != nil {
		return quality.Arr{}, err
	}
	p, err := Pick(profiles, profileRef)
	if err != nil {
		return quality.Arr{}, c.fail("not_found", "%v", err)
	}
	formats, err := c.CustomFormats(ctx)
	if err != nil {
		return quality.Arr{}, err
	}
	origin := quality.ArrOrigin{Instance: c.cfg.Name, Kind: c.cfg.Kind, URL: c.cfg.BaseURL, SyncedAt: now.UTC().Format(time.RFC3339)}
	return Build(origin, p, formats, old), nil
}

func intField(raw json.RawMessage) (int, bool) {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return v, true
		}
	}
	return 0, false
}

func convertSpec(s Specification) (quality.ArrSpec, string) {
	out := quality.ArrSpec{Name: s.Name, Implementation: s.Implementation, Negate: s.Negate, Required: s.Required}
	if !quality.ArrSpecSupported(s.Implementation) {
		return out, fmt.Sprintf("specification %q is a %s, which Kura cannot evaluate", s.Name, s.Implementation)
	}
	raw, ok := s.field("value")
	if !ok {
		return out, fmt.Sprintf("specification %q has no value", s.Name)
	}
	switch s.Implementation {
	case quality.ArrSpecTitle, quality.ArrSpecGroup:
		if json.Unmarshal(raw, &out.Pattern) != nil {
			return out, fmt.Sprintf("specification %q: the pattern is not text", s.Name)
		}
	default:
		if out.Value, ok = intField(raw); !ok {
			return out, fmt.Sprintf("specification %q: the value is not a number", s.Name)
		}
		if s.Implementation == quality.ArrSpecLanguage {
			if ex, ok := s.field("exceptLanguage"); ok {
				_ = json.Unmarshal(ex, &out.ExceptLanguage)
			}
		}
	}
	if why := quality.CheckArrSpec(out); why != "" {
		return out, fmt.Sprintf("specification %q: %s", s.Name, why)
	}
	return out, ""
}

// Build converts a Sonarr profile and the instance's custom formats into
// the section. A format with a pattern that does not compile, or with a
// specification Kura cannot evaluate, is left out and listed in Skipped
// with the reason: it is never dropped silently. A format the profile
// scores 0 is left out without being listed, because it cannot change a
// score.
func Build(origin quality.ArrOrigin, p QualityProfile, formats []CustomFormat, old *quality.Arr) quality.Arr {
	origin.ProfileID, origin.ProfileName = p.ID, p.Name
	out := quality.Arr{Source: origin, UpgradeAllowed: p.UpgradeAllowed, MinFormatScore: p.MinFormatScore, CutoffFormatScore: p.CutoffFormatScore,
		MinUpgradeFormatScore: p.MinUpgradeFormatScore, Cutoff: p.Cutoff,
		Qualities: []quality.ArrQualityItem{}, Formats: []quality.ArrFormat{}, Skipped: []quality.ArrSkipped{}, SeaDex: quality.DefaultArrSeaDex()}
	if old != nil {
		out.SeaDex = old.SeaDex
	}
	def := func(q *QualityDef) quality.ArrQuality {
		return quality.ArrQuality{ID: q.ID, Name: q.Name, Source: q.Source, Resolution: q.Resolution}
	}
	for _, it := range p.Items {
		item := quality.ArrQualityItem{ID: it.ID, Name: it.Name, Allowed: it.Allowed, Qualities: []quality.ArrQuality{}}
		switch {
		case it.Quality != nil:
			item.ID, item.Name = it.Quality.ID, it.Quality.Name
			item.Qualities = append(item.Qualities, def(it.Quality))
		default:
			for _, sub := range it.Items {
				if sub.Quality != nil {
					item.Qualities = append(item.Qualities, def(sub.Quality))
				}
			}
		}
		if len(item.Qualities) > 0 {
			out.Qualities = append(out.Qualities, item)
		}
	}
	scores := map[int]int{}
	for _, fi := range p.FormatItems {
		scores[fi.Format] = fi.Score
	}
	sorted := append([]CustomFormat(nil), formats...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, f := range sorted {
		score := scores[f.ID]
		if score == 0 {
			continue
		}
		cf := quality.ArrFormat{ID: f.ID, Name: f.Name, Score: score, Specifications: []quality.ArrSpec{}}
		why := ""
		for _, s := range f.Specifications {
			spec, bad := convertSpec(s)
			if bad != "" {
				why = bad
				break
			}
			cf.Specifications = append(cf.Specifications, spec)
		}
		if why != "" {
			out.Skipped = append(out.Skipped, quality.ArrSkipped{Name: f.Name, Score: score, Reason: why})
			continue
		}
		out.Formats = append(out.Formats, cf)
	}
	out.Source.Hash = Hash(out)
	return out
}

// Hash is the SHA-256 of what a section imported: everything but where and
// when it came from, and but the SeaDex mapping, which is Kura's.
func Hash(a quality.Arr) string {
	a.Source, a.SeaDex = quality.ArrOrigin{}, quality.ArrSeaDex{}
	b, _ := json.Marshal(a)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ScoreChange is a format whose score changed.
type ScoreChange struct {
	Name string `json:"name"`
	From int    `json:"from"`
	To   int    `json:"to"`
}

// Diff is the summary of what a sync would change.
type Diff struct {
	Changed bool `json:"changed"`
	// First is true when the profile had no arr section before.
	First          bool          `json:"first"`
	FormatsAdded   []string      `json:"formats_added"`
	FormatsRemoved []string      `json:"formats_removed"`
	FormatsChanged []string      `json:"formats_changed"`
	ScoreChanges   []ScoreChange `json:"score_changes"`
	// Settings lists the changed profile settings as text: "min format
	// score 0 -> 100".
	Settings         []string             `json:"settings"`
	QualitiesChanged bool                 `json:"qualities_changed"`
	Skipped          []quality.ArrSkipped `json:"skipped"`
	Formats          int                  `json:"formats"`
	Specifications   int                  `json:"specifications"`
	AllowedQualities int                  `json:"allowed_qualities"`
}

// Compare summarises the difference between the stored section and a new
// one. old may be nil.
func Compare(old *quality.Arr, cur quality.Arr) Diff {
	d := Diff{FormatsAdded: []string{}, FormatsRemoved: []string{}, FormatsChanged: []string{}, ScoreChanges: []ScoreChange{}, Settings: []string{},
		Skipped: cur.Skipped}
	if d.Skipped == nil {
		d.Skipped = []quality.ArrSkipped{}
	}
	d.Formats, d.Specifications, _, d.AllowedQualities = cur.Counts()
	if old == nil {
		d.Changed, d.First = true, true
		for _, f := range cur.Formats {
			d.FormatsAdded = append(d.FormatsAdded, f.Name)
		}
		return d
	}
	before := map[string]quality.ArrFormat{}
	for _, f := range old.Formats {
		before[f.Name] = f
	}
	after := map[string]bool{}
	for _, f := range cur.Formats {
		after[f.Name] = true
		o, had := before[f.Name]
		if !had {
			d.FormatsAdded = append(d.FormatsAdded, f.Name)
			continue
		}
		if o.Score != f.Score {
			d.ScoreChanges = append(d.ScoreChanges, ScoreChange{Name: f.Name, From: o.Score, To: f.Score})
		}
		x, _ := json.Marshal(o.Specifications)
		y, _ := json.Marshal(f.Specifications)
		if string(x) != string(y) {
			d.FormatsChanged = append(d.FormatsChanged, f.Name)
		}
	}
	for _, f := range old.Formats {
		if !after[f.Name] {
			d.FormatsRemoved = append(d.FormatsRemoved, f.Name)
		}
	}
	num := func(what string, a, b int) {
		if a != b {
			d.Settings = append(d.Settings, fmt.Sprintf("%s %d -> %d", what, a, b))
		}
	}
	num("min format score", old.MinFormatScore, cur.MinFormatScore)
	num("cutoff format score", old.CutoffFormatScore, cur.CutoffFormatScore)
	num("min upgrade format score", old.MinUpgradeFormatScore, cur.MinUpgradeFormatScore)
	num("cutoff quality id", old.Cutoff, cur.Cutoff)
	if old.UpgradeAllowed != cur.UpgradeAllowed {
		d.Settings = append(d.Settings, fmt.Sprintf("upgrades allowed %v -> %v", old.UpgradeAllowed, cur.UpgradeAllowed))
	}
	if old.Source.ProfileID != cur.Source.ProfileID || old.Source.ProfileName != cur.Source.ProfileName {
		d.Settings = append(d.Settings, fmt.Sprintf("profile %q (id %d) -> %q (id %d)", old.Source.ProfileName, old.Source.ProfileID, cur.Source.ProfileName, cur.Source.ProfileID))
	}
	x, _ := json.Marshal(old.Qualities)
	y, _ := json.Marshal(cur.Qualities)
	d.QualitiesChanged = string(x) != string(y)
	d.Changed = Hash(*old) != Hash(cur) || len(d.Settings) > 0
	return d
}

// Lines renders a diff for a person.
func (d Diff) Lines() []string {
	out := []string{fmt.Sprintf("%d formats (%d specifications), %d allowed qualities, %d skipped", d.Formats, d.Specifications, d.AllowedQualities, len(d.Skipped))}
	switch {
	case d.First:
		out = append(out, "first sync: every format is new")
	case !d.Changed:
		out = append(out, "nothing changed")
	}
	list := func(what string, names []string) {
		if len(names) > 0 && !d.First {
			out = append(out, fmt.Sprintf("%s (%d): %s", what, len(names), strings.Join(names, ", ")))
		}
	}
	list("formats added", d.FormatsAdded)
	list("formats removed", d.FormatsRemoved)
	list("formats changed", d.FormatsChanged)
	for _, c := range d.ScoreChanges {
		out = append(out, fmt.Sprintf("score of %s: %d -> %d", c.Name, c.From, c.To))
	}
	out = append(out, d.Settings...)
	if d.QualitiesChanged {
		out = append(out, "the allowed qualities or their order changed")
	}
	for _, s := range d.Skipped {
		out = append(out, fmt.Sprintf("skipped %s (score %d): %s", s.Name, s.Score, s.Reason))
	}
	return out
}
