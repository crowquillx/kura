package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/crowquillx/kura/internal/store"
)

// scopeList is the repeatable --scope flag.
type scopeList []string

func (s *scopeList) String() string { return strings.Join(*s, ",") }

func (s *scopeList) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

type apiKeyJSON struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Prefix     string   `json:"prefix"`
	Scopes     []string `json:"scopes"`
	System     bool     `json:"system"`
	CreatedAt  string   `json:"created_at"`
	LastUsedAt *string  `json:"last_used_at"`
	RevokedAt  *string  `json:"revoked_at"`
	// Key is set by create alone: it is not stored and cannot be read again.
	Key string `json:"key,omitempty"`
}

func apiKeyOut(k store.APIKey) apiKeyJSON {
	out := apiKeyJSON{ID: k.ID, Name: k.Name, Prefix: k.Prefix, Scopes: k.Scopes, System: k.System(), CreatedAt: k.CreatedAt}
	if out.Scopes == nil {
		out.Scopes = []string{}
	}
	if k.LastUsedAt.Valid {
		out.LastUsedAt = &k.LastUsedAt.String
	}
	if k.RevokedAt.Valid {
		out.RevokedAt = &k.RevokedAt.String
	}
	return out
}

// cmdAPIKey is "kura apikey create | list | revoke". It manages API keys in
// the data directory's database through the functions the HTTP API uses
// (store.CreateAPIKey and its neighbours), so a script or a media-server
// plugin can be given a key before a web account exists. A key made here is
// a system key: it belongs to no user. A running server on the same data
// directory looks every key up per request, so a new key works and a
// revoked one stops working at once.
//
// The key is written to standard output and nowhere else: not to the log,
// not into the event.
func (a *env) cmdAPIKey(args []string) error {
	const usage = "usage: kura apikey create --name NAME [--scope SCOPE ...] | list | revoke --id N"
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := a.flags("apikey " + args[0])
	asJSON := fs.Bool("json", false, "print JSON")
	switch args[0] {
	case "create":
		var scopes scopeList
		name := fs.String("name", "", "what the key is for (required), 1 to 100 characters")
		fs.Var(&scopes, "scope", "limit the key to a scope; may be repeated. Without it the key has full access. Scopes: "+strings.Join(store.APIKeyScopes, ", "))
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *name == "" {
			return errors.New("apikey create needs --name NAME")
		}
		k, key, err := a.store.CreateAPIKey(a.ctx, 0, *name, scopes)
		if err != nil {
			return err
		}
		if *asJSON {
			out := apiKeyOut(k)
			out.Key = key
			return a.printJSON(out)
		}
		// The key alone goes to standard output, so that it can be
		// captured: KEY=$(kura apikey create --name plugin).
		access := "full access"
		if len(k.Scopes) > 0 {
			access = "scopes " + strings.Join(k.Scopes, ", ")
		}
		fmt.Fprintf(a.errOut, "API key %d %q created (%s). It is shown once and cannot be read again:\n", k.ID, k.Name, access)
		fmt.Fprintln(a.out, key)
		return nil
	case "list":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		keys, err := a.store.ListAllAPIKeys(a.ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			out := make([]apiKeyJSON, 0, len(keys))
			for _, k := range keys {
				out = append(out, apiKeyOut(k))
			}
			return a.printJSON(out)
		}
		for _, k := range keys {
			owner, access, state, used := "system", "full access", "active", "never used"
			if !k.System() {
				owner = fmt.Sprintf("user %d", k.UserID)
			}
			if len(k.Scopes) > 0 {
				access = strings.Join(k.Scopes, ",")
			}
			if k.RevokedAt.Valid {
				state = "revoked " + k.RevokedAt.String
			}
			if k.LastUsedAt.Valid {
				used = "last used " + k.LastUsedAt.String
			}
			fmt.Fprintf(a.out, "%d\t%s…\t%s\t%s\t%s\t%s\tcreated %s\t%s\n", k.ID, k.Prefix, k.Name, owner, access, state, k.CreatedAt, used)
		}
		fmt.Fprintf(a.out, "%d API keys\n", len(keys))
		return nil
	case "revoke":
		id := fs.Int64("id", 0, "id of the key (required), from kura apikey list")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *id <= 0 {
			return errors.New("apikey revoke needs --id N")
		}
		if err := a.store.RevokeAnyAPIKey(a.ctx, *id); err != nil {
			if errors.Is(err, store.ErrAPIKeyNotFound) {
				return fmt.Errorf("API key %d does not exist or is already revoked", *id)
			}
			return err
		}
		fmt.Fprintf(a.out, "API key %d revoked\n", *id)
		return nil
	}
	return errors.New(usage)
}
