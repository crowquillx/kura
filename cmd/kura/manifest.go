package main

import (
	"bufio"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/importer"
)

// manifestFS builds an in-memory filesystem from the manifest files, for
// validating against a library Kura cannot reach. Link paths are placed
// under the first library storage root; every mount storage root becomes a
// mountpoint; target paths pass through the configured path map.
func (a *env) manifestFS() (fsmeta.FS, error) {
	roots, err := a.store.Q().ListStorageRoots(a.ctx)
	if err != nil {
		return nil, err
	}
	var pairs []fsmeta.Mapping
	if _, err := a.store.Setting(a.ctx, importer.SettingPathMap, &pairs); err != nil {
		return nil, err
	}
	pm, err := fsmeta.NewPathMap(pairs...)
	if err != nil {
		return nil, err
	}
	mem := fsmeta.NewMemFS()
	libPath := ""
	dev := uint64(100)
	for _, r := range roots {
		switch r.Kind {
		case "library":
			if libPath == "" {
				libPath = r.Path
			}
			if err := mem.AddDir(r.Path); err != nil {
				return nil, err
			}
		case "mount":
			dev++
			if err := mem.Mount(r.Path, dev); err != nil {
				return nil, err
			}
		}
	}
	if libPath == "" {
		return nil, fmt.Errorf("manifest mode needs a library storage root (import --root NAME --library-path PATH)")
	}
	mapped := func(p string) string {
		if m, err := pm.Forward(p); err == nil {
			return m
		}
		return p
	}
	scan := func(file string, fn func(left, right string) error) error {
		f, err := os.Open(file) //kura:allow-content-io reads a manifest TSV named on the command line, never media
		if err != nil {
			return err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 1<<20), 1<<24)
		for line := 1; sc.Scan(); line++ {
			if strings.TrimSpace(sc.Text()) == "" {
				continue
			}
			left, right, ok := strings.Cut(sc.Text(), "\t")
			if !ok {
				return fmt.Errorf("%s:%d: no tab", file, line)
			}
			if err := fn(left, right); err != nil {
				return fmt.Errorf("%s:%d: %w", file, line, err)
			}
		}
		return sc.Err()
	}
	if a.sizes != "" {
		err := scan(a.sizes, func(size, target string) error {
			n, err := strconv.ParseInt(strings.TrimSpace(size), 10, 64)
			if err != nil {
				return err
			}
			return mem.AddFile(mapped(path.Clean(target)), n)
		})
		if err != nil {
			return nil, err
		}
	}
	err = scan(a.manifest, func(link, target string) error {
		return mem.AddSymlink(path.Join(libPath, link), target)
	})
	if err != nil {
		return nil, err
	}
	return mem, nil
}
