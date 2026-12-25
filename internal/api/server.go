// Package api is Kura's HTTP server: the REST API under /api/v1, the event
// stream, the metrics endpoint and the embedded web interface.
//
// Every route is declared once in Routes. The router, the authentication
// middleware, the OpenAPI parity test and the access tests all read that
// table, so a route cannot exist without an access rule.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/crowquillx/kura/internal/app"
)

// Prefix is the path prefix of API version 1.
const Prefix = "/api/v1"

const healthRoute = "GET " + Prefix + "/health"

// MaxBodyBytes is the largest request body accepted.
const MaxBodyBytes = 1 << 20

// Config configures a Server.
type Config struct {
	App *app.App
	Log *slog.Logger
	// TrustedProxies are the networks whose X-Forwarded-For and
	// X-Forwarded-Proto headers are believed. Empty means none.
	TrustedProxies []netip.Prefix
	// BaseURL is the public origin of the server ("https://kura.example").
	// When set, a browser request from that origin passes the CSRF check
	// even when the Host header differs.
	BaseURL string
	// SessionIdle and SessionAbsolute bound a session: it ends after this
	// long without a request, and this long after login whatever happens
	// (defaults 90 days and 365 days).
	SessionIdle     time.Duration
	SessionAbsolute time.Duration
	// Argon2 sets the password-hash cost. Zero means DefaultArgon2.
	Argon2 Argon2Params
	// Heartbeat is the interval of the SSE keep-alive comment (default 20 s).
	Heartbeat time.Duration
	// StreamWriteTimeout is how long one write to an event stream may take
	// before the client is dropped as too slow (default 15 s).
	StreamWriteTimeout time.Duration
	// UI is the built web interface. Nil means the embedded one.
	UI fs.FS
	// Version, Commit and BuildDate are reported by /health: the build's
	// version, the short hash of its commit and its build time in UTC.
	// The last two are "unknown" in a build that was not told them.
	Version, Commit, BuildDate string
	// AllowedHosts are the Host header values the server answers to, beyond
	// the loopback names and the host of BaseURL, which are always
	// accepted. An entry is a host name or an IP address, without a port;
	// "*" accepts every host and turns the check off. A request with
	// another Host is answered 421: this is the defence against DNS
	// rebinding.
	AllowedHosts []string
	// AllowIPHosts accepts every Host that is an IP address literal. A
	// rebinding attack needs a name the attacker controls, so an address
	// literal is not a way in; the server sets this when it listens on a
	// wildcard address and cannot name its own addresses.
	AllowIPHosts bool
	// SetupToken, when not empty, must accompany POST /setup unless the
	// request comes from the local network (loopback, private, link-local or
	// carrier-grade NAT addresses). It is the one-time token kura serve
	// prints at start-up while no user exists. Empty means no token is
	// asked for (the state of a server embedded in a test).
	SetupToken string
	// OnSetup, when set, is called once the administrator was created.
	OnSetup func()
}

// Server is the HTTP server.
type Server struct {
	cfg     Config
	app     *app.App
	log     *slog.Logger
	mux     *http.ServeMux
	routes  []Route
	hub     *hub
	metrics *httpMetrics
	limitIP *limiter
	limitID *limiter
	hashSem chan struct{}
	ui      fs.FS
	uiFiles map[string]*uiFile // the files of ui by name
	started time.Time
	streams atomic.Int64 // open event streams
	// assignPublishes counts the publishes an assignment of an
	// acquisition's files asked for; a test reads it.
	assignPublishes atomic.Int64
	hosts           hostPolicy
	// literals are the routes matched before the router (Route.Literal).
	literals []literalRoute
}

// Access is who may call a route.
type Access int

const (
	// Public routes need no credential.
	Public Access = iota
	// Authenticated routes need a session cookie or an API key.
	Authenticated
	// MetricsAccess is Authenticated unless the metrics.public setting is on.
	MetricsAccess
)

