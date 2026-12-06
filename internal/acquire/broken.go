package acquire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
)

// CauseBackendBroken is the cause of the transition to
// temporarily_unavailable when a backend's own health report says an entry
// is broken, before any file was seen missing.
const CauseBackendBroken = "backend_reports_broken"

// CauseBackendCleared is the cause of the way back: the backend no longer
// lists the entry as broken, and its files are on the mount.
const CauseBackendCleared = "backend_cleared_and_targets_present"

// BrokenEntry is one entry a backend reports as broken.
type BrokenEntry struct {
	Name string `json:"entry_name"`
	// InfoHashes are the lower-case info hashes the report names for the
	// entry: of the entry itself, or of its broken files.
	InfoHashes []string     `json:"info_hashes"`
	Files      []BrokenFile `json:"broken_files"`
	CheckedAt  string       `json:"last_checked_at,omitempty"`
}

// BrokenFile is one broken file of an entry.
type BrokenFile struct {
	Name     string `json:"file_name"`
	InfoHash string `json:"info_hash"`
	Reason   string `json:"reason"`
	Size     int64  `json:"size"`
}

// BrokenReporter is implemented by a backend that publishes the health of
// its entries. It is read-only: one GET, and nothing is asked to be checked
// or repaired.
type BrokenReporter interface {
	// Broken lists the entries the backend currently reports as broken.
	Broken(ctx context.Context) ([]BrokenEntry, error)
}

// Entry health states, as Decypharr's repair API names them. Only
// HealthBroken ever leads Kura to act; unknown, stale, unsupported and
// repairing say nothing about the files.
const (
	HealthHealthy     = "healthy"
	HealthBroken      = "broken"
	HealthRepairing   = "repairing"
	HealthUnknown     = "unknown"
	HealthStale       = "stale"
	HealthUnsupported = "unsupported"
)

// HealthChecker is implemented by a backend that answers for one entry and
// can be asked to check one again. CheckEntry is the only write Kura sends
// to a repair API: it asks for a check, never a repair, a fix or a clear.
type HealthChecker interface {
	// EntryHealth returns the entry's current state; a state Kura does not
	// know is returned as HealthUnknown.
	EntryHealth(ctx context.Context, name string) (string, error)
	// CheckEntry asks the backend to check the entry again now.
	CheckEntry(ctx context.Context, name string) error
}

// decypharrHealth is one EntryHealth of Decypharr's repair API
// (docs/research/acquisition-and-storage.md, "Repair"). InfoHash on the
// entry itself is not in the research text; it is read when present.
type decypharrHealth struct {
	EntryName   string `json:"entry_name"`
	Status      string `json:"status"`
	InfoHash    string `json:"info_hash"`
	BrokenFiles []struct {
		FileName string `json:"file_name"`
		InfoHash string `json:"info_hash"`
		Reason   string `json:"reason"`
		Size     int64  `json:"size"`
	} `json:"broken_files"`
	LastCheckedAt string `json:"last_checked_at"`
}

// decodeDecypharrHealth reads the reply of GET /api/repair/health. The
// research states the fields of an entry and not the envelope, so both a
// bare list and an object that wraps one are accepted.
func decodeDecypharrHealth(body []byte) ([]decypharrHealth, error) {
	var list []decypharrHealth
	if err := json.Unmarshal(body, &list); err == nil {
		return list, nil
	}
	var wrapped map[string]json.RawMessage
	if err := json.Unmarshal(body, &wrapped); err != nil {
		return nil, errors.New("the backend's health report is not JSON")
	}
	for _, key := range []string{"entries", "items", "data", "health", "results"} {
		if raw, ok := wrapped[key]; ok {
			if err := json.Unmarshal(raw, &list); err == nil {
				return list, nil
			}
		}
	}
	return nil, errors.New("the backend's health report has a shape this version does not read")
}

// Broken asks Decypharr for the entries its repair worker found broken.
// Only Decypharr has the route; a plain qBittorrent answers nothing here.
func (b *qbit) Broken(ctx context.Context) ([]BrokenEntry, error) {
	if !b.decypharr {
		return nil, ErrUnsupported
	}
	res, err := b.call(ctx, b.http, http.MethodGet, "/api/repair/health?status=broken", nil)
	if err != nil {
		return nil, err
	}
	switch {
	case res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden:
		return nil, ErrAuth
	case res.Status == http.StatusNotFound:
		return nil, ErrUnsupported // a version without the repair API
	case res.Status != http.StatusOK:
		return nil, fmt.Errorf("the backend's health report answered status %d", res.Status)
	}
	list, err := decodeDecypharrHealth(res.Body)
	if err != nil {
		return nil, err
	}
	var out []BrokenEntry
	for _, h := range list {
		// The filter is asked for in the query; an entry with another
		// status is ignored whatever the server sent.
		if h.Status != "" && h.Status != "broken" {
			continue
		}
		e := BrokenEntry{Name: h.EntryName, CheckedAt: h.LastCheckedAt}
		seen := map[string]bool{}
		add := func(hash string) {
			hash = strings.ToLower(strings.TrimSpace(hash))
			if hash != "" && !seen[hash] {
				seen[hash] = true
				e.InfoHashes = append(e.InfoHashes, hash)
			}
		}
		add(h.InfoHash)
		for _, f := range h.BrokenFiles {
			add(f.InfoHash)
			e.Files = append(e.Files, BrokenFile{Name: f.FileName, InfoHash: strings.ToLower(f.InfoHash), Reason: f.Reason, Size: f.Size})
		}
		sort.Strings(e.InfoHashes)
		if len(e.InfoHashes) > 0 {
			out = append(out, e)
		}
	}
	return out, nil
}

