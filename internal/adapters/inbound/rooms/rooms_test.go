package rooms

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestListIsBuiltOncePerTTL(t *testing.T) {
	var calls atomic.Int32
	clock := time.Unix(1000, 0)
	h := &Handler{
		List: func() any { calls.Add(1); return []string{"a", "b"} },
		TTL:  time.Second,
		Now:  func() time.Time { return clock },
	}
	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/rooms", nil))
		return rec
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ { // many lobby tabs at once: no 429, one build
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := get(); rec.Code != http.StatusOK || rec.Body.String() != `["a","b"]` {
				t.Errorf("code %d body %q", rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("list built %d times for one TTL window", calls.Load())
	}
	clock = clock.Add(999 * time.Millisecond)
	get()
	if calls.Load() != 1 {
		t.Fatal("rebuilt before the TTL passed")
	}
	clock = clock.Add(time.Millisecond)
	if rec := get(); rec.Header().Get("Content-Type") != "application/json" || calls.Load() != 2 {
		t.Fatalf("after TTL: %d builds, headers %v", calls.Load(), rec.Header())
	}
}

func TestOnlyGetAndHead(t *testing.T) {
	h := &Handler{List: func() any { return nil }, TTL: time.Second}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/rooms", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rec.Code)
	}
}
