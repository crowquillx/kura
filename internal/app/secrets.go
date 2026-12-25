package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/secretbox"
	"github.com/crowquillx/kura/internal/store/db"
)

// settingDataKey is the settings row that holds the data key, wrapped with
// the key of the key file. It is not a setting anyone edits and is not in
// SettingDefs.
const settingDataKey = "secrets.data_key"

// What a sealed value is used for; part of what is authenticated, so a
// ciphertext moved to another column does not open.
const (
	UseIndexerKey         = "indexer.api_key"
	UseBackendSecret      = "backend.secret"
	UseMediaServerKey     = "media_server.api_key"
	UseAniDBPassword      = "anidb.password"
	UseAcquisitionPayload = "acquisition.payload"
	// UseArrKey ("arr.api_key") is declared with the Arr sources.
)

// ErrSecretsLocked reports that the key file is not the one this database's
// secrets were sealed with: stored secrets cannot be read and new ones
// cannot be stored until the right key file is back or the secrets are
// reset.
var ErrSecretsLocked = errors.New("the secret key file does not match this database: put the original secret.key back, or run `kura secrets reset` and enter the secrets again")

// ErrSecretsReadable refuses to reset secrets that are not locked.
var ErrSecretsReadable = errors.New("the secret key file fits this database and the stored secrets can be read: there is nothing to reset")

type secretsState struct {
	mu      sync.Mutex
	box     *secretbox.Box
	keyPath string
	keyID   string
	created bool
	warned  map[string]bool
}

type dataKeyRecord struct {
	Version int    `json:"v"`
	Wrapped string `json:"wrapped"`
	// KeyID names the key file the data key was wrapped with (not secret).
	KeyID string `json:"key_id"`
}

// KeyPath is where the key file lives: Options.SecretKeyFile, or secret.key
// in the data directory.
func (a *App) KeyPath() string {
	if a.opts.SecretKeyFile != "" {
		return a.opts.SecretKeyFile
	}
	return filepath.Join(a.DataDir, "secret.key")
}

// openSecrets loads or creates the key file, loads or creates the data key
// and seals whatever the database still holds in clear. A key file that
// does not fit the database leaves the application running with its
// secrets locked.
func (a *App) openSecrets(ctx context.Context) error {
	st := &a.secrets
	st.keyPath, st.warned = a.KeyPath(), map[string]bool{}
	kek, created, err := secretbox.LoadOrCreateKey(st.keyPath)
	if err != nil {
		return fmt.Errorf("secret key file: %w", err)
	}
	st.created, st.keyID = created, secretbox.KeyID(kek)
	var rec dataKeyRecord
	found, err := a.Store.Setting(ctx, settingDataKey, &rec)
	if err != nil {
		return err
	}
	if !found {
		wrapped, err := secretbox.NewDataKey(kek)
		if err != nil {
			return err
		}
		rec = dataKeyRecord{Version: 1, Wrapped: wrapped, KeyID: st.keyID}
		if err := a.Store.SetSetting(ctx, settingDataKey, rec); err != nil {
			return err
		}
	}
	box, err := secretbox.Unwrap(kek, rec.Wrapped)
	if errors.Is(err, secretbox.ErrLocked) {
		a.Log.Error("the secret key file does not match this database; stored secrets cannot be read until the original key file is back or `kura secrets reset` is run",
			"key_file", st.keyPath, "key_id", st.keyID, "database_key_id", rec.KeyID)
		return nil
	}
	if err != nil {
		return err
	}
	st.box = box
	n, err := a.sealExisting(ctx)
	if err != nil {
		return fmt.Errorf("seal stored secrets: %w", err)
	}
	if n > 0 {
		a.Log.Info("sealed secrets that were stored in clear", "values", n)
		if err := a.Store.Emit(ctx, a.Store.Q(), "secrets.sealed", map[string]any{"values": n, "key_id": st.keyID}); err != nil {
			return err
		}
	}
	return nil
}

// SecretsStatus describes the encryption of stored secrets.
type SecretsStatus struct {
	// State is "ok" or "locked".
	State   string `json:"state"`
	KeyFile string `json:"key_file"`
	KeyID   string `json:"key_id"`
	// Created is true when this process wrote the key file.
	Created bool `json:"key_file_created"`
}