// EntryHealth calls GET /api/repair/health/{name}. The reply is read as one
// EntryHealth, bare or wrapped in an object, or as a list holding it.
func (b *qbit) EntryHealth(ctx context.Context, name string) (string, error) {
	if !b.decypharr {
		return "", ErrUnsupported
	}
	res, err := b.call(ctx, b.http, http.MethodGet, "/api/repair/health/"+url.PathEscape(name), nil)
	if err != nil {
		return "", err
	}
	if err := healthStatus(res.Status); err != nil {
		return "", err
	}
	var one decypharrHealth
	if err := json.Unmarshal(res.Body, &one); err != nil || one.Status == "" {
		list, lerr := decodeDecypharrHealth(res.Body)
		if lerr != nil {
			var wrapped map[string]decypharrHealth
			if json.Unmarshal(res.Body, &wrapped) != nil {
				return "", lerr
			}
			for _, v := range wrapped {
				if v.Status != "" {
					one = v
				}
			}
		}
		for _, h := range list {
			if h.EntryName == name || len(list) == 1 {
				one = h
			}
		}
	}
	switch one.Status {
	case HealthHealthy, HealthBroken, HealthRepairing, HealthStale, HealthUnsupported:
		return one.Status, nil
	}
	return HealthUnknown, nil
}

// CheckEntry calls POST /api/repair/health/{name}/check.
func (b *qbit) CheckEntry(ctx context.Context, name string) error {
	if !b.decypharr {
		return ErrUnsupported
	}
	res, err := b.call(ctx, b.http, http.MethodPost, "/api/repair/health/"+url.PathEscape(name)+"/check", nil)
	if err != nil {
		return err
	}
	if res.Status == http.StatusAccepted || res.Status == http.StatusNoContent {
		return nil
	}
	return healthStatus(res.Status)
}

func healthStatus(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrAuth
	case status == http.StatusNotFound:
		return ErrUnsupported // a version without the route, or an entry it does not know
	case status != http.StatusOK:
		return fmt.Errorf("the backend's repair API answered status %d", status)
	}
	return nil
}

// brokenIndex is what one reconciliation pass learned from the backends'
// health reports.
type brokenIndex struct {
	// byHash maps an info hash to the entries that name it, per backend.
	byHash map[int64]map[string][]BrokenEntry
	// unknown lists the backends whose report could not be read in this
	// pass: nothing is concluded about their entries, in either direction.
	unknown map[int64]bool
	// reports is how many backends answered.
	reports int
}

// brokenFor returns the broken files the report names for an acquisition's
// info hash that are among the given file names, and whether the entry is
// broken at all. A report that names files marks only those files; a report
// that names none marks the whole entry.
func (ix *brokenIndex) brokenFor(backendID int64, infoHash string, names []string) (files []BrokenFile, broken bool) {
	if ix == nil || infoHash == "" {
		return nil, false
	}
	entries, ids := ix.entriesOf(backendID, infoHash)
	if len(entries) == 0 {
		return nil, false
	}
	have := map[string]bool{}
	for _, n := range names {
		have[path.Base(n)] = true
	}
	named := false
	for _, e := range entries {
		for _, f := range e.Files {
			if f.InfoHash != "" && !ids[f.InfoHash] {
				continue
			}
			named = true
			if have[path.Base(f.Name)] {
				files = append(files, f)
			}
		}
	}
	if !named {
		return nil, true // the entry is broken, no file is singled out
	}
	return files, len(files) > 0
}

// entriesOf returns the report's entries for an acquisition's info hash:
// the entry of the torrent itself, and those of the season parts Decypharr
// may have split it into, which carry their own IDs (seasonPartID). ids
// holds every ID that belongs to the acquisition. A part ID is an MD5 and
// never equals a 40-character info hash, so the parts of one torrent are
// never taken for another's.
func (ix *brokenIndex) entriesOf(backendID int64, infoHash string) (entries []BrokenEntry, ids map[string]bool) {
	m := ix.byHash[backendID]
	if len(m) == 0 {
		return nil, nil
	}
	hash := strings.ToLower(infoHash)
	ids = map[string]bool{hash: true}
	for _, id := range seasonPartIDs(JobID(hash)) {
		ids[id] = true
	}
	seen := map[string]bool{}
	add := func(id string) {
		for _, e := range m[id] {
			// An entry is listed under every hash it names; take it once.
			key := e.Name + "\x00" + strings.Join(e.InfoHashes, ",")
			if !seen[key] {
				seen[key] = true
				entries = append(entries, e)
			}
		}
	}
	add(hash)
	for _, id := range seasonPartIDs(JobID(hash)) {
		add(id)
	}
	return entries, ids
}

// pollBroken asks every given backend that reports health, once.
func (e *Engine) pollBroken(ctx context.Context, backendIDs []int64) *brokenIndex {
	ix := &brokenIndex{byHash: map[int64]map[string][]BrokenEntry{}, unknown: map[int64]bool{}}
	for _, id := range backendIDs {
		b, _, err := e.Backend(ctx, id)
		if err != nil {
			ix.unknown[id] = true
			continue
		}
		rep, ok := b.(BrokenReporter)
		if !ok || !b.Capabilities().RepairHealth {
			continue
		}
		entries, err := rep.Broken(ctx)
		switch {
		case errors.Is(err, ErrUnsupported):
			continue // this instance has no health report: nothing is known, nothing is held back
		case err != nil:
			ix.unknown[id] = true
			e.log().Warn("the backend's health report could not be read; nothing is concluded from it in this pass", "backend_id", id, "error", err)
			continue
		}
		ix.reports++
		m := map[string][]BrokenEntry{}
		for _, be := range entries {
			for _, h := range be.InfoHashes {
				m[h] = append(m[h], be)
			}
		}
		ix.byHash[id] = m
	}
	return ix
}
