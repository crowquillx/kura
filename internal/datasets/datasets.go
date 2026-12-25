// Package datasets fetches, validates, activates and loads the community
// mapping datasets. The raw files live on disk under
// <data dir>/datasets/<source>/<sha256>; SQL records only which file is
// active. Mapping rows are parsed into memory at start-up and never stored.
package datasets

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

const (
	// MaxSize caps a dataset download or file.
	MaxSize = 200 << 20
	// FetchTimeout bounds one download.
	FetchTimeout = 60 * time.Second
	// MinRowShare is the share of the active import's row count a new file
	// must reach, per counted row kind, to be accepted.
	MinRowShare = 0.9
)

// Source describes one dataset.
type Source struct {
	Name  string
	URL   string
	Parse func(io.Reader) (*mapping.Dataset, error)
	// SHA256Sidecar says the file is published with "<URL>.sha256", a
	// sha256sum line, beside it. A download that does not match it is
	// rejected.
	SHA256Sidecar bool
}

// Sources lists the datasets Kura knows, in merge order: Animap, the
// primary source (ADR 0033), first.
var Sources = []Source{
	{Name: "animap", URL: "https://github.com/cplieger/animap/releases/latest/download/animap.json", Parse: mapping.ParseAnimap, SHA256Sidecar: true},
	{Name: "anime-lists", URL: "https://raw.githubusercontent.com/Anime-Lists/anime-lists/master/anime-list-master.xml", Parse: mapping.ParseAnimeLists},
}

// MaxSidecarSize caps a checksum sidecar download.
const MaxSidecarSize = 4 << 10

// countedRows are the Dataset.Stats keys the 90% rule compares.
var countedRows = []string{"anime", "episodes", "links", "segments"}

var (
	ErrUnknownSource = errors.New("datasets: unknown source")
	ErrNotHTTPS      = errors.New("datasets: only https URLs are fetched")
	ErrTooLarge      = fmt.Errorf("datasets: file is larger than %d bytes", MaxSize)
	ErrNoActive      = errors.New("datasets: no active import; run `kura datasets update` or `kura datasets import-file`")
	// ErrSidecar is a checksum sidecar that could not be fetched or read.
	// Nothing is imported, and the active import stays.
	ErrSidecar = errors.New("datasets: checksum sidecar unusable")
)

// Outcome values of a Result.
const (
	OutcomeActivated   = "activated"
	OutcomeRejected    = "rejected"
	OutcomeUnchanged   = "unchanged"    // same bytes as the active import
	OutcomeNotModified = "not_modified" // the server answered 304
)

