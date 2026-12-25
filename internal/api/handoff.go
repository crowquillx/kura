package api

import (
	"encoding/base64"
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
)

// handoffMaxBody is the body limit of a hand-off: a file of
// acquire.MaxHandFile bytes in base64, and the JSON around it.
const handoffMaxBody = acquire.MaxHandFile/3*4 + 64<<10

type handoffInput struct {
	AID                    int                  `json:"aid"`
	Magnet                 string               `json:"magnet"`
	Torrent                string               `json:"torrent_base64"`
	NZBURL                 string               `json:"nzb_url"`
	NZB                    string               `json:"nzb_base64"`
	FileName               string               `json:"file_name"`
	Title                  string               `json:"title"`
	Episodes               *[]domain.EpisodeRef `json:"episodes"`
	DryRun                 bool                 `json:"dry_run"`
	OverrideOwnedElsewhere bool                 `json:"override_owned_elsewhere"`
}

// handleHandoff takes a release a person hands over for an anime: a magnet
// link, a .torrent, an NZB link or an .nzb. A dry run says what Kura reads
// in it; otherwise it becomes an acquisition that goes to a backend.
func (s *Server) handleHandoff(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in handoffInput
	if err := decode(r, &in); err != nil {
		return err
	}
	fields := map[string]string{}
	if in.AID <= 0 {
		fields["aid"] = "the AniDB anime ID is required"
	}
	sources := 0
	for _, v := range []string{in.Magnet, in.Torrent, in.NZBURL, in.NZB} {
		if v != "" {
			sources++
		}
	}
	if sources != 1 {
		fields["magnet"] = "give exactly one of magnet, torrent_base64, nzb_url and nzb_base64"
	}
	if utf8.RuneCountInString(in.Title) > 500 {
		fields["title"] = "at most 500 characters"
	}
	if utf8.RuneCountInString(in.FileName) > 500 {
		fields["file_name"] = "at most 500 characters"
	}
	h := acquire.HandoffInput{AID: in.AID, Magnet: in.Magnet, NZBURL: in.NZBURL, FileName: in.FileName, Title: in.Title,
		OverrideOwned: in.OverrideOwnedElsewhere, DryRun: in.DryRun}
	decodeFile := func(field, text string) []byte {
		if text == "" {
			return nil
		}
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil || len(b) == 0 {
			fields[field] = "standard base64 of the file"
			return nil
		}
		if len(b) > acquire.MaxHandFile {
			fields[field] = "at most 16 MiB"
			return nil
		}
		return b
	}
	h.TorrentFile = decodeFile("torrent_base64", in.Torrent)
	h.NZBFile = decodeFile("nzb_base64", in.NZB)
	if in.Episodes != nil {
		if len(*in.Episodes) > 5000 {
			fields["episodes"] = "at most 5000 episodes"
		}
		h.Episodes = *in.Episodes
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return err
	}
	res, err := e.Handoff(ctx, h)
	switch {
	case errors.Is(err, datasets.ErrNoActive):
		return errConflict("no_datasets", "no mapping dataset is loaded; a hand-off needs the anime's episodes")
	case errors.Is(err, acquire.ErrBadFile):
		field := "torrent_base64"
		if len(h.NZBFile) > 0 {
			field = "nzb_base64"
		}
		return errInvalid(map[string]string{field: err.Error()})
	case errors.Is(err, acquire.ErrNeedEpisodes):
		return &Error{Status: http.StatusUnprocessableEntity, Code: "need_episodes",
			Message: "the release's name names no episode of this anime; send the episodes it holds", Details: M{"fields": M{"episodes": "say which episodes the release holds"}, "handoff": res}}
	case errors.Is(err, acquire.ErrOwnedElsewhere):
		return &Error{Status: http.StatusConflict, Code: "owned_elsewhere",
			Message: "a reference library already holds this anime or its franchise; send override_owned_elsewhere: true to hand it over anyway",
			Details: M{"reason": err.Error(), "policy": s.app.OwnedPolicy(ctx), "override": "override_owned_elsewhere", "handoff": res}}
	case errors.Is(err, acquire.ErrDuplicate):
		return errConflict("already_in_flight", "an acquisition for one of these episodes is already under way")
	case errors.Is(err, acquire.ErrNotAllowed):
		return &Error{Status: http.StatusConflict, Code: "handoff_refused", Message: err.Error(), Details: M{"handoff": res}}
	case err != nil:
		return err
	}
	if in.DryRun {
		return writeJSON(w, http.StatusOK, res)
	}
	return writeJSON(w, http.StatusCreated, res)
}