// Route is one API route. Path is relative to Prefix and uses net/http
// pattern syntax.
type Route struct {
	Method string
	Path   string
	Access Access
	// Stream marks a long-lived response that manages its own deadlines.
	Stream bool
	// Literal marks a route whose path has a fixed word where a sibling
	// route has a wildcard, in a way net/http's router refuses to register
	// beside it ("/anime/by-aid/{aid}" and "/anime/{id}/episodes" both
	// match "/anime/by-aid/episodes"). Such a route is matched by hand
	// before the router: the fixed word wins, and its wildcard takes
	// exactly one path segment.
	Literal bool
	// Scopes are the API key scopes that may call the route. A key without
	// scopes may call every route its access rule allows; a key with
	// scopes may call only the routes that name one of them.
	Scopes []string
	// QueryKey lets the route take an API key in ?api_key= when no header
	// carries one; authenticate accepts only a read:calendar key there.
	QueryKey bool
	// MaxBody replaces MaxBodyBytes for a route that takes a file.
	MaxBody int64
	// SonarrCompat marks a route of the Sonarr-compatible API (ADR 0027)
	// or the Radarr-compatible one (ADR 0034): its Path is absolute (under
	// SonarrPrefix or RadarrPrefix, not under Prefix), it takes the key in
	// the apikey query parameter too, and it takes only an API key with the
	// scope sonarr_compat, never a session.
	SonarrCompat bool
	// NoCompress keeps the answers of a GET route uncompressed. It marks
	// the routes about credentials and the two that show an indexer's own
	// links or identifiers: the size of a compressed answer can tell a secret in it to
	// someone who chooses another part of it (docs/security.md,
	// "Compressed answers").
	NoCompress bool
	handler    func(http.ResponseWriter, *http.Request) error
}

// fullPath is the path a route is served at.
func (rt Route) fullPath() string {
	if rt.SonarrCompat {
		return rt.Path
	}
	return Prefix + rt.Path
}

// New builds a Server. Call Close when done.
func New(cfg Config) *Server {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	// Long sessions: a phone on the home network should not have to sign
	// in again every day (ADR 0025).
	if cfg.SessionIdle <= 0 {
		cfg.SessionIdle = 90 * 24 * time.Hour
	}
	if cfg.SessionAbsolute <= 0 {
		cfg.SessionAbsolute = 365 * 24 * time.Hour
	}
	if cfg.Argon2 == (Argon2Params{}) {
		cfg.Argon2 = DefaultArgon2
	}
	if cfg.StreamWriteTimeout <= 0 {
		cfg.StreamWriteTimeout = 15 * time.Second
	}
	if cfg.Heartbeat <= 0 {
		cfg.Heartbeat = 20 * time.Second
	}
	s := &Server{cfg: cfg, app: cfg.App, log: cfg.Log, mux: http.NewServeMux(), metrics: newHTTPMetrics(),
		limitIP: newLimiter(20, 10*time.Minute), limitID: newLimiter(5, 10*time.Minute), hashSem: make(chan struct{}, 4),
		ui: cfg.UI, started: time.Now()}
	if s.ui == nil {
		s.ui = embeddedUI()
	}
	s.uiFiles = uiFiles(s.ui)
	s.hub = newHub(s.app.Store, s.log)
	s.hosts = newHostPolicy(cfg)
	// Retention asks the hub how far the slowest connected stream has read.
	s.app.SetEventFloor(s.hub.floor)
	s.routes = s.table()
	for _, rt := range s.routes {
		if rt.Literal {
			s.literals = append(s.literals, newLiteralRoute(rt, s.wrap(rt)))
			continue
		}
		s.mux.Handle(rt.Method+" "+rt.fullPath(), s.wrap(rt))
	}
	s.mux.HandleFunc(SonarrPrefix+"/", func(w http.ResponseWriter, r *http.Request) {
		s.observe(w, r, "unmatched", func(w http.ResponseWriter, r *http.Request) error {
			return &Error{Status: http.StatusNotFound, Code: "not_found", Message: "Kura's Sonarr-compatible API has no such route or method"}
		})
	})
	s.mux.HandleFunc(RadarrPrefix+"/", func(w http.ResponseWriter, r *http.Request) {
		s.observe(w, r, "unmatched", func(w http.ResponseWriter, r *http.Request) error {
			return &Error{Status: http.StatusNotFound, Code: "not_found", Message: "Kura's Radarr-compatible API has no such route or method"}
		})
	})
	// Sonarr v5's API, which Kura does not have. A client tells Sonarr v4
	// from v5 by asking it (Silo's request plugin reads
	// /api/v5/settings/metadata) and needs a 404, not the web interface.
	s.mux.HandleFunc("/api/v5/", func(w http.ResponseWriter, r *http.Request) {
		s.observe(w, r, "unmatched", func(w http.ResponseWriter, r *http.Request) error {
			return &Error{Status: http.StatusNotFound, Code: "not_found", Message: "Kura answers Sonarr's v3 API only"}
		})
	})
	s.mux.HandleFunc(Prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		s.observe(w, r, "unmatched", func(w http.ResponseWriter, r *http.Request) error {
			return &Error{Status: http.StatusNotFound, Code: "not_found", Message: "no such API route or method"}
		})
	})
	s.mux.HandleFunc("/", s.serveUI)
	return s
}

// Routes returns the route table.
func (s *Server) Routes() []Route { return s.routes }

