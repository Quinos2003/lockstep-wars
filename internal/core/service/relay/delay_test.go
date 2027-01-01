package relay_test

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
)

// lagRoom starts a 2-player room driven by hand: each player reports the
// hash for tick T when the relay is lag ticks past it.
type lagRoom struct {
	t    *testing.T
	h    *harness
	a, b *peer
	bTok string
	tick uint32
}

func newLagRoom(t *testing.T, cfg relay.Config) *lagRoom {
	h := newHarnessWith(t, cfg)
	r := &lagRoom{t: t, h: h, a: hello(h, "lag", "a", ""), b: hello(h, "lag", "b", "")}
	r.a.take()
	r.bTok = decodeAll(t, r.b.take())[0].(protocol.Welcome).Token
	return r
}

// run advances n ticks; player a reports with lagA, player b with lagB.
func (r *lagRoom) run(n int, lagA, lagB uint32) []uint8 {
	var delays []uint8
	for i := 0; i < n; i++ {
		r.h.relay.Tick()
		r.tick++
		for _, x := range []struct {
			p   *peer
			lag uint32
		}{{r.a, lagA}, {r.b, lagB}} {
			if r.tick > x.lag {
				t := r.tick - 1 - x.lag
				r.h.relay.HandleFrame(x.p, protocol.Encode(protocol.Hash{Tick: t, Hash: 1}))
			}
		}
		for _, f := range r.a.take() {
			if m, _ := protocol.Decode(f); m != nil {
				if d, ok := m.(protocol.Delay); ok {
					delays = append(delays, d.Ticks)
				}
			}
		}
		r.b.take()
	}
	return delays
}

func last(d []uint8) uint8 {
	if len(d) == 0 {
		return 0
	}
	return d[len(d)-1]
}

func TestDelayFollowsTheSlowestPlayer(t *testing.T) {
	r := newLagRoom(t, relay.DefaultConfig())
	if got := last(r.run(100, 0, 5)); got != 6 {
		t.Fatalf("delay %d, want 6 (lag 5 + 1 margin)", got)
	}
}

func TestDelayFallsGraduallyAndRespectsBounds(t *testing.T) {
	cfg := relay.DefaultConfig()
	r := newLagRoom(t, cfg)
	up := r.run(100, 20, 0)
	if got := last(up); got != cfg.MaxDelay {
		t.Fatalf("delay %d, want clamp at %d", got, cfg.MaxDelay)
	}
	d := append(up, r.run(400, 0, 0)...)
	for i := 1; i < len(d); i++ {
		if d[i] < d[i-1] && d[i-1]-d[i] > 1 {
			t.Fatalf("delay dropped by more than one tick per update: %v", d)
		}
	}
	if got := last(d); got != cfg.MinDelay {
		t.Fatalf("delay %d, want floor %d", got, cfg.MinDelay)
	}
}

func TestCatchUpHashesAreNotLatency(t *testing.T) {
	r := newLagRoom(t, relay.DefaultConfig())
	r.run(60, 0, 1000) // player b silent (e.g. reconnecting)
	// b fast-forwards and reports a tick from long ago
	r.h.relay.HandleFrame(r.b, protocol.Encode(protocol.Hash{Tick: 20, Hash: 1}))
	if got := last(r.run(40, 0, 1000)); got > 3 {
		t.Fatalf("catch-up hash inflated delay to %d", got)
	}
}

func TestFixedDelayWhenAdaptiveIsOff(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.AdaptiveDelay = false
	r := newLagRoom(t, cfg)
	if d := r.run(100, 7, 7); len(d) != 0 {
		t.Fatalf("delay changed with adaptation off: %v", d)
	}
}

// A reconnecting player fast-forwards the last few ticks and reports their
// hashes in a burst, each a little late. That is catch-up, not latency, so
// it must not drag the delay up; lag counts only from the reconnect on.
func TestReconnectBurstIsNotLatency(t *testing.T) {
	r := newLagRoom(t, relay.DefaultConfig())
	r.run(60, 0, 0) // delay settles at MinDelay
	r.h.relay.Disconnect(r.b)
	r.run(39, 0, 1000) // the next Tick is a DelayEvery boundary
	r.b = hello(r.h, "lag", "b", r.bTok)
	r.b.take()
	for tick := r.tick - 25; tick < r.tick; tick++ { // lags 24..0, all < maxLagSample
		r.h.relay.HandleFrame(r.b, protocol.Encode(protocol.Hash{Tick: tick, Hash: 1}))
	}
	if d := r.run(1, 0, 0); last(d) > 2 {
		t.Fatalf("reconnect burst raised the delay to %d", last(d))
	}
}

// A MaxDelay above the wire limit is capped, so the relay never sends a
// Delay the clients' decoder refuses.
func TestDelayNeverExceedsWireLimit(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.MaxDelay = 40
	r := newLagRoom(t, cfg)
	d := r.run(200, 29, 0)
	if last(d) != protocol.MaxInputDelay {
		t.Fatalf("delay %d, want the wire cap %d", last(d), protocol.MaxInputDelay)
	}
}
