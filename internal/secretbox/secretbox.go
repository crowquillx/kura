// Package secretbox encrypts the secrets Kura stores in its database:
// indexer keys, backend secrets, the media-server key, the AniDB password
// and the download links of acquisitions.
//
// It is envelope encryption from the standard library. A key file outside
// the database holds a 256-bit key-encryption key. The database holds one
// random 256-bit data key, wrapped with that key (AES-256-GCM); every secret
// is sealed with the data key (AES-256-GCM, a random 96-bit nonce per value,
// the value's use as additional data). Whoever has the database without the
// key file has ciphertext; whoever has both has everything.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Prefix marks a sealed value. A stored value without it is plaintext from
// before encryption was added, and is sealed at the next start.
const Prefix = "kura:v1:"

// KeySize is the size of both keys in bytes.
const KeySize = 32

var (
	// ErrLocked reports that the data key could not be unwrapped: the key
	// file is not the one this database was sealed with.
	ErrLocked = errors.New("secretbox: the secret key does not match this database")
	// ErrCorrupt reports a sealed value that does not open.
	ErrCorrupt = errors.New("secretbox: a sealed value does not open")
	// ErrKeyFile reports a key file that is not a key.
	ErrKeyFile = errors.New("secretbox: the key file does not hold a key")
)

// LoadOrCreateKey reads the key file, or creates it with a new random key
// when it does not exist. The file holds 64 hexadecimal digits and is
// readable by its owner only; created is true when it was written now.
func LoadOrCreateKey(path string) (key []byte, created bool, err error) {
	b, err := os.ReadFile(path) //kura:allow-content-io reads Kura's own secret key file, never media
	switch {
	case err == nil:
		key, err = hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(key) != KeySize {
			return nil, false, fmt.Errorf("%w: %s must hold %d hexadecimal digits", ErrKeyFile, path, 2*KeySize)
		}
		// Tighten a file someone copied with wider permissions.
		if info, serr := os.Lstat(path); serr == nil && info.Mode().Perm()&0o077 != 0 {
			_ = os.Chmod(path, 0o600)
		}
		return key, false, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, false, err
	}
	key = make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //kura:allow-content-io writes Kura's own secret key file once, when none exists
	if err != nil {
		return nil, false, err
	}
	_, werr := f.WriteString(hex.EncodeToString(key) + "\n")
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(path)
		return nil, false, werr
	}
	return key, true, nil
}

// KeyID is a short public name of a key: the first 8 hexadecimal digits of
// its SHA-256. It tells two key files apart without revealing either.
func KeyID(key []byte) string {
	sum := sha256.Sum256(append([]byte("kura key id\x00"), key...))
	return hex.EncodeToString(sum[:4])
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("secretbox: a key is %d bytes, not %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func seal(aead cipher.AEAD, plain, aad []byte) (string, error) {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, aad)), nil
}

func open(aead cipher.AEAD, text string, aad []byte) ([]byte, error) {
	raw, err := base64.RawStdEncoding.DecodeString(text)
	if err != nil || len(raw) < aead.NonceSize()+aead.Overhead() {
		return nil, ErrCorrupt
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], aad) //kura:allow-content-io cipher.AEAD.Open decrypts bytes in memory; no file is involved
	if err != nil {
		return nil, ErrCorrupt
	}
	return plain, nil
}

const wrapAAD = "kura data key v1"

// NewDataKey makes a random data key and returns it wrapped with the key of
// the key file, for storage in the database.
func NewDataKey(kek []byte) (wrapped string, err error) {
	aead, err := gcm(kek)
	if err != nil {
		return "", err
	}
	dek := make([]byte, KeySize)
	if _, err := rand.Read(dek); err != nil {
		return "", err
	}
	return seal(aead, dek, []byte(wrapAAD))
}

// Box seals and opens values with one data key.
type Box struct{ aead cipher.AEAD }

// Unwrap opens a stored data key with the key of the key file. It fails
// with ErrLocked when the key file is another one.
func Unwrap(kek []byte, wrapped string) (*Box, error) {
	outer, err := gcm(kek)
	if err != nil {
		return nil, err
	}
	dek, err := open(outer, wrapped, []byte(wrapAAD))
	if err != nil {
		return nil, ErrLocked
	}
	inner, err := gcm(dek)
	if err != nil {
		return nil, err
	}
	return &Box{aead: inner}, nil
}

// IsSealed reports whether a stored value is ciphertext.
func IsSealed(s string) bool { return strings.HasPrefix(s, Prefix) }

// Seal encrypts a value for one use ("indexer.api_key"). The empty string
// stays empty, and a value that is sealed already is returned as it is, so
// sealing twice is harmless.
func (b *Box) Seal(use, plain string) (string, error) {
	if plain == "" || IsSealed(plain) {
		return plain, nil
	}
	s, err := seal(b.aead, []byte(plain), []byte(use))
	if err != nil {
		return "", err
	}
	return Prefix + s, nil
}

// Unseal decrypts a stored value. A value that is not sealed is plaintext
// from before encryption was added and is returned as it is.
func (b *Box) Unseal(use, stored string) (string, error) {
	if !IsSealed(stored) {
		return stored, nil
	}
	plain, err := open(b.aead, stored[len(Prefix):], []byte(use))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