// Handler returns the root handler: the Host check, then the router.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts.allowed(r.Host) {
			s.observe(w, r, "misdirected", func(http.ResponseWriter, *http.Request) error {
				return &Error{Status: http.StatusMisdirectedRequest, Code: "misdirected_request",
					Message: "this server does not answer to that Host; start it with --allowed-host for the name it is reached by"}
			})
			return
		}
		// Sonarr and Radarr match their routes without regard to case, and
		// Seerr asks for /api/v3/qualityProfile.
		if lower := strings.ToLower(r.URL.Path); (strings.HasPrefix(lower, SonarrPrefix+"/") || strings.HasPrefix(lower, RadarrPrefix+"/")) && lower != r.URL.Path {
			r.URL.Path, r.URL.RawPath = lower, ""
		}
		for _, lr := range s.literals {
			if lr.serve(w, r) {
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

// literalRoute matches one Literal route: "<prefix>/<one segment>".
type literalRoute struct {
	method, prefix, name string
	h                    http.Handler
}

func newLiteralRoute(rt Route, h http.Handler) literalRoute {
	i := strings.LastIndex(rt.Path, "/{")
	if i < 0 || !strings.HasSuffix(rt.Path, "}") {
		panic("api: a literal route ends in one wildcard: " + rt.Path)
	}
	return literalRoute{method: rt.Method, prefix: Prefix + rt.Path[:i+1], name: rt.Path[i+2 : len(rt.Path)-1], h: h}
}

func (lr literalRoute) serve(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, lr.prefix)
	if !ok || r.Method != lr.method || rest == "" || strings.Contains(rest, "/") {
		return false
	}
	r.SetPathValue(lr.name, rest)
	lr.h.ServeHTTP(w, r)
	return true
}

// Close ends every event stream and stops the event broadcaster.
func (s *Server) Close() { s.hub.close() }

// Error is an API error. It is rendered as {"error":{code,message,details}}.
type Error struct {
	Status  int
	Code    string
	Message string
	Details any
	// RetryAfter, when positive, is sent as the Retry-After header.
	RetryAfter time.Duration
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errBadRequest(msg string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: msg}
}

func errNotFound(what string) *Error {
	return &Error{Status: http.StatusNotFound, Code: "not_found", Message: what + " not found"}
}

func errConflict(code, msg string) *Error {
	return &Error{Status: http.StatusConflict, Code: code, Message: msg}
}

// errInvalid reports failed validation; fields maps a field name to what is
// wrong with it.
func errInvalid(fields map[string]string) *Error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: "validation_failed", Message: "the request is not valid", Details: map[string]any{"fields": fields}}
}

func errField(field, msg string) *Error { return errInvalid(map[string]string{field: msg}) }

// M is a JSON object.
type M = map[string]any

func writeJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if sw, ok := w.(*statusWriter); ok && sw.compress && status == http.StatusOK {
		w.Header().Add("Vary", "Accept-Encoding")
		if sw.gzip {
			return writeGzipJSON(w, v)
		}
	}
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var ae *Error
	if !errors.As(err, &ae) {
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			ae = &Error{Status: http.StatusRequestEntityTooLarge, Code: "body_too_large", Message: fmt.Sprintf("the request body is larger than %d bytes", MaxBodyBytes)}
		case errors.Is(err, context.Canceled):
			ae = &Error{Status: 499, Code: "cancelled", Message: "the request was cancelled"}
		default:
			// The cause goes to the log, not to the client.
			s.log.Error("request failed", "request_id", requestID(r), "error", err)
			ae = &Error{Status: http.StatusInternalServerError, Code: "internal", Message: "internal error; the request ID identifies it in the server log",
				Details: map[string]any{"request_id": requestID(r)}}
		}
	}
	if ae.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(ae.RetryAfter.Seconds())+1))
	}
	body := M{"code": ae.Code, "message": ae.Message}
	if ae.Details != nil {
		body["details"] = ae.Details
	}
	_ = writeJSON(w, ae.Status, M{"error": body})
}

// decode reads one JSON value into dst. Unknown fields, trailing data, a
// wrong content type and an oversized body are errors.
func decode(r *http.Request, dst any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		if base, _, _ := strings.Cut(ct, ";"); !strings.EqualFold(strings.TrimSpace(base), "application/json") {
			return &Error{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type", Message: "the body must be application/json"}
		}
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		if errors.Is(err, io.EOF) {
			return errBadRequest("the request needs a JSON body")
		}
		return errBadRequest("invalid JSON body: " + err.Error())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errBadRequest("the body must hold exactly one JSON value")
	}
	return nil
}

