package acquire

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/extindex"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Lifecycle states of an acquisition, as stored in acquisitions.state.
const (
	StPending            = "pending"                 // recorded; nothing sent
	StSearching          = "searching"               // choosing the next candidate and a backend
	StSubmitted          = "submitted"               // a backend accepted it
	StProcessing         = "processing"              // the backend is working on it
	StAvailable          = "available"               // complete and readable; then imported
	StNotCached          = "not_cached"              // the debrid cache does not hold the candidate
	StFailed             = "failed"                  // gave up; a person can retry
	StTempUnavailable    = "temporarily_unavailable" // a file was missing once on a healthy mount
	StMountUnavailable   = "mount_unavailable"       // the mount is not healthy; says nothing about the files
	StAuthFailure        = "auth_failure"            // the backend refused the credential
	StPermanentlyRemoved = "permanently_removed"     // missing twice in a row on a healthy mount; rechecked, and back when the files are
	StReplacementPending = "replacement_pending"     // a better release is on its way
	StRetired            = "retired"                 // replaced and unreferenced, or removed by a person
)

// States lists every state in lifecycle order.
var States = []string{StPending, StSearching, StSubmitted, StProcessing, StAvailable, StNotCached, StFailed,
	StTempUnavailable, StMountUnavailable, StAuthFailure, StPermanentlyRemoved, StReplacementPending, StRetired}

// transitions is the whole state machine. auth_failure returns to the state
// it interrupted (resume_state), which is checked separately.
var transitions = map[string][]string{
	StPending:            {StSearching, StFailed},
	StSearching:          {StSubmitted, StNotCached, StFailed, StAuthFailure},
	StNotCached:          {StSearching, StSubmitted, StFailed, StAuthFailure},
	StSubmitted:          {StProcessing, StAvailable, StSearching, StFailed, StAuthFailure},
	StProcessing:         {StAvailable, StSearching, StFailed, StAuthFailure},
	StAvailable:          {StTempUnavailable, StMountUnavailable, StAuthFailure, StPermanentlyRemoved, StReplacementPending, StRetired, StFailed},
	StTempUnavailable:    {StAvailable, StMountUnavailable, StPermanentlyRemoved, StReplacementPending, StRetired},
	StMountUnavailable:   {StAvailable, StTempUnavailable, StRetired},
	StReplacementPending: {StAvailable, StRetired},
	StAuthFailure:        {StFailed},
	StFailed:             {StPending},
	StPermanentlyRemoved: {StAvailable, StRetired},
	StRetired:            {},
}

// CanTransition reports whether the state machine has the edge.
func CanTransition(from, to string) bool {
	return slices.Contains(transitions[from], to)
}

// InFlight reports whether an acquisition in the state is on its way and
// therefore holds its episodes against a second grab.
func InFlight(state string) bool {
	switch state {
	case StPending, StSearching, StSubmitted, StProcessing, StNotCached:
		return true
	}
	return false
}

// Ownership of an acquisition.
const (
	Managed  = "managed"  // Kura submitted it and may ask the backend to remove it
	External = "external" // Kura only reads it
)

// ErrStale reports that an acquisition was moved by someone else between a
// read and a write. The step is simply run again from the new state.
var ErrStale = errors.New("acquire: the acquisition changed state concurrently")

// ErrDuplicate reports that an episode already has an acquisition under way.
var ErrDuplicate = errors.New("acquire: an acquisition for the same episode is already under way")

// ErrNotAllowed reports an action the acquisition's state does not allow.
var ErrNotAllowed = errors.New("acquire: the acquisition's state does not allow this")

// ErrOwnedElsewhere reports a grab of an anime that a reference library
// already holds, itself or through its franchise, while the policy is
// "refuse" and no person overrode it.
var ErrOwnedElsewhere = errors.New("acquire: the anime is owned by a reference library")

// Policies for an anime that is owned elsewhere (acquire.owned_elsewhere).
const (
	OwnedAllow  = "allow"
	OwnedWarn   = "warn"
	OwnedRefuse = "refuse"
)

