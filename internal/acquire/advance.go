package acquire

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/extindex"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Import steps of an available acquisition, in order.
const (
	stepImported  = "imported"  // files recorded as assets and identified
	stepPublished = "published" // links retargeted and the manifest persisted
	stepNotified  = "notified"  // the media-server notification is queued
	stepSettled   = "settled"   // what it replaced is retired or kept
)

// AdvanceResult says where an acquisition stands after Advance.
type AdvanceResult struct {
	ID    int64  `json:"acquisition_id"`
	State string `json:"state"`
	// Waiting is true when the acquisition waits for the backend and
	// Advance should be called again later.
	Waiting bool `json:"waiting"`
	// Done is true when there is nothing left to do for it.
	Done bool `json:"done"`
}

// Advance moves one acquisition as far as it can go now. Every step reads
// the state from the database, does one thing and writes one transition, so
// Advance may be interrupted anywhere and called again, by the same process
// or by a new one.
func (e *Engine) Advance(ctx context.Context, id int64) (AdvanceResult, error) {
	e.Settings.defaults()
	res := AdvanceResult{ID: id}
	polls := 0
	for i := 0; i < 200; i++ {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		a, err := e.Store.Q().GetAcquisition(ctx, id)
		if err != nil {
			return res, err
		}
		res.State = a.State
		waiting := false
		switch a.State {
		case StPending:
			if err = e.hook("pending"); err == nil {
				err = e.move(ctx, &a, StSearching, "started", nil)
			}
		case StSearching:
			err = e.stepSubmit(ctx, a)
		case StNotCached:
			err = e.stepNotCached(ctx, a)
		case StSubmitted, StProcessing:
			waiting, err = e.stepPoll(ctx, a)
		case StAvailable:
			if a.ImportStep == stepSettled {
				res.Done = true
				return res, nil
			}
			waiting, err = e.stepImport(ctx, a)
		default:
			res.Done = true
			return res, nil
		}
		if errors.Is(err, ErrStale) {
			continue // someone else moved it; read again
		}
		if err != nil {
			return res, err
		}
		if waiting {
			polls++
			if polls >= e.Settings.Polls {
				res.Waiting = true
				return res, nil
			}
			t := time.NewTimer(e.Settings.PollInterval)
			select {
			case <-ctx.Done():
				t.Stop()
				return res, ctx.Err()
			case <-t.C:
			}
		}
	}
	return res, fmt.Errorf("acquire: acquisition %d did not settle in 200 steps", id)
}

// backendsFor lists the enabled backends that accept a protocol, in the
// order they are tried: the profile's preferred names first, then priority.
func (e *Engine) backendsFor(ctx context.Context, protocol string, uncached bool, p quality.Profile) ([]db.Backend, error) {
	rows, err := e.Store.Q().ListBackends(ctx)
	if err != nil {
		return nil, err
	}
	var out []db.Backend
	for _, r := range rows {
		if r.Enabled == 0 || (r.Uncached != 0) != uncached {
			continue
		}
		b, _, err := e.Backend(ctx, r.ID)
		if err != nil {
			continue
		}
		caps := b.Capabilities()
		if !caps.Submit {
			continue
		}
		if slices.Contains(caps.Protocols, protocol) {
			out = append(out, r)
		}
	}
	rank := func(name string) int {
		for i, n := range p.PreferredBackends {
			if n == name {
				return i
			}
		}
		return len(p.PreferredBackends)
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i].Name) < rank(out[j].Name) })
	return out, nil
}

// failOrNext moves on from a candidate that cannot be used: to the next
// candidate, or to failed when there is none.
func (e *Engine) failOrNext(ctx context.Context, a db.Acquisition, cands []Candidate, cause string, detail map[string]any) error {
	next := int(a.CandidateIndex) + 1
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		state, reason := outcomeOf(cause, detail)
		if err := e.setOutcome(ctx, q, &a, int(a.CandidateIndex), state, reason); err != nil {
			return err
		}
		// The candidate taken as a last resort was the last one to try:
		// the others had failed before it.
		if next >= len(cands) || a.LastResort != 0 {
			if back := e.lastResort(a); back >= 0 && back < len(cands) {
				return e.goBack(ctx, q, a, cands, back, cause, detail)
			}
			return e.transition(ctx, q, &a, StFailed, cause, detail)
		}
		if err := q.SetAcquisitionCandidate(ctx, db.SetAcquisitionCandidateParams{CandidateIndex: int64(next), InfoHash: "", Title: cands[next].Shown(),
			Score: int64(cands[next].Score), BackendID: sql.NullInt64{}, JobID: "", UpdatedAt: e.Store.Now(), ID: a.ID}); err != nil {
			return err
		}
		if a.State == StSearching {
			// Already searching: the candidate index is the progress, and
			// the skip is an event, not a transition.
			return e.Store.Emit(ctx, q, "acquisition.candidate_skipped", map[string]any{"acquisition_id": a.ID, "cause": cause, "detail": detail})
		}
		return e.transition(ctx, q, &a, StSearching, cause, detail)
	})
}

// goBack returns an acquisition that ran out of candidates to the best
// obfuscated pack it passed over (search.obfuscated_packs = avoid): a pack
// whose files go to review is better than nothing. It is marked
// last_resort, so it happens once and the submission says why.
func (e *Engine) goBack(ctx context.Context, q *db.Queries, a db.Acquisition, cands []Candidate, back int, cause string, detail map[string]any) error {
	c := cands[back]
	if err := q.SetAcquisitionCandidate(ctx, db.SetAcquisitionCandidateParams{CandidateIndex: int64(back), InfoHash: "", Title: c.Shown(),
		Score: int64(c.Score), BackendID: sql.NullInt64{}, JobID: "", UpdatedAt: e.Store.Now(), ID: a.ID}); err != nil {
		return err
	}
	if err := q.SetAcquisitionLastResort(ctx, db.SetAcquisitionLastResortParams{LastResort: 1, ID: a.ID}); err != nil {
		return err
	}
	info := map[string]any{"candidate": c.Title, "after": cause}
	if a.State == StSearching {
		return e.Store.Emit(ctx, q, "acquisition.last_resort", map[string]any{"acquisition_id": a.ID, "candidate": c.Title, "after": cause, "detail": detail})
	}
	return e.transition(ctx, q, &a, StSearching, CauseLastResort, info)
}

// afterFailure settles what a failed acquisition leaves behind: anything it
// was meant to replace goes back to available.
func (e *Engine) afterFailure(ctx context.Context, id int64) {
	a, err := e.Store.Q().GetAcquisition(ctx, id)
	if err != nil || a.State != StFailed {
		return
	}
	if err := e.settle(ctx, int(a.AnidbAid)); err != nil {
		e.log().Error("settle after a failed acquisition", "acquisition_id", id, "error", err)
	}
}

// adopt looks for a job the backend already has for a candidate: one Kura
// submitted and did not record because it stopped in between. A torrent is
// matched by info hash, an NZB by its name.
func adopt(ctx context.Context, b Backend, category string, c Candidate) (JobID, bool) {
	jobs, err := b.List(ctx, category)
	if err != nil {
		return "", false
	}
	for _, j := range jobs {
		if j.State == StateFailed || j.State == StateGone {
			continue
		}
		switch c.Protocol {
		case release.Torrent:
			if c.InfoHash != "" && string(j.ID) == c.InfoHash {
				return j.ID, true
			}
		case release.Usenet:
			if j.Name != "" && (j.Name == c.Title || j.Name == c.Title+".nzb") {
				return j.ID, true
			}
		}
	}
	return "", false
}

