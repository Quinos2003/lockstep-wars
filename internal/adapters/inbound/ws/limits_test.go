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
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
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

// hello is a valid first frame; the adapter closes anything else.
var hello = protocol.Encode(protocol.Hello{Room: "r", Name: "n", Players: 2})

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
		if c.Write(ctx, websocket.MessageBinary, hello) != nil {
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
	mu     sync.Mutex
	peer   ports.Peer
	frames int
}

func (s *sender) HandleFrame(p ports.Peer, _ []byte) {
	s.mu.Lock()
	s.peer = p
	s.frames++
	s.mu.Unlock()
}
func (s *sender) Disconnect(ports.Peer) {}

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
	if err := c.Write(ctx, websocket.MessageBinary, hello); err != nil {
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

func TestSilentConnectionIsClosed(t *testing.T) {
	url, ctx := serve(t, &ws.Handler{Relay: &nopRelay{}, Log: nopLog{}, HelloTimeout: 100 * time.Millisecond})
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if !closedSoon(ctx, c) {
		t.Fatal("a connection that never sent a frame was kept")
	}
}

// disconnectRelay counts how many connections the adapter dropped.
type disconnectRelay struct {
	nopRelay
	mu    sync.Mutex
	drops int
}

func (r *disconnectRelay) Disconnect(ports.Peer) { r.mu.Lock(); r.drops++; r.mu.Unlock() }

func (r *disconnectRelay) dropped() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.drops
}

// A client that keeps reading answers pings and stays; one that stops
// reading leaves pings unanswered, like a half-open socket, and is dropped.
// The test watches the server side (Disconnect calls): a client-side read
// timeout would close the client itself and prove nothing.
func TestUnansweredPingsDropTheClient(t *testing.T) {
	r := &disconnectRelay{}
	// A generous pong timeout: under -race a busy scheduler can delay a pong
	// well past 50 ms, and a healthy client must not be dropped for that.
	h := &ws.Handler{Relay: r, Log: nopLog{}, PingInterval: 30 * time.Millisecond, PingTimeout: 250 * time.Millisecond}
	url, ctx := serve(t, h)

	alive, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer alive.CloseNow()
	_ = alive.Write(ctx, websocket.MessageBinary, hello)
	go func() {
		for {
			if _, _, err := alive.Read(ctx); err != nil {
				return
			}
		}
	}()
	time.Sleep(600 * time.Millisecond) // many ping rounds
	if n := r.dropped(); n != 0 {
		t.Fatalf("a reading client was dropped (%d disconnects)", n)
	}

	dead, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dead.CloseNow()
	_ = dead.Write(ctx, websocket.MessageBinary, hello)
	deadline := time.Now().Add(2 * time.Second)
	for r.dropped() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := r.dropped(); n != 1 {
		t.Fatalf("%d disconnects, want only the client that never answered pings", n)
	}
}

// Normal frames are small; the one big frame allowed is the snapshot reply
// after the relay asks for one, and only once.
func TestReadLimitWidensOnlyForOneSnapshot(t *testing.T) {
	s := &sender{}
	url, ctx := serve(t, &ws.Handler{Relay: s, Log: nopLog{}})

	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	// Writes the server should refuse are best-effort: when its close wins
	// the race, the client's own write fails with a broken pipe.
	_ = c.Write(ctx, websocket.MessageBinary, make([]byte, ws.SmallReadLimit+1))
	if !closedSoon(ctx, c) {
		t.Fatal("an oversize normal frame was accepted")
	}

	c, _, err = websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_ = c.Write(ctx, websocket.MessageBinary, hello)
	var p ports.Peer
	for i := 0; i < 100 && p == nil; i++ {
		time.Sleep(10 * time.Millisecond)
		s.mu.Lock()
		p = s.peer
		s.mu.Unlock()
	}
	_ = p.Send(protocol.Encode(protocol.SnapshotRequest{Tick: 1}))
	if _, _, err := c.Read(ctx); err != nil { // the request reaches the client first
		t.Fatal(err)
	}
	snap := protocol.Encode(protocol.Snapshot{Tick: 1, Data: make([]byte, 100<<10)})
	if err := c.Write(ctx, websocket.MessageBinary, snap); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageBinary, []byte{2}); err != nil {
		t.Fatal(err)
	}
	_ = c.Write(ctx, websocket.MessageBinary, snap) // refused: best-effort
	if !closedSoon(ctx, c) {
		t.Fatal("a second big frame after one snapshot was accepted")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.frames < 3 {
		t.Fatalf("relay saw %d frames; the snapshot reply should have reached it", s.frames)
	}
}

