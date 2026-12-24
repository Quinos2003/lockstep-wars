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
	w.Header().Add("Vary", "Accept-Encoding")
	clean := path.Clean("/" + r.URL.Path)
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && !strings.HasSuffix(clean, "/") {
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
