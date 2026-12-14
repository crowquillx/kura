package acquire

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/release"
)

// A hand-off is a release a person gives Kura directly, for an anime they
// name: a magnet link, a .torrent, an NZB link or an .nzb. It is judged
// like a one-result search (ownership, the library, the profile's score),
// becomes an ordinary acquisition with the person's episodes or the ones
// its name resolves to, and goes to a backend the usual way. Its files are
// identified with that anime and those episodes as the context, as every
// acquisition's are; whatever does not fit goes to review.

// Uploads keeps handed-over files by a reference the engine stores with the
// candidate.
type Uploads interface {
	Put(data []byte, ext string) (ref string, err error)
	Get(ref string) ([]byte, error)
}

// HandoffIndexer is the indexer name a hand-off's candidate carries.
const HandoffIndexer = "hand-off"

// ErrNeedEpisodes reports a hand-off whose episodes could not be read from
// its name: the person has to say which episodes it holds.
var ErrNeedEpisodes = errors.New("the release names no episode of this anime")

// HandoffInput is one hand-off. Exactly one of Magnet, TorrentFile, NZBURL
// and NZBFile is set.
type HandoffInput struct {
	AID         int
	Magnet      string
	TorrentFile []byte
	NZBURL      string
	NZBFile     []byte
	// FileName is the name of the uploaded file, a fallback for the title.
	FileName string
	// Title replaces the name the release states.
	Title string
	// Episodes, when set, are the episodes the release holds; otherwise
	// they are resolved from its name and size.
	Episodes      []domain.EpisodeRef
	OverrideOwned bool
	DryRun        bool
}

// HandoffResult describes a hand-off, and the acquisition it became unless
// it was a dry run.
type HandoffResult struct {
	Title        string              `json:"title"`
	Protocol     string              `json:"protocol"`
	InfoHash     string              `json:"info_hash"`
	Size         int64               `json:"size"`
	FileCount    int                 `json:"file_count"`
	Files        []File              `json:"files"`
	Private      bool                `json:"private"`
	Coverage     []domain.EpisodeRef `json:"coverage"`
	CoverageFrom string              `json:"coverage_from"` // "given", "name" or ""
	Resolution   indexer.Resolution  `json:"resolution"`
	Flags        []string            `json:"flags"`
	Decision     quality.Decision    `json:"decision"`
	Backends     []string            `json:"backends"`
	Warnings     []string            `json:"warnings"`
	// OwnedElsewhere is set when a reference library holds the anime.
	OwnedElsewhere *library.Ownership `json:"owned_elsewhere"`
	OwnedPolicy    string             `json:"owned_elsewhere_policy"`
	AcquisitionID  int64              `json:"acquisition_id,omitempty"`
}

