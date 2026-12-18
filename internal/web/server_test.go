package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/static"
)

type failingPinger struct{}

func (failingPinger) Ping(context.Context) error { return errors.New("down") }

func TestHealthz(t *testing.T) {
	s := store.NewTestStore(t)
	srv := NewServer(Deps{DB: s})
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"ok":true}` {
		t.Fatalf("body = %q", got)
	}
}

func TestHealthzDBDown(t *testing.T) {
	srv := NewServer(Deps{DB: failingPinger{}})
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
}

// TestStaticServesFonts checks the embedded woff2 fonts are served with their
// type and a long cache lifetime, and that unknown fonts are 404.
func TestStaticServesFonts(t *testing.T) {
	s := &Server{deps: Deps{Static: static.FS}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /static/{name}", s.handleStaticAsset)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/barlow-semi-condensed-400.woff2", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "font/woff2" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", got)
	}
	if !strings.HasPrefix(rec.Body.String(), "wOF2") {
		t.Errorf("body does not start with wOF2")
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/styles.css", nil))
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("styles.css Cache-Control = %q, want no-cache", got)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/nope.woff2", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("nope.woff2 status = %d, want 404", rec.Code)
	}
}

// TestStaticServesFavicon checks the radar favicon is served as SVG.
func TestStaticServesFavicon(t *testing.T) {
	s := &Server{deps: Deps{Static: static.FS}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /static/{name}", s.handleStaticAsset)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/favicon.svg", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/svg+xml" {
		t.Errorf("Content-Type = %q, want image/svg+xml", got)
	}
	if !strings.HasPrefix(rec.Body.String(), "<svg ") {
		t.Errorf("body does not start with <svg")
	}
}

// TestStaticServesTouchIcon checks the Home Screen icon is served as PNG.
func TestStaticServesTouchIcon(t *testing.T) {
	s := &Server{deps: Deps{Static: static.FS}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /static/{name}", s.handleStaticAsset)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/apple-touch-icon.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", got)
	}
	if !strings.HasPrefix(rec.Body.String(), "\x89PNG\r\n\x1a\n") {
		t.Errorf("body is not a PNG")
	}
}