// Settings are the acquisition settings the engine reads.
type Settings struct {
	// RemoveReplaced lets Kura ask a backend to delete the content of a
	// retired, managed acquisition. Off by default.
	RemoveReplaced bool
	// NotCachedBlock and FailedBlock are how long a release stays on the
	// blocklist after a cache miss and after a backend failure.
	NotCachedBlock time.Duration
	FailedBlock    time.Duration
	// MinConfidence is the lowest coverage confidence grabbed without a
	// person.
	MinConfidence float64
	// SearchFloor is the least time between two searches of one monitor.
	SearchFloor time.Duration
	MaxQueries  int
	// PollInterval and Polls bound the waiting inside one Advance call.
	PollInterval time.Duration
	Polls        int
	// MaxErrors is how many Advance runs of one acquisition may end in an
	// error since its last transition before it fails for good (default
	// 30). A backend that cannot be reached, or answers that it is busy,
	// while it holds the job is not counted: the job waits for it.
	MaxErrors int
	// RefusedAttempts is how many times a provider may refuse one
	// candidate (ErrRefused) before the next candidate is tried (default 3).
	RefusedAttempts int
	// GoneGrace is how long a backend must keep answering that it does not
	// know a job before the job is given up (default 10 min).
	GoneGrace time.Duration
	// OwnedElsewhere is the policy for an anime a reference library holds:
	// allow, warn or refuse. Empty means refuse.
	OwnedElsewhere string
	// ObfuscatedPacks is search.obfuscated_packs: what is done with a
	// usenet release whose NZB is an obfuscated pack (avoid, allow,
	// reject). Empty means avoid.
	ObfuscatedPacks string
	// AirDelay is how long after it aired an episode is wanted by a
	// search. An RSS sync takes an aired episode without it.
	AirDelay time.Duration
	// PackMin is the number of missing regular episodes of a finished
	// anime from which a search looks for packs first (default 3;
	// negative: never). PackRetry is how long a pack search that found
	// nothing, with every indexer answering, is not repeated (default 7
	// days).
	PackMin   int
	PackRetry time.Duration
	// StallTimeout is how long a backend job's progress may stay the same
	// before its candidate is given up with cause "stalled" (default 6 h).
	// Negative: never.
	StallTimeout time.Duration
	// ResolveTimeout is how long a job the backend reports complete may
	// stay unresolvable on the mount before its candidate is given up with
	// cause "unresolvable" (default 6 h). Negative: never.
	ResolveTimeout time.Duration
	// RemovedRecheck is how often the files of a permanently_removed
	// acquisition are looked for again (default 24 h). Negative: never.
	RemovedRecheck time.Duration
	// MissingBrake is the share of a storage root's acquisitions that may
	// miss files in one reconciliation pass before the pass treats it as a
	// mount or backend problem (default 0.5). Negative: no brake.
	MissingBrake float64
	// BrokenGrace is how long a backend may report an acquisition broken
	// before Kura asks it to check again and then acts (default 24 h).
	// Negative: Kura only marks it unavailable, as before.
	BrokenGrace time.Duration
}

func (s *Settings) defaults() {
	if s.NotCachedBlock <= 0 {
		s.NotCachedBlock = 6 * time.Hour
	}
	if s.FailedBlock <= 0 {
		s.FailedBlock = 72 * time.Hour
	}
	if s.MinConfidence <= 0 {
		s.MinConfidence = identify.DefaultThreshold
	}
	if s.SearchFloor <= 0 {
		s.SearchFloor = 30 * time.Minute
	}
	if s.PollInterval <= 0 {
		s.PollInterval = 2 * time.Second
	}
	if s.Polls <= 0 {
		s.Polls = 5
	}
	if s.MaxErrors <= 0 {
		s.MaxErrors = 30
	}
	if s.RefusedAttempts <= 0 {
		s.RefusedAttempts = 3
	}
	if s.GoneGrace == 0 {
		s.GoneGrace = 10 * time.Minute
	}
	if s.OwnedElsewhere == "" {
		s.OwnedElsewhere = OwnedRefuse
	}
	if s.ObfuscatedPacks == "" {
		s.ObfuscatedPacks = ObfuscatedAvoid
	}
	if s.StallTimeout == 0 {
		s.StallTimeout = 6 * time.Hour
	}
	if s.PackMin == 0 {
		s.PackMin = 3
	}
	if s.PackRetry <= 0 {
		s.PackRetry = 7 * 24 * time.Hour
	}
	if s.ResolveTimeout == 0 {
		s.ResolveTimeout = 6 * time.Hour
	}
	if s.RemovedRecheck == 0 {
		s.RemovedRecheck = 24 * time.Hour
	}
	if s.MissingBrake == 0 {
		s.MissingBrake = 0.5
	}
	if s.BrokenGrace == 0 {
		s.BrokenGrace = 24 * time.Hour
	}
}

