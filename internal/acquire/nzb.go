package acquire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/store/db"
)

// Usenet grabs and obfuscated packs (ADR 0028).
//
// Kura fetches the NZB of a usenet candidate an indexer listed and uploads
// it to the backend (mode=addfile) instead of handing over the link
// (mode=addurl). Reading it first shows what the release holds: an NZB
// whose video files have scrambled names ("5f4dcc3b….mkv") is an
// obfuscated pack, whose files cannot be told apart once they arrive, so
// every one of them would go to review. search.obfuscated_packs decides
// what is done with one.

// Values of search.obfuscated_packs.
const (
	// ObfuscatedAvoid passes an obfuscated pack over for the next
	// candidate, and goes back to the best one only when every other
	// candidate failed (the last resort). The default.
	ObfuscatedAvoid = "avoid"
	// ObfuscatedAllow submits it like any other release.
	ObfuscatedAllow = "allow"
	// ObfuscatedReject never submits it.
	ObfuscatedReject = "reject"
)

// ObfuscatedPolicies lists the values of search.obfuscated_packs.
var ObfuscatedPolicies = []string{ObfuscatedAvoid, ObfuscatedAllow, ObfuscatedReject}

// Causes of the obfuscated-pack rule, as history and event causes.
const (
	CauseObfuscatedPack = "obfuscated_pack"        // a candidate passed over
	CauseLastResort     = "obfuscated_last_resort" // gone back to one, then submitted
)

// ObfuscatedVideos counts the video files of an NZB whose names are
// scrambled. A video file is one with a media container extension
// (importer.IsVideo); par2, nfo, sfv and archive members are not. A name
// is scrambled when the parser flags it Obfuscated: one run of 16 or more
// letters and digits with no separator, hexadecimal or mixed.
func ObfuscatedVideos(files []NZBFile) (videos, scrambled int) {
	for _, f := range files {
		base := path.Base(f.Name)
		if !importer.IsVideo(base) {
			continue
		}
		videos++
		for _, flag := range parse.Parse(base).Flags {
			if flag == "Obfuscated" {
				scrambled++
				break
			}
		}
	}
	return videos, scrambled
}

// ObfuscatedPack reports whether an NZB is an obfuscated pack: it names at
// least two video files, and at least two of them have scrambled names.
// One scrambled video file is not a pack: the release's own name says what
// it is. One scrambled file among named ones leaves one file for review,
// whose episode the others narrow down. An NZB of RAR, 7z or zip volumes
// only names no video file and is not a pack of this kind: the backend
// shows the members of an archive under their own names.
func ObfuscatedPack(files []NZBFile) bool {
	videos, scrambled := ObfuscatedVideos(files)
	return videos >= 2 && scrambled >= 2
}

// fetchedNZB is an NZB Kura fetched for a candidate.
type fetchedNZB struct {
	data       []byte
	meta       NZBMeta
	obfuscated bool
	scrambled  int
}

// indexerRow reads the Kura indexer row from a candidate's indexer_id:
// "7" for a direct indexer, "7:12" for indexer 12 behind Prowlarr row 7.
func indexerRow(indexerID string) (int64, bool) {
	head, _, _ := strings.Cut(indexerID, ":")
	id, err := strconv.ParseInt(head, 10, 64)
	return id, err == nil && id > 0
}