// forgetStale drops the backend's entry of a release Kura is about to add
// again when that entry cannot serve the new add. Decypharr keeps one entry
// per hash and answers an add of a hash it holds with "already there", so
// the add would adopt the old entry:
//
//   - an entry whose files went missing (an earlier managed acquisition of
//     Kura's ended permanently_removed): its queue entry and symlink folder
//     stay, the links dangle, and the adoption would never resolve;
//   - an entry that failed (state error): the new acquisition would fail
//     at once with the old error.
//
// Forget removes the queue entry and Decypharr's own symlink folder and
// leaves the content at the provider alone, so the add asks the provider
// again. It is done only while the backend lists the entry in Kura's
// category, which only Kura adds to: an entry in another manager's
// category is not Kura's to touch (see heldElsewhere). Every call is
// audited, against the acquisition whose job the entry was, or the new one
// when none is recorded.
func (e *Engine) forgetStale(ctx context.Context, a db.Acquisition, b Backend, cfg Config, hash string) error {
	olds, err := e.Store.Q().ListAcquisitionsByHash(ctx, hash)
	if err != nil {
		return err
	}
	var removed *db.Acquisition
	owner := a
	for i, o := range olds {
		if o.ID == a.ID || o.Ownership != Managed || !o.BackendID.Valid || o.BackendID.Int64 != cfg.ID || !strings.EqualFold(o.JobID, hash) {
			continue
		}
		owner = olds[i]
		if o.State == StPermanentlyRemoved {
			removed = &olds[i]
		}
	}
	jobs, err := b.List(ctx, cfg.Category)
	if err != nil {
		return nil // not known: the add decides, and the resolve deadline ends a stale adoption
	}
	var entry *Status
	for i, j := range jobs {
		if strings.EqualFold(string(j.ID), hash) && j.State != StateGone {
			entry = &jobs[i]
		}
	}
	var reason string
	switch {
	case entry == nil:
		return nil
	case removed != nil:
		owner = *removed
		reason = fmt.Sprintf("acquisition %d adds the same release again after its files went missing", a.ID)
	case entry.State == StateFailed:
		reason = fmt.Sprintf("acquisition %d adds the same release again, and the backend's entry of it failed", a.ID)
		if entry.Error != "" {
			reason += ": " + entry.Error
		}
	default:
		return nil
	}
	if err := e.audit(ctx, e.Store.Q(), owner, cfg.Name, "forget", reason, "requested", ""); err != nil {
		return err
	}
	outcome, errText := "ok", ""
	if ferr := b.Forget(ctx, entry.ID); ferr != nil {
		outcome, errText = "error", ferr.Error()
	}
	return e.audit(ctx, e.Store.Q(), owner, cfg.Name, "forget", reason, outcome, errText)
}

// heldElsewhere reports the category another manager holds a torrent in at
// the backend. A backend keeps one entry per info hash, so an add of a hash
// that Sonarr, Radarr or a person already added is answered "already
// there" and leaves the entry in their category. Kura then reads that
// entry and never cancels, forgets or removes it: the acquisition is
// external. "" when the hash is not there, is in Kura's category, or the
// backend could not say.
func heldElsewhere(ctx context.Context, b Backend, cfg Config, hash string) string {
	st, err := b.Status(ctx, JobID(hash))
	if err != nil || st.State == StateGone || st.Category == "" || st.Category == cfg.Category {
		return ""
	}
	return st.Category
}

// submitTo sends candidate idx to one backend and records the job.
// nzb, when set, is the NZB Kura fetched for the candidate: it is uploaded
// instead of the link, and its file list is stored with the acquisition.
func (e *Engine) submitTo(ctx context.Context, a db.Acquisition, idx int, c Candidate, row db.Backend, uncached bool, cause string, nzb *fetchedNZB) error {
	b, cfg, err := e.Backend(ctx, row.ID)
	if err != nil {
		return err
	}
	p, err := c.payload()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRelease, err)
	}
	if nzb != nil {
		p.NZB, p.URL = nzb.data, ""
	}
	nzbFiles, nzbObfuscated, err := nzbFilesJSON(nzb)
	if err != nil {
		return err
	}
	if c.Upload != "" {
		if e.Uploads == nil {
			return fmt.Errorf("%w: the handed-over file is not available", ErrInvalidRelease)
		}
		data, err := e.Uploads.Get(c.Upload)
		if err != nil {
			return fmt.Errorf("%w: the handed-over file: %v", ErrInvalidRelease, err)
		}
		if c.Protocol == release.Torrent {
			p.TorrentFile = data
		} else {
			p.NZB = data
		}
	}
	var job JobID
	found, elsewhere := false, ""
	if c.Protocol == release.Torrent && c.InfoHash != "" {
		if elsewhere = heldElsewhere(ctx, b, cfg, c.InfoHash); elsewhere != "" {
			job, found = JobID(release.NormalizeInfoHash(c.InfoHash)), true
		} else if err := e.forgetStale(ctx, a, b, cfg, c.InfoHash); err != nil {
			return err
		}
	}
	if !found {
		job, found = adopt(ctx, b, cfg.Category, c)
	}
	if !found {
		if job, err = b.Submit(ctx, p, cfg.Category); err != nil {
			return err
		}
	}
	// A stop here leaves a job at the backend that the database does not
	// know. The next run finds it with adopt.
	if err := e.hook("after_submit"); err != nil {
		return err
	}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		// The uncached fallback may have gone back to an earlier candidate.
		if err := q.SetAcquisitionCandidate(ctx, db.SetAcquisitionCandidateParams{CandidateIndex: int64(idx), InfoHash: c.InfoHash, Title: c.Shown(),
			Score: int64(c.Score), UpdatedAt: e.Store.Now(), ID: a.ID}); err != nil {
			return err
		}
		if err := q.SetAcquisitionJob(ctx, db.SetAcquisitionJobParams{BackendID: sql.NullInt64{Int64: row.ID, Valid: true}, JobID: string(job),
			UncachedTried: store.Bool(uncached), UpdatedAt: e.Store.Now(), ID: a.ID}); err != nil {
			return err
		}
		if err := q.SetAcquisitionNZB(ctx, db.SetAcquisitionNZBParams{NzbFiles: nzbFiles, NzbObfuscated: nzbObfuscated, ID: a.ID}); err != nil {
			return err
		}
		if elsewhere != "" {
			if err := q.SetAcquisitionOwnership(ctx, db.SetAcquisitionOwnershipParams{Ownership: External, ID: a.ID}); err != nil {
				return err
			}
		}
		reason := "backend " + row.Name
		if uncached {
			reason += ", as a download: the cache did not hold it"
		}
		if cause == CauseLastResort {
			reason += ", as a last resort: its video files have scrambled names, and every other candidate failed"
		}
		if elsewhere != "" {
			reason += ", where another manager holds it in category " + elsewhere + "; Kura only reads it"
		}
		cur, err := q.GetAcquisition(ctx, a.ID)
		if err != nil {
			return err
		}
		if err := e.setOutcome(ctx, q, &cur, idx, OutcomeSubmitted, reason); err != nil {
			return err
		}
		detail := map[string]any{"backend": row.Name, "adopted": found, "uncached": uncached, "candidate": c.Title}
		if elsewhere != "" {
			detail["held_in_category"] = elsewhere
		}
		if c.Protocol == release.Usenet {
			// How the backend got the release: the NZB Kura fetched, or the
			// link (a fetch that failed, a link a person handed over).
			detail["nzb_uploaded"] = len(p.NZB) > 0
		}
		return e.transition(ctx, q, &a, StSubmitted, cause, detail)
	})
}

