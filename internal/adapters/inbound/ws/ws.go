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
	// send any header. When set, a request without a valid address in it is
	// refused, since it did not come through the proxy.
	ClientIPHeader string

	// HelloTimeout is how long a new connection may take to send its first
	// frame (0 = DefaultHelloTimeout).
	HelloTimeout time.Duration
	// PingInterval and PingTimeout drive keepalive pings (0 = defaults). A
	// lobby client sends nothing, so pings, not traffic, find dead sockets.
	PingInterval time.Duration
	PingTimeout  time.Duration

	// MaxConns caps concurrent connections (0 = DefaultMaxConns).
	MaxConns int64
	// FrameRate and FrameBurst bound incoming frames per connection with a
	// token bucket (0 = defaults). A client that exceeds it is dropped.
	FrameRate  float64
	FrameBurst float64

	conns atomic.Int64
	ipMu  sync.Mutex
	perIP map[string]int
	live  map[*conn]struct{} // under ipMu, for CloseAll
}

// Defaults for the limits above. A normal client sends about 20 frames a
// second (one input or less plus one hash per tick).
const (
	DefaultMaxConns      = 1024
	DefaultMaxConnsPerIP = 8
	DefaultFrameRate     = 100
	DefaultFrameBurst    = 200
	DefaultQueueBytes    = 8 << 20
	DefaultHelloTimeout  = 10 * time.Second
	DefaultPingInterval  = 25 * time.Second
	DefaultPingTimeout   = 10 * time.Second

	// SmallReadLimit is the largest frame a client sends in normal play: an
	// Input is at most MaxCommandBytes plus its header, a Hello a few
	// hundred bytes.
	SmallReadLimit = 2048
	// ReadLimit is the largest frame a client may ever send: a Snapshot.
	// It is allowed for one frame after the relay asks this connection for
	// a snapshot, within snapshotWindow.
	ReadLimit      = protocol.MaxFrameBytes
	snapshotWindow = 10 * time.Second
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
	bigUntil atomic.Int64 // unix nanos until which one big frame may arrive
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
	if len(frame) > 0 && protocol.Type(frame[0]) == protocol.TypeSnapshotRequest {
		// The reply is the one frame a client sends that is bigger than
		// SmallReadLimit. The new limit applies from the next message read.
		c.bigUntil.Store(time.Now().Add(snapshotWindow).UnixNano())
		c.c.SetReadLimit(ReadLimit)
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

// clientIP is the key used for per-IP limits: the IPv4 address, or the
// IPv6 /64 (one host often holds a whole /64). With ClientIPHeader set it
// comes from that header, and ok is false when the header is missing or
// not an address, which means the request bypassed the proxy.
func (h *Handler) clientIP(r *http.Request) (key string, ok bool) {
	raw := ""
	if h.ClientIPHeader != "" {
		raw = strings.TrimSpace(r.Header.Get(h.ClientIPHeader))
	} else if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		raw = host
	} else {
		raw = r.RemoteAddr
	}
	ip := net.ParseIP(raw)
	if ip == nil {
		return "", false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String(), true
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64", true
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
	ip, ok := h.clientIP(r)
	if !ok {
		http.Error(w, "bad client address", http.StatusBadRequest)
		return
	}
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
	wc.SetReadLimit(SmallReadLimit)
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
	h.track(c, true)
	defer func() {
		h.track(c, false)
		h.Relay.Disconnect(c)
		c.Close()
		_ = wc.CloseNow()
	}()
	go c.writeLoop(ctx)
	go h.pingLoop(ctx, c)
	hello := h.HelloTimeout
	if hello <= 0 {
		hello = DefaultHelloTimeout
	}
	for first := true; ; first = false {
		rctx, rcancel := ctx, context.CancelFunc(func() {})
		if first {
			// A connection that never says Hello would hold a slot forever.
			rctx, rcancel = context.WithTimeout(ctx, hello)
		}
		typ, data, err := wc.Read(rctx)
		rcancel()
		if err != nil {
			return
		}
		if first && !isHello(typ, data) {
			// Only a Hello opens a session; anything else is not a client.
			_ = wc.Close(websocket.StatusPolicyViolation, "expected hello")
			return
		}
		c.afterRead(data)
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

func isHello(typ websocket.MessageType, data []byte) bool {
	if typ != websocket.MessageBinary {
		return false
	}
	m, err := protocol.Decode(data)
	return err == nil && m.Type() == protocol.TypeHello
}

// afterRead drops the read limit back to SmallReadLimit once the big frame
// allowed by a SnapshotRequest has arrived, or the window has passed, so a
// client gets at most one big frame per request.
func (c *conn) afterRead(data []byte) {
	until := c.bigUntil.Load()
	if until == 0 {
		return
	}
	snapshot := len(data) > 0 && protocol.Type(data[0]) == protocol.TypeSnapshot
	if snapshot || len(data) > SmallReadLimit || time.Now().UnixNano() > until {
		c.bigUntil.Store(0)
		c.c.SetReadLimit(SmallReadLimit)
	}
}

// pingLoop pings the client and drops it when a pong does not come back in
// time: it finds half-open sockets and idle lobby clients that are gone.
func (h *Handler) pingLoop(ctx context.Context, c *conn) {
	every, wait := h.PingInterval, h.PingTimeout
	if every <= 0 {
		every = DefaultPingInterval
	}
	if wait <= 0 {
		wait = DefaultPingTimeout
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, wait)
			err := c.c.Ping(pctx)
			cancel()
			if err != nil {
				c.Close()
				return
			}
		}
	}
}

func (h *Handler) track(c *conn, add bool) {
	h.ipMu.Lock()
	defer h.ipMu.Unlock()
	if h.live == nil {
		h.live = map[*conn]struct{}{}
	}
	if add {
		h.live[c] = struct{}{}
	} else {
		delete(h.live, c)
	}
}

// CloseAll closes every open connection, first giving each up to the
// context's deadline to flush frames already queued (such as the relay's
// shutdown Error). http.Server.Shutdown does not close hijacked websocket
// connections, so the composition root calls this after it.
func (h *Handler) CloseAll(ctx context.Context) {
	h.ipMu.Lock()
	conns := make([]*conn, 0, len(h.live))
	for c := range h.live {
		conns = append(conns, c)
	}
	h.ipMu.Unlock()
	var wg sync.WaitGroup
	for _, c := range conns {
		wg.Add(1)
		go func() { // close handshakes in parallel; each can wait on its peer
			defer wg.Done()
			for c.queued.Load() > 0 && ctx.Err() == nil {
				select {
				case <-ctx.Done():
				case <-time.After(10 * time.Millisecond):
				}
			}
			_ = c.c.Close(websocket.StatusGoingAway, "server restarting")
			c.Close()
		}()
	}
	wg.Wait()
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
