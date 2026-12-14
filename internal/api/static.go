package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	openapi "github.com/crowquillx/kura/api"
	"github.com/crowquillx/kura/web"
)

// embeddedUI returns the built web interface, or nil when the binary was
// built without one.
func embeddedUI() fs.FS {
	if ui, ok := web.Dist(); ok {
		return ui
	}
	return nil
}

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	_, err := w.Write(openapi.Document)
	return err
}

const placeholderPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Kura</title>
<link rel="stylesheet" href="/placeholder.css">
</head>
<body>
<main>
<h1>Kura</h1>
<p>The web interface is not built into this binary.</p>
<p>The server is running. The API is at <a href="/api/v1/health"><code>/api/v1</code></a> and its description at
<a href="/api/v1/openapi.yaml"><code>/api/v1/openapi.yaml</code></a>.</p>
<p>To include the interface, run <code>make web</code> and build again.</p>
</main>
</body>
</html>
`

const placeholderCSS = `body{font:16px/1.5 system-ui,sans-serif;margin:0;background:#f6f6f4;color:#1c1c1a}
main{max-width:40rem;margin:12vh auto;padding:0 1.5rem}
code{background:#e8e8e4;padding:.1em .3em;border-radius:3px}
@media (prefers-color-scheme:dark){body{background:#161614;color:#e8e8e4}code{background:#2a2a27}a{color:#9ec3ff}}
`

// serveUI serves the single-page application: a file when the path names
// one, index.html otherwise, so client-side routes survive a reload. Paths
// under /api never reach it.
func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	s.observe(w, r, "ui", func(w http.ResponseWriter, r *http.Request) error {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return &Error{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "only GET is served here"}
		}
		if s.ui == nil {
			switch r.URL.Path {
			case "/placeholder.css":
				w.Header().Set("Content-Type", "text/css; charset=utf-8")
				_, err := w.Write([]byte(placeholderCSS))
				return err
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, err := w.Write([]byte(placeholderPage))
			return err
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if info, err := fs.Stat(s.ui, name); err != nil || info.IsDir() {
			name = "index.html"
		}
		if name == "index.html" {
			// The entry page must be revalidated; hashed assets may be cached.
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, s.ui, name)
		return nil
	})
}
