// Package netguard is the outbound HTTP rule shared by every client Kura
// has: the media server, indexers, download backends, SeaDex and the
// external index. It holds the address rule (which destinations may be
// dialled at all) and a small polite client: one request at a time per
// service with a minimum spacing, a capped response body, bounded retries
// with backoff that honour Retry-After, and errors that never contain the
// request URL, because an indexer URL carries its API key.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrBlockedAddress reports a connection refused by the outbound guard.
var ErrBlockedAddress = errors.New("destination address is not allowed")

// ErrBodyTooLarge reports a response larger than the client's cap.
var ErrBodyTooLarge = errors.New("response body is larger than the limit")

// CheckURL accepts only absolute http and https URLs with a host and without
// credentials, query or fragment.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("base_url is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("base_url must use http or https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("base_url needs a host")
	}
	if u.User != nil {
		return errors.New("base_url must not contain credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("base_url must not contain a query or a fragment")
	}
	return nil
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// AddressAllowed is the outbound address rule. Link-local addresses
// (169.254.0.0/16, which holds the cloud metadata endpoints, and fe80::/10)
// are always refused. With allowPrivate false, loopback, private, unique
// local, carrier-grade NAT, unspecified and multicast addresses are refused
// too.
func AddressAllowed(ip net.IP, allowPrivate bool) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if allowPrivate {
		return true
	}
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() || cgnat.Contains(ip))
}

// NewHTTPClient returns a client whose every connection passes
// AddressAllowed. The check runs on the address actually dialled, after name
// resolution, so a name that resolves to a refused address is refused too.
// Redirects are not followed: the request carries a credential.
func NewHTTPClient(allowPrivate bool, timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(strings.SplitN(host, "%", 2)[0])
		if ip == nil || !AddressAllowed(ip, allowPrivate) {
			return fmt.Errorf("%w: %s", ErrBlockedAddress, host)
		}
		return nil
	}}
	tr := &http.Transport{
		Proxy:                 nil, // a proxy would hide the destination from the guard
		DialContext:           d.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          4,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{Transport: tr, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Client is a polite client for one remote service.
type Client struct {
	// HTTP performs the requests; build it with NewHTTPClient.
	HTTP *http.Client
	// UserAgent is sent on every request.
	UserAgent string
	// MinInterval is the least time between the starts of two requests.
	MinInterval time.Duration
	// MaxBody caps a response body in bytes (default 8 MiB).
	MaxBody int64
	// Retries is how many times a request is repeated after a 429, a 5xx
	// or a transport error (default 2). Negative means none.
	Retries int
	// BackoffBase and BackoffCap bound the wait between attempts (defaults
	// 500 ms and 30 s). A Retry-After header replaces the computed wait and
	// is capped by BackoffCap as well.
	BackoffBase time.Duration
	BackoffCap  time.Duration
	// Sleep and Now are replaced by tests.
	Sleep func(ctx context.Context, d time.Duration) error
	Now   func() time.Time
	// OnAttempt, when set, is told the outcome of each attempt: the status
	// code, or 0 when no response arrived.
	OnAttempt func(status int, err error)

	mu   sync.Mutex
	next time.Time
}

// Response is a completed exchange. Body is the whole, size-capped body.
type Response struct {
	Status   int
	Header   http.Header
	Body     []byte
	Attempts int
}

// StatusError reports a response whose status the caller did not accept.
type StatusError struct {
	Status int
}

func (e *StatusError) Error() string { return fmt.Sprintf("unexpected HTTP status %d", e.Status) }

func (c *Client) defaults() (maxBody int64, retries int, base, limit time.Duration) {
	maxBody, retries, base, limit = c.MaxBody, c.Retries, c.BackoffBase, c.BackoffCap
	if maxBody <= 0 {
		maxBody = 8 << 20
	}
	if retries == 0 {
		retries = 2
	} else if retries < 0 {
		retries = 0
	}
	if base <= 0 {
		base = 500 * time.Millisecond
	}
	if limit <= 0 {
		limit = 30 * time.Second
	}
	return
}

// Clock returns the time, from Now when it is set.
func (c *Client) Clock() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Pause waits for d or until ctx ends, through Sleep when it is set.
func (c *Client) Pause(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// wait blocks until the rate limit allows the next request.
func (c *Client) wait(ctx context.Context) error {
	if c.MinInterval <= 0 {
		return ctx.Err()
	}
	c.mu.Lock()
	now := c.Clock()
	at := c.next
	if at.Before(now) {
		at = now
	}
	c.next = at.Add(c.MinInterval)
	c.mu.Unlock()
	return c.Pause(ctx, at.Sub(now))
}

// RetryAfter reads a Retry-After header: seconds, or an HTTP date.
func RetryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	// A number out of range parses as the largest one; both are cut to the
	// longest wait a Duration holds.
	if n, err := strconv.ParseInt(v, 10, 64); (err == nil || errors.Is(err, strconv.ErrRange)) && n >= 0 {
		return time.Duration(min(n, int64(math.MaxInt64/time.Second))) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d, true
		}
		return 0, true
	}
	return 0, false
}

// Sanitize removes the URL from a transport error. Go's client puts the full
// URL, query included, into the error text; an indexer URL holds an API key.
func Sanitize(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s request failed: %w", strings.ToLower(ue.Op), ue.Err)
	}
	return err
}