// Handoff reads a release a person handed over and, unless DryRun is set,
// records it as an acquisition of the anime. It fails with ErrNotAllowed
// for something that cannot be acquired, ErrNeedEpisodes when the episodes
// are unknown, ErrBadFile for a file that cannot be read, and the errors of
// Grab (ErrDuplicate, ErrOwnedElsewhere).
func (e *Engine) Handoff(ctx context.Context, in HandoffInput) (HandoffResult, error) {
	res := HandoffResult{Files: []File{}, Coverage: []domain.EpisodeRef{}, Flags: []string{}, Backends: []string{}, Warnings: []string{}}
	sources := 0
	for _, set := range []bool{in.Magnet != "", len(in.TorrentFile) > 0, in.NZBURL != "", len(in.NZBFile) > 0} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		return res, fmt.Errorf("%w: give exactly one of a magnet link, a .torrent, an NZB link or an .nzb", ErrNotAllowed)
	}
	data, titles, err := e.Data(ctx)
	if err != nil {
		return res, err
	}
	rec, known := data.Index.Anime(in.AID)
	if !known {
		return res, fmt.Errorf("%w: the datasets do not know AniDB anime %d", ErrNotAllowed, in.AID)
	}

	rel := release.Release{Indexer: HandoffIndexer, IndexerID: HandoffIndexer, Leechers: -1}
	var upload []byte
	ext := ""
	fallback := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(path.Base(in.FileName), ".torrent"), ".nzb"))
	switch {
	case in.Magnet != "":
		m := strings.TrimSpace(in.Magnet)
		if !strings.HasPrefix(strings.ToLower(m), "magnet:?") || len(m) > 8192 {
			return res, fmt.Errorf("%w: not a magnet link", ErrNotAllowed)
		}
		rel.Protocol, rel.Magnet = release.Torrent, m
		rel.InfoHash = release.InfoHashFromMagnet(m)
		if rel.InfoHash == "" {
			return res, fmt.Errorf("%w: the magnet link has no BitTorrent v1 info hash (xt=urn:btih:…)", ErrNotAllowed)
		}
		if q, err := url.ParseQuery(m[len("magnet:?"):]); err == nil {
			rel.Title = cleanName(q.Get("dn"))
			if n, err := strconv.ParseInt(q.Get("xl"), 10, 64); err == nil && n > 0 {
				rel.Size = n
			}
		}
	case len(in.TorrentFile) > 0:
		t, err := ParseTorrent(in.TorrentFile)
		if err != nil {
			return res, err
		}
		rel.Protocol, rel.InfoHash, rel.Title, rel.Size, rel.Files = release.Torrent, t.InfoHash, t.Name, t.Size, t.FileCount
		rel.Magnet = t.Magnet()
		res.Files, res.Private = t.Files, t.Private
		upload, ext = in.TorrentFile, "torrent"
	case in.NZBURL != "":
		u, err := url.Parse(strings.TrimSpace(in.NZBURL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(in.NZBURL) > 4096 {
			return res, fmt.Errorf("%w: the NZB link must be an http or https address", ErrNotAllowed)
		}
		rel.Protocol, rel.DownloadURL = release.Usenet, u.String()
		if fallback == "" || fallback == "." {
			fallback = strings.TrimSuffix(path.Base(u.Path), ".nzb")
		}
	default:
		n, err := ParseNZB(in.NZBFile)
		if err != nil {
			return res, err
		}
		rel.Protocol, rel.Title, rel.Size, rel.Files = release.Usenet, n.Name, n.Size, n.FileCount
		res.Files = n.Files
		upload, ext = in.NZBFile, "nzb"
	}
	if t := cleanName(in.Title); t != "" {
		rel.Title = t
	}
	if rel.Title == "" && fallback != "" && fallback != "." && fallback != "/" {
		rel.Title = cleanName(fallback)
	}
	if rel.Title == "" {
		if rel.Protocol == release.Torrent && len(res.Files) == 1 {
			rel.Title = res.Files[0].Name
		} else {
			return res, fmt.Errorf("%w: the release states no name; give it a title", ErrNotAllowed)
		}
	}
	rel.Normalize()
	if len(upload) > 0 && e.Uploads == nil {
		return res, fmt.Errorf("%w: this server keeps no handed-over files", ErrNotAllowed)
	}
	res.Title, res.Protocol, res.InfoHash, res.Size, res.FileCount = rel.Title, rel.Protocol, rel.InfoHash, rel.Size, rel.Files
	if res.FileCount == 0 {
		res.FileCount = len(res.Files)
	}
	if res.Private {
		res.Warnings = append(res.Warnings, "The torrent is private: a debrid service may refuse it, and a client needs the tracker's passkey in it.")
	}

	// The profile of the anime's monitor when there is one.
	var monitorID, profileID int64
	if m, err := e.Store.Q().GetMonitorByAID(ctx, int64(in.AID)); err == nil {
		monitorID, profileID = m.ID, m.ProfileID
	} else if !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}
	p := e.profileOf(ctx, sql.NullInt64{Int64: profileID, Valid: profileID > 0})
	listing, _ := e.listing(ctx, in.AID, p)
	lib, err := e.library(ctx, in.AID, p, listing)
	if err != nil {
		return res, err
	}

	sc := &identify.Context{AID: in.AID}
	if e.Facts != nil {
		sc.Year, sc.Episodes = e.Facts(ctx, in.AID)
	}
	resolution := indexer.Resolve(&rel, sc, data.Index, titles)
	res.Resolution = resolution
	if resolution.AID != 0 && resolution.AID != in.AID {
		res.Warnings = append(res.Warnings, fmt.Sprintf("The name reads as AniDB anime %d, not %d: say which episodes of this anime it holds, or hand it to that anime.", resolution.AID, in.AID))
	}
	var coverage []domain.EpisodeRef
	switch {
	case len(in.Episodes) > 0:
		seen := map[domain.EpisodeRef]bool{}
		for _, ref := range in.Episodes {
			if ref.AID != in.AID || !domain.ValidKind(ref.Kind) || ref.Number < 1 || ref.Number > 100000 {
				return res, fmt.Errorf("%w: each episode needs this anime's aid, a kind and a number of 1 or more", ErrNotAllowed)
			}
			if !seen[ref] {
				seen[ref] = true
				coverage = append(coverage, ref)
			}
		}
		res.CoverageFrom = "given"
	default:
		for _, ref := range resolution.Coverage {
			if ref.AID == in.AID {
				coverage = append(coverage, ref)
			}
		}
		if len(coverage) > 0 {
			res.CoverageFrom = "name"
		}
	}
	coverage = release.SortRefs(coverage)
	if len(coverage) > 0 {
		res.Coverage = coverage
	}
	if last := rec.Last[domain.KindRegular]; last > 0 {
		for _, ref := range coverage {
			if ref.Kind == domain.KindRegular && ref.Number > last {
				res.Warnings = append(res.Warnings, fmt.Sprintf("Episode %d is beyond the %d regular episodes the datasets know.", ref.Number, last))
				break
			}
		}
	}

	// Judged like a one-result search: ownership, the library, the score.
	judged, err := e.Judge(ctx, in.AID, []indexer.Result{{Release: rel, Resolution: indexer.Resolution{Coverage: coverage, Confidence: 1, AID: in.AID}}}, coverage, p, lib)
	if err != nil {
		return res, err
	}
	res.OwnedElsewhere, res.OwnedPolicy = judged.OwnedElsewhere, judged.OwnedPolicy
	f := judged.Candidates[0]
	res.Decision = f.Decision
	for _, flag := range f.Flags {
		// A file is the payload of an .nzb hand-off; the profile is
		// advisory for a person's choice.
		if flag == "no_payload" || flag == "chosen" || flag == "low_confidence" {
			continue
		}
		res.Flags = append(res.Flags, flag)
	}
	for _, flag := range res.Flags {
		if flag == "in_library" {
			return res, fmt.Errorf("%w: this release is in the library, or on its way, already", ErrNotAllowed)
		}
	}
	rows, err := e.backendsFor(ctx, rel.Protocol, false, p)
	if err != nil {
		return res, err
	}
	for _, r := range rows {
		res.Backends = append(res.Backends, r.Name)
	}
	if len(rows) == 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("No enabled backend takes %s releases.", rel.Protocol))
		if !in.DryRun {
			return res, fmt.Errorf("%w: no enabled backend takes %s releases", ErrNotAllowed, rel.Protocol)
		}
	}
	if len(coverage) == 0 {
		if in.DryRun {
			return res, nil
		}
		return res, ErrNeedEpisodes
	}
	if in.DryRun {
		return res, nil
	}

	c := f.cand
	c.Indexer, c.IndexerID, c.Coverage, c.Confidence = HandoffIndexer, HandoffIndexer, coverage, 1
	if len(upload) > 0 {
		if c.Upload, err = e.Uploads.Put(upload, ext); err != nil {
			return res, fmt.Errorf("keep the handed-over file: %w", err)
		}
	}
	if _, err := c.payload(); err != nil {
		return res, fmt.Errorf("%w: %v", ErrNotAllowed, err)
	}
	grab := GrabInput{AID: in.AID, MonitorID: monitorID, ProfileID: profileID, Candidates: []Candidate{c}, Claims: coverage,
		Action: "manual", Cause: "handed over by a person", OverrideOwned: in.OverrideOwned}
	seen := map[int64]bool{}
	for _, ref := range coverage {
		if id, ok := lib.AcquisitionOf[ref]; ok && !seen[id] {
			seen[id] = true
			grab.Replaces = append(grab.Replaces, id)
		}
	}
	id, err := e.Grab(ctx, grab)
	if err != nil {
		return res, err
	}
	res.AcquisitionID = id
	return res, nil
}
