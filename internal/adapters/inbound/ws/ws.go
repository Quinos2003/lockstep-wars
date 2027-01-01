// Package ws exposes the relay service over WebSocket. Each connection is a
// ports.Peer with a bounded send queue drained by its own goroutine, so a
// slow client can never block the relay.
package ws

import (
	"context"
	"net"
	"net/http"
	"strings"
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
	QueueSize      int      // frames (0 = 4096)
	// QueueBytes caps bytes waiting to be written to one client (0 =
	// DefaultQueueBytes). It must hold a full Catchup: several frames of
	// about 256 KB sent back to back to a late joiner.
	QueueBytes int64

	// MaxConnsPerIP caps concurrent connections from one client address
	// (0 = DefaultMaxConnsPerIP), so one host cannot hold every room open.
	MaxConnsPerIP int
	// ClientIPHeader names a header carrying the client address, set by a
	// trusted proxy in front (for example "Fly-Client-IP"). Empty means use
	// the TCP peer address. Never set it without such a proxy: clients can
	// send any header.
	ClientIPHeader string

	// MaxConns caps concurrent connections (0 = DefaultMaxConns).
	MaxConns int64
	// FrameRate and FrameBurst bound incoming frames per connection with a
	// token bucket (0 = defaults). A client that exceeds it is dropped.
	FrameRate  float64
	FrameBurst float64

	conns atomic.Int64
	ipMu  sync.Mutex
	perIP map[string]int
}

// Defaults for the limits above. A normal client sends about 20 frames a
// second (one input or less plus one hash per tick).
const (
	DefaultMaxConns      = 1024
	DefaultMaxConnsPerIP = 8
	DefaultFrameRate     = 100
	DefaultFrameBurst    = 200
	DefaultQueueBytes    = 8 << 20
	// ReadLimit is the largest frame a client may send.
	ReadLimit = protocol.MaxFrameBytes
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
	c        *websocket.Conn
	out      chan []byte
	queued   atomic.Int64 // bytes in out, not yet written
	maxBytes int64
	once     sync.Once
	done     chan struct{}
	cancel   context.CancelFunc
}

// Send queues a frame. If the queue is full, by frames or by bytes, the
// client is too slow to keep up with lockstep and is disconnected; it can
// reconnect and catch up. Send never calls back into the relay: Close only
// cancels the connection, and the read loop's goroutine disconnects it.
func (c *conn) Send(frame []byte) error {
	select {
	case <-c.done:
		return nil
	default:
	}
	n := int64(len(frame))
	if c.queued.Add(n) > c.maxBytes {
		c.queued.Add(-n)
		c.Close()
		return nil
	}
	select {
	case c.out <- frame:
	default:
		c.queued.Add(-n)
		c.Close()
	}
	return nil
}

// clientIP is the address used for per-IP limits.
func (h *Handler) clientIP(r *http.Request) string {
	if h.ClientIPHeader != "" {
		if v := strings.TrimSpace(r.Header.Get(h.ClientIPHeader)); v != "" {
			return v
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// takeIP reserves a connection for an address, or reports the cap is hit.
func (h *Handler) takeIP(ip string) bool {
	max := h.MaxConnsPerIP
	if max <= 0 {
		max = DefaultMaxConnsPerIP
	}
	h.ipMu.Lock()
	defer h.ipMu.Unlock()
	if h.perIP == nil {
		h.perIP = map[string]int{}
	}
	if h.perIP[ip] >= max {
		return false
	}
	h.perIP[ip]++
	return true
}

func (h *Handler) releaseIP(ip string) {
	h.ipMu.Lock()
	defer h.ipMu.Unlock()
	if h.perIP[ip]--; h.perIP[ip] <= 0 {
		delete(h.perIP, ip)
	}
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
	ip := h.clientIP(r)
	if !h.takeIP(ip) {
		http.Error(w, "too many connections from this address", http.StatusTooManyRequests)
		return
	}
	defer h.releaseIP(ip)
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
	qb := h.QueueBytes
	if qb <= 0 {
		qb = DefaultQueueBytes
	}
	ctx, cancel := context.WithCancel(r.Context())
	c := &conn{c: wc, out: make(chan []byte, q), maxBytes: qb, done: make(chan struct{}), cancel: cancel}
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
			c.queued.Add(-int64(len(f)))
			if err != nil {
				c.Close()
				return
			}
		}
	}
}
