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
func (r *nopRelay) Disconnect(ports.Peer)          {}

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

func TestPerIPCap(t *testing.T) {
	url, ctx := serve(t, &ws.Handler{Relay: &nopRelay{}, Log: nopLog{}, MaxConnsPerIP: 2})
	var open []*websocket.Conn
	for i := 0; i < 2; i++ {
		c, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, c)
	}
	_, resp, err := websocket.Dial(ctx, url, nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third connection from one address not refused: %v", err)
	}
	// Closing one frees its place.
	open[0].Close(websocket.StatusNormalClosure, "")
	var c *websocket.Conn
	for i := 0; i < 50 && c == nil; i++ {
		time.Sleep(20 * time.Millisecond)
		c, _, _ = websocket.Dial(ctx, url, nil)
	}
	if c == nil {
		t.Fatal("place not freed after a close")
	}
	c.CloseNow()
	open[1].CloseNow()
}

// With a trusted proxy header configured, the cap counts the address it
// names, not the proxy's.
func TestPerIPCapUsesProxyHeader(t *testing.T) {
	url, ctx := serve(t, &ws.Handler{Relay: &nopRelay{}, Log: nopLog{}, MaxConnsPerIP: 1, ClientIPHeader: "Fly-Client-IP"})
	dial := func(ip string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Fly-Client-IP": {ip}}})
	}
	a, _, err := dial("203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseNow()
	b, _, err := dial("203.0.113.2")
	if err != nil {
		t.Fatalf("a second client address refused: %v", err)
	}
	defer b.CloseNow()
	if _, resp, err := dial("203.0.113.1"); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second connection from the same client address not refused: %v", err)
	}
}

// sender records the peer the relay sees, so the test can push frames at it.
type sender struct {
	mu   sync.Mutex
	peer ports.Peer
}

func (s *sender) HandleFrame(p ports.Peer, _ []byte) { s.mu.Lock(); s.peer = p; s.mu.Unlock() }
func (s *sender) Disconnect(ports.Peer)              {}

// A client that does not read is dropped once the bytes queued for it pass
// QueueBytes, even while the frame count is far below QueueSize.
func TestQueueBytesCap(t *testing.T) {
	s := &sender{}
	url, ctx := serve(t, &ws.Handler{Relay: s, Log: nopLog{}, QueueBytes: 1 << 20, QueueSize: 4096})
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.SetReadLimit(64 << 20) // so only the server's queue cap can drop it
	if err := c.Write(ctx, websocket.MessageBinary, []byte{1}); err != nil {
		t.Fatal(err)
	}
	var p ports.Peer
	for i := 0; i < 100 && p == nil; i++ {
		time.Sleep(10 * time.Millisecond)
		s.mu.Lock()
		p = s.peer
		s.mu.Unlock()
	}
	if p == nil {
		t.Fatal("no peer")
	}
	// 64 frames of 256 KB is 16 MiB: far over 1 MiB, though only 64 frames.
	chunk := make([]byte, 256<<10)
	for i := 0; i < 64; i++ {
		_ = p.Send(chunk)
	}
	// A timed-out read closes a coder/websocket connection, so count what
	// arrives instead of probing for the close.
	got := 0
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(rctx); err != nil {
			break
		}
		got++
	}
	if got >= 64 {
		t.Fatalf("all %d frames delivered; the client should have been dropped", got)
	}
}
