package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/secretbox"
)

// TestSecretsAtRest: rows written in clear (as an older version left them)
// are sealed at the next start, once; nothing that is a secret is readable
// in the database afterwards; and everything still works, across restarts.
func TestSecretsAtRest(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	const siloKey, anidbPass = "silo-key-0123456789abcdef", "anidb-pass-0123456789"
	r.must(r.a.SetMediaServer(ctx, mediaserver.Config{Enabled: true, Kind: "silo", BaseURL: "http://silo.invalid", APIKey: siloKey}))
	cfg := DefaultAniDBSettings()
	cfg.Username, cfg.Password = "someone", anidbPass
	r.must(r.a.SetAniDBSettings(ctx, cfg, false))
	// An acquisition in flight: its candidates hold a magnet link.
	r.dec.HoldLinks = true
	rep, err := r.engine().RunMonitorSearch(ctx, r.monitor, true)
	r.must(err)
	r.must(r.drive())

	secrets := []string{acqToken, acqKey, siloKey, anidbPass, "magnet:?xt=urn:btih:"}
	clear := func() []string {
		dump, err := r.a.Store.Dump(ctx, "indexers", "backends", "settings", "acquisitions", "acquisition_history", "events", "jobs")
		r.must(err)
		var found []string
		for _, s := range secrets {
			if strings.Contains(dump, s) {
				found = append(found, s)
			}
		}
		return found
	}
	// The rig wrote the indexer and the backend row directly, in clear:
	// that is the state an upgrade finds.
	if got := clear(); len(got) != 2 {
		t.Fatalf("before the first restart, in clear: %v (want the indexer key and the backend secret)", got)
	}
	r.restart()
	if got := clear(); len(got) != 0 {
		t.Fatalf("in clear after the start-up pass: %v", got)
	}
	if n := eventKinds(t, r.a, "secrets.sealed"); n != 1 {
		t.Errorf("%d secrets.sealed events", n)
	}
	// Idempotent: another start seals nothing and writes nothing.
	before := stateHash(t, r.a)
	r.restart()
	if stateHash(t, r.a) != before || eventKinds(t, r.a, "secrets.sealed") != 1 {
		t.Error("a second start changed the stored secrets")
	}
	row, err := r.a.Store.Q().GetBackend(ctx, 1)
	r.must(err)
	ix, err := r.a.Store.Q().GetIndexer(ctx, 1)
	r.must(err)
	if !secretbox.IsSealed(row.Secret) || !secretbox.IsSealed(ix.ApiKey) {
		t.Fatalf("stored: %q %q", row.Secret, ix.ApiKey)
	}
	// Everything reads back.
	if ms, err := r.a.MediaServer(ctx); err != nil || ms.APIKey != siloKey {
		t.Errorf("media-server key: %v", err)
	}
	if ad, err := r.a.AniDBSettings(ctx); err != nil || ad.Password != anidbPass {
		t.Errorf("AniDB password: %v", err)
	}
	if _, bc, err := r.a.BackendAdapter(ctx, row); err != nil || bc.Secret != acqToken {
		t.Errorf("backend secret: %v", err)
	}
	if res := r.a.IndexerClient(ctx, ix).Test(ctx); !res.OK {
		t.Errorf("the indexer does not answer with the opened key: %+v", res)
	}
	// The acquisition goes on with its sealed download link.
	r.dec.ReleaseLinks()
	r.must(r.drive())
	if a, _ := r.a.Store.Q().GetAcquisition(ctx, rep.Grabbed[0]); a.State != acquire.StAvailable {
		t.Fatalf("the acquisition did not complete after the restart: %s (%s)", a.State, a.LastError)
	}
	if got := clear(); len(got) != 0 {
		t.Fatalf("in clear at the end: %v", got)
	}
	// The key file: owner only, and never in the database.
	info, err := os.Lstat(filepath.Join(r.dir, "secret.key"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", info, err)
	}
	key, _ := os.ReadFile(filepath.Join(r.dir, "secret.key"))
	if dump, _ := r.a.Store.Dump(ctx, "settings"); strings.Contains(dump, strings.TrimSpace(string(key))) {
		t.Error("the key is in the database")
	}
	// A value sealed for one use does not open as another.
	if r.a.OpenSecret(UseIndexerKey, row.Secret) != "" {
		t.Error("a backend secret opened as an indexer key")
	}
}

// TestSecretKeyFileElsewhere: the key file can live outside the data
// directory, where a backup of the directory does not carry it.
func TestSecretKeyFileElsewhere(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "keys", "kura.key")
	dir := t.TempDir()
	a, err := Open(t.Context(), Options{DataDir: dir, SecretKeyFile: keyFile})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if st := a.SecretsStatus(); st.State != "ok" || st.KeyFile != keyFile || !st.Created || len(st.KeyID) != 8 {
		t.Fatalf("status: %+v", st)
	}
	if _, err := os.Lstat(filepath.Join(dir, "secret.key")); err == nil {
		t.Error("a key file was also written into the data directory")
	}
	if _, err := os.Lstat(keyFile); err != nil {
		t.Error(err)
	}
	// A key file that is not a key stops the start instead of being replaced.
	a.Close()
	if err := os.WriteFile(keyFile, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), Options{DataDir: dir, SecretKeyFile: keyFile}); err == nil {
		t.Error("a damaged key file was accepted")
	}
}