// Result reports one import attempt.
type Result struct {
	Source   string         `json:"source"`
	Outcome  string         `json:"outcome"`
	ImportID int64          `json:"import_id,omitempty"`
	SHA256   string         `json:"sha256,omitempty"`
	Size     int64          `json:"size,omitempty"`
	Counts   map[string]int `json:"row_counts,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	Warnings int            `json:"warnings,omitempty"`
}

// Manager owns the dataset files and their records.
type Manager struct {
	Store *store.Store
	// Dir is <data dir>/datasets.
	Dir string
	// Client performs downloads. Nil means a client with FetchTimeout.
	Client *http.Client
	// URLs overrides Source.URL per source name (tests, mirrors).
	URLs map[string]string
}

func findSource(name string) (Source, error) {
	for _, s := range Sources {
		if s.Name == name {
			return s, nil
		}
	}
	return Source{}, fmt.Errorf("%w: %q", ErrUnknownSource, name)
}

func (m *Manager) filePath(source, sum string) string { return filepath.Join(m.Dir, source, sum) }

// Update downloads a source and imports it. It sends If-None-Match with the
// active import's ETag.
func (m *Manager) Update(ctx context.Context, source string) (Result, error) {
	src, err := findSource(source)
	if err != nil {
		return Result{}, err
	}
	raw := src.URL
	if u, ok := m.URLs[source]; ok {
		raw = u
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Result{}, err
	}
	if u.Scheme != "https" {
		return Result{}, fmt.Errorf("%w: %s", ErrNotHTTPS, raw)
	}
	ctx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", "kura")
	active, err := m.Store.Q().GetActiveDatasetImport(ctx, source)
	hasActive := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Result{}, err
	}
	if hasActive && active.Etag != "" {
		req.Header.Set("If-None-Match", active.Etag)
	}
	client := m.Client
	if client == nil {
		client = &http.Client{Timeout: FetchTimeout}
	}
	// A redirect must not downgrade to plain http.
	c := *client
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" {
			return fmt.Errorf("%w: redirect to %s", ErrNotHTTPS, r.URL)
		}
		if len(via) >= 10 {
			return errors.New("datasets: too many redirects")
		}
		return nil
	}
	resp, err := c.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("datasets: fetch %s: %w", source, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && hasActive {
		if err := m.Store.Q().TouchDatasetImport(ctx, db.TouchDatasetImportParams{Etag: active.Etag, FetchedAt: m.Store.Now(), ID: active.ID}); err != nil {
			return Result{}, err
		}
		return Result{Source: source, Outcome: OutcomeNotModified, ImportID: active.ID, SHA256: active.Sha256, Size: active.Size}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("datasets: fetch %s: HTTP %s", source, resp.Status)
	}
	if resp.ContentLength > MaxSize {
		return Result{}, ErrTooLarge
	}
	want := ""
	if src.SHA256Sidecar {
		if want, err = fetchSidecar(ctx, &c, raw+".sha256"); err != nil {
			return Result{}, fmt.Errorf("datasets: fetch %s checksum: %w", source, err)
		}
	}
	return m.ingest(ctx, src, raw, resp.Header.Get("ETag"), want, resp.Body)
}

// fetchSidecar reads the SHA-256 a "<file>.sha256" sidecar states: the
// first field of a sha256sum line, 64 hexadecimal digits.
func fetchSidecar(ctx context.Context, c *http.Client, raw string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "kura")
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: HTTP %s", ErrSidecar, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxSidecarSize+1)) //kura:allow-content-io reads the checksum sidecar of a dataset download, not media
	if err != nil {
		return "", err
	}
	if len(b) > MaxSidecarSize {
		return "", fmt.Errorf("%w: larger than %d bytes", ErrSidecar, MaxSidecarSize)
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 || len(fields[0]) != sha256.Size*2 {
		return "", fmt.Errorf("%w: no SHA-256 in it", ErrSidecar)
	}
	sum := strings.ToLower(fields[0])
	if _, err := hex.DecodeString(sum); err != nil {
		return "", fmt.Errorf("%w: no SHA-256 in it", ErrSidecar)
	}
	return sum, nil
}

// ImportFile imports a dataset from a local file, for offline use.
func (m *Manager) ImportFile(ctx context.Context, source, path string) (Result, error) {
	src, err := findSource(source)
	if err != nil {
		return Result{}, err
	}
	f, err := os.Open(path) //kura:allow-content-io reads a mapping dataset file the operator named, not media
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return m.ingest(ctx, src, "file://"+abs, "", "", f)
}

// ingest stores the bytes under their checksum, validates them and activates
// or rejects the import. A non-empty want is the SHA-256 the publisher
// states for the file; bytes with another checksum are rejected and not kept.
func (m *Manager) ingest(ctx context.Context, src Source, ref, etag, want string, r io.Reader) (Result, error) {
	res := Result{Source: src.Name}
	dir := filepath.Join(m.Dir, src.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, err
	}
	tmp, err := os.CreateTemp(dir, ".incoming-*") //kura:allow-content-io writes Kura's own copy of a dataset download
	if err != nil {
		return res, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, MaxSize+1))
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return res, fmt.Errorf("datasets: store %s: %w", src.Name, err)
	}
	if n > MaxSize {
		return res, ErrTooLarge
	}
	res.SHA256, res.Size = hex.EncodeToString(h.Sum(nil)), n

	q := m.Store.Q()
	active, err := q.GetActiveDatasetImport(ctx, src.Name)
	hasActive := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}
	if want != "" && want != res.SHA256 {
		// A changed or truncated download: record the refusal, keep the
		// active import, and do not store the bytes.
		err := m.record(ctx, src, ref, etag, &res, "checksum "+res.SHA256+" does not match the published "+want)
		return res, err
	}
	if hasActive && active.Sha256 == res.SHA256 {
		if etag == "" {
			etag = active.Etag
		}
		if err := q.TouchDatasetImport(ctx, db.TouchDatasetImportParams{Etag: etag, FetchedAt: m.Store.Now(), ID: active.ID}); err != nil {
			return res, err
		}
		res.Outcome, res.ImportID = OutcomeUnchanged, active.ID
		return res, nil
	}
	final := m.filePath(src.Name, res.SHA256)
	if err := os.Rename(tmpName, final); err != nil {
		return res, err
	}

	// Validate: the file must parse, and must not have shrunk.
	ds, perr := m.parseFile(src, res.SHA256)
	reason := ""
	if perr != nil {
		reason = "does not parse: " + perr.Error()
	} else {
		res.Counts = map[string]int{}
		for _, k := range countedRows {
			res.Counts[k] = ds.Stats[k]
		}
		res.Warnings = len(ds.Warnings)
		if hasActive {
			var prev map[string]int
			_ = json.Unmarshal([]byte(active.RowCounts), &prev)
			var short []string
			for _, k := range countedRows {
				if float64(res.Counts[k]) < MinRowShare*float64(prev[k]) {
					short = append(short, fmt.Sprintf("%s %d < 90%% of %d", k, res.Counts[k], prev[k]))
				}
			}
			if len(short) > 0 {
				reason = "row counts fell: " + strings.Join(short, "; ")
			}
		}
	}
	err = m.record(ctx, src, ref, etag, &res, reason)
	return res, err
}

// record inserts the import row and activates it, or rejects it with the
// reason, in one transaction, and emits the matching event.
func (m *Manager) record(ctx context.Context, src Source, ref, etag string, res *Result, reason string) error {
	counts, _ := json.Marshal(res.Counts)
	if res.Counts == nil {
		counts = []byte("{}")
	}
	return m.Store.Tx(ctx, func(q *db.Queries) error {
		now := m.Store.Now()
		id, err := q.InsertDatasetImport(ctx, db.InsertDatasetImportParams{
			Source: src.Name, UpstreamRef: ref, Etag: etag, Sha256: res.SHA256, Size: res.Size,
			FetchedAt: now, RowCounts: string(counts), Status: "staged",
		})
		if err != nil {
			return err
		}
		res.ImportID = id
		if reason != "" {
			res.Outcome, res.Reason = OutcomeRejected, reason
			if err := q.RejectDatasetImport(ctx, db.RejectDatasetImportParams{RejectReason: reason, RowCounts: string(counts), ID: id}); err != nil {
				return err
			}
			return m.Store.Emit(ctx, q, "dataset.rejected", res)
		}
		res.Outcome = OutcomeActivated
		if err := q.SupersedeActiveDatasetImport(ctx, src.Name); err != nil {
			return err
		}
		if err := q.ActivateDatasetImport(ctx, db.ActivateDatasetImportParams{ActivatedAt: store.NullString(now), RowCounts: string(counts), ID: id}); err != nil {
			return err
		}
		return m.Store.Emit(ctx, q, "dataset.activated", res)
	})
}

// parseFile parses a stored dataset file and checks its checksum on the way.
func (m *Manager) parseFile(src Source, sum string) (*mapping.Dataset, error) {
	f, err := os.Open(m.filePath(src.Name, sum)) //kura:allow-content-io reads Kura's own stored dataset file
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	ds, err := src.Parse(io.TeeReader(f, h))
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(h, f); err != nil { // whatever the parser left unread
		return nil, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return nil, fmt.Errorf("datasets: %s file is corrupt: checksum %s, recorded %s", src.Name, got, sum)
	}
	return ds, nil
}

// Status lists every import, oldest first per source.
func (m *Manager) Status(ctx context.Context) ([]db.DatasetImport, error) {
	return m.Store.Q().ListDatasetImports(ctx)
}

// Loaded is the in-memory mapping data built from the active imports.
type Loaded struct {
	Index *mapping.Index
	// Effective has no Episodes: EIDs holds what they say in less memory.
	Effective *mapping.Effective
	// Version identifies the inputs: the active checksums and the overrides.
	Version string
	// Sources names the datasets that were loaded.
	Sources []string
	// EIDs maps an episode to its AniDB episode ID, where a dataset has it.
	EIDs EIDIndex
	// files names the parsed files: a line with source and checksum for each.
	files string
}

// Load parses the active files, applies mapping_overrides and builds the
// index. It fails with ErrNoActive when no source has an active import.
func (m *Manager) Load(ctx context.Context) (*Loaded, error) { return m.LoadFrom(ctx, nil) }

// LoadFrom gives the result of Load. When prev was built from the files that
// are active now, it applies the current overrides to prev's data instead of
// parsing and merging the files again. prev does not change and stays usable.
func (m *Manager) LoadFrom(ctx context.Context, prev *Loaded) (*Loaded, error) {
	active, err := m.Store.Q().ListActiveDatasetImports(ctx)
	if err != nil {
		return nil, err
	}
	bySource := map[string]db.DatasetImport{}
	for _, a := range active {
		bySource[a.Source] = a
	}
	l := &Loaded{}
	for _, src := range Sources {
		if a, ok := bySource[src.Name]; ok {
			l.Sources = append(l.Sources, src.Name)
			l.files += src.Name + "=" + a.Sha256 + "\n"
		}
	}
	if len(l.Sources) == 0 {
		return nil, ErrNoActive
	}
	reuse := prev != nil && prev.files == l.files
	// The files are parsed side by side, each result in its source's place.
	sets, errs := make([]*mapping.Dataset, len(Sources)), make([]error, len(Sources))
	if !reuse {
		var parsing sync.WaitGroup
		for i, src := range Sources {
			if a, ok := bySource[src.Name]; ok {
				parsing.Go(func() { sets[i], errs[i] = m.parseFile(src, a.Sha256) })
			}
		}
		parsing.Wait()
	}
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("datasets: load %s: %w", Sources[i].Name, err)
		}
	}
	ver := sha256.New()
	_, _ = io.WriteString(ver, l.files)
	rows, err := m.Store.Q().ListMappingOverrides(ctx)
	if err != nil {
		return nil, err
	}
	var overrides []mapping.Override
	for _, r := range rows {
		o := mapping.Override{Action: r.Action, AID: int(r.AnidbAid), Kind: domain.EpKind(r.Kind), SrcStart: int(r.SrcStart), SrcEnd: int(r.SrcEnd), Provider: r.Provider, Reason: r.Reason}
		if err := json.Unmarshal([]byte(r.Segments), &o.Segments); err != nil {
			return nil, fmt.Errorf("datasets: mapping override %d: %w", r.ID, err)
		}
		overrides = append(overrides, o)
		fmt.Fprintf(ver, "override %d %s %d %s %d %d %s %s\n", r.ID, r.Action, r.AnidbAid, r.Kind, r.SrcStart, r.SrcEnd, r.Provider, r.Segments)
	}
	sort.Strings(l.Sources)
	l.Version = hex.EncodeToString(ver.Sum(nil))[:16]
	if reuse {
		l.Effective = prev.Effective.WithOverrides(overrides)
		l.Index = mapping.NewIndex(l.Effective)
		l.EIDs = prev.EIDs // overrides carry no episode IDs
		return l, nil
	}
	l.Effective = mapping.MergeWith(mapping.Options{Overrides: overrides}, sets...)
	l.Index = mapping.NewIndex(l.Effective)
	l.EIDs = NewEIDIndex(l.Effective.Episodes)
	l.Effective.Episodes = nil
	return l, nil
}