// Do sends the request build returns, as often as the retry rule allows.
// build is called once per attempt, so a body is rebuilt each time. A
// response with any status other than 429 and 5xx is returned to the caller
// as is; after the last attempt a 429 or 5xx is returned together with a
// *StatusError.
func (c *Client) Do(ctx context.Context, build func(ctx context.Context) (*http.Request, error)) (Response, error) {
	maxBody, retries, base, limit := c.defaults()
	var last Response
	var lastErr error
	for attempt := 0; ; attempt++ {
		if err := c.wait(ctx); err != nil {
			return last, err
		}
		req, err := build(ctx)
		if err != nil {
			return last, err
		}
		if c.UserAgent != "" && req.Header.Get("User-Agent") == "" {
			req.Header.Set("User-Agent", c.UserAgent)
		}
		wait := base << uint(min(attempt, 16))
		res, err := c.HTTP.Do(req)
		if err != nil {
			err = Sanitize(err)
			if c.OnAttempt != nil {
				c.OnAttempt(0, err)
			}
			lastErr = err
			if errors.Is(err, ErrBlockedAddress) || ctx.Err() != nil {
				return last, err
			}
		} else {
			body, rerr := io.ReadAll(io.LimitReader(res.Body, maxBody+1)) //kura:allow-content-io reads a size-capped HTTP response body, never a file
			res.Body.Close()
			last = Response{Status: res.StatusCode, Header: res.Header, Body: body, Attempts: attempt + 1}
			switch {
			case rerr != nil:
				lastErr = fmt.Errorf("read response: %w", Sanitize(rerr))
			case int64(len(body)) > maxBody:
				if c.OnAttempt != nil {
					c.OnAttempt(res.StatusCode, ErrBodyTooLarge)
				}
				return last, fmt.Errorf("%w (%d bytes)", ErrBodyTooLarge, maxBody)
			case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500:
				lastErr = &StatusError{Status: res.StatusCode}
				if d, ok := RetryAfter(res.Header, c.Clock()); ok {
					wait = d
				}
			default:
				if c.OnAttempt != nil {
					c.OnAttempt(res.StatusCode, nil)
				}
				return last, nil
			}
			if c.OnAttempt != nil {
				c.OnAttempt(res.StatusCode, lastErr)
			}
		}
		if attempt >= retries {
			return last, lastErr
		}
		if wait > limit {
			wait = limit
		}
		if err := c.Pause(ctx, wait); err != nil {
			return last, err
		}
	}
}

// JoinURL appends a path to a base URL that passed CheckURL.
func JoinURL(base, p string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(p, "/")
}
