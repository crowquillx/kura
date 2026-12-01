// Package web embeds the built web interface. The interface is built by
// `make web` into web/dist; a checkout without a build holds only a
// placeholder file there, and Dist reports that no interface is present.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist returns the built interface. ok is false when web/dist has no
// index.html, which is the case until the interface is built.
func Dist() (ui fs.FS, ok bool) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, false
	}
	return sub, true
}
