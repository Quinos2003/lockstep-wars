// Package replayhttp lets browsers list and download saved replays.
//
//	GET /api/replays        newest first: [{"name","size","modified"}]
//	GET /replays/{name}     the replay file
//
// Names are restricted to the characters replay files are written with,
// so a request can never reach outside the replay directory.
package replayhttp

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MaxListed caps the listing.
const MaxListed = 200

// Handler serves a replay directory.
type Handler struct{ Dir string }

// Entry is one listed replay.
type Entry struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// Register mounts the routes on mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/replays", h.list)
	mux.HandleFunc("GET /replays/{name}", h.get)
}

// ValidName reports whether name is a plain replay file name.
func ValidName(name string) bool {
	if !strings.HasSuffix(name, ".lswr") || strings.HasPrefix(name, ".") || len(name) > 128 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func (h *Handler) list(w http.ResponseWriter, _ *http.Request) {
	entries, err := os.ReadDir(h.Dir)
	if err != nil {
		http.Error(w, "replays unavailable", http.StatusServiceUnavailable)
		return
	}
	out := []Entry{}
	for _, e := range entries {
		if e.IsDir() || !ValidName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Entry{Name: e.Name(), Size: info.Size(), Modified: info.ModTime().UTC()})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Modified.Equal(out[j].Modified) {
			return out[i].Modified.After(out[j].Modified)
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > MaxListed {
		out = out[:MaxListed]
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = json.NewEncoder(w).Encode(out)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !ValidName(name) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, filepath.Join(h.Dir, name))
}
