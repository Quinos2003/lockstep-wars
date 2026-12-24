//go:build !js

package ws_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Quinos2003/lockstep-wars/internal/adapters/inbound/ws"
	"github.com/Quinos2003/lockstep-wars/internal/core/ports"
)

type nopRelay struct {
	mu     sync.Mutex
	frames int
}

func (r *nopRelay) HandleFrame(ports.Peer, []byte) { r.mu.Lock(); r.frames++; r.mu.Unlock() }
func (r *nopRelay) Disconnect(ports.Peer)           {}

type nopLog struct{}

func (nopLog) Printf(string, ...any) {}

func serve(t *testing.T, h *ws.Handler) (string, context.Context) {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), ctx
}

// closedSoon reports whether the server closes the connection: a read
// returns an error.
func closedSoon(ctx context.Context, c *websocket.Conn) bool {
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, _, err := c.Read(rctx)
	return err != nil && !strings.Contains(err.Error(), "deadline")
}

func TestConnectionCap(t *testing.T) {
	url, ctx := serve(t, &ws.Handler{Relay: &nopRelay{}, Log: nopLog{}, MaxConns: 1})
	a, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseNow()
	_, resp, err := websocket.Dial(ctx, url, nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second connection not refused: %v", err)
	}
}

func TestFrameRateLimitDropsFlooder(t *testing.T) {
	rel := &nopRelay{}
	url, ctx := serve(t, &ws.Handler{Relay: rel, Log: nopLog{}, FrameRate: 1, FrameBurst: 3})
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	for i := 0; i < 20; i++ {
		if c.Write(ctx, websocket.MessageBinary, []byte{1}) != nil {
			break
		}
	}
	if !closedSoon(ctx, c) {
		t.Fatal("flooding client was not disconnected")
	}
	rel.mu.Lock()
	defer rel.mu.Unlock()
	if rel.frames > 3 {
		t.Fatalf("%d frames reached the relay, burst is 3", rel.frames)
	}
}

func TestOversizedFrameIsRejected(t *testing.T) {
	url, ctx := serve(t, &ws.Handler{Relay: &nopRelay{}, Log: nopLog{}})
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_ = c.Write(ctx, websocket.MessageBinary, make([]byte, ws.ReadLimit+1))
	if !closedSoon(ctx, c) {
		t.Fatal("oversized frame accepted")
	}
}

func TestCrossOriginRejected(t *testing.T) {
	url, ctx := serve(t, &ws.Handler{Relay: &nopRelay{}, Log: nopLog{}})
	h := http.Header{}
	h.Set("Origin", "https://evil.example")
	_, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: h})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin upgrade not refused: %v", err)
	}
	url2, ctx2 := serve(t, &ws.Handler{Relay: &nopRelay{}, Log: nopLog{}, OriginPatterns: []string{"evil.example"}})
	c, _, err := websocket.Dial(ctx2, url2, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatalf("allow-listed origin refused: %v", err)
	}
	c.CloseNow()
}