// stepSubmit selects the current candidate, picks a backend and submits.
func (e *Engine) stepSubmit(ctx context.Context, a db.Acquisition) error {
	cands := e.decodeCandidates(a.Candidates)
	idx := int(a.CandidateIndex)
	if idx >= len(cands) {
		err := e.move(ctx, &a, StFailed, "no_candidate_left", nil)
		e.afterFailure(ctx, a.ID)
		return err
	}
	c := cands[idx]
	p := e.profileOf(ctx, a.ProfileID)
	if a.InfoHash == "" && a.JobID == "" {
		// Not selected yet: check the blocklist, then claim the hash.
		blocked, err := e.blocked(ctx)
		if err != nil {
			return err
		}
		for _, k := range c.blockKeys() {
			if b, ok := blocked[k]; ok {
				err := e.failOrNext(ctx, a, cands, "candidate_blocklisted", map[string]any{"candidate": c.Title, "reason": b.Reason})
				e.afterFailure(ctx, a.ID)
				return err
			}
		}
		if _, err := c.payload(); err != nil {
			err := e.failOrNext(ctx, a, cands, "candidate_not_grabbable", map[string]any{"candidate": c.Title, "error": err.Error()})
			e.afterFailure(ctx, a.ID)
			return err
		}
		err = e.Store.Q().SetAcquisitionCandidate(ctx, db.SetAcquisitionCandidateParams{CandidateIndex: int64(idx), InfoHash: c.InfoHash, Title: c.Shown(),
			Score: int64(c.Score), UpdatedAt: e.Store.Now(), ID: a.ID})
		if isUnique(err) {
			// Another live acquisition holds this hash: a backend keeps
			// one entry per info hash.
			err := e.failOrNext(ctx, a, cands, "candidate_already_acquired", map[string]any{"candidate": c.Title})
			e.afterFailure(ctx, a.ID)
			return err
		}
		if err != nil {
			return err
		}
		a.InfoHash, a.Title = c.InfoHash, c.Shown()
	}
	if err := e.hook("selected"); err != nil {
		return err
	}
	rows, err := e.backendsFor(ctx, c.Protocol, false, p)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		err := e.move(ctx, &a, StFailed, "no_backend", map[string]any{"error": "no enabled backend accepts " + c.Protocol})
		e.afterFailure(ctx, a.ID)
		return err
	}
	row := rows[0]
	nzb, err := e.nzbFor(ctx, a, c)
	if err != nil {
		return err
	}
	cause := "accepted"
	if nzb != nil && nzb.obfuscated {
		policy := e.obfuscatedPolicy(a)
		switch {
		case policy == ObfuscatedAllow:
		case policy == ObfuscatedAvoid && a.LastResort != 0:
			cause = CauseLastResort
		default:
			videos, _ := ObfuscatedVideos(nzb.meta.Posted)
			reason := fmt.Sprintf("%d of its %d video files have scrambled names, so they could not be told apart", nzb.scrambled, videos)
			if policy == ObfuscatedReject {
				reason += " (search.obfuscated_packs is reject)"
			}
			err := e.failOrNext(ctx, a, cands, CauseObfuscatedPack, map[string]any{"candidate": c.Title, "reason": reason, "policy": policy})
			e.afterFailure(ctx, a.ID)
			return err
		}
	}
	err = e.submitTo(ctx, a, idx, c, row, false, cause, nzb)
	switch {
	case err == nil:
		return e.hook("submitted")
	case errors.Is(err, ErrNotCached):
		// The add is the cache check. The miss is a state of its own, and
		// the release is kept off the next plans for a while.
		return e.Store.Tx(ctx, func(q *db.Queries) error {
			if err := e.block(ctx, q, c, a.ID, "not_cached", "backend "+row.Name, e.Settings.NotCachedBlock); err != nil {
				return err
			}
			if err := e.setOutcome(ctx, q, &a, idx, OutcomeNotCached, "backend "+row.Name+" answered that its cache does not hold it"); err != nil {
				return err
			}
			return e.transition(ctx, q, &a, StNotCached, "torrent_not_cached", map[string]any{"backend": row.Name, "candidate": c.Title})
		})
	case errors.Is(err, ErrBlocked), errors.Is(err, ErrInvalidRelease):
		if terr := e.Store.Tx(ctx, func(q *db.Queries) error {
			return e.block(ctx, q, c, a.ID, "refused_by_backend", err.Error(), 30*24*time.Hour)
		}); terr != nil {
			return terr
		}
		ferr := e.failOrNext(ctx, a, cands, "refused_by_backend", map[string]any{"backend": row.Name, "candidate": c.Title, "error": err.Error()})
		e.afterFailure(ctx, a.ID)
		return ferr
	case errors.Is(err, ErrAuth):
		return e.move(ctx, &a, StAuthFailure, "backend_auth", map[string]any{"backend": row.Name})
	case errors.Is(err, ErrRefused):
		return e.refused(ctx, a, cands, c, row.Name, err)
	}
	return err
}

// refused handles a provider's refusal of a candidate. The refusal says
// "retryable": it is retried, with the job's backoff, until it has been
// refused Settings.RefusedAttempts times; then the candidate is kept off
// the plans as long as a cache miss and the next one is tried. Before
// this, the refusals counted towards MaxErrors and failed the whole
// acquisition with candidates left untried.
func (e *Engine) refused(ctx context.Context, a db.Acquisition, cands []Candidate, c Candidate, backend string, err error) error {
	n := int(a.Errors) + 1 // NoteError counts this one
	if n < e.Settings.RefusedAttempts {
		return err
	}
	if terr := e.Store.Tx(ctx, func(q *db.Queries) error {
		return e.block(ctx, q, c, a.ID, CauseRefusedByProvider, "backend "+backend, e.Settings.NotCachedBlock)
	}); terr != nil {
		return terr
	}
	ferr := e.failOrNext(ctx, a, cands, CauseRefusedByProvider, map[string]any{"backend": backend, "candidate": c.Title, "error": err.Error(), "attempts": n})
	e.afterFailure(ctx, a.ID)
	return ferr
}

// uncachedChoice is a candidate the uncached policy sends to a backend
// marked "uncached", and that backend.
type uncachedChoice struct {
	idx     int
	backend db.Backend
}

// uncachedChoices lists, best first, what an acquisition in not_cached may
// download: the current candidate (prefer_best) or, after the last one,
// every candidate that missed the cache (fallback). One that was left for
// another reason, or is kept off the plans for one, is not among them.
func (e *Engine) uncachedChoices(ctx context.Context, a db.Acquisition, cands []Candidate) ([]uncachedChoice, error) {
	idx := int(a.CandidateIndex)
	p := e.profileOf(ctx, a.ProfileID)
	if a.UncachedTried != 0 || idx >= len(cands) {
		return nil, nil
	}
	from := idx
	switch {
	case p.Uncached == quality.UncachedBest:
	case p.Uncached == quality.UncachedFallback && idx+1 >= len(cands):
		from = 0
	default:
		return nil, nil
	}
	blocks, err := e.Store.Q().ListActiveBlocks(ctx, sql.NullString{String: e.Store.Now(), Valid: true})
	if err != nil {
		return nil, err
	}
	missedKey, barredKey := map[string]bool{}, map[string]bool{}
	for _, b := range blocks {
		if b.Reason == OutcomeNotCached {
			missedKey[b.Key] = true
		} else {
			barredKey[b.Key] = true
		}
	}
	var out []uncachedChoice
	for i := from; i <= idx; i++ {
		c := cands[i]
		missed := i == idx || (c.Outcome != nil && c.Outcome.State == OutcomeNotCached)
		barred := false
		for _, k := range c.blockKeys() {
			missed, barred = missed || missedKey[k], barred || barredKey[k]
		}
		if !missed || barred {
			continue
		}
		rows, err := e.backendsFor(ctx, c.Protocol, true, p)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			out = append(out, uncachedChoice{i, rows[0]})
		}
	}
	return out, nil
}

