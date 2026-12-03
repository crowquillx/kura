package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// uploadStore keeps the .torrent and .nzb files a person hands over, under
// <data>/uploads, named by the SHA-256 of their content. They are Kura's
// own files, never media. A .torrent may carry a tracker passkey, so the
// directory and the files are readable by Kura's user only. Nothing deletes
// them yet; they are small.
type uploadStore struct{ dir string }

var uploadRef = regexp.MustCompile(`^[0-9a-f]{64}\.(?:torrent|nzb)$`)

func (u uploadStore) Put(data []byte, ext string) (string, error) {
	if ext != "torrent" && ext != "nzb" {
		return "", fmt.Errorf("uploads: unknown kind %q", ext)
	}
	sum := sha256.Sum256(data)
	ref := hex.EncodeToString(sum[:]) + "." + ext
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return "", err
	}
	final := filepath.Join(u.dir, ref)
	if _, err := os.Lstat(final); err == nil {
		return ref, nil
	}
	tmp := final + ".part"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return ref, nil
}

func (u uploadStore) Get(ref string) ([]byte, error) {
	if !uploadRef.MatchString(ref) {
		return nil, errors.New("uploads: not a reference")
	}
	return os.ReadFile(filepath.Join(u.dir, ref)) //kura:allow-content-io reads a .torrent or .nzb a person handed to Kura, kept in Kura's data directory; never media
}
