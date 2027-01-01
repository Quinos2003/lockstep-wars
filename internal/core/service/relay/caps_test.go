package relay_test

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

// rawRoom starts a two-player room with bare peers, so tests control every
// frame a client sends.
func rawRoom(t *testing.T, cfg relay.Config, id string) (*relay.Service, *peer, *peer) {
	t.Helper()
	st := &store{files: map[string][]byte{}}
	r := relay.New(cfg, st, &logger{}, &counter{})
	a, b := &peer{}, &peer{}
	for _, p := range []*peer{a, b} {
		r.HandleFrame(p, protocol.Encode(protocol.Hello{Room: id, Name: "x", Players: 2}))
	}
	a.take()
	b.take()
	return r, a, b
}

func decoded(t *testing.T, p *peer) []protocol.Message {
	t.Helper()
	var out []protocol.Message
	for _, f := range p.take() {
		m, err := protocol.Decode(f)
		if err != nil {
			t.Fatalf("relay sent a frame clients reject: %v", err)
		}
		out = append(out, m)
	}
	return out
}

func roomInfo(r *relay.Service) relay.RoomInfo { return r.Rooms()[0] }

// stop is a valid command; target tells instances apart in a bundle.
func stop(target uint32) []byte {
	return sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{sim.EntityID(target)}}.Encode()
}

func target(t *testing.T, data []byte) uint32 {
	t.Helper()
	c, err := sim.DecodeCommand(data)
	if err != nil {
		t.Fatal(err)
	}
	return uint32(c.Units[0])
}

// Clients reject a bundle with more than MaxInputsPerPlayerPerTick inputs
// from one player, so the relay keeps the first ones and counts the rest.
func TestBundleKeepsPerPlayerCap(t *testing.T) {
	r, a, b := rawRoom(t, relay.DefaultConfig(), "cap")
	const extra = 4
	// b's inputs for the same tick do not count against a's cap.
	for i := 0; i < 3; i++ {
		r.HandleFrame(b, protocol.Encode(protocol.Input{Tick: 3, Data: stop(0xb0)}))
	}
	for i := 0; i < protocol.MaxInputsPerPlayerPerTick+extra; i++ {
		r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 3, Data: stop(uint32(i))}))
	}
	for i := 0; i < 4; i++ {
		r.Tick()
	}
	var got []protocol.BundleInput
	for _, m := range decoded(t, b) {
		if bd, ok := m.(protocol.Bundle); ok && bd.Tick == 3 {
			for _, in := range bd.Inputs {
				if in.Player == 0 {
					got = append(got, in)
				}
			}
		}
	}
	if len(got) != protocol.MaxInputsPerPlayerPerTick {
		t.Fatalf("bundle holds %d inputs", len(got))
	}
	for i, in := range got {
		if in.Seq != uint32(i) || target(t, in.Data) != uint32(i) {
			t.Fatalf("input %d: seq %d target %d, want the earliest ones", i, in.Seq, target(t, in.Data))
		}
	}
	if d := roomInfo(r).DroppedInputs; d != extra {
		t.Fatalf("dropped %d, want %d", d, extra)
	}
}

func TestLateInputMovesForwardAndIsCounted(t *testing.T) {
	r, a, b := rawRoom(t, relay.DefaultConfig(), "late")
	for i := 0; i < 5; i++ {
		r.Tick()
	}
	b.take()
	r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 1, Data: stop(7)}))
	r.Tick()
	var at5 protocol.Bundle
	for _, m := range decoded(t, b) {
		if bd, ok := m.(protocol.Bundle); ok {
			at5 = bd
		}
	}
	if at5.Tick != 5 || len(at5.Inputs) != 1 || target(t, at5.Inputs[0].Data) != 7 {
		t.Fatalf("late input not in the next open tick: %+v", at5)
	}
	if roomInfo(r).LateInputs != 1 {
		t.Fatalf("late inputs %d", roomInfo(r).LateInputs)
	}
}