// stepNotCached decides what follows a cache miss: the uncached backend,
// when one is configured and the profile allows it, or the next candidate.
// This replaces a second download client per category: the backend marked
// "uncached" is the one instance that may start a real download.
func (e *Engine) stepNotCached(ctx context.Context, a db.Acquisition) error {
	cands := e.decodeCandidates(a.Candidates)
	idx := int(a.CandidateIndex)
	if idx >= len(cands) {
		err := e.move(ctx, &a, StFailed, "no_candidate_left", nil)
		e.afterFailure(ctx, a.ID)
		return err
	}
	choices, err := e.uncachedChoices(ctx, a, cands)
	if err != nil {
		return err
	}
	use := -1
	var row db.Backend
	for _, ch := range choices {
		// Claim the hash only. The candidate changes with the submission, so
		// an add that has to be repeated comes to the same choice again.
		err := e.Store.Q().SetAcquisitionCandidate(ctx, db.SetAcquisitionCandidateParams{CandidateIndex: int64(idx), InfoHash: cands[ch.idx].InfoHash,
			Title: cands[idx].Shown(), Score: int64(cands[idx].Score), UpdatedAt: e.Store.Now(), ID: a.ID})
		if isUnique(err) {
			continue // another live acquisition took it in the meantime
		}
		if err != nil {
			return err
		}
		use, row = ch.idx, ch.backend
		break
	}
	if use < 0 {
		cause := "next_candidate"
		if idx+1 >= len(cands) {
			cause = "every_candidate_missed_the_cache"
		}
		err := e.failOrNext(ctx, a, cands, cause, map[string]any{"candidate": cands[idx].Title})
		e.afterFailure(ctx, a.ID)
		return err
	}
	c := cands[use]
	nzb, err := e.nzbFor(ctx, a, c)
	if err != nil {
		return err
	}
	err = e.submitTo(ctx, a, use, c, row, true, "uncached_backend", nzb)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrAuth):
		return e.move(ctx, &a, StAuthFailure, "backend_auth", map[string]any{"backend": row.Name})
	case errors.Is(err, ErrNotCached), errors.Is(err, ErrBlocked), errors.Is(err, ErrInvalidRelease):
		// A backend marked uncached that still answers "not cached" is
		// misconfigured; do not ask it again for this acquisition.
		if serr := e.Store.Q().SetAcquisitionJob(ctx, db.SetAcquisitionJobParams{BackendID: a.BackendID, JobID: "", UncachedTried: 1, UpdatedAt: e.Store.Now(), ID: a.ID}); serr != nil {
			return serr
		}
		ferr := e.move(ctx, &a, StFailed, "uncached_backend_refused", map[string]any{"backend": row.Name, "error": err.Error()})
		e.afterFailure(ctx, a.ID)
		return ferr
	case errors.Is(err, ErrRefused):
		return e.refused(ctx, a, cands, c, row.Name, err)
	}
	return err
}

// locate finds a finished job's folder as Kura sees it. The backend's own
// path (content_path, storage) is in the backend's namespace; only its last
// component is used, under the configured download directory.
func (e *Engine) locate(ctx context.Context, cfg Config, st Status) (string, bool) {
	name := path.Base(st.ContentHint)
	if st.ContentHint == "" {
		name = st.Name
	}
	if name == "" || name == "." || name == "/" {
		return "", false
	}
	var tries []string
	switch {
	case cfg.Kind == KindManual:
		tries = []string{st.ContentHint}
	case st.Category != "" && st.Category != cfg.Category:
		// Another manager's entry (heldElsewhere): its folder is under its
		// own category, next to Kura's.
		tries = []string{path.Join(cfg.DownloadDir, st.Category, name)}
		if path.Base(cfg.DownloadDir) == cfg.Category {
			tries = append(tries, path.Join(path.Dir(cfg.DownloadDir), st.Category, name))
		}
	default:
		tries = []string{path.Join(cfg.DownloadDir, cfg.Category, name), path.Join(cfg.DownloadDir, name)}
	}
	for _, p := range tries {
		if _, err := e.FS.Lstat(ctx, p); err == nil {
			return p, true
		}
	}
	return "", false
}

// locateAll finds the folders of a completed job: its own, or, when the
// backend split it and its own folder does not exist, one per part. missing
// names the first folder that did not appear.
func (e *Engine) locateAll(ctx context.Context, cfg Config, st Status) (dirs []string, missing string) {
	if dir, ok := e.locate(ctx, cfg, st); ok {
		return []string{dir}, ""
	}
	if len(st.Parts) == 0 {
		return nil, folderName(st)
	}
	for _, p := range st.Parts {
		dir, ok := e.locate(ctx, cfg, p)
		if !ok {
			return nil, folderName(p)
		}
		dirs = append(dirs, dir)
	}
	return dirs, ""
}

func folderName(st Status) string {
	if st.ContentHint != "" {
		return path.Base(st.ContentHint)
	}
	return st.Name
}

// contentDirs lists the folders an available acquisition's files are in.
func contentDirs(a db.Acquisition) []string {
	var dirs []string
	if err := json.Unmarshal([]byte(a.ContentDirs), &dirs); err == nil && len(dirs) > 0 {
		return dirs
	}
	return []string{a.ContentPath}
}

// resolveFolders resolves each folder and returns their files together,
// sorted by path. One folder not ready makes the whole job not ready.
func resolveFolders(ctx context.Context, fsys fsmeta.FS, dirs []string, mapTarget func(string) string) ([]Target, error) {
	var out []Target
	for _, dir := range dirs {
		targets, err := ResolveFolder(ctx, fsys, dir, mapTarget)
		if err != nil {
			return nil, err
		}
		out = append(out, targets...)
	}
	if len(dirs) > 1 {
		sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	}
	return out, nil
}

