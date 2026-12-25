package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Argon2Params is the cost of the argon2id password hash.
type Argon2Params struct {
	MemoryKiB uint32
	Time      uint32
	Threads   uint8
}

// DefaultArgon2 follows the first OWASP recommendation for argon2id:
// 46 MiB, one pass, one thread.
var DefaultArgon2 = Argon2Params{MemoryKiB: 46 * 1024, Time: 1, Threads: 1}

const (
	saltLen = 16
	keyLen  = 32
)

// HashPassword returns an argon2id hash in PHC string form.
func HashPassword(password string, p Argon2Params) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	sum := argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, keyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.MemoryKiB, p.Time, p.Threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(sum)), nil
}

// VerifyPassword checks a password against a PHC string in constant time.
// The cost is read from the string, within limits, so stored hashes keep
// working when the default changes.
func VerifyPassword(password, phc string) bool {
	parts := strings.Split(phc, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	var p Argon2Params
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.MemoryKiB, &p.Time, &p.Threads); err != nil {
		return false
	}
	if p.MemoryKiB < 8 || p.MemoryKiB > 1<<20 || p.Time < 1 || p.Time > 16 || p.Threads < 1 || p.Threads > 16 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) < 16 || len(want) > 64 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func hashToken(token string) string { return store.HashToken(token) }

func newToken() (string, error) { return store.NewToken() }

const (
	sessionCookie = "kura_session"
	apiKeyHeader  = "X-Api-Key"
	apiKeyPrefix  = store.APIKeyPrefix
)

// ScopeReadMapping limits an API key to reading the mapping: GET
// /episodes/resolve, /mapping/lookup, /presentations/resolve-episode,
// /presentations/{id}/shows and /health. It is the scope of a key handed to
// a media-server plugin, which then cannot change Kura.
const ScopeReadMapping = store.ScopeReadMapping

// ScopeSonarrCompat limits an API key to the Sonarr-compatible API, and is
// the only kind of key that API takes (ADR 0027).
const ScopeSonarrCompat = store.ScopeSonarrCompat

// ScopeReadCalendar limits an API key to GET /calendar and GET
// /calendar.ics. Only a key with this scope and no other is accepted in
// an address, because a calendar application cannot send a header and an
// address ends up in its settings, history and logs.
const ScopeReadCalendar = store.ScopeReadCalendar

// queryKeyParam carries an API key in the address, on a route that allows
// it (Route.QueryKey).
const queryKeyParam = "api_key"

// Scopes lists every API key scope.
var Scopes = store.APIKeyScopes

// scopeAllows reports whether a key with the scopes held may call a route
// that names the scopes allowed.
func scopeAllows(held, allowed []string) bool {
	for _, h := range held {
		for _, a := range allowed {
			if h == a {
				return true
			}
		}
	}
	return false
}

// parseScopes reads the stored scopes of a key; see
// store.ParseAPIKeyScopes.
func parseScopes(raw string) []string { return store.ParseAPIKeyScopes(raw) }

// principal is the authenticated caller of a request.
type principal struct {
	// UserID is 0 and Username store.SystemUsername for a system API key,
	// one created with `kura apikey create` and owned by no user.
	UserID    int64
	Username  string
	Via       string // "session" or "api_key"
	SessionID int64
	// Scopes are the scopes of the API key; empty for a key without
	// limits and for a session.
	Scopes []string
}

func principalOf(r *http.Request) *principal {
	p, _ := r.Context().Value(keyPrincipal).(*principal)
	return p
}

func (s *Server) trusted(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range s.cfg.TrustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func remoteAddr(r *http.Request) netip.Addr {
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return ap.Addr().Unmap()
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if a, err := netip.ParseAddr(host); err == nil {
			return a.Unmap()
		}
	}
	return netip.Addr{}
}

