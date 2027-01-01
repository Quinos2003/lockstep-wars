// Package rooms serves the relay's room list as JSON. Building the list
// takes the relay's service lock, so the encoded result is cached for TTL
// and every caller in that window gets the same bytes: the lock is taken
// at most once per TTL however many lobby tabs poll.
package rooms

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Handler serves List() as JSON, rebuilt at most once per TTL.
type Handler struct {
	List func() any
	TTL  time.Duration
	Now  func() time.Time // nil means time.Now

	mu    sync.Mutex
	body  []byte
	built time.Time
	have  bool
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// snapshot returns the cached encoding, rebuilding it when older than TTL.
// Callers that arrive during a rebuild wait for it instead of starting
// another one.
func (h *Handler) snapshot() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if now := h.now(); !h.have || now.Sub(h.built) >= h.TTL {
		b, err := json.Marshal(h.List())
		if err != nil {
			return nil, err
		}
		h.body, h.built, h.have = b, now, true
	}
	return h.body, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	b, err := h.snapshot()
	if err != nil {
		http.Error(w, "room list unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}
