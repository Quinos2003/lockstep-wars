// Package ports declares what the core services need from the outside
// world. Adapters implement these; the core never imports an adapter.
package ports

// Peer is one connected client as the relay sees it. Send must not block
// for long: adapters queue frames and drop the peer if it falls behind.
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
