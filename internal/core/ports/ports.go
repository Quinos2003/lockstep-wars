// Package ports declares what the core services need from the outside
// world. Adapters implement these; the core never imports an adapter.
package ports

// Peer is one connected client as the relay sees it. Send must not block
// for long: adapters queue frames and drop the peer if it falls behind. The
// queue must be sized in bytes to hold at least one full Catchup (several
// frames of up to about 256 KB, sent back to back to a late joiner), or
// the joiner is dropped at once.
//
// The relay may call Close while holding its own lock (a reconnect replaces
// the old connection), so Close must not call Service.Disconnect
// synchronously; doing it from another goroutine is fine.
type Peer interface {
	Send(frame []byte) error
	Close()
}

// ReplayStore persists finished matches.
type ReplayStore interface {
	Save(name string, data []byte) error
}

// Logger records notable events such as desync reports.
type Logger interface {
	Printf(format string, args ...any)
}

// Entropy supplies match seeds and resume tokens. Production adapters must
// use a cryptographic source: tokens are the only proof of slot ownership.
type Entropy interface {
	Uint64() uint64
}
