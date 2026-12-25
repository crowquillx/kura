package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEventKindsAreRegistered reads the source of every package for the
// kinds passed to Emit and fails when one is missing from the registry
// that GET /events/kinds and the webhook settings list, or when the
// registry names a kind nothing writes.
func TestEventKindsAreRegistered(t *testing.T) {
	re := regexp.MustCompile(`Emit\([^"\n]*"([a-z_]+\.[a-z_.]+)"`)
	written := map[string]string{}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path) //kura:allow-content-io Go source of this repository, not media
		if err != nil {
			return err
		}
		for _, m := range re.FindAllSubmatch(src, -1) {
			written[string(m[1])] = path
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(written) < 50 {
		t.Fatalf("only %d kinds found in the source: the pattern no longer matches", len(written))
	}
	for kind, path := range written {
		if _, ok := eventKindText[kind]; !ok {
			t.Errorf("event kind %q (%s) is not in eventKindText", kind, path)
		}
	}
	for _, k := range EventKinds() {
		if written[k.Kind] == "" {
			t.Errorf("event kind %q is registered and nothing writes it", k.Kind)
		}
		if k.Description == "" {
			t.Errorf("event kind %q has no description", k.Kind)
		}
	}
}
