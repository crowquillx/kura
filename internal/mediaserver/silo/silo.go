// Package silo is the Silo implementation of mediaserver.Notifier.
//
// The request shape was read from Silo's source at silo-server commit
// a78b690f137e (docs/scan-api.md and internal/apiv2/scan_controls.go). It
// has not been validated against a running Silo.
package silo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/mediaserver"
)

// Name is the integration name.
const Name = "silo"

const (
	scanPath         = "/api/v2/scan"
	capabilitiesPath = "/api/v2/scan/capabilities"
	userAgent        = "Kura (media-server client)"
	maxBody          = 64 << 10
)

// Client calls Silo's scan API.
type Client struct {
	BaseURL   string
	APIKey    string
	LibraryID string
	HTTP      *http.Client
	// Attempts is the number of tries per request (default 3). The wait
	// between tries starts at Backoff (default 500 ms), doubles, and is
	// capped at MaxBackoff (default 10 s).
	Attempts   int
	Backoff    time.Duration
	MaxBackoff time.Duration
	// OnAttempt, when set, is told about every HTTP request made.
	OnAttempt func(mediaserver.Attempt)
}

var _ mediaserver.Notifier = (*Client)(nil)

// New builds a client from a stored configuration.
func New(cfg mediaserver.Config, allowPrivate bool) *Client {
	return &Client{BaseURL: strings.TrimRight(cfg.BaseURL, "/"), APIKey: cfg.APIKey, LibraryID: cfg.LibraryID,
		HTTP: mediaserver.NewHTTPClient(allowPrivate, 30*time.Second)}
}

// Name implements mediaserver.Notifier.
func (c *Client) Name() string { return Name }

type scanRequest struct {
	// Silo's library IDs are decimal strings on the wire.
	LibraryID string `json:"library_id,omitempty"`
	Path      string `json:"path,omitempty"`
}

type scanResponse struct {
	Status    string `json:"status"`
	Mode      string `json:"mode"`
	LibraryID string `json:"library_id"`
}

// do sends one request with retries and returns the status and the first
// maxBody bytes of the answer.
func (c *Client) do(ctx context.Context, op, method, urlPath, scanDir string, body []byte) (status int, answer []byte, attempts int, err error) {
	if err := mediaserver.CheckURL(c.BaseURL); err != nil {
		return 0, nil, 0, &mediaserver.PermanentError{Err: err}
	}
	tries, wait, maxWait := c.Attempts, c.Backoff, c.MaxBackoff
	if tries <= 0 {
		tries = 3
	}
	if wait <= 0 {
		wait = 500 * time.Millisecond
	}
	if maxWait <= 0 {
		maxWait = 10 * time.Second
	}
	for n := 1; ; n++ {
		start := time.Now()
		status, answer, err = c.once(ctx, method, urlPath, body)
		ok := err == nil && status >= 200 && status < 300
		if c.OnAttempt != nil {
			a := mediaserver.Attempt{Integration: Name, Operation: op, Path: scanDir, Number: n, Status: status, OK: ok, Duration: time.Since(start)}
			if err != nil {
				a.Error = err.Error()
			}
			c.OnAttempt(a)
		}
		if ok {
			return status, answer, n, nil
		}
		if err == nil {
			err = fmt.Errorf("silo: %s %s: HTTP %d%s", method, urlPath, status, problemDetail(answer))
			// Only a server-side or rate-limit answer is worth another try.
			if status < 500 && status != http.StatusTooManyRequests {
				return status, answer, n, &mediaserver.PermanentError{Err: err}
			}
		} else if errors.Is(err, mediaserver.ErrBlockedAddress) {
			return 0, nil, n, &mediaserver.PermanentError{Err: err}
		}
		if n >= tries || ctx.Err() != nil {
			return status, answer, n, err
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return status, answer, n, ctx.Err()
		case <-t.C:
		}
		if wait *= 2; wait > maxWait {
			wait = maxWait
		}
	}
}

func (c *Client) once(ctx context.Context, method, urlPath string, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+urlPath, rd)
	if err != nil {
		return 0, nil, errors.New("silo: cannot build the request")
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("silo: %s %s: %w", method, urlPath, scrub(err))
	}
	defer res.Body.Close()
	buf := make([]byte, maxBody)
	n, _ := io.ReadFull(res.Body, buf)
	return res.StatusCode, buf[:n], nil
}

// scrub drops the URL from a transport error; the text that remains names
// the failure and not the destination's credentials or query.
func scrub(err error) error {
	var ue interface{ Unwrap() error }
	if errors.As(err, &ue) {
		if inner := ue.Unwrap(); inner != nil {
			return inner
		}
	}
	return err
}

// problemDetail extracts the title or detail of an RFC 9457 problem
// document, when the answer is one.
func problemDetail(b []byte) string {
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Type   string `json:"type"`
	}
	if json.Unmarshal(b, &p) != nil {
		return ""
	}
	for _, v := range []string{p.Detail, p.Title, p.Type} {
		if v != "" {
			if len(v) > 200 {
				v = v[:200]
			}
			return ": " + v
		}
	}
	return ""
}

// ScanDir sends POST /api/v2/scan with the directory as "path" and, when
// configured, the library as "library_id". Silo answers 202 and scans
// asynchronously; the directory must exist on the Silo side.
func (c *Client) ScanDir(ctx context.Context, dir string) (mediaserver.ScanResult, error) {
	out := mediaserver.ScanResult{Path: dir}
	body, err := json.Marshal(scanRequest{LibraryID: c.LibraryID, Path: dir})
	if err != nil {
		return out, err
	}
	_, answer, n, err := c.do(ctx, "scan", http.MethodPost, scanPath, dir, body)
	out.Attempts = n
	if err != nil {
		return out, err
	}
	var r scanResponse
	if json.Unmarshal(answer, &r) == nil {
		out.Mode, out.LibraryID = r.Mode, r.LibraryID
	}
	return out, nil
}

// Check calls GET /api/v2/scan/capabilities, which needs the same
// administrator credential as a scan and changes nothing.
func (c *Client) Check(ctx context.Context) (mediaserver.CheckResult, error) {
	one := *c
	one.Attempts = 1
	status, answer, _, err := one.do(ctx, "check", http.MethodGet, capabilitiesPath, "", nil)
	res := mediaserver.CheckResult{Status: status}
	if err != nil {
		res.Detail = err.Error()
		return res, nil
	}
	var capability struct {
		State string `json:"state"`
	}
	if json.Unmarshal(answer, &capability) != nil || capability.State == "" {
		res.Detail = "the answer is not Silo's scan capabilities document; check the base URL"
		return res, nil
	}
	res.State = capability.State
	res.OK = capability.State == "available"
	if !res.OK {
		res.Detail = "the server reports scan controls as " + capability.State
	}
	return res, nil
}