func TestClientIPHeaderIsValidated(t *testing.T) {
	url, ctx := serve(t, &ws.Handler{Relay: &nopRelay{}, Log: nopLog{}, MaxConnsPerIP: 1, ClientIPHeader: "Fly-Client-IP"})
	dial := func(ip string) (*websocket.Conn, *http.Response, error) {
		h := http.Header{}
		if ip != "" {
			h.Set("Fly-Client-IP", ip)
		}
		return websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: h})
	}
	for _, bad := range []string{"", "not-an-ip", "1.2.3.4, 5.6.7.8"} {
		if _, resp, err := dial(bad); err == nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("header %q: want 400, got %v", bad, err)
		}
	}
	a, _, err := dial("2001:db8:1:2::1")
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseNow()
	if _, resp, err := dial("2001:db8:1:2:ffff::9"); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("a second address in the same /64 was not capped: %v", err)
	}
	b, _, err := dial("2001:db8:1:3::1")
	if err != nil {
		t.Fatalf("a different /64 was refused: %v", err)
	}
	defer b.CloseNow()
	c, _, err := dial("::ffff:198.51.100.7")
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if _, resp, err := dial("198.51.100.7"); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("IPv4-mapped and plain IPv4 not treated as one address: %v", err)
	}
}

func TestCloseAllFlushesAndCloses(t *testing.T) {
	s := &sender{}
	h := &ws.Handler{Relay: s, Log: nopLog{}}
	url, ctx := serve(t, h)
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_ = c.Write(ctx, websocket.MessageBinary, hello)
	var p ports.Peer
	for i := 0; i < 100 && p == nil; i++ {
		time.Sleep(10 * time.Millisecond)
		s.mu.Lock()
		p = s.peer
		s.mu.Unlock()
	}
	// Many frames queued at once: CloseAll must let them all go out first.
	const queued = 300
	for i := 0; i < queued-1; i++ {
		_ = p.Send(protocol.Encode(protocol.Hash{Tick: uint32(i)}))
	}
	_ = p.Send(protocol.Encode(protocol.Error{Text: "server restarting"}))
	done := make(chan struct{})
	go func() {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		h.CloseAll(cctx)
		close(done)
	}()
	var last []byte
	for i := 0; i < queued; i++ {
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("frame %d of %d lost on shutdown: %v", i, queued, err)
		}
		last = data
	}
	if m, _ := protocol.Decode(last); m == nil || m.Type() != protocol.TypeError {
		t.Fatalf("last frame %v, want the Error frame", m)
	}
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatalf("close status %v", err)
	}
	<-done
}

// A connection whose first frame is not a Hello is closed, so a junk frame
// cannot reset the hello deadline and hold a slot forever.
func TestFirstFrameMustBeHello(t *testing.T) {
	r := &nopRelay{}
	url, ctx := serve(t, &ws.Handler{Relay: r, Log: nopLog{}})
	for _, first := range [][]byte{{1}, protocol.Encode(protocol.Hash{Tick: 1})} {
		c, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Write(ctx, websocket.MessageBinary, first)
		_, _, err = c.Read(ctx)
		if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatalf("first frame % x: close %v, want policy violation", first, err)
		}
		c.CloseNow()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frames != 0 {
		t.Fatalf("relay saw %d frames from non-clients", r.frames)
	}
}