// decodeOptional is decode for a body that may be absent.
func decodeOptional(r *http.Request, dst any) error {
	if r.ContentLength == 0 {
		return nil
	}
	err := decode(r, dst)
	var ae *Error
	if errors.As(err, &ae) && ae.Message == "the request needs a JSON body" {
		return nil
	}
	return err
}

// page is offset pagination.
type page struct{ Limit, Offset int }

func pageOf(r *http.Request) (page, error) {
	p := page{Limit: 50}
	q := r.URL.Query()
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			return p, errField("limit", "must be a whole number from 1 to 500")
		}
		p.Limit = n
	}
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 10_000_000 {
			return p, errField("offset", "must be a whole number, 0 or more")
		}
		p.Offset = n
	}
	return p, nil
}

func (p page) envelope(items any, total int) M {
	return M{"items": items, "total": total, "limit": p.Limit, "offset": p.Offset}
}

// slicePage cuts one page out of a list held in memory.
func slicePage[T any](all []T, p page) []T {
	if p.Offset >= len(all) {
		return []T{}
	}
	return all[p.Offset:min(p.Offset+p.Limit, len(all))]
}

func pathID(r *http.Request, name string) (int64, error) {
	v, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || v <= 0 {
		return 0, errBadRequest(name + " must be a positive whole number")
	}
	return v, nil
}

// queryInt reads an optional whole-number query parameter.
func queryInt(r *http.Request, name string, minimum, maximum int) (value int, present bool, err error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, false, nil
	}
	n, perr := strconv.Atoi(raw)
	if perr != nil || n < minimum || n > maximum {
		return 0, true, errField(name, fmt.Sprintf("must be a whole number from %d to %d", minimum, maximum))
	}
	return n, true, nil
}

func queryBool(r *http.Request, name string) (value, present bool, err error) {
	switch r.URL.Query().Get(name) {
	case "":
		return false, false, nil
	case "true", "1":
		return true, true, nil
	case "false", "0":
		return false, true, nil
	}
	return false, true, errField(name, "must be true or false")
}

type ctxKey int

const (
	keyRequestID ctxKey = iota
	keyPrincipal
)

func requestID(r *http.Request) string {
	v, _ := r.Context().Value(keyRequestID).(string)
	return v
}

func newRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// statusWriter records the status code and keeps Flush and deadlines
// reachable through Unwrap.
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
	// compress is set on a route whose JSON may be compressed, gzip when
	// this client takes it; writeJSON reads both.
	compress, gzip bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status, w.wrote = http.StatusOK, true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// setSecurityHeaders sets the headers every response carries. The policy
// fits a self-hosted single-page application with no inline script.
func setSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	// same-origin, not no-referrer: under no-referrer a browser sends
	// "Origin: null" with the interface's own POSTs, so the CSRF check
	// cannot see that they come from Kura. Nothing leaves for another
	// origin either way.
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; "+
		"font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
}

// observe runs fn with a request ID, security headers, a body limit, panic
// recovery, the access log and the request metrics. route is the label used
// in logs and metrics: the pattern, never the raw path.
func (s *Server) observe(w http.ResponseWriter, r *http.Request, route string, fn func(http.ResponseWriter, *http.Request) error) {
	s.observeLimit(w, r, route, MaxBodyBytes, fn)
}

// observeLimit is observe with a body limit of its own.
func (s *Server) observeLimit(w http.ResponseWriter, r *http.Request, route string, maxBody int64, fn func(http.ResponseWriter, *http.Request) error) {
	start := time.Now()
	id := newRequestID()
	r = r.WithContext(context.WithValue(r.Context(), keyRequestID, id))
	sw := &statusWriter{ResponseWriter: w}
	h := sw.Header()
	h.Set("X-Request-Id", id)
	setSecurityHeaders(h)
	if strings.HasPrefix(r.URL.Path, Prefix+"/") {
		h.Set("Cache-Control", "no-store")
	}
	r.Body = http.MaxBytesReader(sw, r.Body, maxBody)
	func() {
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				s.log.Error("handler panicked", "request_id", id, "route", route, "panic", fmt.Sprint(p))
				if !sw.wrote {
					s.writeError(sw, r, errors.New("panic"))
				}
			}
		}()
		if err := fn(sw, r); err != nil && !sw.wrote {
			s.writeError(sw, r, err)
		}
	}()
	if !sw.wrote {
		sw.status = http.StatusOK
	}
	d := time.Since(start)
	s.metrics.record(r.Method, route, sw.status, d)
	// The access log holds the route and the path. It never holds a header,
	// a cookie, a query string or a body.
	attrs := []any{"request_id", id, "method", r.Method, "route", route, "path", r.URL.Path, "status", sw.status,
		"duration_ms", d.Milliseconds(), "remote", s.clientIP(r).String()}
	if p := principalOf(r); p != nil {
		attrs = append(attrs, "user_id", p.UserID, "auth", p.Via)
	}
	level := slog.LevelInfo
	if route == healthRoute && sw.status == http.StatusOK {
		// A container health check asks every few seconds; a passing one
		// is not worth a line.
		level = slog.LevelDebug
	}
	s.log.Log(r.Context(), level, "http request", attrs...)
}