// A client whose snapshot ring no longer holds the desync tick never sends
// one. The relay reports with what it has once SnapshotWait passes.
func TestDesyncReportDoesNotWaitForever(t *testing.T) {
	cfg := relay.DefaultConfig()
	r, a, b := rawRoom(t, cfg, "wait")
	for i := 0; i < 3; i++ {
		r.Tick()
	}
	r.HandleFrame(a, protocol.Encode(protocol.Hash{Tick: 1, Hash: 1}))
	r.HandleFrame(b, protocol.Encode(protocol.Hash{Tick: 1, Hash: 2}))
	r.HandleFrame(a, protocol.Encode(protocol.Snapshot{Tick: 1, Data: []byte("state")}))
	reports := func() int {
		n := 0
		for _, m := range decoded(t, b) {
			if _, ok := m.(protocol.DesyncReport); ok {
				n++
			}
		}
		return n
	}
	for i := uint32(0); i < cfg.SnapshotWait-1; i++ {
		r.Tick()
	}
	if reports() != 0 {
		t.Fatal("reported before the wait ran out")
	}
	r.Tick()
	r.Tick()
	if n := reports(); n != 1 {
		t.Fatalf("%d reports after the wait", n)
	}
	if roomInfo(r).SnapshotRequests != 1 {
		t.Fatalf("snapshot requests %d", roomInfo(r).SnapshotRequests)
	}
}

// Replay() seals incrementally: a second call after more play still gives a
// replay whose checkpoints verify.
func TestReplaySealsIncrementally(t *testing.T) {
	h := newHarness(t)
	h.join("inc", "a", 2, "", false, session.Options{})
	h.join("inc", "b", 2, "", false, session.Options{})
	for _, n := range []int{250, 250} {
		h.steps(n)
		rep, ok := h.relay.Replay("inc")
		if !ok {
			t.Fatal("no replay")
		}
		if tick, err := rep.Verify(); err != nil {
			t.Fatalf("after %d ticks: diverged at %d: %v", len(rep.Bundles), tick, err)
		}
	}
}

func TestFloodIsCounted(t *testing.T) {
	cfg := relay.DefaultConfig()
	r, a, _ := rawRoom(t, cfg, "flood2")
	const extra = 5
	for i := uint32(0); i < cfg.MaxInputsPerTick+extra; i++ {
		// spread over ticks so only the arrival cap applies
		r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 1 + i%10, Data: stop(1)}))
	}
	if d := roomInfo(r).DroppedInputs; d != extra {
		t.Fatalf("dropped %d, want %d", d, extra)
	}
}

// A real diff can hold a line far over MaxTextLen (a path lists every
// tile). The report the relay sends must still decode on every client.
func TestDesyncReportWithLongDiffDecodes(t *testing.T) {
	r, a, b := rawRoom(t, relay.DefaultConfig(), "longdiff")
	for i := 0; i < 3; i++ {
		r.Tick()
	}
	w := sim.New(1, 2)
	good := w.EncodeState()
	w.Entities[len(w.Entities)-1].Path = make([]int32, 3000)
	bad := w.EncodeState()
	r.HandleFrame(a, protocol.Encode(protocol.Hash{Tick: 1, Hash: 1}))
	r.HandleFrame(b, protocol.Encode(protocol.Hash{Tick: 1, Hash: 2}))
	r.HandleFrame(a, protocol.Encode(protocol.Snapshot{Tick: 1, Data: good}))
	r.HandleFrame(b, protocol.Encode(protocol.Snapshot{Tick: 1, Data: bad}))
	found := false
	for _, m := range decoded(t, b) { // fails if any frame is rejected
		if rep, ok := m.(protocol.DesyncReport); ok {
			found = true
			for _, l := range rep.Lines {
				if len(l) > protocol.MaxTextLen {
					t.Fatalf("line of %d bytes", len(l))
				}
			}
		}
	}
	if !found {
		t.Fatal("no desync report")
	}
}

// Garbage command bytes are dropped at the relay: they would otherwise be
// stored in the log and sent to every client, only to be dropped there.
func TestInvalidCommandsAreDropped(t *testing.T) {
	r, a, b := rawRoom(t, relay.DefaultConfig(), "junk")
	r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 3, Data: make([]byte, protocol.MaxCommandBytes)}))
	r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 3, Data: sim.Command{Kind: sim.CmdStop}.Encode()}))
	r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 3, Data: stop(42)}))
	for i := 0; i < 4; i++ {
		r.Tick()
	}
	for _, m := range decoded(t, b) {
		if bd, ok := m.(protocol.Bundle); ok && bd.Tick == 3 {
			if len(bd.Inputs) != 1 || target(t, bd.Inputs[0].Data) != 42 {
				t.Fatalf("bundle %+v, want only the valid command", bd.Inputs)
			}
		}
	}
	if d := roomInfo(r).DroppedInputs; d != 2 {
		t.Fatalf("dropped %d, want 2", d)
	}
}

