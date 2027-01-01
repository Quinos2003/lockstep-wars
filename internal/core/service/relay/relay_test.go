package relay_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim/simbot"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

// --- in-memory adapters -------------------------------------------------

type peer struct {
	mu     sync.Mutex
	frames [][]byte
	closed bool
}

func (p *peer) Send(f []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.frames = append(p.frames, append([]byte(nil), f...))
	return nil
}

func (p *peer) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
}

func (p *peer) take() [][]byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.frames
	p.frames = nil
	return f
}

type store struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (s *store) Save(name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[name] = data
	return nil
}

type logger struct {
	mu    sync.Mutex
	lines []string
}

func (l *logger) Printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, format)
}

type counter struct{ n uint64 }

func (c *counter) Uint64() uint64 { c.n += 7919; return c.n }

// --- harness --------------------------------------------------------------

type client struct {
	s    *session.Session
	p    *peer
	name string
	// hashes[tick] = hash after that tick, as computed by this client
	hashes map[uint32]uint64
	online bool
	// bot drives commands for this client's slot when set
	bot bool
}

type harness struct {
	t       *testing.T
	relay   *relay.Service
	store   *store
	log     *logger
	clients []*client
}

func newHarness(t *testing.T) *harness {
	st := &store{files: map[string][]byte{}}
	lg := &logger{}
	return &harness{t: t, relay: relay.New(relay.DefaultConfig(), st, lg, &counter{}), store: st, log: lg}
}

func (h *harness) join(room, name string, players uint8, token string, spectate bool, opts session.Options) *client {
	c := &client{s: session.New(opts), p: &peer{}, name: name, hashes: map[uint32]uint64{}, online: true, bot: !spectate}
	c.s.Join(room, name, players, token, spectate)
	h.clients = append(h.clients, c)
	h.pump()
	return c
}

// pump moves frames both ways until quiet.
func (h *harness) pump() {
	for moved := true; moved; {
		moved = false
		for _, c := range h.clients {
			if !c.online {
				continue
			}
			for _, f := range c.s.TakeOutbox() {
				h.relay.HandleFrame(c.p, f)
				moved = true
			}
			for _, f := range c.p.take() {
				if err := c.s.HandleFrame(f); err != nil {
					h.t.Fatalf("%s: %v", c.name, err)
				}
				moved = true
			}
		}
	}
}

// step advances the relay by one tick and lets every online client run
// everything it can, issuing bot commands for its own slot first.
func (h *harness) step() {
	for _, c := range h.clients {
		if !c.online || !c.bot || c.s.World() == nil {
			continue
		}
		for _, in := range simbot.Inputs(c.s.World()) {
			if uint8(in.Player) == c.s.Slot() {
				cmd, err := sim.DecodeCommand(in.Data)
				if err != nil {
					h.t.Fatal(err)
				}
				c.s.Issue(cmd)
			}
		}
	}
	h.pump()
	h.relay.Tick()
	h.pump()
	for _, c := range h.clients {
		if !c.online {
			continue
		}
		for c.s.Advance(1) == 1 {
			w := c.s.World()
			c.hashes[w.Tick-1] = w.Hash()
		}
	}
	h.pump()
}

func (h *harness) steps(n int) {
	for i := 0; i < n; i++ {
		h.step()
	}
}

func (h *harness) disconnect(c *client) {
	c.online = false
	h.relay.Disconnect(c.p)
}

// assertAgree checks that every pair of clients agrees on every tick both
// computed.
func (h *harness) assertAgree(a, b *client) int {
	h.t.Helper()
	n := 0
	for tick, ha := range a.hashes {
		if hb, ok := b.hashes[tick]; ok {
			n++
			if ha != hb {
				h.t.Fatalf("%s and %s disagree at tick %d", a.name, b.name, tick)
			}
		}
	}
	return n
}

// --- tests ----------------------------------------------------------------

