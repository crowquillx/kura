package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/app"
)

// aniListCallbackPath is the path of the OAuth callback under Prefix. The
// redirect URI an operator registers at AniList is the server's public
// origin followed by Prefix and this path.
const aniListCallbackPath = "/anilist/oauth/callback"

// aniListRedirectURI returns the callback address, or "" when the server
// was not told its public origin: without --base-url Kura cannot name an
// address AniList would send the browser back to.
func (s *Server) aniListRedirectURI() string {
	if s.cfg.BaseURL == "" {
		return ""
	}
	return strings.TrimRight(s.cfg.BaseURL, "/") + Prefix + aniListCallbackPath
}

func aniListError(err error) error {
	var bad *app.ErrInvalidAniList
	switch {
	case errors.As(err, &bad):
		return errInvalid(bad.Fields)
	case errors.Is(err, app.ErrAniListOutbound):
		return errConflict("outbound_unavailable", err.Error())
	case errors.Is(err, app.ErrAniListNotConfigured):
		return errConflict("anilist_not_configured", err.Error())
	case errors.Is(err, app.ErrAniListUnavailable):
		return errConflict("anilist_unavailable", err.Error())
	case errors.Is(err, app.ErrAniListNotConnected):
		return errConflict("anilist_not_connected", err.Error())
	case errors.Is(err, app.ErrAniListInboundOff):
		return errConflict("anilist_inbound_off", err.Error())
	case errors.Is(err, app.ErrSecretsLocked):
		return errConflict("secrets_locked", "the stored secrets are locked; the AniList client secret and token cannot be stored")
	case errors.Is(err, anilist.ErrUnauthorized):
		return errConflict("anilist_token_refused", "AniList refused the stored token; connect the account again")
	}
	return err
}

func (s *Server) aniListStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := s.app.AniListStatus(r.Context())
	if err != nil {
		return err
	}
	out := struct {
		app.AniListStatus
		// RedirectURI is what to register at AniList; null without
		// --base-url.
		RedirectURI *string `json:"redirect_uri"`
	}{AniListStatus: st}
	if uri := s.aniListRedirectURI(); uri != "" {
		out.RedirectURI = &uri
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetAniList(w http.ResponseWriter, r *http.Request) error {
	return s.aniListStatus(w, r)
}

func (s *Server) handlePutAniList(w http.ResponseWriter, r *http.Request) error {
	var in app.AniListInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if _, err := s.app.SetAniListSettings(r.Context(), in); err != nil {
		return aniListError(err)
	}
	s.app.Wake()
	return s.aniListStatus(w, r)
}

// handleAniListConnect starts the OAuth authorization-code flow and
// answers with the address at AniList to send the browser to.
func (s *Server) handleAniListConnect(w http.ResponseWriter, r *http.Request) error {
	if err := decodeOptional(r, &struct{}{}); err != nil {
		return err
	}
	redirect := s.aniListRedirectURI()
	if redirect == "" {
		return errConflict("base_url_required", "start the server with --base-url: the address AniList sends the browser back to is built from it")
	}
	link, expires, err := s.app.StartAniListConnect(r.Context(), redirect)
	if err != nil {
		return aniListError(err)
	}
	return writeJSON(w, http.StatusOK, M{"authorize_url": link, "redirect_uri": redirect, "expires_at": expires.UTC()})
}

// handleAniListCallback is where AniList sends the browser back to. It is
// a GET that changes state, so it is guarded twice: the browser must carry
// the administrator's session (a top-level navigation does), and the state
// must be the unused, unexpired one this server issued. The answer is a
// redirect to the settings page, which shows the outcome; the page never
// sees the code.
func (s *Server) handleAniListCallback(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	outcome := "connected"
	switch {
	case q.Get("error") != "":
		// The operator declined at AniList.
		outcome = "denied"
	default:
		if _, err := s.app.CompleteAniListConnect(r.Context(), q.Get("state"), q.Get("code")); err != nil {
			switch {
			case errors.Is(err, app.ErrAniListState):
				outcome = "bad_state"
			case errors.Is(err, anilist.ErrOAuth):
				outcome = "refused"
			case errors.Is(err, app.ErrAniListNotConfigured), errors.Is(err, app.ErrAniListUnavailable):
				outcome = "not_configured"
			default:
				outcome = "failed"
			}
			s.log.Warn("AniList authorization did not complete", "outcome", outcome, "error", err)
		} else {
			s.app.Wake()
		}
	}
	target := "/settings/anilist?" + url.Values{"anilist": {outcome}}.Encode()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target, http.StatusSeeOther)
	return nil
}

func (s *Server) handleAniListDisconnect(w http.ResponseWriter, r *http.Request) error {
	if err := decodeOptional(r, &struct{}{}); err != nil {
		return err
	}
	if err := s.app.DisconnectAniList(r.Context()); err != nil {
		return aniListError(err)
	}
	return s.aniListStatus(w, r)
}

// handleAniListSync runs a dry run in the request (one read of the lists
// from AniList, nothing written) or queues the sync job.
func (s *Server) handleAniListSync(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		DryRun bool `json:"dry_run"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if in.DryRun {
		rep, err := s.app.SyncAniList(ctx, true)
		if err != nil {
			if mapped := aniListError(err); mapped != err {
				return mapped
			}
			return errConflict("anilist_sync_failed", err.Error())
		}
		return writeJSON(w, http.StatusOK, rep)
	}
	st, err := s.app.AniListStatus(ctx)
	if err != nil {
		return err
	}
	if !st.Connected {
		return aniListError(app.ErrAniListNotConnected)
	}
	if !st.InboundEnabled {
		return aniListError(app.ErrAniListInboundOff)
	}
	id, created, err := s.app.EnqueueAniListSync(ctx)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, M{"job_id": id, "created": created})
}

func (s *Server) handleAniListEntries(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	var mapped *bool
	if v, ok, err := queryBool(r, "mapped"); err != nil {
		return err
	} else if ok {
		mapped = &v
	}
	list := r.URL.Query().Get("list")
	if list != "" && !app.ValidAniListListKey(list) {
		return errField("list", "a status in upper case, or custom:<name>")
	}
	rows, err := s.app.AniListEntries(r.Context(), mapped, list)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, p.envelope(slicePage(rows, p), len(rows)))
}

// handleAniListSuggestions lists sequels and prequels of monitored anime
// that Kura neither holds nor monitors, from stored AniList records.
func (s *Server) handleAniListSuggestions(w http.ResponseWriter, r *http.Request) error {
	list, err := s.app.AniListSuggestions(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"items": list, "total": len(list), "auto_monitor_sequels": s.app.SettingBool(r.Context(), app.SettingAniListAutoSequels)})
}