// wrap builds the handler of a route: access control, the CSRF check, then
// the handler.
func (s *Server) wrap(rt Route) http.Handler {
	label := rt.Method + " " + rt.fullPath()
	maxBody := int64(MaxBodyBytes)
	if rt.MaxBody > 0 {
		maxBody = rt.MaxBody
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.observeLimit(w, r, label, maxBody, func(w http.ResponseWriter, r *http.Request) error {
			if !rt.Stream {
				_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
			}
			need := rt.Access == Authenticated || (rt.Access == MetricsAccess && !s.app.SettingBool(r.Context(), app.SettingMetricsPublic))
			p, err := s.authenticate(w, r, rt.SonarrCompat, rt.QueryKey)
			if err != nil {
				return err
			}
			if rt.SonarrCompat && p != nil {
				// Only a key made for it: not a session, and not a key
				// without the scope, which holds more than a request
				// manager needs and travels in its URLs.
				if p.Via != "api_key" {
					p = nil
				} else if !scopeAllows(p.Scopes, []string{ScopeSonarrCompat}) {
					return &Error{Status: http.StatusForbidden, Code: "insufficient_scope",
						Message: "the Sonarr-compatible API takes only an API key with the scope " + ScopeSonarrCompat}
				}
			}
			if p != nil {
				// Stored in the request the access log reads.
				*r = *r.WithContext(context.WithValue(r.Context(), keyPrincipal, p))
			}
			if need && p == nil {
				if rt.SonarrCompat {
					return &Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "send an API key with the scope " + ScopeSonarrCompat + " in X-Api-Key or apikey"}
				}
				return &Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "sign in or send an API key in X-Api-Key"}
			}
			// A scoped key is held to its scopes on every route, a public
			// one included: what it may do is the list, not the list plus
			// whatever needs no credential.
			if p != nil && len(p.Scopes) > 0 && !scopeAllows(p.Scopes, rt.Scopes) {
				return &Error{Status: http.StatusForbidden, Code: "insufficient_scope",
					Message: "this API key is limited to the scopes " + strings.Join(p.Scopes, ", ") + ", which do not cover this route"}
			}
			if err := s.checkCSRF(r, p); err != nil {
				return err
			}
			if sw, ok := w.(*statusWriter); ok && rt.compresses() {
				sw.compress, sw.gzip = true, acceptsGzip(r)
			}
			err = rt.handler(w, r)
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				s.hub.poke()
			}
			return err
		})
	})
}

