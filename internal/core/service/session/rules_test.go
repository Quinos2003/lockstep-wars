package session

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

var stop = sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{1}}

func inputs(t *testing.T, s *Session) []protocol.Input {
	t.Helper()
	var out []protocol.Input
	for _, f := range s.TakeOutbox() {
		m, err := protocol.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		if in, ok := m.(protocol.Input); ok {
			out = append(out, in)
		}
	}
	return out
}

func bundles(t *testing.T, s *Session, from, to uint32) {
	t.Helper()
	for i := from; i <= to; i++ {
		feed(t, s, protocol.Bundle{Tick: i})
	}
}

func TestIssueFollowsTheFrontier(t *testing.T) {
	// No bundles yet: schedule from the next tick to run.
	s := started(t, 0)
	if err := s.Issue(stop); err != nil {
		t.Fatal(err)
	}
	if in := inputs(t, s); len(in) != 1 || in[0].Tick != 0+3 {
		t.Fatalf("no bundles: %+v", in)
	}
	// Thirty bundles buffered but not run: the relay is at tick 29, so the
	// command must land past it, not at world tick + delay.
	bundles(t, s, 0, 29)
	s.Issue(stop)
	if in := inputs(t, s); len(in) != 1 || in[0].Tick != 30+3 {
		t.Fatalf("behind the relay: %+v", in)
	}
	// Caught up: back to next tick + delay.
	s.Advance(100)
	s.Issue(stop)
	if in := inputs(t, s); len(in) != 1 || in[0].Tick != 30+3 {
		t.Fatalf("after catching up: %+v", in)
	}
}

func TestIssueSeqRises(t *testing.T) {
	s := started(t, 0)
	for i := 0; i < 3; i++ {
		s.Issue(stop)
	}
	in := inputs(t, s)
	for i, x := range in {
		if x.Seq != uint32(i) {
			t.Fatalf("input %d has seq %d", i, x.Seq)
		}
	}
}

func TestIssueErrors(t *testing.T) {
	s := New(Options{})
	if err := s.Issue(stop); err != ErrNotPlaying {
		t.Fatalf("before start: %v", err)
	}
	s = started(t, 0)
	if err := s.Issue(sim.Command{Kind: sim.CmdStop}); err != ErrBadCommand {
		t.Fatalf("no units: %v", err)
	}
	if err := s.Issue(sim.Command{Kind: sim.CmdStop, Units: make([]sim.EntityID, sim.MaxCmdUnits+1)}); err != ErrBadCommand {
		t.Fatalf("too many units: %v", err)
	}
	if len(inputs(t, s)) != 0 {
		t.Fatal("rejected commands were sent")
	}
	feed(t, s, protocol.Error{Text: "room closed"})
	if s.State() != StateFailed || s.Err() != "room closed" {
		t.Fatalf("state %v err %q", s.State(), s.Err())
	}
	if err := s.Issue(stop); err != ErrNotPlaying {
		t.Fatalf("after failure: %v", err)
	}
}

func TestBundlesBeforeStartRejected(t *testing.T) {
	s := New(Options{})
	feed(t, s, protocol.Welcome{Slot: 0, Players: 2})
	for _, m := range []protocol.Message{protocol.Bundle{Tick: 0}, protocol.Catchup{Bundles: []protocol.Bundle{{Tick: 0}}}} {
		if err := s.HandleFrame(protocol.Encode(m)); err != ErrUnexpected {
			t.Fatalf("%T before Start: err %v", m, err)
		}
	}
}

func TestStartValidation(t *testing.T) {
	for _, c := range []struct {
		slot  uint8
		names []string
		ok    bool
	}{
		{0, nil, false},
		{2, []string{"a", "b"}, false},
		{1, []string{"a", "b"}, true},
		{protocol.Spectator, []string{"a"}, true},
		{protocol.Spectator, nil, false},
	} {
		s := New(Options{})
		feed(t, s, protocol.Welcome{Slot: c.slot, Players: 2})
		err := s.HandleFrame(protocol.Encode(protocol.Start{Seed: 1, Names: c.names}))
		if (err == nil) != c.ok {
			t.Fatalf("slot %d names %v: err %v", c.slot, c.names, err)
		}
	}
}

func TestRestartDropsOldBundles(t *testing.T) {
	s := started(t, 0)
	bundles(t, s, 0, 5)
	feed(t, s, protocol.Start{Seed: 9, Names: []string{"a", "b"}})
	if s.Pending() != 0 || len(s.bundles) != 0 || s.Advance(10) != 0 {
		t.Fatal("bundles from before the new Start survived")
	}
}

func TestExecutedBundlesAreFreed(t *testing.T) {
	s := started(t, 0)
	bundles(t, s, 0, 9)
	s.Advance(6)
	if len(s.bundles) != 4 {
		t.Fatalf("%d bundles held after running 6 of 10", len(s.bundles))
	}
}

func TestBundleWindow(t *testing.T) {
	s := started(t, 0)
	feed(t, s, protocol.Bundle{Tick: bundleWindow - 1})
	feed(t, s, protocol.Bundle{Tick: bundleWindow})
	feed(t, s, protocol.Bundle{Tick: protocol.MaxMatchTicks - 1})
	if len(s.bundles) != 1 {
		t.Fatalf("held %d bundles, want only the one inside the window", len(s.bundles))
	}
	// A contiguous catchup moves the window with it.
	cu := protocol.Catchup{}
	for i := uint32(0); i < 3*bundleWindow; i++ {
		cu.Bundles = append(cu.Bundles, protocol.Bundle{Tick: i})
	}
	feed(t, s, cu)
	if s.Pending() != 3*bundleWindow {
		t.Fatalf("pending %d after a long catchup", s.Pending())
	}
}

