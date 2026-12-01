package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

// The installable web app's files: the manifest needs its own MIME type
// (Go doesn't know .webmanifest), and fixed-name files revalidate while
// hashed assets are cached for good.
func TestSPAWebAppFiles(t *testing.T) {
	s := &Server{Web: fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html>")},
		"manifest.webmanifest": {Data: []byte(`{"name":"TainerHub"}`)},
		"apple-touch-icon.png": {Data: []byte("\x89PNG\r\n\x1a\n")},
		"assets/app-abc123.js": {Data: []byte("console.log(1)")},
	}}
	h := s.spa()
	for _, tc := range []struct{ path, ctype, cache string }{
		{"/manifest.webmanifest", "application/manifest+json", "no-cache"},
		{"/apple-touch-icon.png", "image/png", "no-cache"},
		{"/assets/app-abc123.js", "text/javascript; charset=utf-8", "public, max-age=31536000, immutable"},
		{"/containers", "text/html; charset=utf-8", "no-cache"}, // SPA route falls back to index.html
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", tc.path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != tc.ctype {
			t.Errorf("%s: Content-Type %q, want %q", tc.path, got, tc.ctype)
		}
		if got := rec.Header().Get("Cache-Control"); got != tc.cache {
			t.Errorf("%s: Cache-Control %q, want %q", tc.path, got, tc.cache)
		}
	}
}