// SecretsStatus reports whether stored secrets can be read.
func (a *App) SecretsStatus() SecretsStatus {
	st := &a.secrets
	out := SecretsStatus{State: "ok", KeyFile: st.keyPath, KeyID: st.keyID, Created: st.created}
	if st.box == nil {
		out.State = "locked"
	}
	return out
}

// SealSecret encrypts a secret for storage. The empty value stays empty.
func (a *App) SealSecret(use, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if a.secrets.box == nil {
		return "", ErrSecretsLocked
	}
	return a.secrets.box.Seal(use, plain)
}

// resealSecret seals the secret of a configuration that replaces a stored
// one. An empty value means the stored secret could not be opened (or there
// is none) and keeps the sealed value as it is, so that the right key file
// still opens it; only clear removes it.
func (a *App) resealSecret(use, plain, stored string, clear bool) (string, error) {
	if plain == "" && !clear && secretbox.IsSealed(stored) {
		return stored, nil
	}
	return a.SealSecret(use, plain)
}

// OpenSecret decrypts a stored secret. A value that cannot be opened (the
// key file is another one, or the value is damaged) is returned empty, and
// the failure is logged once per use: the integration then behaves as if no
// secret were set, which its own checks report.
func (a *App) OpenSecret(use, stored string) string {
	if stored == "" || !secretbox.IsSealed(stored) {
		return stored
	}
	err := ErrSecretsLocked
	if a.secrets.box != nil {
		var plain string
		if plain, err = a.secrets.box.Unseal(use, stored); err == nil {
			return plain
		}
	}
	a.secrets.mu.Lock()
	first := !a.secrets.warned[use]
	a.secrets.warned[use] = true
	a.secrets.mu.Unlock()
	if first {
		a.Log.Error("a stored secret cannot be opened and is treated as not set", "use", use, "error", err)
	}
	return ""
}

// sealPayload seals the download links of acquisition candidates in a
// stored JSON list. Fields other than magnet and download_url are kept as
// they are, whatever they are.
func (a *App) sealPayload(text string) (string, bool, error) {
	var list []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &list); err != nil {
		return text, false, nil // not a list: nothing to seal
	}
	changed := false
	for _, c := range list {
		for _, field := range []string{"magnet", "download_url"} {
			var v string
			if raw, ok := c[field]; !ok || json.Unmarshal(raw, &v) != nil || v == "" || secretbox.IsSealed(v) {
				continue
			}
			sealed, err := a.SealSecret(UseAcquisitionPayload, v)
			if err != nil {
				return text, false, err
			}
			c[field], _ = json.Marshal(sealed)
			changed = true
		}
	}
	if !changed {
		return text, false, nil
	}
	b, err := json.Marshal(list)
	return string(b), err == nil, err
}