// stepPoll asks the backend how the job is doing.
func (e *Engine) stepPoll(ctx context.Context, a db.Acquisition) (waiting bool, err error) {
	if !a.BackendID.Valid {
		return false, e.move(ctx, &a, StFailed, "no_backend", nil)
	}
	b, cfg, err := e.Backend(ctx, a.BackendID.Int64)
	if err != nil {
		return false, err
	}
	st, err := b.Status(ctx, JobID(a.JobID))
	if errors.Is(err, ErrAuth) {
		return false, e.move(ctx, &a, StAuthFailure, "backend_auth", map[string]any{"backend": cfg.Name})
	}
	if err != nil {
		return false, err
	}
	if e.Observed != nil {
		e.Observed(a.ID, st)
	}
	if st.State != StateGone && a.GoneAt != "" {
		if err := e.Store.Q().SetAcquisitionGoneAt(ctx, db.SetAcquisitionGoneAtParams{GoneAt: "", ID: a.ID}); err != nil {
			return false, err
		}
	}
	cands := e.decodeCandidates(a.Candidates)
	var cur Candidate
	if int(a.CandidateIndex) < len(cands) {
		cur = cands[a.CandidateIndex]
	}
	giveUp := func(cause, detail string, blockFor time.Duration) error {
		if blockFor > 0 && cur.Title != "" {
			if err := e.Store.Tx(ctx, func(q *db.Queries) error { return e.block(ctx, q, cur, a.ID, cause, detail, blockFor) }); err != nil {
				return err
			}
		}
		err := e.failOrNext(ctx, a, cands, cause, map[string]any{"backend": cfg.Name, "error": detail})
		e.afterFailure(ctx, a.ID)
		return err
	}
	switch st.State {
	case StateQueued, StateDownloading, StateProcessing:
		late, age, err := e.stalled(ctx, a, st)
		if err != nil {
			return false, err
		}
		if late {
			// Nothing changed in all that time. The job is cancelled at the
			// backend, so it does not hold the release there, and the next
			// candidate is tried.
			reason := fmt.Sprintf("progress stuck at %.0f%% for %s", st.Progress*100, age.Round(time.Minute))
			if _, err := e.cancelAtBackend(ctx, a, CauseStalled+": "+reason); err != nil {
				return false, err
			}
			return false, giveUp(CauseStalled, reason, e.Settings.FailedBlock)
		}
		if a.State == StSubmitted {
			if err := e.move(ctx, &a, StProcessing, "backend_"+string(st.State), map[string]any{"progress": st.Progress}); err != nil {
				return false, err
			}
		}
		return true, nil
	case StateFailed:
		return false, giveUp("backend_failed", st.Error, e.Settings.FailedBlock)
	case StateGone:
		// One answer is not enough: Decypharr lists nothing while it
		// starts, and a job can be between a SABnzbd queue and its
		// history. The job is given up when the backend has not known it
		// for Settings.GoneGrace.
		now := e.Store.Clock()
		since := a.GoneAt
		if since == "" {
			since = store.FormatTime(now)
			if err := e.Store.Q().SetAcquisitionGoneAt(ctx, db.SetAcquisitionGoneAtParams{GoneAt: since, ID: a.ID}); err != nil {
				return false, err
			}
		}
		at, perr := store.ParseTime(since)
		if perr == nil && e.Settings.GoneGrace > 0 && now.Sub(at) < e.Settings.GoneGrace {
			why := "the backend does not list the job; waiting to see whether it comes back"
			if err := e.Store.Q().SetAcquisitionWaitReason(ctx, db.SetAcquisitionWaitReasonParams{Reason: why, ID: a.ID}); err != nil {
				return false, err
			}
			return true, nil
		}
		return false, giveUp("job_gone", fmt.Sprintf("the backend has not listed the job for %s", now.Sub(at).Round(time.Second)), 0)
	}
	// Complete.
	if err := e.hook("complete_seen"); err != nil {
		return false, err
	}
	completeAt := a.CompleteAt
	if completeAt == "" {
		completeAt = e.Store.Now()
		if err := e.Store.Q().SetAcquisitionCompleteAt(ctx, db.SetAcquisitionCompleteAtParams{CompleteAt: completeAt, ID: a.ID}); err != nil {
			return false, err
		}
	}
	// unresolved waits for the folder, until the resolve deadline: then
	// the candidate is given up with a cause a person can read. The job
	// stays at the backend; nothing destructive is asked for. Until then
	// the reason is kept with the acquisition, so a person can see what it
	// waits for.
	unresolved := func(why string) (bool, error) {
		if err := e.Store.Q().SetAcquisitionWaitReason(ctx, db.SetAcquisitionWaitReasonParams{Reason: why, ID: a.ID}); err != nil {
			return false, err
		}
		at, perr := store.ParseTime(completeAt)
		if e.Settings.ResolveTimeout <= 0 || perr != nil {
			return true, nil
		}
		age := e.Store.Clock().Sub(at)
		if age < e.Settings.ResolveTimeout {
			return true, nil
		}
		return false, giveUp(CauseUnresolvable, fmt.Sprintf("the backend reported the job complete %s ago, and %s", age.Round(time.Minute), why), e.Settings.FailedBlock)
	}
	dirs, missing := e.locateAll(ctx, cfg, st)
	if missing != "" {
		// Decypharr names the folder before it exists.
		return unresolved(fmt.Sprintf("no folder %q appeared under the download folder %s", missing, cfg.DownloadDir))
	}
	targets, err := resolveFolders(ctx, e.FS, dirs, e.mapTarget(ctx))
	switch {
	case errors.Is(err, ErrNotReady):
		return unresolved(fmt.Sprintf("its files did not resolve on the mount (%v); check import.path_map and the mount", err))
	case err != nil:
		return false, err
	case len(targets) == 0:
		return false, giveUp("no_media_files", "the finished job holds no media file", e.Settings.FailedBlock)
	}
	if b.Capabilities().ManifestAPI {
		manifest, merr := b.Manifest(ctx, JobID(a.JobID))
		if merr == nil {
			if cerr := CheckManifest(targets, manifest); cerr != nil {
				return false, giveUp("size_mismatch", cerr.Error(), e.Settings.FailedBlock)
			}
		} else if !errors.Is(merr, ErrUnsupported) && !errors.Is(merr, ErrNotFound) {
			return false, merr
		}
	}
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		contentDirs := "[]"
		if len(dirs) > 1 {
			raw, err := json.Marshal(dirs)
			if err != nil {
				return err
			}
			contentDirs = string(raw)
		}
		if err := q.SetAcquisitionContent(ctx, db.SetAcquisitionContentParams{ContentPath: dirs[0], ContentDirs: contentDirs, UpdatedAt: e.Store.Now(), ID: a.ID}); err != nil {
			return err
		}
		detail := map[string]any{"backend": cfg.Name, "files": len(targets)}
		if len(dirs) > 1 {
			detail["folders"] = len(dirs)
		}
		return e.transition(ctx, q, &a, StAvailable, "backend_complete", detail)
	})
	if err != nil {
		return false, err
	}
	return false, e.hook("available")
}

func (e *Engine) setStep(ctx context.Context, id int64, step string) error {
	return e.Store.Q().SetAcquisitionImportStep(ctx, db.SetAcquisitionImportStepParams{ImportStep: step, UpdatedAt: e.Store.Now(), ID: id})
}

// stepImport runs the next import step of an available acquisition. The
// order is the upgrade sequence: the replacement is confirmed available
// (it is, to be here), its files are identified, the links are retargeted
// and the manifest persisted, the media server is told, and only then is
// what it replaced retired, and only when nothing references it any more.
// Each step is safe to repeat; import_step records how far it came.
func (e *Engine) stepImport(ctx context.Context, a db.Acquisition) (waiting bool, err error) {
	switch a.ImportStep {
	case "":
		if err := e.hook("before_import"); err != nil {
			return false, err
		}
		targets, err := resolveFolders(ctx, e.FS, contentDirs(a), e.mapTarget(ctx))
		if errors.Is(err, ErrNotReady) {
			return e.importWait(ctx, a, err)
		}
		if err != nil {
			return false, err
		}
		cands := e.decodeCandidates(a.Candidates)
		in := importer.AcquiredInput{AcquisitionID: a.ID, InfoHash: a.InfoHash}
		claims, err := e.Store.Q().ListAcquisitionEpisodes(ctx, a.ID)
		if err != nil {
			return false, err
		}
		in.Context = &identify.Context{AID: int(a.AnidbAid), Wanted: refsOf(claims)}
		if int(a.CandidateIndex) < len(cands) {
			c := cands[a.CandidateIndex]
			score := e.importScore(ctx, a, c, targets)
			in.Score, in.SeaDex = &score, c.SeaDex
			in.Attrs, _ = json.Marshal(c.Attrs)
		}
		for _, t := range targets {
			in.Files = append(in.Files, importer.AcquiredFile{Path: t.Path, Size: t.Size})
		}
		in.Manifest, in.BySize = e.manifestFor(ctx, a)
		imp, err := e.Importer(ctx)
		if err != nil {
			return false, err
		}
		rep, err := imp.ImportAcquired(ctx, in)
		if errors.Is(err, importer.ErrUnmappedTarget) {
			// A configuration problem a retry cannot fix: the mount the
			// files live on is not a storage root, or its path is not
			// mapped.
			return false, e.move(ctx, &a, StFailed, "target_outside_storage_roots",
				map[string]any{"error": "the files are under no storage root; add the mount as a storage root or map its path with import.path_map"})
		}
		if err != nil {
			return false, err
		}
		if err := e.scoreSiblings(ctx, a, rep); err != nil {
			return false, err
		}
		identified, review := 0, 0
		for _, as := range rep.Assets {
			if as.Status == identify.StatusAuto || as.Status == identify.StatusConfirmed {
				identified++
			} else {
				review++
			}
		}
		if err := e.setStep(ctx, a.ID, stepImported); err != nil {
			return false, err
		}
		if err := e.Store.Emit(ctx, e.Store.Q(), "acquisition.imported", map[string]any{"acquisition_id": a.ID, "aid": a.AnidbAid, "assets": len(rep.Assets),
			"identified": identified, "review": review}); err != nil {
			return false, err
		}
		return false, e.hook("after_import")
	case stepImported:
		if e.Publish != nil && e.PublishAuto != nil && e.PublishAuto(ctx) {
			if err := e.Publish(ctx); err != nil {
				return false, err
			}
		}
		if err := e.hook("after_publish_apply"); err != nil {
			return false, err
		}
		if err := e.setStep(ctx, a.ID, stepPublished); err != nil {
			return false, err
		}
		return false, e.hook("after_publish")
	case stepPublished:
		if e.Notify != nil {
			targets, err := e.assetTargets(ctx, a.ID)
			if err != nil {
				return false, err
			}
			if err := e.Notify(ctx, targets); err != nil {
				return false, err
			}
		}
		if err := e.setStep(ctx, a.ID, stepNotified); err != nil {
			return false, err
		}
		return false, e.hook("after_notify")
	case stepNotified:
		if err := e.settle(ctx, int(a.AnidbAid)); err != nil {
			return false, err
		}
		if err := e.setStep(ctx, a.ID, stepSettled); err != nil {
			return false, err
		}
		return false, e.hook("settled")
	}
	return false, nil
}