// The room-wide log total is the backstop: empty bundles still cost 6 bytes
// each, so a tiny budget ends the match.
func TestLogByteBudgetEndsMatch(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.MaxLogBytes = 200
	r, _, b := rawRoom(t, cfg, "budget")
	for i := 0; i < 40; i++ {
		r.Tick()
	}
	var errText string
	for _, m := range decoded(t, b) {
		if e, ok := m.(protocol.Error); ok {
			errText = e.Text
		}
	}
	if errText != "match length limit reached" || len(r.Rooms()) != 0 {
		t.Fatalf("err %q rooms %d", errText, len(r.Rooms()))
	}
	r.WaitForSaves()
}

// One player flooding the log only uses up their own share: the honest
// player's commands keep flowing and the match does not end.
func TestFloodingPlayerCannotEndTheMatch(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.MaxLogBytes = 4000 // 2000 per player
	r, a, b := rawRoom(t, cfg, "share")
	big := sim.Command{Kind: sim.CmdStop, Units: make([]sim.EntityID, sim.MaxCmdUnits)}
	for i := range big.Units {
		big.Units[i] = sim.EntityID(i + 1)
	}
	bigCmd := big.Encode()
	const ticks = 40
	honest := 0
	for tick := uint32(0); tick < ticks; tick++ {
		for i := 0; i < protocol.MaxInputsPerPlayerPerTick; i++ {
			r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: tick + 3, Data: bigCmd}))
		}
		r.HandleFrame(b, protocol.Encode(protocol.Input{Tick: tick + 3, Data: stop(1)}))
		r.Tick()
	}
	for _, m := range decoded(t, b) {
		if _, ok := m.(protocol.Error); ok {
			t.Fatal("the match ended")
		}
		if bd, ok := m.(protocol.Bundle); ok {
			for _, in := range bd.Inputs {
				if in.Player == 1 {
					honest++
				}
			}
		}
	}
	perBig := 9 + len(bigCmd)
	accepted := 2000 / perBig
	if want := ticks - 3; honest != want {
		t.Fatalf("honest player got %d commands through, want %d", honest, want)
	}
	if d := roomInfo(r).DroppedInputs; d != uint32(ticks*protocol.MaxInputsPerPlayerPerTick-accepted) {
		t.Fatalf("dropped %d, want %d", d, ticks*protocol.MaxInputsPerPlayerPerTick-accepted)
	}
}

// Seats do not move when someone leaves before the start, so every
// player's Welcome slot stays true.
func TestSeatsStayFixedBeforeStart(t *testing.T) {
	h := newHarness(t)
	a := h.join("seats", "a", 3, "", false, session.Options{})
	b := h.join("seats", "b", 3, "", false, session.Options{})
	h.disconnect(a)
	c := h.join("seats", "c", 3, "", false, session.Options{})
	d := h.join("seats", "", 3, "", false, session.Options{})
	d.name = "player 3" // an empty name gets its seat number
	for _, x := range []*client{b, c, d} {
		if x.s.State() != session.StatePlaying {
			t.Fatalf("%s not playing", x.name)
		}
		if got := x.s.Names()[x.s.Slot()]; got != x.name {
			t.Fatalf("%s thinks it is slot %d, which Start names %q", x.name, x.s.Slot(), got)
		}
	}
	if b.s.Slot() != 1 || c.s.Slot() != 0 || d.s.Slot() != 2 {
		t.Fatalf("slots b=%d c=%d d=%d, want 1 0 2", b.s.Slot(), c.s.Slot(), d.s.Slot())
	}
	h.steps(20)
	h.assertAgree(b, c)
}

// closingPeer disconnects itself from another goroutine when closed, as
// the port allows.
type closingPeer struct {
	peer
	relay *relay.Service
	done  chan struct{}
}

func (p *closingPeer) Close() {
	p.peer.Close()
	go func() {
		p.relay.Disconnect(p)
		close(p.done)
	}()
}

