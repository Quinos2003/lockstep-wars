package relay_test

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
)

// lagRoom starts a room driven by hand: each player reports the hash for
// tick T when the relay is lag ticks past it.
type lagRoom struct {
	t       *testing.T
	h       *harness
	cfg     relay.Config
	peers   []*peer
	tokens  []string
	welcome []uint8 // Welcome.InputDelay each player got
	tick    uint32
	// delays and delayTicks record every Delay frame player 0 saw and the
	// relay tick it was sent on.
	delays     []uint8
	delayTicks []uint32
}

func join(h *harness, room, name string, players uint8, token string) (*peer, protocol.Welcome) {
	p := &peer{}
	h.relay.HandleFrame(p, protocol.Encode(protocol.Hello{Room: room, Name: name, Players: players, Token: token}))
	for _, m := range decodeAll(h.t, p.take()) {
		if w, ok := m.(protocol.Welcome); ok {
			return p, w
		}
	}
	h.t.Fatalf("%s got no Welcome", name)
	return nil, protocol.Welcome{}
}

func newLagRoomN(t *testing.T, cfg relay.Config, n int) *lagRoom {
	r := &lagRoom{t: t, h: newHarnessWith(t, cfg), cfg: cfg}
	for i := 0; i < n; i++ {
		p, w := join(r.h, "lag", string(rune('a'+i)), uint8(n), "")
		r.peers = append(r.peers, p)
		r.tokens = append(r.tokens, w.Token)
		r.welcome = append(r.welcome, w.InputDelay)
	}
	for _, p := range r.peers {
		p.take()
	}
	return r
}

func newLagRoom(t *testing.T, cfg relay.Config) *lagRoom { return newLagRoomN(t, cfg, 2) }

const silent = 1000

// run advances n ticks; player i reports with lags[i] (silent = never).
func (r *lagRoom) run(n int, lags ...uint32) []uint8 {
	start := len(r.delays)
	for i := 0; i < n; i++ {
		r.h.relay.Tick()
		r.tick++
		for j, p := range r.peers {
			if lags[j] == silent || r.tick <= lags[j] || p == nil {
				continue
			}
			r.hash(j, r.tick-1-lags[j])
		}
		for _, m := range decodeAll(r.t, r.peers[0].take()) { // fails on a frame clients refuse
			if d, ok := m.(protocol.Delay); ok {
				r.delays = append(r.delays, d.Ticks)
				r.delayTicks = append(r.delayTicks, r.tick)
			}
		}
		for _, p := range r.peers[1:] {
			if p != nil {
				p.take()
			}
		}
	}
	return r.delays[start:]
}

func (r *lagRoom) hash(player int, tick uint32) {
	r.h.relay.HandleFrame(r.peers[player], protocol.Encode(protocol.Hash{Tick: tick, Hash: 1}))
}

// current is the delay clients should be using now.
func (r *lagRoom) current() uint8 {
	if len(r.delays) == 0 {
		return r.cfg.InputDelay
	}
	return r.delays[len(r.delays)-1]
}

func (r *lagRoom) reconnect(i int) protocol.Welcome {
	r.h.relay.Disconnect(r.peers[i])
	p, w := join(r.h, "lag", string(rune('a'+i)), uint8(len(r.peers)), r.tokens[i])
	p.take()
	r.peers[i] = p
	return w
}

func last(d []uint8) uint8 {
	if len(d) == 0 {
		return 0
	}
	return d[len(d)-1]
}

func TestDelayFollowsTheSlowestPlayerOfTwo(t *testing.T) {
	r := newLagRoom(t, relay.DefaultConfig())
	r.run(100, 0, 5)
	if r.current() != 6 {
		t.Fatalf("delay %d, want 6 (lag 5 + 1 margin)", r.current())
	}
}

// Every update moves the delay by exactly one tick, and updates happen
// only on DelayEvery boundaries.
func TestDelayStepsOneTickPerUpdateAndRespectsBounds(t *testing.T) {
	cfg := relay.DefaultConfig()
	r := newLagRoom(t, cfg)
	r.run(300, 20, 0)
	if r.current() != cfg.MaxDelay {
		t.Fatalf("delay %d, want clamp at %d", r.current(), cfg.MaxDelay)
	}
	r.run(400, 0, 0)
	if r.current() != cfg.MinDelay {
		t.Fatalf("delay %d, want floor %d", r.current(), cfg.MinDelay)
	}
	prev := cfg.InputDelay
	for i, d := range r.delays {
		if diff := int(d) - int(prev); diff != 1 && diff != -1 {
			t.Fatalf("delay went %d -> %d in one update: %v", prev, d, r.delays)
		}
		if r.delayTicks[i]%cfg.DelayEvery != 0 {
			t.Fatalf("Delay sent on tick %d, not a multiple of %d", r.delayTicks[i], cfg.DelayEvery)
		}
		prev = d
	}
}