// importWait keeps an available acquisition whose files stopped resolving
// between the poll and the import waiting, with the reason where a person
// sees it, until the resolve deadline counted from the completion: then it
// fails with cause unresolvable, and a person can retry it. The candidate
// is not blocklisted: its files did resolve once, so the mount is the
// likelier cause.
func (e *Engine) importWait(ctx context.Context, a db.Acquisition, cause error) (bool, error) {
	why := fmt.Sprintf("its files no longer resolve on the mount (%v); check the mount", cause)
	if err := e.Store.Q().SetAcquisitionWaitReason(ctx, db.SetAcquisitionWaitReasonParams{Reason: why, ID: a.ID}); err != nil {
		return false, err
	}
	at, perr := store.ParseTime(a.CompleteAt)
	if e.Settings.ResolveTimeout <= 0 || perr != nil || e.Store.Clock().Sub(at) < e.Settings.ResolveTimeout {
		return true, nil
	}
	err := e.move(ctx, &a, StFailed, CauseUnresolvable, map[string]any{"error": why})
	e.afterFailure(ctx, a.ID)
	return false, err
}

// manifestFor gathers the manifest evidence for the files of an
// acquisition: SeaDex's file lists for the anime and, when the external
// index is on and the acquisition has an info hash, its file list for the
// torrent. byName matches a file by base name and exact size; bySize lists
// every catalogue file of exactly a size, whatever its name, for a file
// whose own name is obfuscated (usually a usenet release). SeaDex's lists
// are searched by size regardless of info hash, because a usenet
// acquisition has none and an obfuscated upload is usually a byte-identical
// copy of a listed torrent; the importer accepts a size match only when it
// is unique and one-to-one (importer.AcquiredInput.BySize).
func (e *Engine) manifestFor(ctx context.Context, a db.Acquisition) (byName func(name string, size int64) []identify.ManifestEntry, bySize func(size int64) []identify.ManifestEntry) {
	var listing seadex.Listing
	haveListing := false
	if e.SeaDex != nil {
		listing, haveListing = e.SeaDex(ctx, int(a.AnidbAid))
	}
	var tor *extindex.Torrent
	if e.ExtIndex != nil && a.InfoHash != "" {
		tor = e.ExtIndex(ctx, a.InfoHash)
	}
	if !haveListing && tor == nil {
		return nil, nil
	}
	byName = func(name string, size int64) []identify.ManifestEntry {
		var out []identify.ManifestEntry
		if haveListing {
			out = append(out, listing.Manifest(a.InfoHash, name, size)...)
		}
		if tor != nil {
			out = append(out, tor.Manifest(name, size)...)
		}
		return out
	}
	bySize = func(size int64) []identify.ManifestEntry {
		var out []identify.ManifestEntry
		if haveListing {
			out = append(out, listing.BySize(size)...)
		}
		if tor != nil {
			out = append(out, tor.BySize(size)...)
		}
		return out
	}
	return byName, bySize
}

// importScore scores the release of an import again, as the search did but
// under the profile as it is now. The score stored with the candidate may be
// from before an edit of the profile, or from an older version, and
// scoreSiblings puts the rivals on today's scale.
func (e *Engine) importScore(ctx context.Context, a db.Acquisition, c Candidate, targets []Target) int64 {
	names := []string{c.Title}
	if c.SeaDex != "" && len(targets) > 0 {
		// A SeaDex pick was described from its largest file (seadexOverlay).
		largest := slices.MaxFunc(targets, func(x, y Target) int { return cmp.Compare(x.Size, y.Size) })
		names = append(names, path.Base(largest.Path))
	}
	d := quality.Evaluate(e.profileOf(ctx, a.ProfileID), quality.Candidate{Key: c.Key, Title: c.Title, MatchTitles: names, Attrs: c.Attrs, Size: c.Size,
		Indexer: c.Indexer, Coverage: c.Coverage, SeaDex: c.SeaDex, SeaDexListed: c.SeaDexListed})
	return int64(d.Score)
}

// scoreSiblings scores the other assets of the episodes this acquisition
// covers under the same profile, as the search that chose the release did.
// The library planner prefers the higher score when both assets have one, so
// the asset that was just judged better must meet a rival scored on the same
// scale; a stored score may be from another profile or an older version.
func (e *Engine) scoreSiblings(ctx context.Context, a db.Acquisition, rep importer.AcquiredReport) error {
	p := e.profileOf(ctx, a.ProfileID)
	listing, _ := e.listing(ctx, int(a.AnidbAid), p)
	q := e.Store.Q()
	rows, err := q.ListEpisodeAssets(ctx, sql.NullInt64{Int64: a.AnidbAid, Valid: true})
	if err != nil {
		return err
	}
	covered := map[domain.EpisodeRef]bool{}
	for _, as := range rep.Assets {
		for _, ref := range as.Refs {
			covered[ref] = true
		}
	}
	done := map[int64]bool{}
	for _, r := range rows {
		ref := domain.EpisodeRef{AID: int(a.AnidbAid), Kind: domain.EpKind(r.Kind), Number: int(r.Number)}
		own := r.AcquisitionID.Valid && r.AcquisitionID.Int64 == a.ID
		if !covered[ref] || own && r.QualityScore.Valid || done[r.AssetID] {
			continue
		}
		done[r.AssetID] = true
		attrs, mark := attrsOfAsset(r.Release, r.IdentHints)
		if mark == "" && listing.Listed() {
			mark = listing.Mark(r.InfoHash, []seadex.File{{Name: path.Base(r.RelPath), Length: r.Size}})
		}
		ex := quality.EvaluateExisting(p, r.AssetID, attrs, assetNames(r.RelPath), mark, listing.Listed(), r.Manual != 0)
		if err := q.SetAssetQualityScore(ctx, db.SetAssetQualityScoreParams{QualityScore: sql.NullInt64{Int64: int64(ex.Score), Valid: true}, ID: r.AssetID}); err != nil {
			return err
		}
	}
	return nil
}

// rootsByID returns every storage root by its ID.
func rootsByID(ctx context.Context, q *db.Queries) (map[int64]db.StorageRoot, error) {
	roots, err := q.ListStorageRoots(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int64]db.StorageRoot{}
	for _, r := range roots {
		out[r.ID] = r
	}
	return out, nil
}

// assetTargets returns the content paths of an acquisition's assets in the
// media server's namespace: what published links point at.
func (e *Engine) assetTargets(ctx context.Context, acquisitionID int64) ([]string, error) {
	q := e.Store.Q()
	assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: acquisitionID, Valid: true})
	if err != nil {
		return nil, err
	}
	rootOf, err := rootsByID(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, as := range assets {
		out = append(out, importer.MediaPath(rootOf[as.StorageRootID], as.RelPath))
	}
	return out, nil
}

