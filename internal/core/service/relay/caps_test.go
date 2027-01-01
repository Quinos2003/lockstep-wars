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

// Clients reject a bundle with more than MaxInputsPerPlayerPerTick inputs
// from one player, so the relay keeps the first ones and counts the rest.
func TestBundleKeepsPerPlayerCap(t *testing.T) {
	r, a, b := rawRoom(t, relay.DefaultConfig(), "cap")
	const extra = 4
	// b's inputs for the same tick do not count against a's cap.
	for i := 0; i < 3; i++ {
		r.HandleFrame(b, protocol.Encode(protocol.Input{Tick: 3, Data: []byte{0xb0}}))
	}
	for i := 0; i < protocol.MaxInputsPerPlayerPerTick+extra; i++ {
		r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 3, Data: []byte{byte(i)}}))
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
		if in.Seq != uint32(i) || in.Data[0] != byte(i) {
			t.Fatalf("input %d: seq %d data %d, want the earliest ones", i, in.Seq, in.Data[0])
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
	r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 1, Data: []byte{7}}))
	r.Tick()
	var at5 protocol.Bundle
	for _, m := range decoded(t, b) {
		if bd, ok := m.(protocol.Bundle); ok {
			at5 = bd
		}
	}
	if at5.Tick != 5 || len(at5.Inputs) != 1 || at5.Inputs[0].Data[0] != 7 {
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
		r.HandleFrame(a, protocol.Encode(protocol.Input{Tick: 1 + i%10, Data: []byte{1}}))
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
