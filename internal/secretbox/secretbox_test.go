package secretbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "secret.key")
	key, created, err := LoadOrCreateKey(path)
	if err != nil || !created || len(key) != KeySize {
		t.Fatalf("create: %v %v %d", err, created, len(key))
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", info.Mode(), err)
	}
	again, created, err := LoadOrCreateKey(path)
	if err != nil || created || string(again) != string(key) {
		t.Fatalf("load: %v %v", err, created)
	}
	// A file with wider permissions is tightened, not refused.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadOrCreateKey(path); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Lstat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode after load: %v", info.Mode())
	}
	bad := filepath.Join(t.TempDir(), "bad.key")
	for _, body := range []string{"", "not hex", strings.Repeat("ab", 16), strings.Repeat("zz", 32)} {
		if err := os.WriteFile(bad, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadOrCreateKey(bad); !errors.Is(err, ErrKeyFile) {
			t.Errorf("key file %q: %v", body, err)
		}
	}
	if KeyID(key) == KeyID(make([]byte, KeySize)) || len(KeyID(key)) != 8 || strings.Contains(KeyID(key), string(key)) {
		t.Error("key id")
	}
}

func TestSealAndOpen(t *testing.T) {
	kek := []byte(strings.Repeat("k", KeySize))
	wrapped, err := NewDataKey(kek)
	if err != nil {
		t.Fatal(err)
	}
	box, err := Unwrap(kek, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "prowlarr-key-0123456789"
	sealed, err := box.Seal("indexer.api_key", secret)
	if err != nil || !IsSealed(sealed) || strings.Contains(sealed, secret) {
		t.Fatalf("seal: %q %v", sealed, err)
	}
	cases := []struct {
		name, use, stored, want string
		err                     error
	}{
		{"round trip", "indexer.api_key", sealed, secret, nil},
		{"plaintext from before passes through", "indexer.api_key", "legacy-key", "legacy-key", nil},
		{"empty stays empty", "indexer.api_key", "", "", nil},
		{"another use does not open it", "backend.secret", sealed, "", ErrCorrupt},
		{"a changed byte", "indexer.api_key", sealed[:len(sealed)-2] + "AA", "", ErrCorrupt},
		{"truncated", "indexer.api_key", Prefix + "AAAA", "", ErrCorrupt},
		{"not base64", "indexer.api_key", Prefix + "!!!", "", ErrCorrupt},
	}
	for _, c := range cases {
		got, err := box.Unseal(c.use, c.stored)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %q %v, want %q %v", c.name, got, err, c.want, c.err)
		}
	}
	// Sealing twice is harmless; two seals of one value differ.
	if twice, _ := box.Seal("indexer.api_key", sealed); twice != sealed {
		t.Error("a sealed value was sealed again")
	}
	if other, _ := box.Seal("indexer.api_key", secret); other == sealed {
		t.Error("two seals of one value are equal: the nonce is not random")
	}
	if empty, _ := box.Seal("x", ""); empty != "" {
		t.Error("the empty value was sealed")
	}
	// Another key file does not unwrap the data key.
	if _, err := Unwrap([]byte(strings.Repeat("x", KeySize)), wrapped); !errors.Is(err, ErrLocked) {
		t.Errorf("wrong key: %v", err)
	}
	if _, err := Unwrap(kek, "garbage"); !errors.Is(err, ErrLocked) {
		t.Errorf("garbage data key: %v", err)
	}
	// The same key file and data key open it in another process.
	box2, _ := Unwrap(kek, wrapped)
	if got, err := box2.Unseal("indexer.api_key", sealed); got != secret || err != nil {
		t.Errorf("second box: %q %v", got, err)
	}
}