// referenced reports whether anything still depends on an acquisition: a
// published link that points at one of its files, an episode for which one
// of its files is the only present asset, or another acquisition that
// holds the same release.
func (e *Engine) referenced(ctx context.Context, a db.Acquisition) (bool, string, error) {
	q := e.Store.Q()
	assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
	if err != nil {
		return false, "", err
	}
	if len(assets) == 0 {
		// Its files may have moved to another acquisition of the same
		// release (a re-grab after they went missing): that one holds the
		// content at the backend now.
		return e.sameReleaseLive(ctx, a)
	}
	rootOf, err := rootsByID(ctx, q)
	if err != nil {
		return false, "", err
	}
	mine := map[int64]bool{}
	for _, as := range assets {
		mine[as.ID] = true
	}
	all, err := q.ListEpisodeAssets(ctx, sql.NullInt64{Int64: a.AnidbAid, Valid: true})
	if err != nil {
		return false, "", err
	}
	others := map[domain.EpisodeRef]bool{}
	for _, r := range all {
		if !mine[r.AssetID] && r.State != importer.StateMissing {
			others[domain.EpisodeRef{AID: int(a.AnidbAid), Kind: domain.EpKind(r.Kind), Number: int(r.Number)}] = true
		}
	}
	for _, as := range assets {
		if as.State == importer.StateRetired {
			continue
		}
		n, err := q.CountPublishedLinksTo(ctx, importer.MediaPath(rootOf[as.StorageRootID], as.RelPath))
		if err != nil {
			return false, "", err
		}
		if n > 0 {
			return true, "a published link points at " + path.Base(as.RelPath), nil
		}
		eps, err := q.ListAssetEpisodesOf(ctx, as.ID)
		if err != nil {
			return false, "", err
		}
		for _, ep := range eps {
			ref := domain.EpisodeRef{AID: int(ep.AnidbAid.Int64), Kind: domain.EpKind(ep.Kind), Number: int(ep.Number)}
			if ref.AID != int(a.AnidbAid) || !others[ref] {
				return true, fmt.Sprintf("it holds the only asset of episode %s", ref.Label()), nil
			}
		}
	}
	return e.sameReleaseLive(ctx, a)
}

// sameReleaseLive reports whether another live acquisition holds the same
// release as a.
func (e *Engine) sameReleaseLive(ctx context.Context, a db.Acquisition) (bool, string, error) {
	if a.InfoHash == "" {
		return false, "", nil
	}
	other, err := e.Store.Q().GetLiveAcquisitionByHash(ctx, a.InfoHash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, "", nil
	case err != nil:
		return false, "", err
	case other.ID != a.ID:
		return true, fmt.Sprintf("acquisition %d holds the same release", other.ID), nil
	}
	return false, "", nil
}

// settle decides the fate of every acquisition of an anime that waits for a
// replacement. While an acquisition for one of its episodes is still in
// flight it keeps waiting. Otherwise it is retired when nothing references
// it, and goes back to available when something does.
func (e *Engine) settle(ctx context.Context, aid int) error {
	q := e.Store.Q()
	list, err := q.ListAcquisitionsOfAnime(ctx, int64(aid))
	if err != nil {
		return err
	}
	flying, err := q.ListInFlightEpisodes(ctx, int64(aid))
	if err != nil {
		return err
	}
	inFlight := map[domain.EpisodeRef]bool{}
	for _, f := range flying {
		inFlight[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(f.Kind), Number: int(f.Number)}] = true
	}
	// An acquisition that is available and not yet settled is a
	// replacement that has not finished importing.
	importing := map[domain.EpisodeRef]bool{}
	for _, a := range list {
		if a.State == StAvailable && a.ImportStep != stepNotified && a.ImportStep != stepSettled {
			eps, err := q.ListAcquisitionEpisodes(ctx, a.ID)
			if err != nil {
				return err
			}
			for _, ref := range refsOf(eps) {
				importing[ref] = true
			}
		}
	}
	for _, a := range list {
		if a.State != StReplacementPending {
			continue
		}
		assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
		if err != nil {
			return err
		}
		wait := false
		for _, as := range assets {
			eps, err := q.ListAssetEpisodesOf(ctx, as.ID)
			if err != nil {
				return err
			}
			for _, ep := range eps {
				ref := domain.EpisodeRef{AID: int(ep.AnidbAid.Int64), Kind: domain.EpKind(ep.Kind), Number: int(ep.Number)}
				wait = wait || inFlight[ref] || importing[ref]
			}
		}
		if wait {
			continue
		}
		ref, why, err := e.referenced(ctx, a)
		if err != nil {
			return err
		}
		if ref {
			if err := e.move(ctx, &a, StAvailable, "still_referenced", map[string]any{"why": why}); err != nil && !errors.Is(err, ErrStale) {
				return err
			}
			continue
		}
		if err := e.retire(ctx, a, "replaced_and_unreferenced"); err != nil && !errors.Is(err, ErrStale) {
			return err
		}
	}
	return e.runRemovals(ctx)
}

// retire ends an acquisition nothing references: its state becomes retired
// and its assets are retired with it. Whether the backend is then asked to
// delete the content is a separate, audited decision: only for a managed
// acquisition, only with acquire.remove_replaced on, and always through the
// backend's API. Kura never removes anything under a mount itself.
func (e *Engine) retire(ctx context.Context, a db.Acquisition, cause string) error {
	remove, why := false, ""
	switch {
	case a.Ownership != Managed:
		why = "the acquisition is external; Kura only reads it"
	case !e.Settings.RemoveReplaced:
		why = "acquire.remove_replaced is off"
	case !a.BackendID.Valid || a.JobID == "":
		why = "there is no backend job to remove"
	default:
		remove = true
	}
	backendName := ""
	if a.BackendID.Valid {
		if row, err := e.Store.Q().GetBackend(ctx, a.BackendID.Int64); err == nil {
			backendName = row.Name
		}
	}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		detail := map[string]any{"content": "kept at the backend", "why": why}
		if remove {
			detail = map[string]any{"content": "removal requested from the backend"}
		}
		if err := e.transition(ctx, q, &a, StRetired, cause, detail); err != nil {
			return err
		}
		if _, err := e.retireAssets(ctx, q, a.ID); err != nil {
			return err
		}
		if remove {
			// The intent is written with the retirement. The call itself
			// follows, and is repeated after a restart until it has an
			// outcome.
			return e.audit(ctx, q, a, backendName, "remove", cause, "requested", "")
		}
		return nil
	})
}

// runRemovals performs every removal that was requested and has no outcome
// yet. The removal of a replaced acquisition needs acquire.remove_replaced;
// one a person asked for (Remove) does not, and is held back while a
// published link or another library item still uses the content.
func (e *Engine) runRemovals(ctx context.Context) error {
	pending, err := e.Store.Q().ListPendingBackendAudit(ctx)
	if err != nil {
		return err
	}
	for _, p := range pending {
		if p.Action != "remove" || !p.AcquisitionID.Valid {
			continue
		}
		a, err := e.Store.Q().GetAcquisition(ctx, p.AcquisitionID.Int64)
		if err != nil {
			continue
		}
		outcome, errText := "ok", ""
		explicit := a.State == StRetired && e.removedByPerson(ctx, a.ID)
		switch {
		case a.State != StRetired || a.Ownership != Managed || (!explicit && !e.Settings.RemoveReplaced):
			outcome, errText = "refused", "the acquisition is not a retired managed one, or acquire.remove_replaced was turned off"
		default:
			if ref, why, rerr := e.referenced(ctx, a); rerr != nil {
				return rerr
			} else if ref {
				outcome, errText = "refused", "referenced again: "+why
				break
			}
			if explicit {
				if used, why, rerr := e.stillUsed(ctx, a); rerr != nil {
					return rerr
				} else if used {
					outcome, errText = "refused", why
					break
				}
			}
			b, cfg, berr := e.Backend(ctx, a.BackendID.Int64)
			if berr != nil {
				outcome, errText = "error", berr.Error()
				break
			}
			switch rerr := b.Remove(ctx, JobID(a.JobID), cfg.Category); {
			case explicit && errors.Is(rerr, ErrNotFound):
				// Cancelled a moment ago, or deleted there by hand: gone
				// is what was asked for.
				errText = "the backend no longer holds the job: " + rerr.Error()
			case rerr != nil:
				outcome, errText = "error", rerr.Error()
			}
		}
		if err := e.audit(ctx, e.Store.Q(), a, p.Backend, "remove", p.Reason, outcome, errText); err != nil {
			return err
		}
	}
	return nil
}