// Engine runs acquisitions. It holds no state of its own between calls:
// everything is in the database, so a new Engine after a restart continues
// where the last one stopped.
type Engine struct {
	Store *store.Store
	Log   *slog.Logger
	// FS reads backend folders and mounts: metadata calls only.
	FS fsmeta.FS
	// Data returns the mapping index and the title index.
	Data func(ctx context.Context) (*datasets.Loaded, *identify.TitleIndex, error)
	// SearchTitles, when set, supplies the titles a search is planned
	// with instead of the dataset titles alone.
	SearchTitles func(ctx context.Context, data *datasets.Loaded) indexer.TitleSource
	// Indexers returns the enabled indexer clients.
	Indexers func(ctx context.Context) ([]*indexer.Client, error)
	// SeaDex returns SeaDex's listing of an anime; ok is false when SeaDex
	// is off or could not be read.
	SeaDex func(ctx context.Context, aid int) (l seadex.Listing, ok bool)
	// ExtIndex returns the external index's record of a torrent, or nil
	// when the index is off, unreachable or has none.
	ExtIndex func(ctx context.Context, infoHash string) *extindex.Torrent
	// Backend builds the adapter of a backend row.
	Backend func(ctx context.Context, id int64) (Backend, Config, error)
	// Importer builds the import engine over the current mapping data.
	Importer func(ctx context.Context) (*importer.Engine, error)
	// PathMap returns import.path_map, which translates a path the backend
	// wrote (the target of its symlinks) into Kura's namespace. Nil, or a
	// nil map, translates nothing.
	PathMap func(ctx context.Context) (*fsmeta.PathMap, error)
	// Publish applies every presentation when automatic publishing is on;
	// it is not called otherwise. It must be idempotent.
	Publish     func(ctx context.Context) error
	PublishAuto func(ctx context.Context) bool
	// Republish, when set, applies every presentation after a removal and
	// tells the media server which directories changed. removed are the
	// content paths (media namespace) of the files that left the library:
	// the links to them are expected to go. Remove uses it, under the same
	// PublishAuto condition; without it Remove falls back to Publish.
	Republish func(ctx context.Context, removed []string) error
	// Notify tells the media server about the directories that hold links
	// to the given content paths (media namespace).
	Notify func(ctx context.Context, targets []string) error
	// RootHealthy probes the storage root an asset lives on.
	RootHealthy func(ctx context.Context, rootID int64) bool
	// Wake is called after an acquisition was created or moved, so its
	// advance job can be queued.
	Wake func(ctx context.Context, acquisitionID int64)
	// SearchSoon, when set, queues a search of a monitor now (it keeps the
	// search floor): files were confirmed lost and a replacement is wanted.
	SearchSoon func(ctx context.Context, monitorID int64)
	// SealPayload and OpenPayload, when set, encrypt and decrypt the magnet
	// and the download URL of a candidate where it is stored with its
	// acquisition: either can carry an indexer key or a passkey.
	SealPayload func(plain string) (string, error)
	OpenPayload func(stored string) string
	// Facts, when set, returns the year an anime first aired and its number
	// of regular episodes from stored metadata; 0 for what is not known. It
	// reads what is stored and sends nothing.
	Facts func(ctx context.Context, aid int) (year, episodes int)
	// Runtimes, when set, returns the length in minutes of the episodes of an
	// anime whose length stored metadata knows. It sends nothing.
	Runtimes func(ctx context.Context, aid int) map[domain.EpisodeRef]int
	// Airing, when set, returns what stored metadata says about when the
	// episodes of an anime air. It reads what is stored and sends nothing.
	// Nil leaves the wanted set to the datasets' episode counts.
	Airing func(ctx context.Context, aid int) monitor.Schedule
	// Owned, when set, answers whether a reference library holds an anime
	// or a member of its franchise. Nil means nothing is owned elsewhere.
	Owned func(ctx context.Context, aid int) (*library.Ownership, error)
	// Uploads keeps the .torrent and .nzb files a person hands over
	// (Handoff); nil refuses a hand-off of a file.
	Uploads  Uploads
	Settings Settings
	// Hook, when set, is called at named points between steps. An error
	// aborts the step there. Tests use it to stop the engine as a crash
	// would.
	Hook func(point string) error
	// Observed, when set, is told each answer of a backend's status call
	// for an acquisition: the poll the engine makes anyway, so a caller can
	// show progress without asking the backend again.
	Observed func(acquisitionID int64, st Status)
}

