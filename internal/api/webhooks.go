package api

import (
	"errors"
	"net/http"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/notify"
)

func webhookError(err error) error {
	var bad *app.ErrInvalidWebhook
	switch {
	case errors.As(err, &bad):
		return errInvalid(bad.Fields)
	case errors.Is(err, app.ErrNoSuchWebhook):
		return errNotFound("webhook")
	case errors.Is(err, app.ErrSecretsLocked):
		return errConflict("secrets_locked", "the stored secrets are locked; a webhook URL cannot be stored until the key file is back or the secrets were reset")
	}
	return err
}

func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request) error {
	hooks, err := s.app.Webhooks(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"items": hooks, "total": len(hooks)})
}

// handleWebhookKinds lists the kinds of message a webhook can filter on,
// with the coalescing window, the retry bound, the payload version and the
// formats (services) a webhook can have, with the fields each takes.
func (s *Server) handleWebhookKinds(w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, http.StatusOK, M{"items": notify.Kinds(), "total": len(notify.Kinds()), "payload_version": notify.Version,
		"formats": notify.Formats(), "services": notify.Specs(), "window_seconds": int(app.WebhookWindow.Seconds()),
		"max_attempts": notify.MaxAttempts, "signature_header": notify.SignatureHeader})
}

func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) error {
	var in app.WebhookInput
	if err := decode(r, &in); err != nil {
		return err
	}
	format := notify.FormatGeneric
	if in.Format != nil {
		format = *in.Format
	}
	if spec, ok := notify.SpecOf(format); ok && spec.URL != notify.Defaulted && (in.URL == nil || *in.URL == "") {
		return errField("url", "the address messages are sent to")
	}
	out, err := s.app.SaveWebhook(r.Context(), 0, in)
	if err != nil {
		return webhookError(err)
	}
	s.app.Wake()
	return writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleGetWebhook(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	out, err := s.app.GetWebhook(r.Context(), id)
	if err != nil {
		return webhookError(err)
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateWebhook(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var in app.WebhookInput
	if err := decode(r, &in); err != nil {
		return err
	}
	out, err := s.app.SaveWebhook(r.Context(), id, in)
	if err != nil {
		return webhookError(err)
	}
	s.app.Wake()
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if err := s.app.DeleteWebhook(r.Context(), id); err != nil {
		return webhookError(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleTestWebhook sends one test message now. A receiver that refuses it
// is a completed test with ok false, not an API error.
func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if err := decodeOptional(r, &struct{}{}); err != nil {
		return err
	}
	out, err := s.app.TestWebhook(r.Context(), id)
	if err != nil {
		return webhookError(err)
	}
	return writeJSON(w, http.StatusOK, out)
}

var deliveryStatuses = map[string]bool{"pending": true, "delivered": true, "failed": true}

func (s *Server) handleWebhookDeliveries(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	status := r.URL.Query().Get("status")
	if status != "" && !deliveryStatuses[status] {
		return errField("status", "one of pending, delivered, failed")
	}
	rows, total, err := s.app.WebhookDeliveries(r.Context(), id, status, p.Limit, p.Offset)
	if err != nil {
		return webhookError(err)
	}
	return writeJSON(w, http.StatusOK, p.envelope(rows, total))
}