// Cancel stops an acquisition that is on its way. A managed job that a
// backend already holds is cancelled there through the API, with an audit
// row before and after.
func (e *Engine) Cancel(ctx context.Context, id int64, reason string) error {
	a, err := e.Store.Q().GetAcquisition(ctx, id)
	if err != nil {
		return err
	}
	if !InFlight(a.State) && a.State != StAuthFailure {
		return fmt.Errorf("%w: it is %s", ErrNotAllowed, a.State)
	}
	if _, err := e.cancelAtBackend(ctx, a, reason); err != nil {
		return err
	}
	if err := e.move(ctx, &a, StFailed, "cancelled", map[string]any{"reason": reason}); err != nil {
		return err
	}
	return e.settle(ctx, int(a.AnidbAid))
}

// Retry puts a failed acquisition back to pending, from its first
// candidate. It fails with ErrDuplicate when another acquisition has taken
// one of its episodes in the meantime.
func (e *Engine) Retry(ctx context.Context, id int64) error {
	a, err := e.Store.Q().GetAcquisition(ctx, id)
	if err != nil {
		return err
	}
	if a.State != StFailed {
		return fmt.Errorf("%w: only a failed acquisition can be retried; it is %s", ErrNotAllowed, a.State)
	}
	cands := e.decodeCandidates(a.Candidates)
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.ResetAcquisition(ctx, db.ResetAcquisitionParams{UpdatedAt: e.Store.Now(), ID: a.ID}); err != nil {
			return err
		}
		title, score := a.Title, a.Score
		if len(cands) > 0 {
			title, score = cands[0].Shown(), int64(cands[0].Score)
		}
		if err := q.SetAcquisitionCandidate(ctx, db.SetAcquisitionCandidateParams{InfoHash: "", Title: title, Score: score, UpdatedAt: e.Store.Now(), ID: a.ID}); err != nil {
			return err
		}
		return e.transition(ctx, q, &a, StPending, "retry", nil)
	})
	if err != nil {
		return err
	}
	e.wake(ctx, id)
	return nil
}

// Blocklist puts the acquisition's current release on the blocklist until a
// person removes it, and cancels the acquisition when it is still on its
// way.
func (e *Engine) Blocklist(ctx context.Context, id int64, reason string) error {
	a, err := e.Store.Q().GetAcquisition(ctx, id)
	if err != nil {
		return err
	}
	cands := e.decodeCandidates(a.Candidates)
	if int(a.CandidateIndex) >= len(cands) {
		return fmt.Errorf("%w: it has no release to blocklist", ErrNotAllowed)
	}
	if reason == "" {
		reason = "blocklisted by a person"
	}
	if err := e.Store.Tx(ctx, func(q *db.Queries) error { return e.block(ctx, q, cands[a.CandidateIndex], a.ID, "manual", reason, 0) }); err != nil {
		return err
	}
	if InFlight(a.State) {
		return e.Cancel(ctx, id, reason)
	}
	return nil
}

// AddManual records a directory of a manual backend as an external
// acquisition, to be imported like any other. Kura only reads it.
func (e *Engine) AddManual(ctx context.Context, backendID int64, dir string, aid int) (int64, error) {
	b, cfg, err := e.Backend(ctx, backendID)
	if err != nil {
		return 0, err
	}
	if b.Kind() != KindManual {
		return 0, fmt.Errorf("%w: only a manual backend takes a directory", ErrNotAllowed)
	}
	dir = path.Clean("/" + dir)[1:]
	if dir == "" || dir == "." {
		return 0, fmt.Errorf("%w: the directory is empty", ErrNotAllowed)
	}
	full := path.Join(cfg.DownloadDir, dir)
	targets, err := ResolveFolder(ctx, e.FS, full, e.mapTarget(ctx))
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrNotAllowed, err)
	}
	if len(targets) == 0 {
		return 0, fmt.Errorf("%w: the directory holds no media file", ErrNotAllowed)
	}
	var id int64
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		now := e.Store.Now()
		var err error
		id, err = q.InsertAcquisition(ctx, db.InsertAcquisitionParams{AnidbAid: int64(aid), BackendID: sql.NullInt64{Int64: backendID, Valid: true}, Ownership: External,
			State: StSubmitted, Protocol: ProtoManual, JobID: dir, Title: path.Base(dir), Candidates: "[]", Action: "manual", ContentPath: full, CreatedAt: now, UpdatedAt: now})
		if err != nil {
			return err
		}
		if err := q.InsertAcquisitionHistory(ctx, db.InsertAcquisitionHistoryParams{AcquisitionID: id, Ts: now, FromState: "", ToState: StSubmitted,
			Cause: "manual directory added by a person", Detail: "{}"}); err != nil {
			return err
		}
		return e.Store.Emit(ctx, q, "acquisition.transition", map[string]any{"acquisition_id": id, "aid": aid, "from": "", "to": StSubmitted,
			"cause": "manual directory", "title": path.Base(dir)})
	})
	if err != nil {
		return 0, err
	}
	e.wake(ctx, id)
	return id, nil
}

// Active lists the acquisitions that Advance still has work for.
func (e *Engine) Active(ctx context.Context) ([]int64, error) {
	rows, err := e.Store.Q().ListActiveAcquisitions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out, nil
}

// NoteError records that an Advance run of an acquisition ended in an
// error. Errors are retried by the job that called Advance; this is the
// bound on that: after Settings.MaxErrors of them an acquisition that is
// still on its way fails with the last error, where a person can see it and
// retry it.
func (e *Engine) NoteError(ctx context.Context, id int64, cause error) error {
	e.Settings.defaults()
	text := cause.Error()
	if len(text) > 500 {
		text = text[:500]
	}
	if errors.Is(cause, ErrUnavailable) || errors.Is(cause, ErrBusy) {
		// A backend that holds the job and cannot be reached, or is busy,
		// says nothing about the job: an outage must not fail every
		// acquisition it holds. The error is shown, and not counted.
		a, err := e.Store.Q().GetAcquisition(ctx, id)
		if err != nil {
			return err
		}
		switch a.State {
		case StSubmitted, StProcessing, StAvailable:
			return e.Store.Q().SetAcquisitionWaitReason(ctx, db.SetAcquisitionWaitReasonParams{Reason: text, ID: id})
		}
	}
	n, err := e.Store.Q().NoteAcquisitionError(ctx, db.NoteAcquisitionErrorParams{LastError: text, UpdatedAt: e.Store.Now(), ID: id})
	if err != nil || int(n) < e.Settings.MaxErrors {
		return err
	}
	a, err := e.Store.Q().GetAcquisition(ctx, id)
	if err != nil || !CanTransition(a.State, StFailed) {
		return err
	}
	if err := e.move(ctx, &a, StFailed, "too_many_errors", map[string]any{"errors": n, "error": text}); err != nil && !errors.Is(err, ErrStale) {
		return err
	}
	return e.settle(ctx, int(a.AnidbAid))
}

// CanSubmit reports whether any enabled backend takes submissions. Without
// one a search would only create acquisitions that fail at once.
func (e *Engine) CanSubmit(ctx context.Context) (bool, error) {
	rows, err := e.Store.Q().ListBackends(ctx)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if r.Enabled == 0 {
			continue
		}
		if b, _, err := e.Backend(ctx, r.ID); err == nil && b.Capabilities().Submit {
			return true, nil
		}
	}
	return false, nil
}