func TestTwoPlayersStayInLockstep(t *testing.T) {
	h := newHarness(t)
	a := h.join("r", "ana", 2, "", false, session.Options{})
	b := h.join("r", "bo", 2, "", false, session.Options{})
	if a.s.State() != session.StatePlaying || b.s.State() != session.StatePlaying {
		t.Fatal("room did not start")
	}
	if a.s.Slot() != 0 || b.s.Slot() != 1 {
		t.Fatalf("slots %d %d", a.s.Slot(), b.s.Slot())
	}
	h.steps(800)
	if n := h.assertAgree(a, b); n < 790 {
		t.Fatalf("only %d common ticks", n)
	}
	if a.s.Desync() != nil || b.s.Desync() != nil {
		t.Fatal("unexpected desync report")
	}
	// the game actually happened: both players trained units through the relay
	w := a.s.World()
	units := 0
	for _, e := range w.Entities {
		if e.IsUnit() {
			units++
		}
	}
	if units <= 8 {
		t.Fatalf("expected trained units, have %d", units)
	}
}

func TestSixPlayersStayInLockstep(t *testing.T) {
	h := newHarness(t)
	var cs []*client
	for i := 0; i < 6; i++ {
		cs = append(cs, h.join("six", "p", 6, "", false, session.Options{}))
	}
	h.steps(300)
	for i := 1; i < 6; i++ {
		h.assertAgree(cs[0], cs[i])
	}
}

func TestLateInputMovesToNextOpenTick(t *testing.T) {
	h := newHarness(t)
	a := h.join("late", "a", 2, "", false, session.Options{})
	h.join("late", "b", 2, "", false, session.Options{})
	for i := range h.clients {
		h.clients[i].bot = false
	}
	h.steps(10)
	// hand-craft an input for an already-closed tick
	d := sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{5}}
	h.relay.HandleFrame(a.p, protocol.Encode(protocol.Input{Tick: 2, Data: d.Encode()}))
	h.relay.Tick()
	frames := a.p.take()
	var got *protocol.Bundle
	for _, f := range frames {
		if m, _ := protocol.Decode(f); m != nil {
			if b, ok := m.(protocol.Bundle); ok {
				got = &b
			}
		}
	}
	if got == nil || got.Tick != 10 || len(got.Inputs) != 1 {
		t.Fatalf("late input not placed in next tick: %+v", got)
	}
}

// Desync detection end to end: one client corrupts its state after tick
// 60; the relay must name tick 60 as the first diverging tick and report
// the entity field that differs.
func TestDesyncIsDetectedAndReported(t *testing.T) {
	const at = 60
	h := newHarness(t)
	a := h.join("d", "a", 2, "", false, session.Options{})
	b := h.join("d", "b", 2, "", false, session.Options{DebugCorruptAtTick: at})
	h.steps(at + 10)
	for _, c := range []*client{a, b} {
		rep := c.s.Desync()
		if rep == nil {
			t.Fatalf("%s got no desync report", c.name)
		}
		if rep.Tick != at {
			t.Fatalf("report tick %d, want %d", rep.Tick, at)
		}
		joined := strings.Join(rep.Lines, "\n")
		if !strings.Contains(joined, "entity 1 (hub) hp: p0=") {
			t.Fatalf("report lacks entity diff:\n%s", joined)
		}
	}
	if a.hashes[at-1] != b.hashes[at-1] || a.hashes[at] == b.hashes[at] {
		t.Fatal("hashes should agree before the injected tick and differ at it")
	}
}