// ownedBy asks the ownership check. A failure of the check is an error:
// guessing "not owned" would grab what the policy forbids.
func (e *Engine) ownedBy(ctx context.Context, aid int) (*library.Ownership, error) {
	if e.Owned == nil || aid <= 0 {
		return nil, nil
	}
	o, err := e.Owned(ctx, aid)
	if err != nil {
		return nil, fmt.Errorf("acquire: ownership of anime %d: %w", aid, err)
	}
	return o, nil
}

// refusesOwned reports whether the policy holds back automatic grabs.
func (e *Engine) refusesOwned() bool {
	return e.Settings.OwnedElsewhere == "" || e.Settings.OwnedElsewhere == OwnedRefuse
}

// ownedText describes an ownership finding for a person.
func ownedText(aid int, o *library.Ownership) string {
	if o.Relation == library.OwnedSame {
		return fmt.Sprintf("owned elsewhere: reference library %q holds AniDB anime %d in %q", o.Root, aid, o.ShowFolder)
	}
	return fmt.Sprintf("owned elsewhere: reference library %q holds AniDB anime %d of the same franchise in %q", o.Root, o.ViaAID, o.ShowFolder)
}

// mapTarget returns the translation of backend paths into Kura's namespace,
// or nil when there is none. An unreadable setting translates nothing: the
// import that follows reads it again and reports the error.
func (e *Engine) mapTarget(ctx context.Context) func(string) string {
	if e.PathMap == nil {
		return nil
	}
	m, err := e.PathMap(ctx)
	if err != nil || m == nil {
		return nil
	}
	return func(p string) string {
		if mapped, err := m.Forward(p); err == nil {
			return mapped
		}
		return p
	}
}

func (e *Engine) hook(point string) error {
	if e.Hook != nil {
		return e.Hook(point)
	}
	return nil
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

func (e *Engine) wake(ctx context.Context, id int64) {
	if e.Wake != nil {
		e.Wake(ctx, id)
	}
}

// Candidate is one release an acquisition may use, stored with it. Magnet
// and DownloadURL are the payload; DownloadURL can carry an indexer key and
// is never returned by the API or logged.
type Candidate struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	// DisplayTitle is set when the indexer's title describes the release
	// badly and a better name is known. Title stays what the payload and
	// the backend job are named by.
	DisplayTitle string              `json:"display_title,omitempty"`
	Protocol     string              `json:"protocol"`
	InfoHash     string              `json:"info_hash,omitempty"`
	Magnet       string              `json:"magnet,omitempty"`
	DownloadURL  string              `json:"download_url,omitempty"`
	GUID         string              `json:"guid,omitempty"`
	InfoURL      string              `json:"info_url,omitempty"`
	Indexer      string              `json:"indexer"`
	IndexerID    string              `json:"indexer_id"`
	Size         int64               `json:"size"`
	Files        int                 `json:"files,omitempty"`
	Attrs        release.Attrs       `json:"attrs"`
	Coverage     []domain.EpisodeRef `json:"coverage"`
	Confidence   float64             `json:"confidence"`
	SeaDex       string              `json:"seadex,omitempty"`
	SeaDexListed bool                `json:"seadex_listed,omitempty"`
	// Upload names the .torrent or .nzb a person handed over, in the
	// engine's Uploads; it is sent to the backend instead of the magnet or
	// the link.
	Upload   string           `json:"upload,omitempty"`
	Score    int              `json:"score"`
	Decision quality.Decision `json:"decision"`
	// Outcome is what became of the candidate once the acquisition
	// reached it; nil while it was not reached.
	Outcome *Outcome `json:"outcome,omitempty"`
}

