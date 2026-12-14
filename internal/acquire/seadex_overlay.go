package acquire

import (
	"fmt"
	"path"
	"strings"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/parse"
	"github.com/crowquillx/kura/internal/release"
	"github.com/crowquillx/kura/internal/seadex"
)

// ConfSeaDexRecord is the confidence of coverage read from the file list of
// a SeaDex torrent record that a search result matched by info hash: the
// record is curated and names every file.
const ConfSeaDexRecord = 0.95

// Reasons of a resolution that came from a SeaDex record.
const (
	ReasonSeaDexFiles = "seadex_file_list"  // the record's file names give the episodes
	ReasonSeaDexCount = "seadex_file_count" // they do not, but there is a video file per regular episode
)

const seadexSource = "SeaDex record"

// seadexOverlay describes a search result from the SeaDex torrent record
// with the same info hash instead of from what the indexer said about it.
//
// An indexer can list a torrent under a title, a size and a file count that
// belong to one arbitrary file of it: the debrid scraper feeds did, in the
// first live search, for the very release SeaDex names best. The info hash
// is still right, and the record lists every file by name and length, so:
// the size is the sum of the lengths, the file count is the record's, the
// coverage is the union of the episodes the video file names resolve to for
// this anime, and the attributes are parsed from the largest video file.
// When no file name gives an episode and there is at least one video file
// per regular episode, the coverage is every regular episode, assumed.
//
// rel is changed in place; its title, hash, magnet and download URL are
// kept, and DisplayTitle is set. ok is false, and nothing is changed, when
// the record gives no coverage.
func seadexOverlay(rel *release.Release, t seadex.Torrent, aid int, wanted []domain.EpisodeRef, ix *mapping.Index, titles *identify.TitleIndex) (indexer.Resolution, bool) {
	sc := &identify.Context{AID: aid, Wanted: wanted}
	var total int64
	var videos []seadex.File
	largest := -1
	for _, f := range t.Files {
		total += f.Length
		if !importer.IsVideo(f.Name) {
			continue
		}
		videos = append(videos, f)
		if largest < 0 || f.Length > videos[largest].Length {
			largest = len(videos) - 1
		}
	}
	if len(videos) == 0 {
		return indexer.Resolution{}, false
	}
	seen := map[domain.EpisodeRef]bool{}
	var coverage []domain.EpisodeRef
	named := 0
	for _, f := range videos {
		one := release.Release{Title: path.Base(f.Name), Size: f.Length, Files: 1, Protocol: rel.Protocol}
		one.Normalize()
		if strings.Contains(f.Name, "/") {
			// The folders of the torrent can carry what the file name lacks.
			one.Parsed = parse.ParsePath(f.Name)
		}
		r := indexer.Resolve(&one, sc, ix, titles)
		if r.Assumed || r.OffTarget {
			continue // one file is not a batch, and another anime's file is not ours
		}
		hit := false
		for _, ref := range r.Coverage {
			if ref.AID != aid {
				continue
			}
			hit = true
			if !seen[ref] {
				seen[ref] = true
				coverage = append(coverage, ref)
			}
		}
		if hit {
			named++
		}
	}
	rec, _ := ix.Anime(aid)
	last := rec.Last[domain.KindRegular]
	out := indexer.Resolution{AID: aid, Confidence: ConfSeaDexRecord, Reason: ReasonSeaDexFiles}
	what := "SeaDex's " + markOf(t) + " record"
	if t.Group != "" {
		what += " (" + t.Group + ")"
	}
	switch {
	case len(coverage) > 0:
		release.SortRefs(coverage)
		out.Summary = fmt.Sprintf("the info hash is that of %s, which lists %d files: %d of its %d video files name %d episode(s) of aid %d. The indexer's title, size and file count were not used",
			what, len(t.Files), named, len(videos), len(coverage), aid)
	case last > 0 && len(videos) >= last:
		for n := 1; n <= last; n++ {
			coverage = append(coverage, domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n})
		}
		out.Assumed, out.Reason = true, ReasonSeaDexCount
		out.Summary = fmt.Sprintf("the info hash is that of %s, which lists %d files: no file name gives an episode, but there are %d video files for %d regular episodes, so it is taken to hold them all. The indexer's title, size and file count were not used",
			what, len(t.Files), len(videos), last)
	default:
		return indexer.Resolution{}, false
	}
	out.Coverage = coverage

	rep := parse.Parse(path.Base(videos[largest].Name))
	a := release.FromParse(rep)
	if a.Group.Value == "" && t.Group != "" {
		a.Group = release.Str{Value: t.Group, Provenance: release.Declared, Source: seadexSource}
	}
	if t.DualAudio {
		a.DualAudio = release.Flag{Value: true, Provenance: release.Declared, Source: seadexSource}
		if !a.AudioLanguages.Provenance.Known() {
			a.AudioLanguages = release.List{Value: []string{"ja", "en"}, Provenance: release.Inferred, Source: "dual audio is taken to mean Japanese and English"}
		}
	}
	if len(videos) > 1 {
		a.Batch = release.Flag{Value: true, Provenance: release.Declared, Source: fmt.Sprintf("%s lists %d video files", seadexSource, len(videos))}
	}
	// What the indexer stated in structured fields is about the torrent,
	// not about the title it gave: it stays.
	if old := rel.Attrs.AudioLanguages; old.Provenance == release.Declared {
		a.AudioLanguages = old
	}
	if old := rel.Attrs.SubtitleLanguages; old.Provenance == release.Declared {
		a.SubtitleLanguages = old
	}
	name := rep.Title
	if name == "" && len(rec.Titles) > 0 {
		name = rec.Titles[0].Value
	}
	if g := a.Group.Value; g != "" {
		name = "[" + g + "] " + name
	}
	rel.DisplayTitle = fmt.Sprintf("%s (SeaDex %s, %d files)", strings.TrimSpace(name), markOf(t), len(t.Files))
	rel.FileName = path.Base(videos[largest].Name)
	rel.Attrs, rel.Size, rel.Files = a, total, len(t.Files)
	return out, true
}

func markOf(t seadex.Torrent) string {
	if t.IsBest {
		return seadex.MarkBest
	}
	return seadex.MarkAlt
}
