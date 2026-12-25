package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/crowquillx/kura/internal/store/db"
)

// API keys are created in two places, the HTTP API and `kura apikey`. Both
// call the functions of this file, so a key has one format, one hash and one
// way its scopes are stored, wherever it was made.

// APIKeyPrefix starts every API key.
const APIKeyPrefix = "kura_"

// ScopeReadMapping limits an API key to reading the mapping. The routes it
// covers are named in the route table of internal/api.
const ScopeReadMapping = "read:mapping"

// ScopeSonarrCompat limits an API key to the Sonarr-compatible API under
// /api/v3 (ADR 0027). Those routes take no other key.
const ScopeSonarrCompat = "sonarr_compat"

// ScopeReadCalendar limits an API key to the episode calendar. It is the
// only scope a key may have to be accepted in an address (?api_key=), on
// the routes that allow that.
const ScopeReadCalendar = "read:calendar"

// APIKeyScopes lists every API key scope.
var APIKeyScopes = []string{ScopeReadMapping, ScopeSonarrCompat, ScopeReadCalendar}

// SystemUsername is the name a request carries when its API key has no
// owning user.
const SystemUsername = "system"

var (
	// ErrAPIKeyName reports a key name that is empty or too long.
	ErrAPIKeyName = errors.New("the name of an API key is 1 to 100 characters")
	// ErrAPIKeyScope reports a scope that does not exist.
	ErrAPIKeyScope = errors.New("unknown API key scope")
	// ErrAPIKeyNotFound reports a key that does not exist, is already
	// revoked, or is not the caller's to revoke.
	ErrAPIKeyNotFound = errors.New("no such API key")
)

// APIKey is a stored API key. The key itself is not in it: only its SHA-256
// is stored.
type APIKey struct {
	ID int64
	// UserID is the owning user, or 0 for a system key.
	UserID     int64
	Name       string
	Prefix     string
	Scopes     []string
	CreatedAt  string
	LastUsedAt sql.NullString
	RevokedAt  sql.NullString
}

// System reports whether the key has no owning user.
func (k APIKey) System() bool { return k.UserID == 0 }

// HashToken is the stored form of a session token or an API key: the
// SHA-256 of the value, in hex.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewToken returns a 256-bit random value in URL-safe base64.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ParseAPIKeyScopes reads the stored scopes of a key. Text that is not a
// list yields a scope no route names: a key whose limits cannot be read is
// refused everywhere, never widened.
func ParseAPIKeyScopes(raw string) []string {
	var list []string
	if raw == "" || raw == "[]" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return []string{"invalid"}
	}
	return list
}

func knownScope(scope string) bool {
	for _, s := range APIKeyScopes {
		if s == scope {
			return true
		}
	}
	return false
}

// CreateAPIKey stores a new API key and returns it together with the key
// itself, which is not stored and cannot be read again. userID 0 makes a
// system key, one without an owning user. Without scopes the key has no
// limits; with scopes it may call only the routes that name one of them.
// The event it writes holds the name and the scopes, never the key.
func (s *Store) CreateAPIKey(ctx context.Context, userID int64, name string, scopes []string) (APIKey, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return APIKey{}, "", ErrAPIKeyName
	}
	held := []string{}
	for _, sc := range scopes {
		if !knownScope(sc) {
			return APIKey{}, "", fmt.Errorf("%w %q; the scopes are: %s", ErrAPIKeyScope, sc, strings.Join(APIKeyScopes, ", "))
		}
		dup := false
		for _, h := range held {
			dup = dup || h == sc
		}
		if !dup {
			held = append(held, sc)
		}
	}
	stored, err := json.Marshal(held)
	if err != nil {
		return APIKey{}, "", err
	}
	secret, err := NewToken()
	if err != nil {
		return APIKey{}, "", err
	}
	key := APIKeyPrefix + secret
	out := APIKey{UserID: userID, Name: name, Prefix: key[:len(APIKeyPrefix)+6], Scopes: held, CreatedAt: s.Now()}
	err = s.Tx(ctx, func(q *db.Queries) error {
		id, err := q.InsertAPIKey(ctx, db.InsertAPIKeyParams{UserID: NullInt(userID), Name: name, Prefix: out.Prefix,
			KeyHash: HashToken(key), Scopes: string(stored), CreatedAt: out.CreatedAt})
		if err != nil {
			return fmt.Errorf("insert API key: %w", err)
		}
		out.ID = id
		return s.Emit(ctx, q, "auth.api_key_created", map[string]any{"api_key_id": id, "name": name, "scopes": held, "system": userID == 0})
	})
	if err != nil {
		return APIKey{}, "", err
	}
	return out, key, nil
}

// ListAPIKeys returns the keys of a user together with the system keys, or,
// for userID 0, the system keys alone.
func (s *Store) ListAPIKeys(ctx context.Context, userID int64) ([]APIKey, error) {
	rows, err := s.rq.ListAPIKeys(ctx, NullInt(userID))
	if err != nil {
		return nil, fmt.Errorf("list API keys: %w", err)
	}
	out := make([]APIKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, apiKeyOf(r))
	}
	return out, nil
}

func apiKeyOf(r db.ListAPIKeysRow) APIKey {
	return APIKey{ID: r.ID, UserID: r.UserID.Int64, Name: r.Name, Prefix: r.Prefix, Scopes: ParseAPIKeyScopes(r.Scopes),
		CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, RevokedAt: r.RevokedAt}
}

// ListAllAPIKeys returns every key, whoever owns it. It is for the command
// line, whose operator holds the data directory.
func (s *Store) ListAllAPIKeys(ctx context.Context) ([]APIKey, error) {
	rows, err := s.q.ListAllAPIKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("list API keys: %w", err)
	}
	out := make([]APIKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, apiKeyOf(db.ListAPIKeysRow(r)))
	}
	return out, nil
}

// RevokeAPIKey ends a key that userID may end: one of its own, or a system
// key. Revocation is immediate, because every request looks the key up.
func (s *Store) RevokeAPIKey(ctx context.Context, userID, id int64) error {
	return s.revokeAPIKey(ctx, id, func(q *db.Queries) (int64, error) {
		return q.RevokeAPIKey(ctx, db.RevokeAPIKeyParams{RevokedAt: NullString(s.Now()), ID: id, UserID: NullInt(userID)})
	})
}

// RevokeAnyAPIKey ends a key whoever owns it. It is for the command line.
func (s *Store) RevokeAnyAPIKey(ctx context.Context, id int64) error {
	return s.revokeAPIKey(ctx, id, func(q *db.Queries) (int64, error) {
		return q.RevokeAnyAPIKey(ctx, db.RevokeAnyAPIKeyParams{RevokedAt: NullString(s.Now()), ID: id})
	})
}

func (s *Store) revokeAPIKey(ctx context.Context, id int64, revoke func(q *db.Queries) (int64, error)) error {
	return s.Tx(ctx, func(q *db.Queries) error {
		n, err := revoke(q)
		if err != nil {
			return fmt.Errorf("revoke API key %d: %w", id, err)
		}
		if n == 0 {
			return ErrAPIKeyNotFound
		}
		return s.Emit(ctx, q, "auth.api_key_revoked", map[string]any{"api_key_id": id})
	})
}