// clientIP is the peer address, or, when the peer is a trusted proxy, the
// right-most X-Forwarded-For address that is not itself a trusted proxy.
func (s *Server) clientIP(r *http.Request) netip.Addr {
	peer := remoteAddr(r)
	if !peer.IsValid() || !s.trusted(peer) {
		return peer
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		if !s.trusted(a) {
			return a.Unmap()
		}
	}
	return peer
}

// isHTTPS reports whether the client reached Kura over TLS: directly, or
// through a trusted proxy that says so.
func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return s.trusted(remoteAddr(r)) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

var errInvalidKey = &Error{Status: http.StatusUnauthorized, Code: "invalid_api_key", Message: "the API key is not valid"}

// authenticate resolves the caller from the API key header or the session
// cookie. It returns nil, nil when the request carries no valid credential;
// a bad API key is an error, so a client learns that its key is wrong.
// sonarr reads the key from the apikey query parameter as well, which only
// the Sonarr-compatible routes do: Seerr sends its key that way. queryKey
// reads it from ?api_key=, where only a key limited to read:calendar is
// accepted. No log line holds a query string.
//
// It reads on the store's keyed pool, so a request waits neither for the
// write transaction of an import nor for slow lists. A revoked key, an
// ended session and a deleted user are gone for every read that starts
// after the write that removed them was committed, and that write is
// committed before its own request is answered. The last-used and last-seen
// times are written after the request (Server.later).
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request, sonarr, queryKey bool) (*principal, error) {
	ctx := r.Context()
	st := s.app.Store
	q := st.Keyed()
	now := st.Clock()
	key, inAddress := r.Header.Get(apiKeyHeader), false
	switch {
	case key != "":
	case sonarr:
		key = r.URL.Query().Get("apikey")
	case queryKey:
		key = r.URL.Query().Get(queryKeyParam)
		inAddress = key != ""
	}
	if key != "" {
		row, err := q.GetAPIKeyByHash(ctx, hashToken(key))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errInvalidKey
		}
		if err != nil {
			return nil, err
		}
		p := &principal{Username: store.SystemUsername, Via: "api_key", Scopes: parseScopes(row.Scopes)}
		if inAddress && (len(p.Scopes) != 1 || p.Scopes[0] != ScopeReadCalendar) {
			return nil, &Error{Status: http.StatusForbidden, Code: "key_not_for_address",
				Message: "only a key limited to the scope " + ScopeReadCalendar + " may be sent in the address"}
		}
		if row.UserID.Valid {
			u, err := q.GetUser(ctx, row.UserID.Int64)
			if errors.Is(err, sql.ErrNoRows) { // deleted since the key was read, and the key with it
				return nil, errInvalidKey
			}
			if err != nil {
				return nil, err
			}
			p.UserID, p.Username = u.ID, u.Username
		}
		if last, perr := store.ParseTime(row.LastUsedAt.String); !row.LastUsedAt.Valid || perr != nil || now.Sub(last) > time.Minute {
			s.later.do(row.KeyHash, now, func(ctx context.Context) error {
				return st.Q().TouchAPIKey(ctx, db.TouchAPIKeyParams{LastUsedAt: store.NullString(store.FormatTime(now)), ID: row.ID})
			})
		}
		return p, nil
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, nil
	}
	// Asked before the row is read: a touch that is no longer waiting is in
	// the row.
	hash := hashToken(c.Value)
	touched := s.later.waiting(hash)
	sess, err := q.GetSessionByHash(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	expires, err1 := store.ParseTime(sess.ExpiresAt)
	seen, err2 := store.ParseTime(sess.LastSeenAt)
	if touched.After(seen) {
		seen = touched
	}
	if err1 != nil || err2 != nil || !now.Before(expires) || now.Sub(seen) > s.cfg.SessionIdle {
		s.later.do(hash+" ended", now, func(ctx context.Context) error {
			return st.Q().DeleteEndedSession(ctx, db.DeleteEndedSessionParams{TokenHash: hash, LastSeenAt: sess.LastSeenAt})
		})
		s.clearCookie(w, r)
		return nil, nil
	}
	if now.Sub(seen) > time.Minute {
		s.later.do(hash, now, func(ctx context.Context) error {
			return st.Q().TouchSession(ctx, db.TouchSessionParams{LastSeenAt: store.FormatTime(now), TokenHash: hash})
		})
	}
	u, err := q.GetUser(ctx, sess.UserID)
	if errors.Is(err, sql.ErrNoRows) { // deleted since the session was read, and the session with it
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &principal{UserID: u.ID, Username: u.Username, Via: "session", SessionID: sess.ID}, nil
}

// checkCSRF protects cookie-authenticated requests that change state.
// Kura is meant for a home network, never the open internet (ADR 0025), so
// the check refuses only what a browser positively reports as coming from
// another site; the session cookie is SameSite=Lax as well, which already
// keeps it off a cross-site POST in current browsers.
//
//   - A request authenticated by an API key is exempt: a browser cannot be
//     made to add that header across origins.
//   - Sec-Fetch-Site "cross-site" is refused. "same-site" passes: another
//     port or another machine of the same home network is not an attacker.
//     Browsers send Sec-Fetch-Site only to secure origins, so a plain-HTTP
//     address such as http://kura never receives it.
//   - Without Sec-Fetch-Site, an Origin is refused only when it names a
//     public host other than this server (see sameOrigin).
//   - "Origin: null" passes, like a request with neither header. A browser
//     sends it for its own page's POST when the page's referrer policy is
//     no-referrer (the Fetch standard's origin serialisation), which is how
//     a phone reached http://kura and was refused. The other senders of
//     "null" (a sandboxed frame, a data: page) sit on another site, and
//     the SameSite=Lax cookie does not go with their POST.
func (s *Server) checkCSRF(r *http.Request, p *principal) error {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return nil
	}
	if p != nil && p.Via == "api_key" {
		return nil
	}
	refuse := func(msg string) error {
		return &Error{Status: http.StatusForbidden, Code: "csrf", Message: msg}
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		if site == "cross-site" {
			return refuse("cross-site request refused")
		}
		return nil
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "null" {
		if !s.sameOrigin(origin, r) {
			return refuse("cross-origin request refused: the page that sent it is on " + originHost(origin) +
				"; if that is how you reach Kura, start it with --base-url or --allowed-host for that name")
		}
	}
	return nil
}

// originHost is the host of an Origin header for an error message.
func originHost(origin string) string {
	if u, err := url.Parse(origin); err == nil && u.Host != "" {
		return u.Host
	}
	return "an unknown origin"
}

// sameOrigin accepts an Origin whose host name is the request's Host, the
// host of a forwarded Host header, the host of --base-url or an
// --allowed-host name, or a name or address that can only be local: an IP
// address in a loopback, private, link-local or carrier-grade NAT range, a
// name without a dot, or a name under a suffix kept for local networks.
// Scheme and port are ignored, so a reverse proxy that changes either does
// not turn the browser's own page into a foreign one.
func (s *Server) sameOrigin(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	o := normaliseHost(u.Host)
	if o == "" {
		return false
	}
	if o == normaliseHost(r.Host) || localName(o) || s.hosts.names[o] {
		return true
	}
	for _, h := range strings.Split(r.Header.Get("X-Forwarded-Host"), ",") {
		if h = normaliseHost(h); h != "" && h == o {
			return true
		}
	}
	return false
}

// localSuffixes are name suffixes that a home network uses and the public
// DNS does not resolve (RFC 6761, RFC 6762, RFC 8375, the ICANN .internal
// reservation), plus Tailscale's MagicDNS domain.
var localSuffixes = []string{".local", ".lan", ".home", ".home.arpa", ".internal", ".localhost", ".localdomain", ".intranet", ".private", ".ts.net"}

// localName reports whether a normalised host can only name a machine on
// the local network.
func localName(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return localAddr(a)
	}
	if !strings.Contains(h, ".") {
		return true
	}
	for _, sfx := range localSuffixes {
		if strings.HasSuffix(h, sfx) {
			return true
		}
	}
	return false
}