// sealExisting encrypts every secret the database still holds in clear. It
// is idempotent: a sealed value is left alone, so it runs at every start.
func (a *App) sealExisting(ctx context.Context) (int, error) {
	n := 0
	err := a.Store.Tx(ctx, func(q *db.Queries) error {
		n = 0
		indexers, err := q.ListIndexers(ctx)
		if err != nil {
			return err
		}
		for _, r := range indexers {
			if r.ApiKey == "" || secretbox.IsSealed(r.ApiKey) {
				continue
			}
			sealed, err := a.SealSecret(UseIndexerKey, r.ApiKey)
			if err != nil {
				return err
			}
			if err := q.SetIndexerAPIKey(ctx, db.SetIndexerAPIKeyParams{ApiKey: sealed, ID: r.ID}); err != nil {
				return err
			}
			n++
		}
		backends, err := q.ListBackends(ctx)
		if err != nil {
			return err
		}
		for _, r := range backends {
			if r.Secret == "" || secretbox.IsSealed(r.Secret) {
				continue
			}
			sealed, err := a.SealSecret(UseBackendSecret, r.Secret)
			if err != nil {
				return err
			}
			if err := q.SetBackendSecret(ctx, db.SetBackendSecretParams{Secret: sealed, ID: r.ID}); err != nil {
				return err
			}
			n++
		}
		arrs, err := q.ListArrSources(ctx)
		if err != nil {
			return err
		}
		for _, r := range arrs {
			if r.ApiKey == "" || secretbox.IsSealed(r.ApiKey) {
				continue
			}
			sealed, err := a.SealSecret(UseArrKey, r.ApiKey)
			if err != nil {
				return err
			}
			if err := q.SetArrSourceAPIKey(ctx, db.SetArrSourceAPIKeyParams{ApiKey: sealed, ID: r.ID}); err != nil {
				return err
			}
			n++
		}
		acqs, err := q.ListAcquisitionCandidates(ctx)
		if err != nil {
			return err
		}
		for _, r := range acqs {
			sealed, changed, err := a.sealPayload(r.Candidates)
			if err != nil {
				return err
			}
			if !changed {
				continue
			}
			if err := q.SetAcquisitionCandidates(ctx, db.SetAcquisitionCandidatesParams{Candidates: sealed, ID: r.ID}); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err != nil {
		return n, err
	}
	// The two configuration objects that hold a secret.
	var ms mediaserver.Config
	if found, err := a.Store.Setting(ctx, mediaserver.SettingKey, &ms); err != nil {
		return n, err
	} else if found && ms.APIKey != "" && !secretbox.IsSealed(ms.APIKey) {
		if ms.APIKey, err = a.SealSecret(UseMediaServerKey, ms.APIKey); err != nil {
			return n, err
		}
		if err := a.Store.SetSetting(ctx, mediaserver.SettingKey, ms); err != nil {
			return n, err
		}
		n++
	}
	ad := DefaultAniDBSettings()
	if found, err := a.Store.Setting(ctx, SettingKeyAniDB, &ad); err != nil {
		return n, err
	} else if found && ad.Password != "" && !secretbox.IsSealed(ad.Password) {
		if ad.Password, err = a.SealSecret(UseAniDBPassword, ad.Password); err != nil {
			return n, err
		}
		if err := a.Store.SetSetting(ctx, SettingKeyAniDB, ad); err != nil {
			return n, err
		}
		n++
	}
	var tm TMDBSettings
	if found, err := a.Store.Setting(ctx, SettingKeyTMDB, &tm); err != nil {
		return n, err
	} else if found && tm.APIKey != "" && !secretbox.IsSealed(tm.APIKey) {
		if tm.APIKey, err = a.SealSecret(UseTMDBKey, tm.APIKey); err != nil {
			return n, err
		}
		if err := a.Store.SetSetting(ctx, SettingKeyTMDB, tm); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ResetSecrets is the way out of a locked state when the original key file
// is gone: every sealed value is removed, a new data key is made for the
// key file that is there, and the secrets have to be entered again. It
// removes nothing that can be read: unless the secrets are locked it fails
// with ErrSecretsReadable.
func (a *App) ResetSecrets(ctx context.Context) (int, error) {
	if a.secrets.box != nil {
		return 0, ErrSecretsReadable
	}
	kek, _, err := secretbox.LoadOrCreateKey(a.KeyPath())
	if err != nil {
		return 0, err
	}
	n := 0
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		n = 0
		indexers, err := q.ListIndexers(ctx)
		if err != nil {
			return err
		}
		for _, r := range indexers {
			if secretbox.IsSealed(r.ApiKey) {
				if err := q.SetIndexerAPIKey(ctx, db.SetIndexerAPIKeyParams{ApiKey: "", ID: r.ID}); err != nil {
					return err
				}
				n++
			}
		}
		backends, err := q.ListBackends(ctx)
		if err != nil {
			return err
		}
		for _, r := range backends {
			if secretbox.IsSealed(r.Secret) {
				if err := q.SetBackendSecret(ctx, db.SetBackendSecretParams{Secret: "", ID: r.ID}); err != nil {
					return err
				}
				n++
			}
		}
		arrs, err := q.ListArrSources(ctx)
		if err != nil {
			return err
		}
		for _, r := range arrs {
			if secretbox.IsSealed(r.ApiKey) {
				if err := q.SetArrSourceAPIKey(ctx, db.SetArrSourceAPIKeyParams{ApiKey: "", ID: r.ID}); err != nil {
					return err
				}
				n++
			}
		}
		acqs, err := q.ListAcquisitionCandidates(ctx)
		if err != nil {
			return err
		}
		for _, r := range acqs {
			var list []map[string]json.RawMessage
			if json.Unmarshal([]byte(r.Candidates), &list) != nil {
				continue
			}
			changed := false
			for _, c := range list {
				for _, field := range []string{"magnet", "download_url"} {
					var v string
					if raw, ok := c[field]; ok && json.Unmarshal(raw, &v) == nil && secretbox.IsSealed(v) {
						delete(c, field)
						changed = true
					}
				}
			}
			if changed {
				b, _ := json.Marshal(list)
				if err := q.SetAcquisitionCandidates(ctx, db.SetAcquisitionCandidatesParams{Candidates: string(b), ID: r.ID}); err != nil {
					return err
				}
				n++
			}
		}
		hooks, err := q.ListWebhooks(ctx)
		if err != nil {
			return err
		}
		for _, w := range hooks {
			// A webhook without its URL can send nothing: it is switched
			// off until the URL is entered again.
			if secretbox.IsSealed(w.Url) || secretbox.IsSealed(w.Secret) || secretbox.IsSealed(w.Recipient) {
				if err := q.ClearWebhookSecrets(ctx, w.ID); err != nil {
					return err
				}
				n++
			}
		}
		return nil
	})
	if err != nil {
		return n, err
	}
	var ms mediaserver.Config
	if found, err := a.Store.Setting(ctx, mediaserver.SettingKey, &ms); err != nil {
		return n, err
	} else if found && secretbox.IsSealed(ms.APIKey) {
		ms.APIKey, ms.Enabled = "", false
		if err := a.Store.SetSetting(ctx, mediaserver.SettingKey, ms); err != nil {
			return n, err
		}
		n++
	}
	ad := DefaultAniDBSettings()
	if found, err := a.Store.Setting(ctx, SettingKeyAniDB, &ad); err != nil {
		return n, err
	} else if found && secretbox.IsSealed(ad.Password) {
		ad.Password = ""
		if err := a.Store.SetSetting(ctx, SettingKeyAniDB, ad); err != nil {
			return n, err
		}
		n++
	}
	var tm TMDBSettings
	if found, err := a.Store.Setting(ctx, SettingKeyTMDB, &tm); err != nil {
		return n, err
	} else if found && secretbox.IsSealed(tm.APIKey) {
		tm.APIKey = ""
		if err := a.Store.SetSetting(ctx, SettingKeyTMDB, tm); err != nil {
			return n, err
		}
		n++
	}
	var al AniListAccount
	if found, err := a.Store.Setting(ctx, SettingKeyAniList, &al); err != nil {
		return n, err
	} else if found && (secretbox.IsSealed(al.ClientSecret) || secretbox.IsSealed(al.Token)) {
		// Without its token the account is not connected any more.
		al.ClientSecret, al.Token, al.TokenExpiresAt, al.UserID, al.UserName, al.ConnectedAt, al.State = "", "", "", 0, "", "", nil
		if err := a.Store.SetSetting(ctx, SettingKeyAniList, al); err != nil {
			return n, err
		}
		n++
	}
	wrapped, err := secretbox.NewDataKey(kek)
	if err != nil {
		return n, err
	}
	if err := a.Store.SetSetting(ctx, settingDataKey, dataKeyRecord{Version: 1, Wrapped: wrapped, KeyID: secretbox.KeyID(kek)}); err != nil {
		return n, err
	}
	box, err := secretbox.Unwrap(kek, wrapped)
	if err != nil {
		return n, err
	}
	a.secrets.box, a.secrets.keyID = box, secretbox.KeyID(kek)
	return n, a.Store.Emit(ctx, a.Store.Q(), "secrets.reset", map[string]any{"values_removed": n, "key_id": a.secrets.keyID})
}