// nzbFor fetches and reads the NZB of a usenet candidate an indexer listed.
// It returns nil when there is nothing to fetch (a torrent, a handed-over
// file, a link a person handed over, an indexer that is no longer enabled)
// and when the fetch or the reading failed: the candidate then goes to the
// backend by its link, as before, so a grab is never lost to Kura's own
// fetch. A failure is an event, with no link in it. Only a cancelled
// context is an error.
func (e *Engine) nzbFor(ctx context.Context, a db.Acquisition, c Candidate) (*fetchedNZB, error) {
	if c.Protocol != release.Usenet || c.Upload != "" || c.DownloadURL == "" || e.Indexers == nil {
		return nil, nil
	}
	rowID, ok := indexerRow(c.IndexerID)
	if !ok {
		return nil, nil
	}
	clients, err := e.Indexers(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, e.nzbFailed(ctx, a, c, "unavailable", "the indexer clients could not be built")
	}
	var client *indexer.Client
	for _, cl := range clients {
		if cl.Config().ID == rowID {
			client = cl
		}
	}
	if client == nil {
		return nil, nil
	}
	data, err := client.Download(ctx, c.DownloadURL)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		code, text := "unavailable", "the indexer did not answer"
		var ie *indexer.Error
		if errors.As(err, &ie) {
			code, text = ie.Code, ie.Detail
		}
		return nil, e.nzbFailed(ctx, a, c, code, text)
	}
	meta, err := ParseNZB(data)
	if err != nil {
		// The parser's message can quote the answer; the event says only
		// what kind of failure it was.
		return nil, e.nzbFailed(ctx, a, c, "bad_response", "the answer is not a readable NZB")
	}
	_, scrambled := ObfuscatedVideos(meta.Posted)
	return &fetchedNZB{data: data, meta: meta, obfuscated: ObfuscatedPack(meta.Posted), scrambled: scrambled}, nil
}

// nzbFailed records a failed NZB fetch. text is built by Kura from status
// codes and never holds the link; a text that names the link anyway is
// replaced.
func (e *Engine) nzbFailed(ctx context.Context, a db.Acquisition, c Candidate, code, text string) error {
	if strings.Contains(text, c.DownloadURL) || strings.Contains(strings.ToLower(text), "apikey") {
		text = "the request failed"
	}
	e.log().Warn("NZB fetch failed; the backend gets the link instead", "acquisition_id", a.ID, "indexer", c.Indexer, "code", code, "error", text)
	return e.Store.Emit(ctx, e.Store.Q(), "acquisition.nzb_fetch_failed", map[string]any{"acquisition_id": a.ID, "indexer": c.Indexer,
		"candidate": c.Title, "code": code, "error": text})
}

// obfuscatedPolicy is search.obfuscated_packs as it applies to an
// acquisition: a person's grab (action manual) is allow.
func (e *Engine) obfuscatedPolicy(a db.Acquisition) string {
	if a.Action == "manual" {
		return ObfuscatedAllow
	}
	switch e.Settings.ObfuscatedPacks {
	case ObfuscatedAllow, ObfuscatedReject:
		return e.Settings.ObfuscatedPacks
	}
	return ObfuscatedAvoid
}

// lastResort returns the candidate an acquisition goes back to when it has
// run out of candidates: the best one it passed over as an obfuscated pack,
// under the policy avoid, once. -1 when there is none. a.Candidates must
// hold the outcome of the candidate just left.
func (e *Engine) lastResort(a db.Acquisition) int {
	if a.LastResort != 0 || e.obfuscatedPolicy(a) != ObfuscatedAvoid {
		return -1
	}
	var list []struct {
		Outcome *Outcome `json:"outcome"`
	}
	if json.Unmarshal([]byte(a.Candidates), &list) != nil {
		return -1
	}
	for i, c := range list {
		if c.Outcome != nil && c.Outcome.State == OutcomeObfuscated {
			return i
		}
	}
	return -1
}

// nzbFilesJSON is the stored form of an NZB's file list: '[]' for none.
func nzbFilesJSON(n *fetchedNZB) (files string, obfuscated int64, err error) {
	if n == nil {
		return "[]", 0, nil
	}
	if n.obfuscated {
		obfuscated = 1
	}
	if len(n.meta.Posted) == 0 {
		return "[]", obfuscated, nil
	}
	b, err := json.Marshal(n.meta.Posted)
	if err != nil {
		return "", 0, fmt.Errorf("encode the NZB's file list: %w", err)
	}
	return string(b), obfuscated, nil
}