// cgnat is 100.64.0.0/10, the shared address space that Tailscale and
// carrier-grade NAT use.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// localAddr reports whether an address is loopback, private (RFC 1918,
// RFC 4193), link-local or in the carrier-grade NAT range.
func localAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || cgnat.Contains(a)
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: s.isHTTPS(r), MaxAge: int(s.cfg.SessionAbsolute.Seconds())})
}

func (s *Server) clearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: s.isHTTPS(r), MaxAge: -1})
}

// limiter counts failures per key in a fixed window.
type limiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	entries map[string]*limitEntry
}

type limitEntry struct {
	count int
	start time.Time
}

func newLimiter(maximum int, window time.Duration) *limiter {
	return &limiter{max: maximum, window: window, entries: map[string]*limitEntry{}}
}

// blocked reports whether key has used up its failures, and for how long.
func (l *limiter) blocked(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	if e == nil {
		return false, 0
	}
	if now.Sub(e.start) >= l.window {
		delete(l.entries, key)
		return false, 0
	}
	if e.count >= l.max {
		return true, l.window - now.Sub(e.start)
	}
	return false, 0
}

func (l *limiter) fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) > 50_000 {
		for k, e := range l.entries {
			if now.Sub(e.start) >= l.window {
				delete(l.entries, k)
			}
		}
	}
	e := l.entries[key]
	if e == nil || now.Sub(e.start) >= l.window {
		if len(l.entries) > 50_000 {
			return // full of live entries: stop tracking new keys rather than grow without bound
		}
		l.entries[key] = &limitEntry{count: 1, start: now}
		return
	}
	e.count++
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	delete(l.entries, key)
	l.mu.Unlock()
}

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// MinPasswordLength is the shortest password a new or changed account may
// have, in characters. Kura lives on a home network (ADR 0025): any
// non-empty password will do.
const MinPasswordLength = 1