func TestOutboxIsCappedDroppingHashesFirst(t *testing.T) {
	s := started(t, 0)
	s.Issue(stop) // one input, oldest frame
	bundles(t, s, 0, maxOutbox+9)
	s.Advance(maxOutbox + 10)
	out := s.TakeOutbox()
	if len(out) != maxOutbox {
		t.Fatalf("outbox %d, cap %d", len(out), maxOutbox)
	}
	if m, _ := protocol.Decode(out[0]); m.Type() != protocol.TypeInput {
		t.Fatalf("input dropped before hashes; first frame %T", m)
	}
	m, _ := protocol.Decode(out[len(out)-1])
	if h := m.(protocol.Hash); h.Tick != maxOutbox+9 {
		t.Fatalf("newest hash is tick %d", h.Tick)
	}
}

func TestSnapshotRingWindow(t *testing.T) {
	s := started(t, 0)
	n := uint32(snapshotRing + 5)
	var want []byte
	bundles(t, s, 0, n-1)
	for i := uint32(0); i < n; i++ {
		s.Advance(1)
		if i == n-3 {
			want = s.World().EncodeState()
		}
	}
	s.TakeOutbox()
	feed(t, s, protocol.SnapshotRequest{Tick: n - snapshotRing}) // oldest still in the ring
	feed(t, s, protocol.SnapshotRequest{Tick: n - 3})            // in the ring
	feed(t, s, protocol.SnapshotRequest{Tick: 4})                // overwritten by tick 4+ring
	feed(t, s, protocol.SnapshotRequest{Tick: n})                // not run yet
	out := s.TakeOutbox()
	if len(out) != 2 {
		t.Fatalf("%d replies, want 2", len(out))
	}
	if m, _ := protocol.Decode(out[0]); m.(protocol.Snapshot).Tick != n-snapshotRing {
		t.Fatal("oldest ring entry missing")
	}
	m, _ := protocol.Decode(out[1])
	if sn := m.(protocol.Snapshot); sn.Tick != n-3 || string(sn.Data) != string(want) {
		t.Fatalf("snapshot for tick %d does not match the state after it", sn.Tick)
	}
}

func TestPendingAtBoundary(t *testing.T) {
	s := started(t, 0)
	feed(t, s, protocol.Bundle{Tick: 0})
	if s.Pending() != 1 {
		t.Fatalf("pending %d with the next tick's bundle present", s.Pending())
	}
	s.Advance(1)
	if s.Pending() != 0 {
		t.Fatalf("pending %d after running it", s.Pending())
	}
}

func TestDebugCorruptAtTick(t *testing.T) {
	const at = 5
	clean, bad := started(t, 0), New(Options{DebugCorruptAtTick: at})
	feed(t, bad, protocol.Welcome{Slot: 0, Players: 2})
	feed(t, bad, protocol.Start{Seed: 9, Names: []string{"a", "b"}})
	for _, s := range []*Session{clean, bad} {
		bundles(t, s, 0, 9)
	}
	for tick := uint32(0); tick < 10; tick++ {
		clean.Advance(1)
		bad.Advance(1)
		same := clean.World().Hash() == bad.World().Hash()
		if same != (tick < at) {
			t.Fatalf("after tick %d: hashes equal %v", tick, same)
		}
	}
}

// Even a contiguous log cannot push the session past the match length cap.
func TestBundleMatchLengthCap(t *testing.T) {
	s := started(t, 0)
	cu := protocol.Catchup{Bundles: make([]protocol.Bundle, protocol.MaxMatchTicks)}
	for i := range cu.Bundles {
		cu.Bundles[i].Tick = uint32(i)
	}
	feed(t, s, cu)
	feed(t, s, protocol.Bundle{Tick: protocol.MaxMatchTicks})
	if s.Pending() != protocol.MaxMatchTicks {
		t.Fatalf("pending %d, want the cap %d", s.Pending(), protocol.MaxMatchTicks)
	}
}

// The ring size is a memory budget (32 states at up to about 677 KB each in
// a WASM heap) traded against how long the relay may take to ask. Pin it
// so a change is deliberate.
func TestSnapshotRingSize(t *testing.T) {
	if snapshotRing != 32 || bundleWindow != 2000 || maxOutbox != 4096 {
		t.Fatalf("ring %d window %d outbox %d", snapshotRing, bundleWindow, maxOutbox)
	}
}

// With no resend request, a gap stalls the session: nothing past it runs.
func TestGapStalls(t *testing.T) {
	s := started(t, 0)
	bundles(t, s, 0, 2)
	bundles(t, s, 4, 9)
	if s.Advance(100) != 3 || s.Pending() != 0 {
		t.Fatalf("ran past the gap: tick %d pending %d", s.World().Tick, s.Pending())
	}
	if s.Advance(100) != 0 {
		t.Fatal("advanced across a missing tick")
	}
	feed(t, s, protocol.Bundle{Tick: 3})
	if s.Advance(100) != 7 {
		t.Fatal("did not resume once the gap was filled")
	}
}
