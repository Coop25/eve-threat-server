package web

import (
	"errors"
	"io/fs"
	"log"
	"net/http"
	"path"
)

// staticTypes are the asset types served under /static/. HTML pages are
// served by their own guarded routes, never from here.
var staticTypes = map[string]string{
	".js":    "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".woff2": "font/woff2",
	".svg":   "image/svg+xml",
	".png":   "image/png",
}

// immutableCache is sent for font files, which never change under a name:
// browsers keep them for a year without asking again, so a replaced font
// must ship under a new file name (and the @font-face url in styles.css must
// change with it), or users keep the old file.
const immutableCache = "public, max-age=31536000, immutable"

// handleIndex serves the main scan screen.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	s.serveStatic(w, "index.html", "text/html; charset=utf-8")
}

// handleStaticAsset serves a script, stylesheet or font from the embedded files.
func (s *Server) handleStaticAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	ct, ok := staticTypes[path.Ext(name)]
	if !ok || path.Base(name) != name {
		http.NotFound(w, r)
		return
	}
	s.serveStatic(w, name, ct)
}

func (s *Server) serveStatic(w http.ResponseWriter, name, contentType string) {
	b, err := fs.ReadFile(s.deps.Static, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		log.Printf("read %s: %v", name, err)
		http.Error(w, "page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	if path.Ext(name) == ".woff2" {
		w.Header().Set("Cache-Control", immutableCache)
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}