// passwordProblem says what is wrong with a new password, or "" when it is
// acceptable: at least MinPasswordLength characters and at most 1024 bytes.
// The username is not consulted; it stays a parameter so that a stricter
// rule can come back without changing the callers.
func passwordProblem(_ string, password string) string {
	if len(password) > 1024 {
		return "at most 1024 bytes"
	}
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return "required"
	}
	return ""
}

func (c credentials) validate(newAccount bool) error {
	fields := map[string]string{}
	if !usernameRe.MatchString(c.Username) {
		fields["username"] = "1 to 64 characters from A-Z, a-z, 0-9 and . _ @ -"
	}
	switch {
	case len(c.Password) > 1024:
		fields["password"] = "at most 1024 bytes"
	case newAccount:
		if why := passwordProblem(c.Username, c.Password); why != "" {
			fields["password"] = why
		}
	case c.Password == "":
		fields["password"] = "required"
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	return nil
}

// fromLoopback reports whether a request was made on the machine itself: the
// peer address is loopback and nothing says a proxy passed it on. A reverse
// proxy on the same host connects from loopback too, so a request that
// carries a forwarding header counts as remote unless the proxy is a
// configured trusted proxy, in which case the address it reports decides.
func (s *Server) fromLoopback(r *http.Request) bool {
	peer := remoteAddr(r)
	if !peer.IsValid() || !peer.IsLoopback() {
		return false
	}
	if s.trusted(peer) {
		return s.clientIP(r).IsLoopback()
	}
	for _, h := range []string{"X-Forwarded-For", "Forwarded", "X-Forwarded-Host", "X-Real-Ip"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	return true
}

// setupTokenRequired reports whether this request must present the setup
// token to create the administrator: only when it comes from outside the
// local network (ADR 0025).
func (s *Server) setupTokenRequired(r *http.Request) bool {
	return s.cfg.SetupToken != "" && !s.fromLocalNetwork(r)
}

// fromLocalNetwork reports whether a request comes from this machine or the
// local network: the client address (the peer, or what a trusted proxy
// reports) is loopback, private, link-local or carrier-grade NAT. A request
// that an untrusted proxy passed on is judged by the left-most address in
// X-Forwarded-For when there is one, so that a proxy on the same machine
// does not make every visitor local.
func (s *Server) fromLocalNetwork(r *http.Request) bool {
	if s.fromLoopback(r) {
		return true
	}
	peer := remoteAddr(r)
	if !peer.IsValid() || !localAddr(peer) {
		return false
	}
	if s.trusted(peer) {
		return localAddr(s.clientIP(r))
	}
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		a, err := netip.ParseAddr(strings.TrimSpace(strings.Split(fwd, ",")[0]))
		return err == nil && localAddr(a)
	}
	for _, h := range []string{"Forwarded", "X-Real-Ip"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	return true
}

const setupTokenHeader = "X-Setup-Token"

// hash runs one argon2 computation at a time per slot, so a burst of logins
// cannot allocate memory without bound.
func (s *Server) hash(ctx context.Context, fn func()) error {
	select {
	case s.hashSem <- struct{}{}:
		defer func() { <-s.hashSem }()
		fn()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) error {
	n, err := s.app.Store.Keyed().CountUsers(r.Context())
	if err != nil {
		return err
	}
	// token_required tells this caller whether it would have to send the
	// setup token; a browser on the machine itself does not.
	return writeJSON(w, http.StatusOK, M{"needs_setup": n == 0, "token_required": n == 0 && s.setupTokenRequired(r)})
}

// handleSetup creates the administrator. It works only while no user
// exists, and from anywhere but loopback only with the setup token that
// kura serve printed at start-up.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		credentials
		SetupToken string `json:"setup_token"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	in := body.credentials
	ctx, st := r.Context(), s.app.Store
	if n, err := st.Q().CountUsers(ctx); err != nil {
		return err
	} else if n > 0 {
		return errConflict("already_set_up", "an administrator already exists")
	}
	if s.setupTokenRequired(r) {
		now, ipKey := st.Clock(), "setup:"+s.clientIP(r).String()
		if blocked, wait := s.limitIP.blocked(ipKey, now); blocked {
			return &Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many wrong setup tokens; try again later", RetryAfter: wait}
		}
		token := body.SetupToken
		if token == "" {
			token = r.Header.Get(setupTokenHeader)
		}
		if token == "" {
			return &Error{Status: http.StatusForbidden, Code: "setup_token_required",
				Message: "first-run setup from another machine needs the setup token: it is in the server log and in the file setup-token in the data directory"}
		}
		if subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(hashToken(s.cfg.SetupToken))) != 1 {
			s.limitIP.fail(ipKey, now)
			return &Error{Status: http.StatusForbidden, Code: "setup_token_invalid", Message: "the setup token is not the one this server printed at start-up"}
		}
	}
	if err := in.validate(true); err != nil {
		return err
	}
	var phc string
	var herr error
	if err := s.hash(ctx, func() { phc, herr = HashPassword(in.Password, s.cfg.Argon2) }); err != nil {
		return err
	}
	if herr != nil {
		return herr
	}
	var id int64
	err := st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountUsers(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return errConflict("already_set_up", "an administrator already exists")
		}
		now := st.Now()
		if id, err = q.InsertUser(ctx, db.InsertUserParams{Username: in.Username, PasswordHash: phc, CreatedAt: now, UpdatedAt: now}); err != nil {
			return err
		}
		return st.Emit(ctx, q, "auth.setup", M{"user_id": id})
	})
	if err != nil {
		return err
	}
	if s.cfg.OnSetup != nil {
		s.cfg.OnSetup()
	}
	return writeJSON(w, http.StatusCreated, M{"user": M{"id": id, "username": in.Username, "role": "admin"}})
}

// handleChangePassword replaces the caller's password. It needs the current
// password even from a signed-in session, so a borrowed browser cannot lock
// the owner out. Every other session of the user ends; the session that made
// the request stays. API keys are not touched: they are revoked one by one.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	p := principalOf(r)
	if p.UserID == 0 {
		return &Error{Status: http.StatusForbidden, Code: "no_user", Message: "a system API key belongs to no user and has no password to change"}
	}
	fields := map[string]string{}
	if in.Current == "" || len(in.Current) > 1024 {
		fields["current_password"] = "required, at most 1024 bytes"
	}
	if why := passwordProblem(p.Username, in.New); why != "" {
		fields["new_password"] = why
	} else if in.New == in.Current {
		fields["new_password"] = "must differ from the current password"
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	ctx, st := r.Context(), s.app.Store
	now := st.Clock()
	limitKey := fmt.Sprintf("password:%d", p.UserID)
	if blocked, wait := s.limitID.blocked(limitKey, now); blocked {
		return &Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many wrong passwords; try again later", RetryAfter: wait}
	}
	u, err := st.Q().GetUser(ctx, p.UserID)
	if err != nil {
		return err
	}
	ok := false
	if err := s.hash(ctx, func() { ok = VerifyPassword(in.Current, u.PasswordHash) }); err != nil {
		return err
	}
	if !ok {
		s.limitID.fail(limitKey, now)
		return &Error{Status: http.StatusForbidden, Code: "wrong_password", Message: "the current password is wrong"}
	}
	s.limitID.reset(limitKey)
	var phc string
	var herr error
	if err := s.hash(ctx, func() { phc, herr = HashPassword(in.New, s.cfg.Argon2) }); err != nil {
		return err
	}
	if herr != nil {
		return herr
	}
	var ended int64
	err = st.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpdateUserPassword(ctx, db.UpdateUserPasswordParams{PasswordHash: phc, UpdatedAt: st.Now(), ID: u.ID}); err != nil {
			return err
		}
		// SessionID is 0 for an API-key request, which then ends them all.
		var err error
		if ended, err = q.DeleteOtherSessions(ctx, db.DeleteOtherSessionsParams{UserID: u.ID, ID: p.SessionID}); err != nil {
			return err
		}
		return st.Emit(ctx, q, "auth.password_changed", M{"user_id": u.ID, "sessions_ended": ended})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// dummyHash is verified when the username is unknown, so that a login
// attempt costs the same whether or not the account exists.
var dummyHash = sync.OnceValue(func() string {
	h, _ := HashPassword("kura-no-such-user", Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1})
	return h
})

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) error {
	var in credentials
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := in.validate(false); err != nil {
		return err
	}
	ctx, st := r.Context(), s.app.Store
	now := st.Clock()
	ipKey, idKey := s.clientIP(r).String(), strings.ToLower(in.Username)
	for _, c := range []struct {
		l   *limiter
		key string
	}{{s.limitIP, ipKey}, {s.limitID, idKey}} {
		if blocked, wait := c.l.blocked(c.key, now); blocked {
			return &Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many failed sign-in attempts; try again later", RetryAfter: wait}
		}
	}
	u, err := st.Q().GetUserByUsername(ctx, in.Username)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	ok := false
	if err := s.hash(ctx, func() {
		if found {
			ok = VerifyPassword(in.Password, u.PasswordHash)
		} else {
			VerifyPassword(in.Password, s.dummy())
		}
	}); err != nil {
		return err
	}
	if !ok {
		s.limitIP.fail(ipKey, now)
		s.limitID.fail(idKey, now)
		return &Error{Status: http.StatusUnauthorized, Code: "invalid_credentials", Message: "wrong username or password"}
	}
	s.limitID.reset(idKey)
	token, err := newToken()
	if err != nil {
		return err
	}
	// Expired sessions are removed here, at a low rate, instead of by a timer.
	_, _ = st.Q().DeleteExpiredSessions(ctx, db.DeleteExpiredSessionsParams{Now: store.FormatTime(now), IdleCutoff: store.FormatTime(now.Add(-s.cfg.SessionIdle))})
	if _, err := st.Q().InsertSession(ctx, db.InsertSessionParams{TokenHash: hashToken(token), UserID: u.ID, CreatedAt: store.FormatTime(now),
		LastSeenAt: store.FormatTime(now), ExpiresAt: store.FormatTime(now.Add(s.cfg.SessionAbsolute))}); err != nil {
		return err
	}
	s.setCookie(w, r, token)
	return writeJSON(w, http.StatusOK, M{"user": M{"id": u.ID, "username": u.Username, "role": u.Role},
		"expires_at": store.FormatTime(now.Add(s.cfg.SessionAbsolute)), "idle_timeout_seconds": int(s.cfg.SessionIdle.Seconds())})
}

// dummy returns a hash with the configured cost for unknown usernames.
func (s *Server) dummy() string {
	if s.cfg.Argon2 == DefaultArgon2 {
		return defaultDummy()
	}
	return dummyHash()
}

var defaultDummy = sync.OnceValue(func() string {
	h, _ := HashPassword("kura-no-such-user", DefaultArgon2)
	return h
})

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) error {
	if p := principalOf(r); p != nil && p.SessionID != 0 {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			return err
		}
		if err := s.app.Store.Q().DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
			return err
		}
	}
	s.clearCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) error {
	p := principalOf(r)
	return writeJSON(w, http.StatusOK, M{"user": M{"id": p.UserID, "username": p.Username, "role": "admin"}, "auth": p.Via, "scopes": orEmpty(p.Scopes)})
}

func apiKeyDTO(k store.APIKey) M {
	out := M{"id": k.ID, "name": k.Name, "prefix": k.Prefix, "scopes": orEmpty(k.Scopes), "system": k.System(), "created_at": k.CreatedAt, "last_used_at": nil, "revoked_at": nil}
	if k.LastUsedAt.Valid {
		out["last_used_at"] = k.LastUsedAt.String
	}
	if k.RevokedAt.Valid {
		out["revoked_at"] = k.RevokedAt.String
	}
	return out
}

// handleListAPIKeys lists the caller's keys and the system keys, the ones
// `kura apikey create` made: there is one administrator, and a key that
// could not be seen here could not be revoked here either.
func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.ListAPIKeys(r.Context(), principalOf(r).UserID)
	if err != nil {
		return err
	}
	items := make([]M, 0, len(rows))
	for _, k := range rows {
		items = append(items, apiKeyDTO(k))
	}
	return writeJSON(w, http.StatusOK, M{"items": items, "total": len(items), "available_scopes": Scopes})
}

// handleCreateAPIKey returns the key once. Only its SHA-256 is stored.
// Without scopes the key may do everything its user may; with scopes it may
// call only the routes that name one of them. The key is made by
// store.CreateAPIKey, as `kura apikey create` makes one.
func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	k, key, err := s.app.Store.CreateAPIKey(r.Context(), principalOf(r).UserID, in.Name, in.Scopes)
	switch {
	case errors.Is(err, store.ErrAPIKeyName):
		return errField("name", "1 to 100 characters")
	case errors.Is(err, store.ErrAPIKeyScope):
		return errField("scopes", "unknown scope; the scopes are: "+strings.Join(Scopes, ", "))
	case err != nil:
		return err
	}
	out := apiKeyDTO(k)
	out["key"] = key
	return writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	err = s.app.Store.RevokeAPIKey(r.Context(), principalOf(r).UserID, id)
	if errors.Is(err, store.ErrAPIKeyNotFound) {
		return errNotFound("API key")
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