func (s *Server) table() []Route {
	pub := func(m, p string, h func(http.ResponseWriter, *http.Request) error) Route {
		return Route{Method: m, Path: p, Access: Public, handler: h}
	}
	auth := func(m, p string, h func(http.ResponseWriter, *http.Request) error) Route {
		return Route{Method: m, Path: p, Access: Authenticated, handler: h}
	}
	// mapping marks a route the scope read:mapping may call.
	mapping := func(rt Route) Route {
		rt.Scopes = append(rt.Scopes, ScopeReadMapping)
		return rt
	}
	// calendar marks a route the scope read:calendar may call.
	calendar := func(rt Route) Route {
		rt.Scopes = append(rt.Scopes, ScopeReadCalendar)
		return rt
	}
	// secretive marks a route whose answer is never compressed.
	secretive := func(rt Route) Route {
		rt.NoCompress = true
		return rt
	}
	const get, post, patch, put, del = http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete
	return append([]Route{
		mapping(pub(get, "/health", s.handleHealth)),
		pub(get, "/openapi.yaml", s.handleOpenAPI),
		secretive(pub(get, "/setup/status", s.handleSetupStatus)),
		pub(post, "/setup", s.handleSetup),
		pub(post, "/auth/login", s.handleLogin),
		auth(post, "/auth/logout", s.handleLogout),
		auth(post, "/auth/password", s.handleChangePassword),
		secretive(auth(get, "/auth/me", s.handleMe)),
		secretive(auth(get, "/auth/api-keys", s.handleListAPIKeys)),
		auth(post, "/auth/api-keys", s.handleCreateAPIKey),
		auth(del, "/auth/api-keys/{id}", s.handleDeleteAPIKey),

		auth(get, "/dashboard", s.handleDashboard),
		auth(get, "/anime", s.handleListAnime),
		auth(get, "/anime/{id}", s.handleGetAnime),
		{Method: get, Path: "/anime/by-aid/{aid}", Access: Authenticated, Literal: true, handler: s.handleGetAnimeByAID},
		auth(get, "/anime/{id}/episodes", s.handleAnimeEpisodes),
		auth(get, "/anime/{id}/history", s.handleAnimeHistory),
		auth(post, "/anime/{id}/promote", s.handlePromoteAnime),
		auth(post, "/anime/{id}/refresh-metadata", s.handleRefreshMetadata),
		auth(get, "/anime/{id}/related", s.handleRelatedAnime),
		auth(get, "/anime/{id}/poster", s.handleAnimePoster),
		auth(get, "/metadata/status", s.handleMetadataStatus),
		auth(post, "/metadata/refresh", s.handleRefreshAllMetadata),
		auth(get, "/episodes/{id}/still", s.handleEpisodeStill),
		mapping(auth(get, "/episodes/resolve", s.handleResolveEpisode)),
		auth(put, "/anime/{id}/franchise", s.handlePutFranchise),
		auth(del, "/anime/{id}/franchise", s.handleDeleteFranchise),
		auth(get, "/catalog/search", s.handleCatalogSearch),
		auth(get, "/catalog/{aid}/poster", s.handleCatalogPoster),
		auth(get, "/anidb/status", s.handleAniDBStatus),
		auth(get, "/assets", s.handleListAssets),
		auth(get, "/assets/{id}", s.handleGetAsset),
		auth(get, "/source-findings", s.handleListSourceFindings),
		auth(get, "/ownership", s.handleOwnership),
		auth(get, "/ownership/conflicts", s.handleOwnershipConflicts),

		auth(get, "/identifications", s.handleListIdentifications),
		auth(post, "/identifications/bulk", s.handleBulkIdentify),
		auth(post, "/identifications/rerun", s.handleRerun),
		auth(get, "/identifications/{id}", s.handleGetIdentification),
		auth(get, "/identifications/{id}/candidates", s.handleCandidates),
		auth(post, "/identifications/{id}/confirm", s.handleConfirm),
		auth(post, "/identifications/{id}/reject", s.handleReject),
		auth(post, "/identifications/{id}/ignore", s.handleIgnore),
		auth(post, "/identifications/{id}/reopen", s.handleReopen),

		auth(get, "/match-rules", s.handleListMatchRules),
		auth(del, "/match-rules/{id}", s.handleDeleteMatchRule),

		mapping(auth(get, "/mapping/lookup", s.handleMappingLookup)),
		auth(get, "/mapping/overrides", s.handleListOverrides),
		auth(post, "/mapping/overrides", s.handleCreateOverride),
		auth(patch, "/mapping/overrides/{id}", s.handleUpdateOverride),
		auth(del, "/mapping/overrides/{id}", s.handleDeleteOverride),
		auth(get, "/mapping/conflicts", s.handleMappingConflicts),

		auth(get, "/storage/roots", s.handleListRoots),
		auth(post, "/storage/roots", s.handleCreateRoot),
		auth(patch, "/storage/roots/{id}", s.handleUpdateRoot),
		auth(del, "/storage/roots/{id}", s.handleDeleteRoot),
		auth(post, "/storage/roots/{id}/test", s.handleTestRoot),
		auth(post, "/storage/roots/{id}/scan", s.handleScanRoot),
		auth(get, "/storage/roots/{id}/health", s.handleRootHealth),
		auth(get, "/storage/roots/{id}/browse", s.handleBrowseRoot),
		auth(post, "/storage/roots/{id}/import/preview", s.handleImportPreview),
		auth(post, "/storage/roots/{id}/import", s.handleImport),

		auth(get, "/presentations", s.handleListPresentations),
		auth(post, "/presentations", s.handleCreatePresentation),
		auth(patch, "/presentations/{id}", s.handleUpdatePresentation),
		auth(del, "/presentations/{id}", s.handleDeletePresentation),
		auth(post, "/presentations/{id}/plan", s.handlePlan),
		auth(post, "/presentations/{id}/publish", s.handlePublish),
		auth(post, "/presentations/{id}/convert", s.handleConvert),
		mapping(auth(get, "/presentations/resolve-episode", s.handleResolvePublishedEpisode)),
		mapping(auth(get, "/presentations/{id}/shows", s.handleListShows)),
		auth(put, "/presentations/{id}/shows/{show_id}/show-id", s.handleSetShowID),
		auth(post, "/presentations/{id}/shows/{show_id}/renumber", s.handleRenumberShow),
		auth(put, "/presentations/{id}/shows/{show_id}/season-order", s.handleSetSeasonOrder),
		auth(del, "/presentations/{id}/shows/{show_id}/season-order", s.handleReleaseSeasonOrder),
		auth(post, "/presentations/{id}/shows/{show_id}/rename", s.handleRenameShow),
		auth(post, "/presentations/{id}/shows/{show_id}/place", s.handlePlaceInShow),
		auth(get, "/presentations/{id}/shows/{show_id}/seasons/{season}/poster", s.handleSeasonPoster),
		auth(put, "/presentations/{id}/seasons/{anime_id}", s.handlePlaceSeason),

		auth(get, "/datasets", s.handleDatasets),
		auth(post, "/datasets/update", s.handleDatasetsUpdate),

		auth(get, "/jobs", s.handleListJobs),
		auth(get, "/jobs/{id}", s.handleGetJob),
		auth(post, "/jobs/{id}/retry", s.handleRetryJob),
		auth(post, "/jobs/{id}/cancel", s.handleCancelJob),
		auth(get, "/system/tasks", s.handleSystemTasks),
		auth(post, "/system/tasks/{key}/run", s.handleRunSystemTask),

		auth(get, "/events", s.handleListEvents),
		auth(get, "/events/kinds", s.handleEventKinds),
		{Method: get, Path: "/events/stream", Access: Authenticated, Stream: true, handler: s.handleEventStream},

		secretive(auth(get, "/settings", s.handleGetSettings)),
		auth(patch, "/settings", s.handlePatchSettings),
		secretive(auth(get, "/settings/media-server", s.handleGetMediaServer)),
		auth(put, "/settings/media-server", s.handlePutMediaServer),
		auth(post, "/settings/media-server/test", s.handleTestMediaServer),

		secretive(auth(get, "/settings/anidb", s.handleGetAniDB)),
		auth(put, "/settings/anidb", s.handlePutAniDB),
		auth(post, "/settings/anidb/test", s.handleTestAniDB),
		secretive(auth(get, "/settings/anilist", s.handleGetAniList)),
		auth(put, "/settings/anilist", s.handlePutAniList),
		auth(post, "/settings/anilist/connect", s.handleAniListConnect),
		auth(post, "/settings/anilist/disconnect", s.handleAniListDisconnect),
		auth(get, aniListCallbackPath, s.handleAniListCallback),
		auth(post, "/anilist/sync", s.handleAniListSync),
		auth(get, "/anilist/entries", s.handleAniListEntries),
		auth(get, "/anilist/suggestions", s.handleAniListSuggestions),
		secretive(auth(get, "/settings/seadex", s.handleGetSeaDex)),
		auth(put, "/settings/seadex", s.handlePutSeaDex),
		auth(post, "/settings/seadex/test", s.handleTestSeaDex),
		secretive(auth(get, "/settings/tmdb", s.handleGetTMDB)),
		auth(put, "/settings/tmdb", s.handlePutTMDB),

		secretive(auth(get, "/indexers", s.handleListIndexers)),
		auth(post, "/indexers", s.handleCreateIndexer),
		secretive(auth(get, "/indexers/{id}", s.handleGetIndexer)),
		auth(patch, "/indexers/{id}", s.handleUpdateIndexer),
		auth(del, "/indexers/{id}", s.handleDeleteIndexer),
		auth(post, "/indexers/{id}/test", s.handleTestIndexer),
		secretive(auth(get, "/indexers/{id}/capabilities", s.handleIndexerCaps)),

		secretive(auth(get, "/backends", s.handleListBackends)),
		auth(post, "/backends", s.handleCreateBackend),
		secretive(auth(get, "/backends/{id}", s.handleGetBackend)),
		auth(patch, "/backends/{id}", s.handleUpdateBackend),
		auth(del, "/backends/{id}", s.handleDeleteBackend),
		auth(post, "/backends/{id}/test", s.handleTestBackend),
		secretive(auth(get, "/backends/{id}/capabilities", s.handleBackendCaps)),
		auth(get, "/backend-audit", s.handleBackendAudit),

		auth(get, "/quality-profiles", s.handleListProfiles),
		auth(post, "/quality-profiles", s.handleCreateProfile),
		auth(get, "/quality-profiles/default", s.handleDefaultProfile),
		auth(post, "/quality-profiles/validate", s.handleValidateProfile),
		auth(get, "/quality-profiles/{id}", s.handleGetProfile),
		auth(put, "/quality-profiles/{id}", s.handlePutProfile),
		auth(del, "/quality-profiles/{id}", s.handleDeleteProfile),
		auth(post, "/quality-profiles/{id}/explain", s.handleExplainRelease),
		auth(post, "/quality-profiles/from-arr", s.handleCreateProfileFromArr),
		auth(post, "/quality-profiles/{id}/sync-arr", s.handleSyncArrProfile),
		auth(del, "/quality-profiles/{id}/arr-link", s.handleUnlinkArrProfile),

		secretive(auth(get, "/arr-sources", s.handleListArrSources)),
		auth(post, "/arr-sources", s.handleCreateArrSource),
		secretive(auth(get, "/arr-sources/{id}", s.handleGetArrSource)),
		auth(patch, "/arr-sources/{id}", s.handleUpdateArrSource),
		auth(del, "/arr-sources/{id}", s.handleDeleteArrSource),
		auth(post, "/arr-sources/{id}/test", s.handleTestArrSource),
		auth(post, "/arr-sources/{id}/import/preview", s.handlePreviewSonarrImport),
		auth(post, "/arr-sources/{id}/import", s.handleApplySonarrImport),

		auth(get, "/monitors", s.handleListMonitors),
		auth(post, "/monitors", s.handleCreateMonitor),
		auth(post, "/monitors/bulk", s.handleBulkMonitors),
		auth(get, "/monitors/{id}", s.handleGetMonitor),
		auth(patch, "/monitors/{id}", s.handleUpdateMonitor),
		auth(del, "/monitors/{id}", s.handleDeleteMonitor),
		auth(get, "/monitors/{id}/wanted", s.handleMonitorWanted),
		auth(post, "/monitors/{id}/search", s.handleMonitorSearch),
		auth(post, "/wanted/search", s.handleWantedSearch),
		auth(get, "/wanted", s.handleWanted),
		calendar(auth(get, "/calendar", s.handleCalendar)),
		func() Route {
			rt := calendar(auth(get, "/calendar.ics", s.handleCalendarICS))
			rt.QueryKey = true
			return rt
		}(),

		auth(post, "/search", s.handleSearch),
		auth(post, "/search/grab", s.handleGrab),

		auth(get, "/acquisitions", s.handleListAcquisitions),
		auth(post, "/acquisitions", s.handleCreateAcquisition),
		auth(post, "/acquisitions/bulk", s.handleBulkAcquisitions),
		{Method: post, Path: "/acquisitions/handoff", Access: Authenticated, MaxBody: handoffMaxBody, handler: s.handleHandoff},
		secretive(auth(get, "/acquisitions/{id}", s.handleGetAcquisition)),
		auth(post, "/acquisitions/{id}/cancel", s.handleCancelAcquisition),
		auth(post, "/acquisitions/{id}/retry", s.handleRetryAcquisition),
		auth(post, "/acquisitions/{id}/blocklist", s.handleBlocklistAcquisition),
		auth(post, "/acquisitions/{id}/remove", s.handleRemoveAcquisition),
		auth(get, "/acquisitions/{id}/assignment", s.handleGetAssignment),
		auth(post, "/acquisitions/{id}/assignment", s.handlePostAssignment),

		secretive(auth(get, "/blocklist", s.handleListBlocklist)),
		auth(del, "/blocklist/{id}", s.handleDeleteBlock),

		auth(get, "/rss", s.handleRSSStatus),
		auth(post, "/rss/sync", s.handleRSSSync),

		secretive(auth(get, "/webhooks", s.handleListWebhooks)),
		auth(post, "/webhooks", s.handleCreateWebhook),
		secretive(auth(get, "/webhooks/kinds", s.handleWebhookKinds)),
		secretive(auth(get, "/webhooks/{id}", s.handleGetWebhook)),
		auth(patch, "/webhooks/{id}", s.handleUpdateWebhook),
		auth(del, "/webhooks/{id}", s.handleDeleteWebhook),
		auth(post, "/webhooks/{id}/test", s.handleTestWebhook),
		secretive(auth(get, "/webhooks/{id}/deliveries", s.handleWebhookDeliveries)),

		auth(get, "/backups", s.handleListBackups),
		auth(post, "/backups", s.handleCreateBackup),
		{Method: get, Path: "/backups/{name}", Access: Authenticated, Stream: true, handler: s.handleDownloadBackup},

		{Method: get, Path: "/metrics", Access: MetricsAccess, handler: s.handleMetrics},
	}, append(s.sonarrRoutes(), s.radarrRoutes()...)...)
}

// rawJSON passes stored JSON text through; an empty or invalid text becomes
// null.
func rawJSON(text string) json.RawMessage {
	if text == "" || !json.Valid([]byte(text)) {
		return json.RawMessage("null")
	}
	return json.RawMessage(text)
}