// TestLockedSecretsSurviveASave: with another key file in place, saving
// settings without a new secret keeps the sealed one, so that the original
// key file still opens it; clearing a secret removes it all the same.
func TestLockedSecretsSurviveASave(t *testing.T) {
	r := newAcqRig(t)
	ctx := r.ctx
	const secret = "a-secret-0123456789"
	keyFile := filepath.Join(r.dir, "secret.key")
	save := func(value string) {
		t.Helper()
		ad := DefaultAniDBSettings()
		ad.Username, ad.Password = "someone", value
		r.must(r.a.SetAniDBSettings(ctx, ad, false))
		r.must(r.a.SetTMDBSettings(ctx, TMDBSettings{APIKey: value}, false))
		r.must(r.a.SetMediaServer(ctx, mediaserver.Config{Kind: "silo", BaseURL: "http://silo.invalid", APIKey: value}))
		_, err := r.a.SetAniListSettings(ctx, AniListInput{ClientID: ptr("4242"), ClientSecret: value})
		r.must(err)
	}
	read := func() [5]string {
		t.Helper()
		ad, err := r.a.AniDBSettings(ctx)
		r.must(err)
		tm, err := r.a.TMDBSettings(ctx)
		r.must(err)
		ms, err := r.a.MediaServer(ctx)
		r.must(err)
		al, err := r.a.AniListSettings(ctx)
		r.must(err)
		return [5]string{ad.Password, tm.APIKey, ms.APIKey, al.ClientSecret, al.Token}
	}
	save(secret)
	al, err := r.a.AniListSettings(ctx)
	r.must(err)
	al.Token, al.UserID = secret, 4242
	r.must(r.a.storeAniList(ctx, al))
	all := [5]string{secret, secret, secret, secret, secret}
	if read() != all {
		t.Fatal("the secrets were not stored")
	}
	key, err := os.ReadFile(keyFile)
	r.must(err)
	lock := func() {
		t.Helper()
		r.must(r.a.Close())
		r.must(os.Remove(keyFile))
		r.open()
		if st := r.a.SecretsStatus(); st.State != "locked" || read() != [5]string{} {
			t.Fatalf("with another key file: %+v", st)
		}
	}
	unlock := func() {
		t.Helper()
		r.must(r.a.Close())
		r.must(os.WriteFile(keyFile, key, 0o600))
		r.open()
	}

	lock()
	save("")
	unlock()
	if got := read(); got != all {
		t.Fatalf("after a save while locked and the original key file: %q", got)
	}
	if _, err := r.a.ResetSecrets(ctx); !errors.Is(err, ErrSecretsReadable) || read() != all {
		t.Errorf("a reset of secrets that can be read: %v", err)
	}

	lock()
	r.must(r.a.SetAniDBSettings(ctx, DefaultAniDBSettings(), true))
	r.must(r.a.SetTMDBSettings(ctx, TMDBSettings{}, true))
	r.must(r.a.ClearMediaServerKey(ctx))
	_, err = r.a.SetAniListSettings(ctx, AniListInput{ClearClientSecret: true})
	r.must(err)
	r.must(r.a.DisconnectAniList(ctx))
	unlock()
	if got := read(); got != [5]string{} {
		t.Fatalf("secrets cleared while locked came back: %q", got)
	}
}
