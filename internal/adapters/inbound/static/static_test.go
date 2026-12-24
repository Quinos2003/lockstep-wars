package static

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