func TestReconnectWithAsyncDisconnectingPeer(t *testing.T) {
	st := &store{files: map[string][]byte{}}
	r := relay.New(relay.DefaultConfig(), st, &logger{}, &counter{})
	old := &closingPeer{relay: r, done: make(chan struct{})}
	other := &peer{}
	r.HandleFrame(old, protocol.Encode(protocol.Hello{Room: "rc2", Name: "a", Players: 2}))
	r.HandleFrame(other, protocol.Encode(protocol.Hello{Room: "rc2", Name: "b", Players: 2}))
	var token string
	for _, f := range old.take() {
		if m, _ := protocol.Decode(f); m != nil {
			if w, ok := m.(protocol.Welcome); ok {
				token = w.Token
			}
		}
	}
	fresh := &peer{}
	r.HandleFrame(fresh, protocol.Encode(protocol.Hello{Room: "rc2", Name: "a", Players: 2, Token: token}))
	<-old.done // the old peer's Disconnect ran without deadlocking
	if c := roomInfo(r).Connected; c != 2 {
		t.Fatalf("connected %d after reconnect, want 2 (old peer's Disconnect must not free the seat)", c)
	}
}

// Abandoned short matches leave no replay file, so creating and leaving
// rooms cannot fill the disk.
func TestShortMatchIsNotSaved(t *testing.T) {
	h := newHarness(t)
	a := h.join("short", "a", 2, "", false, session.Options{})
	b := h.join("short", "b", 2, "", false, session.Options{})
	h.steps(20)
	h.disconnect(a)
	h.disconnect(b)
	h.steps(int(relay.DefaultConfig().IdleTicks) + 1)
	h.relay.WaitForSaves()
	if len(h.store.files) != 0 {
		t.Fatalf("a %d-tick match was saved", 20)
	}
}

func TestShutdownTellsClients(t *testing.T) {
	h := newHarness(t)
	a := h.join("bye2", "a", 2, "", false, session.Options{})
	h.join("bye2", "b", 2, "", false, session.Options{})
	h.steps(5)
	h.relay.Shutdown()
	h.pump()
	if a.s.State() != session.StateFailed || a.s.Err() != "server restarting" {
		t.Fatalf("state %v err %q", a.s.State(), a.s.Err())
	}
}

func TestRefusedPeersAreClosed(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.MaxRooms = 1
	r := relay.New(cfg, &store{files: map[string][]byte{}}, &logger{}, &counter{})
	bad := &peer{}
	r.HandleFrame(bad, protocol.Encode(protocol.Hello{Room: "bad\troom"}))
	r.HandleFrame(&peer{}, protocol.Encode(protocol.Hello{Room: "one", Players: 2}))
	full := &peer{}
	r.HandleFrame(full, protocol.Encode(protocol.Hello{Room: "two", Players: 2}))
	for name, p := range map[string]*peer{"bad room": bad, "server full": full} {
		p.mu.Lock()
		closed := p.closed
		p.mu.Unlock()
		if !closed {
			t.Fatalf("%s: refused peer left open", name)
		}
	}
}

func TestLobbyExpires(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.LobbyTicks = 20
	r := relay.New(cfg, &store{files: map[string][]byte{}}, &logger{}, &counter{})
	p := &peer{}
	r.HandleFrame(p, protocol.Encode(protocol.Hello{Room: "wait", Players: 3}))
	for i := 0; i < 19; i++ {
		r.Tick()
	}
	if len(r.Rooms()) != 1 {
		t.Fatal("lobby closed early")
	}
	r.Tick()
	var errText string
	for _, m := range decoded(t, p) {
		if e, ok := m.(protocol.Error); ok {
			errText = e.Text
		}
	}
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if len(r.Rooms()) != 0 || errText != "room expired" || !closed || r.ExpiredLobbies() != 1 {
		t.Fatalf("rooms %d err %q closed %v expired %d", len(r.Rooms()), errText, closed, r.ExpiredLobbies())
	}
	// The peer is forgotten: a new Hello starts fresh.
	r.HandleFrame(p, protocol.Encode(protocol.Hello{Room: "wait", Players: 2}))
	if len(r.Rooms()) != 1 {
		t.Fatal("expired peer could not join again")
	}
}