// Shown is the name to show a person: DisplayTitle when there is one.
func (c Candidate) Shown() string {
	if c.DisplayTitle != "" {
		return c.DisplayTitle
	}
	return c.Title
}

func (c Candidate) blockKeys() []string {
	r := release.Release{InfoHash: c.InfoHash, GUID: c.GUID, IndexerID: c.IndexerID, Title: c.Title, Size: c.Size}
	return r.BlockKeys()
}

func (c Candidate) payload() (Payload, error) {
	p := Payload{Protocol: c.Protocol, InfoHash: c.InfoHash, Magnet: c.Magnet, Title: c.Title}
	switch c.Protocol {
	case release.Torrent:
		if c.InfoHash == "" || c.Magnet == "" {
			return p, errors.New("the release has no info hash, so the job could not be found again at the backend")
		}
	case release.Usenet:
		p.URL = c.DownloadURL
		if p.URL == "" && c.Upload == "" {
			return p, errors.New("the release has no NZB link")
		}
	default:
		return p, fmt.Errorf("unknown protocol %q", c.Protocol)
	}
	return p, nil
}

// decodeCandidates reads the stored candidates of an acquisition and opens
// their download links.
func (e *Engine) decodeCandidates(text string) []Candidate {
	var out []Candidate
	_ = json.Unmarshal([]byte(text), &out)
	if e.OpenPayload != nil {
		for i := range out {
			out[i].Magnet, out[i].DownloadURL = e.OpenPayload(out[i].Magnet), e.OpenPayload(out[i].DownloadURL)
		}
	}
	return out
}

func refsOf(rows []db.AcquisitionEpisode) []domain.EpisodeRef {
	out := make([]domain.EpisodeRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.EpisodeRef{AID: int(r.AnidbAid), Kind: domain.EpKind(r.Kind), Number: int(r.Number)})
	}
	return out
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// transition moves an acquisition from the state it was read in to another,
// with a history row, the in-flight flags of its episodes and an event, all
// in the caller's transaction. It is a compare-and-swap on the state, so a
// step that runs twice, or two workers that run the same step, move the
// acquisition once: the loser gets ErrStale.
func (e *Engine) transition(ctx context.Context, q *db.Queries, a *db.Acquisition, to, cause string, detail map[string]any) error {
	from := a.State
	resume := ""
	switch {
	case from == StAuthFailure && to == a.ResumeState && to != "":
		// The interruption ended.
	case to == StRetired && cause == CauseRemoved && from != StRetired:
		// A person's removal ends an acquisition from any state.
	case !CanTransition(from, to):
		return fmt.Errorf("acquire: no transition from %s to %s", from, to)
	}
	if to == StAuthFailure {
		resume = from
	}
	lastErr := ""
	if to == StFailed || to == StAuthFailure || to == StPermanentlyRemoved {
		lastErr = cause
		if d, ok := detail["error"].(string); ok && d != "" {
			lastErr = cause + ": " + d
		}
	}
	now := e.Store.Now()
	n, err := q.CasAcquisitionState(ctx, db.CasAcquisitionStateParams{ToState: to, ResumeState: resume, LastError: lastErr, Now: now, ID: a.ID, FromState: from})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrStale
	}
	if InFlight(from) != InFlight(to) {
		if err := q.SetAcquisitionEpisodesInFlight(ctx, db.SetAcquisitionEpisodesInFlightParams{InFlight: store.Bool(InFlight(to)), AcquisitionID: a.ID}); err != nil {
			if isUnique(err) {
				return ErrDuplicate
			}
			return err
		}
	}
	if detail == nil {
		detail = map[string]any{}
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	if err := q.InsertAcquisitionHistory(ctx, db.InsertAcquisitionHistoryParams{AcquisitionID: a.ID, Ts: now, FromState: from, ToState: to, Cause: cause, Detail: string(raw)}); err != nil {
		return err
	}
	if err := e.Store.Emit(ctx, q, "acquisition.transition", map[string]any{"acquisition_id": a.ID, "aid": a.AnidbAid, "from": from, "to": to,
		"cause": cause, "title": a.Title}); err != nil {
		return err
	}
	a.State, a.ResumeState, a.LastError = to, resume, lastErr
	return nil
}

