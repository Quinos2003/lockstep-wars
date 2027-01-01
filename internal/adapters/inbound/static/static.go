// Package static serves the built browser client. When a client accepts
// gzip and a precompressed "<file>.gz" sits next to the file, the
// compressed copy is served instead (sim.wasm shrinks about 3.5x).
package static

import (
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// CSP limits the page to its own scripts, styles and connections. The
// WASM sim needs 'wasm-unsafe-eval' (instantiation only, not JS eval);
// index.html keeps its stylesheet inline, hence 'unsafe-inline' for styles
// and nothing else. connect-src 'self' covers the same-origin websocket.
const CSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; connect-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

// acceptsGzip reports whether an Accept-Encoding header allows gzip: a
// "gzip" token (or "*") that is not weighted q=0.
func acceptsGzip(header string) bool {
	ok := false
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "gzip" && name != "*" {
			continue
		}
		zero := false
		for _, p := range strings.Split(params, ";") {
			k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
			if strings.EqualFold(strings.TrimSpace(k), "q") {
				v = strings.TrimRight(strings.TrimSpace(v), "0")
				zero = v == "" || v == "." || v == "0" || v == "0."
			}
		}
		if name == "gzip" {
			return !zero // an explicit gzip entry wins over *
		}
		ok = !zero
	}
	return ok
}

// Handler serves files from Dir.
type Handler struct {
	Dir string
	fs  http.Handler
}

// New builds a handler for dir.
func New(dir string) *Handler {
	return &Handler{Dir: dir, fs: http.FileServer(http.Dir(dir))}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Security-Policy", CSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Add("Vary", "Accept-Encoding")
	clean := path.Clean("/" + r.URL.Path)
	// Directory paths (the raw path, since Clean drops a trailing slash) go
	// to the file server, and so does ".../index.html", which ServeFile
	// answers with a redirect to "./" that must not be labelled gzip.
	if acceptsGzip(r.Header.Get("Accept-Encoding")) && !strings.HasSuffix(r.URL.Path, "/") &&
		!strings.HasSuffix(clean, "/index.html") {
		gz := filepath.Join(h.Dir, filepath.FromSlash(clean)) + ".gz"
		if st, err := os.Stat(gz); err == nil && !st.IsDir() {
			if ct := mime.TypeByExtension(path.Ext(clean)); ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			w.Header().Set("Content-Encoding", "gzip")
			http.ServeFile(w, r, gz)
			return
		}
	}
	h.fs.ServeHTTP(w, r)
}
