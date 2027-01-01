package static

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServesPrecompressedWhenAccepted(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "sim.wasm"), []byte("plain"), 0o644)
	os.WriteFile(filepath.Join(dir, "sim.wasm.gz"), []byte("gzipped"), 0o644)
	h := New(dir)

	req := httptest.NewRequest("GET", "/sim.wasm", nil)
	req.Header.Set("Accept-Encoding", "gzip, br")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Body.String() != "gzipped" || rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("got %q %v", rec.Body.String(), rec.Header())
	}

	req = httptest.NewRequest("GET", "/sim.wasm", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Body.String() != "plain" || rec.Header().Get("Content-Encoding") != "" {
		t.Fatal("served gzip to a client that did not accept it")
	}
}

func TestNoTraversal(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "dist")
	os.Mkdir(dir, 0o755)
	os.WriteFile(filepath.Join(root, "secret.gz"), []byte("nope"), 0o644)
	req := httptest.NewRequest("GET", "/x", nil)
	req.URL.Path = "/../secret"
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	New(dir).ServeHTTP(rec, req)
	if rec.Body.String() == "nope" || rec.Code == http.StatusOK && rec.Header().Get("Content-Encoding") == "gzip" {
		t.Fatal("path traversal served a file outside the directory")
	}
}

func TestAcceptsGzip(t *testing.T) {
	for h, want := range map[string]bool{
		"":                     false,
		"gzip":                 true,
		"GZIP":                 true,
		"br, gzip;q=0.5":       true,
		"gzip;q=0":             false,
		"gzip; q=0.000":        false,
		"gzip;q=0.001":         true,
		"*":                    true,
		"*;q=0":                false,
		"gzip;q=0, *":          false,
		"deflate, br":          false,
		"x-gzip":               false,
		"identity, gzip;q=1.0": true,
	} {
		if got := acceptsGzip(h); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", h, got, want)
		}
	}
}

// Every response carries the CSP and nosniff, compressed or not, and a
// refusal of gzip with q=0 gets the plain file.
func TestSecurityHeadersAndQZero(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<p>hi</p>"), 0o644)
	os.WriteFile(filepath.Join(dir, "sim.wasm"), []byte("plain"), 0o644)
	os.WriteFile(filepath.Join(dir, "sim.wasm.gz"), []byte("gzipped"), 0o644)
	h := New(dir)
	for _, c := range []struct{ path, enc, body string }{
		{"/", "", "<p>hi</p>"},
		{"/sim.wasm", "gzip", "gzipped"},
		{"/sim.wasm", "gzip;q=0", "plain"},
	} {
		req := httptest.NewRequest("GET", c.path, nil)
		req.Header.Set("Accept-Encoding", c.enc)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Body.String() != c.body {
			t.Errorf("%s (%q): body %q, want %q", c.path, c.enc, rec.Body.String(), c.body)
		}
		if rec.Header().Get("Content-Security-Policy") != CSP || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s (%q): headers %v", c.path, c.enc, rec.Header())
		}
	}
	for _, want := range []string{"script-src 'self' 'wasm-unsafe-eval'", "connect-src 'self'", "frame-ancestors 'none'", "object-src 'none'"} {
		if !strings.Contains(CSP, want) {
			t.Errorf("CSP lacks %q", want)
		}
	}
	if strings.Contains(CSP, "script-src 'self' 'unsafe-inline'") || strings.Contains(CSP, "'unsafe-eval'") {
		t.Error("CSP allows inline or eval'd script")
	}
}

// /index.html redirects to "./" without a gzip label, and a path with a
// trailing slash is never answered from a .gz file.
func TestIndexRedirectAndTrailingSlashSkipGzip(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<p>hi</p>"), 0o644)
	os.WriteFile(filepath.Join(dir, "index.html.gz"), []byte("gzipped"), 0o644)
	os.WriteFile(filepath.Join(dir, "sim.wasm"), []byte("plain"), 0o644)
	os.WriteFile(filepath.Join(dir, "sim.wasm.gz"), []byte("gzipped"), 0o644)
	h := New(dir)
	for _, p := range []string{"/index.html", "/index.html/", "/sim.wasm/"} {
		req := httptest.NewRequest("GET", p, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Content-Encoding") != "" || rec.Body.String() == "gzipped" {
			t.Errorf("%s: code %d, encoding %q, body %q", p, rec.Code, rec.Header().Get("Content-Encoding"), rec.Body.String())
		}
	}
}