// move is transition in its own transaction.
func (e *Engine) move(ctx context.Context, a *db.Acquisition, to, cause string, detail map[string]any) error {
	return e.Store.Tx(ctx, func(q *db.Queries) error { return e.transition(ctx, q, a, to, cause, detail) })
}

// block puts a candidate on the blocklist under every identity it has.
func (e *Engine) block(ctx context.Context, q *db.Queries, c Candidate, acquisitionID int64, reason, detail string, ttl time.Duration) error {
	expires := sql.NullString{}
	if ttl > 0 {
		expires = store.NullString(store.FormatTime(e.Store.Clock().Add(ttl)))
	}
	for _, k := range c.blockKeys() {
		if _, err := q.InsertBlock(ctx, db.InsertBlockParams{Key: k, Title: c.Title, Reason: reason, Detail: detail,
			AcquisitionID: store.NullInt(acquisitionID), CreatedAt: e.Store.Now(), ExpiresAt: expires}); err != nil {
			return err
		}
	}
	return e.Store.Emit(ctx, q, "blocklist.added", map[string]any{"title": c.Title, "reason": reason, "acquisition_id": acquisitionID})
}

// blocked returns the active blocklist by key.
func (e *Engine) blocked(ctx context.Context) (map[string]db.Blocklist, error) {
	rows, err := e.Store.Q().ListActiveBlocks(ctx, sql.NullString{String: e.Store.Now(), Valid: true})
	if err != nil {
		return nil, err
	}
	out := make(map[string]db.Blocklist, len(rows))
	for _, r := range rows {
		out[r.Key] = r
	}
	return out, nil
}

// audit records a destructive backend call. Every such call has a
// "requested" row before it is made and an outcome row after.
func (e *Engine) audit(ctx context.Context, q *db.Queries, a db.Acquisition, backend, action, reason, outcome, errText string) error {
	if err := q.InsertBackendAudit(ctx, db.InsertBackendAuditParams{Ts: e.Store.Now(), BackendID: a.BackendID, Backend: backend,
		AcquisitionID: sql.NullInt64{Int64: a.ID, Valid: true}, Action: action, JobID: a.JobID, InfoHash: a.InfoHash, Reason: reason, Outcome: outcome, Error: errText}); err != nil {
		return err
	}
	return e.Store.Emit(ctx, q, "backend.destructive_call", map[string]any{"acquisition_id": a.ID, "backend": backend, "action": action,
		"outcome": outcome, "reason": reason})
}

// profileOf loads the profile of an acquisition or a monitor. A missing
// profile falls back to the default, with uncached downloads off.
func (e *Engine) profileOf(ctx context.Context, id sql.NullInt64) quality.Profile {
	if id.Valid {
		if row, err := e.Store.Q().GetQualityProfile(ctx, id.Int64); err == nil {
			if p, err := quality.ParseProfile([]byte(row.Document)); err == nil {
				return p
			}
		}
	}
	return quality.Default()
}
