// Package ws exposes the relay service over WebSocket. Each connection is a
// ports.Peer with a bounded send queue drained by its own goroutine, so a
// slow client can never block the relay.
package ws

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/ports"
)

// Relay is what the handler drives.
type Relay interface {
	HandleFrame(p ports.Peer, frame []byte)
	Disconnect(p ports.Peer)
}

// Handler upgrades HTTP requests to WebSocket connections.
type Handler struct {
	Relay          Relay
	Log            ports.Logger
	OriginPatterns []string // allowed cross-origin hosts; same-origin always allowed
	QueueSize      int

	// MaxConns caps concurrent connections (0 = DefaultMaxConns).
	MaxConns int64
	// FrameRate and FrameBurst bound incoming frames per connection with a
	// token bucket (0 = defaults). A client that exceeds it is dropped.
	FrameRate  float64
	FrameBurst float64

	conns atomic.Int64
}

// Defaults for the limits above. A normal client sends about 20 frames a
// second (one input or less plus one hash per tick).
const (
	DefaultMaxConns   = 1024
	DefaultFrameRate  = 100
	DefaultFrameBurst = 200
	// ReadLimit is the largest frame accepted: a snapshot plus headroom.
	ReadLimit = protocol.MaxSnapshotBytes + 1024
)

// bucket is a token-bucket rate limiter for one connection.
type bucket struct {
	tokens, rate, burst float64
	last                time.Time
}

func (b *bucket) allow(now time.Time) bool {
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

const writeTimeout = 5 * time.Second

type conn struct {
	c      *websocket.Conn
	out    chan []byte
	once   sync.Once
	done   chan struct{}
	cancel context.CancelFunc
}

// Send queues a frame. If the queue is full the client is too slow to keep
// up with lockstep and is disconnected; it can reconnect and catch up.
func (c *conn) Send(frame []byte) error {
	select {
	case <-c.done:
		return nil
	default:
	}
	select {
	case c.out <- frame:
	default:
		c.Close()
	}
	return nil
}

// Close shuts the connection down once.
func (c *conn) Close() {
	c.once.Do(func() {
		close(c.done)
		c.cancel()
	})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	max := h.MaxConns
	if max <= 0 {
		max = DefaultMaxConns
	}
	if h.conns.Add(1) > max {
		h.conns.Add(-1)
		http.Error(w, "server full", http.StatusServiceUnavailable)
		return
	}
	defer h.conns.Add(-1)
	// Accept rejects cross-origin requests unless the origin matches
	// OriginPatterns, which stops other sites from driving a player's
	// browser into the relay.
	wc, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.OriginPatterns})
	if err != nil {
		return
	}
	wc.SetReadLimit(ReadLimit)
	rate, burst := h.FrameRate, h.FrameBurst
	if rate <= 0 {
		rate = DefaultFrameRate
	}
	if burst <= 0 {
		burst = DefaultFrameBurst
	}
	limit := &bucket{tokens: burst, rate: rate, burst: burst, last: time.Now()}
	q := h.QueueSize
	if q <= 0 {
		q = 4096
	}
	ctx, cancel := context.WithCancel(r.Context())
	c := &conn{c: wc, out: make(chan []byte, q), done: make(chan struct{}), cancel: cancel}
	defer func() {
		h.Relay.Disconnect(c)
		c.Close()
		_ = wc.CloseNow()
	}()
	go c.writeLoop(ctx)
	for {
		typ, data, err := wc.Read(ctx)
		if err != nil {
			return
		}
		if !limit.allow(time.Now()) {
			_ = wc.Close(websocket.StatusPolicyViolation, "rate limit")
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		h.Relay.HandleFrame(c, data)
	}
}

func (c *conn) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-c.out:
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.c.Write(wctx, websocket.MessageBinary, f)
			cancel()
			if err != nil {
				c.Close()
				return
			}
		}
	}
}