// With 3+ players one slow (or lying) reporter cannot hold the room's
// delay up; a second slow player can.
func TestSingleOutlierIgnoredWithThreePlayers(t *testing.T) {
	r := newLagRoomN(t, relay.DefaultConfig(), 3)
	r.run(200, 0, 0, 9)
	if r.current() != 2 {
		t.Fatalf("one slow player of three set the delay to %d", r.current())
	}
	r.run(200, 0, 6, 9)
	if r.current() != 7 {
		t.Fatalf("delay %d with two slow players, want 7 (second worst 6 + 1)", r.current())
	}
	// Same lags with the slowest player in the first slot.
	r = newLagRoomN(t, relay.DefaultConfig(), 3)
	r.run(200, 9, 6, 0)
	if r.current() != 7 {
		t.Fatalf("delay %d with slots slowest-first, want 7", r.current())
	}
}

// A player who has just reconnected (no lag sample yet) still counts
// toward the 3-player rule, so the single slow player stays ignored.
func TestOutlierStillIgnoredWhileAPlayerReconnects(t *testing.T) {
	r := newLagRoomN(t, relay.DefaultConfig(), 3)
	r.run(200, 0, 0, 9)
	r.run(39, 0, 0, 9) // the next Tick is a DelayEvery boundary
	r.reconnect(0)
	if r.run(1, silent, 0, 9); r.current() != 2 {
		t.Fatalf("delay %d while player a had no sample yet; one slow player of three took over", r.current())
	}
}

// A player who leaves stops counting: the delay falls back.
func TestDisconnectedPlayerStopsHoldingDelay(t *testing.T) {
	r := newLagRoom(t, relay.DefaultConfig())
	r.run(200, 0, 6)
	if r.current() != 7 {
		t.Fatalf("delay %d, want 7", r.current())
	}
	r.h.relay.Disconnect(r.peers[1])
	r.peers[1] = nil
	r.run(200, 0, silent)
	if r.current() != 2 {
		t.Fatalf("delay %d after the slow player left, want 2", r.current())
	}
}

// The margin rounds the smoothed lag up to whole ticks: a lag of 11
// quarter ticks (2.75) needs a delay of 4, not 3.
func TestDelayRoundsLagUp(t *testing.T) {
	cfg := relay.DefaultConfig()
	r := newLagRoom(t, cfg)
	r.run(99, 3, 3) // steady lag 3: delay 4; the next Tick is a boundary
	if r.current() != 4 {
		t.Fatalf("delay %d, want 4", r.current())
	}
	r.hash(0, r.tick-1-2) // lag 2: smoothed 12 -> 11 quarter ticks
	r.hash(1, r.tick-1-2)
	if d := r.run(1, 2, 2); len(d) != 0 {
		t.Fatalf("delay changed to %d; 2.75 ticks of lag must round up to 3 (+1)", last(d))
	}
}

// Welcome carries the room's current delay: to the first player of a new
// room, to a later joiner, and to a reconnect after the delay changed.
func TestWelcomeCarriesCurrentDelay(t *testing.T) {
	cfg := relay.DefaultConfig()
	r := newLagRoom(t, cfg)
	if r.welcome[0] != cfg.InputDelay || r.welcome[1] != cfg.InputDelay {
		t.Fatalf("first welcomes carried %v, want %d", r.welcome, cfg.InputDelay)
	}
	r.run(200, 0, 6)
	if w := r.reconnect(0); w.InputDelay != r.current() || r.current() == cfg.InputDelay {
		t.Fatalf("reconnect got delay %d, room is at %d", w.InputDelay, r.current())
	}
	if _, w := join(r.h, "lag", "spec", 2, ""); w.InputDelay != r.current() {
		t.Fatalf("late joiner got delay %d, room is at %d", w.InputDelay, r.current())
	}
}

func TestCatchUpHashesAreNotLatency(t *testing.T) {
	r := newLagRoom(t, relay.DefaultConfig())
	r.run(60, 0, silent) // player b silent (e.g. reconnecting)
	r.hash(1, 20)        // b fast-forwards and reports a tick from long ago
	if r.run(40, 0, silent); r.current() > 3 {
		t.Fatalf("catch-up hash inflated delay to %d", r.current())
	}
}

// A reconnecting player fast-forwards the last few ticks and reports their
// hashes in a burst, each a little late. That is catch-up, not latency, so
// it must not drag the delay up; lag counts only from the reconnect on.
func TestReconnectBurstIsNotLatency(t *testing.T) {
	r := newLagRoom(t, relay.DefaultConfig())
	r.run(60, 0, 0) // delay settles at MinDelay
	r.h.relay.Disconnect(r.peers[1])
	r.run(39, 0, silent) // the next Tick is a DelayEvery boundary
	r.reconnect(1)
	for tick := r.tick - 25; tick < r.tick; tick++ { // lags 24..0, all < maxLagSample
		r.hash(1, tick)
	}
	if d := r.run(1, 0, 0); last(d) > 2 {
		t.Fatalf("reconnect burst raised the delay to %d", last(d))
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

// A MaxDelay above the wire limit is capped, so the relay never sends a
// Delay the clients' decoder refuses.
func TestDelayNeverExceedsWireLimit(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.MaxDelay = 40
	r := newLagRoom(t, cfg)
	r.run(600, 29, 0)
	if r.current() != protocol.MaxInputDelay {
		t.Fatalf("delay %d, want the wire cap %d", r.current(), protocol.MaxInputDelay)
	}
}