// Reconnect: a player drops, the match goes on without them, they come
// back with their token, fast-forward through the input log and end up in
// exactly the same state as everyone else.
func TestReconnectFastForwards(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.CheckpointEvery = 0 // full-log path; checkpoints are tested separately
	h := newHarnessWith(t, cfg)
	a := h.join("rc", "a", 2, "", false, session.Options{})
	b := h.join("rc", "b", 2, "", false, session.Options{})
	h.steps(200)
	token := b.s.Token()
	h.disconnect(b)
	h.steps(150)

	b2 := h.join("rc", "b", 2, token, false, session.Options{})
	if b2.s.Slot() != 1 {
		t.Fatalf("reconnected into slot %d", b2.s.Slot())
	}
	if b2.s.Pending() < 340 {
		t.Fatalf("expected the full log to be buffered, have %d", b2.s.Pending())
	}
	ran := 0
	for b2.s.Advance(1) == 1 {
		w := b2.s.World()
		b2.hashes[w.Tick-1] = w.Hash()
		ran++
	}
	if ran < 340 {
		t.Fatalf("fast-forwarded only %d ticks", ran)
	}
	if b2.s.World().Hash() != a.s.World().Hash() {
		t.Fatal("state after fast-forward differs from the live client")
	}
	h.pump()
	h.steps(100)
	if n := h.assertAgree(a, b2); n < 400 {
		t.Fatalf("only %d common ticks", n)
	}
	if a.s.Desync() != nil {
		t.Fatal("reconnect caused a desync report")
	}
}

func TestLateSpectatorFastForwards(t *testing.T) {
	h := newHarness(t)
	a := h.join("sp", "a", 2, "", false, session.Options{})
	h.join("sp", "b", 2, "", false, session.Options{})
	h.steps(250)
	s := h.join("sp", "watcher", 0, "", false, session.Options{}) // room full -> spectator
	if s.s.Slot() != protocol.Spectator {
		t.Fatalf("expected spectator, got slot %d", s.s.Slot())
	}
	s.bot = false
	h.steps(20)
	if s.s.World().Hash() != a.s.World().Hash() {
		t.Fatal("spectator state differs")
	}
	h.assertAgree(a, s)
}

// The relay's input log, saved as a replay and played back, reproduces
// what the clients computed tick by tick.
func TestRelayReplayMatchesLiveGame(t *testing.T) {
	h := newHarness(t)
	a := h.join("rp", "a", 2, "", false, session.Options{})
	h.join("rp", "b", 2, "", false, session.Options{})
	h.steps(500)
	h.relay.Shutdown()
	if len(h.store.files) != 1 {
		t.Fatalf("expected one replay file, got %d", len(h.store.files))
	}
	for _, data := range h.store.files {
		r, err := replay.Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		if tick, err := r.Verify(); err != nil {
			t.Fatalf("sealed replay fails its own checkpoints at tick %d: %v", tick, err)
		}
		if len(r.Checkpoints) != len(r.Bundles)/replay.CheckpointEvery {
			t.Fatalf("%d checkpoints for %d ticks", len(r.Checkpoints), len(r.Bundles))
		}
		r.Play(func(w *sim.World) {
			if want, ok := a.hashes[w.Tick-1]; ok && want != w.Hash() {
				t.Fatalf("replay diverged at tick %d", w.Tick-1)
			}
		})
	}
}

func TestRoomClosesAndSavesReplayWhenEveryoneLeaves(t *testing.T) {
	h := newHarness(t)
	a := h.join("bye", "a", 2, "", false, session.Options{})
	b := h.join("bye", "b", 2, "", false, session.Options{})
	h.steps(150) // past the shortest match worth a replay
	h.disconnect(a)
	h.disconnect(b)
	h.steps(int(relay.DefaultConfig().IdleTicks) + 1)
	if len(h.relay.Rooms()) != 0 {
		t.Fatal("room still open")
	}
	h.relay.WaitForSaves()
	if len(h.store.files) != 1 {
		t.Fatal("replay not saved")
	}
}

func TestGarbageFramesAreIgnored(t *testing.T) {
	h := newHarness(t)
	p := &peer{}
	h.relay.HandleFrame(p, []byte{0xff, 1, 2})
	h.relay.HandleFrame(p, protocol.Encode(protocol.Input{Tick: 1}))
	h.relay.HandleFrame(p, protocol.Encode(protocol.Hash{Tick: 1}))
	h.relay.Tick()
	if len(p.take()) != 0 || len(h.relay.Rooms()) != 0 {
		t.Fatal("garbage changed relay state")
	}
}
