package session

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

func feed(t *testing.T, s *Session, m protocol.Message) {
	t.Helper()
	if err := s.HandleFrame(protocol.Encode(m)); err != nil {
		t.Fatal(err)
	}
}

func started(t *testing.T, slot uint8) *Session {
	s := New(Options{})
	s.Join("r", "me", 2, "", false)
	if len(s.TakeOutbox()) != 1 {
		t.Fatal("expected hello")
	}
	feed(t, s, protocol.Welcome{Slot: slot, Token: "tok", InputDelay: 3, TickRate: 10, Players: 2})
	feed(t, s, protocol.Start{Seed: 9, Names: []string{"a", "b"}})
	return s
}

func TestTicksRunOnlyWhenBundlesArrive(t *testing.T) {
	s := started(t, 0)
	if s.Advance(10) != 0 {
		t.Fatal("ran without a bundle")
	}
	feed(t, s, protocol.Bundle{Tick: 1}) // early bundle is buffered
	if s.Advance(10) != 0 {
		t.Fatal("ran tick 1 before tick 0")
	}
	feed(t, s, protocol.Bundle{Tick: 0})
	if s.Pending() != 2 || s.Advance(10) != 2 || s.World().Tick != 2 {
		t.Fatal("expected two ticks to run")
	}
	out := s.TakeOutbox()
	if len(out) != 2 {
		t.Fatalf("expected two hash frames, got %d", len(out))
	}
	m, _ := protocol.Decode(out[1])
	if h, ok := m.(protocol.Hash); !ok || h.Tick != 1 || h.Hash != s.World().Hash() {
		t.Fatalf("bad hash frame %+v", m)
	}
}

func TestIssueAppliesInputDelay(t *testing.T) {
	s := started(t, 1)
	feed(t, s, protocol.Bundle{Tick: 0})
	s.Advance(1)
	s.TakeOutbox()
	s.Issue(sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{1}})
	out := s.TakeOutbox()
	m, _ := protocol.Decode(out[0])
	if in, ok := m.(protocol.Input); !ok || in.Tick != 1+3 {
		t.Fatalf("input %+v", m)
	}
}

func TestSpectatorCannotIssueOrHash(t *testing.T) {
	s := started(t, protocol.Spectator)
	s.Issue(sim.Command{Kind: sim.CmdStop})
	feed(t, s, protocol.Bundle{Tick: 0})
	s.Advance(1)
	if len(s.TakeOutbox()) != 0 {
		t.Fatal("spectator sent frames")
	}
}

func TestSnapshotRequest(t *testing.T) {
	s := started(t, 0)
	feed(t, s, protocol.Bundle{Tick: 0})
	s.Advance(1)
	s.TakeOutbox()
	feed(t, s, protocol.SnapshotRequest{Tick: 0})
	feed(t, s, protocol.SnapshotRequest{Tick: 999}) // unknown tick: no reply
	out := s.TakeOutbox()
	if len(out) != 1 {
		t.Fatalf("expected one snapshot, got %d", len(out))
	}
	m, _ := protocol.Decode(out[0])
	sn := m.(protocol.Snapshot)
	if sim.HashBytes(sn.Data) != s.World().Hash() {
		t.Fatal("snapshot does not match state")
	}
}

func TestUnexpectedMessage(t *testing.T) {
	s := New(Options{})
	if s.HandleFrame(protocol.Encode(protocol.Hello{Room: "x"})) == nil {
		t.Fatal("client accepted a Hello")
	}
}

func TestCheckpointRestoresAndSkipsOldBundles(t *testing.T) {
	src := started(t, 0)
	for i := uint32(0); i < 40; i++ {
		feed(t, src, protocol.Bundle{Tick: i})
	}
	src.Advance(100)
	src.TakeOutbox()
	feed(t, src, protocol.SnapshotRequest{Tick: 39})
	m, _ := protocol.Decode(src.TakeOutbox()[0])
	cp := protocol.Checkpoint{Tick: 39, Data: m.(protocol.Snapshot).Data}

	s := started(t, 1)
	feed(t, s, cp)
	if s.World().Tick != 40 || s.World().Hash() != src.World().Hash() {
		t.Fatal("checkpoint not restored")
	}
	feed(t, s, protocol.Bundle{Tick: 12}) // older than the checkpoint: ignored
	feed(t, s, protocol.Bundle{Tick: 40})
	if s.Advance(10) != 1 {
		t.Fatal("expected exactly the post-checkpoint bundle to run")
	}

	other := New(Options{})
	feed(t, other, protocol.Welcome{Slot: 0, InputDelay: 3})
	feed(t, other, protocol.Start{Seed: 999, Names: []string{"a", "b"}}) // different match
	if err := other.HandleFrame(protocol.Encode(cp)); err != ErrBadCheckpoint {
		t.Fatalf("checkpoint from a different seed: err %v", err)
	}
	if other.World().Tick != 0 {
		t.Fatal("checkpoint from a different seed accepted")
	}
}

// checkpointAt returns a real checkpoint for tick 39 of a seed-9 match.
func checkpointAt39(t *testing.T) protocol.Checkpoint {
	src := started(t, 0)
	for i := uint32(0); i < 40; i++ {
		feed(t, src, protocol.Bundle{Tick: i})
	}
	src.Advance(100)
	src.TakeOutbox()
	feed(t, src, protocol.SnapshotRequest{Tick: 39})
	m, _ := protocol.Decode(src.TakeOutbox()[0])
	return protocol.Checkpoint{Tick: 39, Data: m.(protocol.Snapshot).Data}
}

// After a restore the session drops every bundle before the restored tick,
// resumes its frontier over the bundles it already held, and reports the
// checkpoint's hash.
func TestCheckpointRestoreResumesFrontier(t *testing.T) {
	cp := checkpointAt39(t)
	s := started(t, 1)
	for _, tick := range []uint32{5, 6, 7, 40, 41, 42, 43, 44} {
		feed(t, s, protocol.Bundle{Tick: tick})
	}
	feed(t, s, cp)
	for tick := range s.bundles {
		if tick < 40 {
			t.Fatalf("bundle %d kept after restoring to tick 40", tick)
		}
	}
	if s.LastHash() != sim.HashBytes(cp.Data) {
		t.Fatal("last hash not taken from the checkpoint")
	}
	if p := s.Pending(); p != 5 {
		t.Fatalf("pending %d after restore, want 5 (held bundles 40..44)", p)
	}
	if ran := s.Advance(10); ran != 5 || s.World().Tick != 45 {
		t.Fatalf("ran %d ticks to %d, want 5 to 45", ran, s.World().Tick)
	}
	// A checkpoint the world is already past is ignored, not an error.
	feed(t, s, cp)
	if s.World().Tick != 45 {
		t.Fatal("stale checkpoint rewound the world")
	}
}

// A checkpoint the session cannot restore fails loudly: the relay sends
// only the bundles after it, so silently staying at tick 0 would stall the
// client forever.
func TestUnrestorableCheckpointFails(t *testing.T) {
	cp := checkpointAt39(t)
	for name, bad := range map[string]protocol.Checkpoint{
		"tick mismatch": {Tick: 38, Data: cp.Data},
		"garbage":       {Tick: 39, Data: []byte{1, 2, 3}},
	} {
		s := started(t, 1)
		if err := s.HandleFrame(protocol.Encode(bad)); err != ErrBadCheckpoint {
			t.Fatalf("%s: err %v", name, err)
		}
		if s.State() != StateFailed || s.Err() == "" {
			t.Fatalf("%s: state %v, err text %q", name, s.State(), s.Err())
		}
	}
	fresh := New(Options{})
	if err := fresh.HandleFrame(protocol.Encode(cp)); err != ErrUnexpected {
		t.Fatalf("checkpoint before start: err %v", err)
	}
}

func TestDelayMessageChangesInputTargets(t *testing.T) {
	s := started(t, 0)
	feed(t, s, protocol.Delay{Ticks: 7})
	if err := s.Issue(sim.Command{Kind: sim.CmdStop, Units: []sim.EntityID{1}}); err != nil {
		t.Fatal(err)
	}
	m, _ := protocol.Decode(s.TakeOutbox()[0])
	if in := m.(protocol.Input); in.Tick != 7 || s.Delay() != 7 {
		t.Fatalf("input for tick %d with delay %d", in.Tick, s.Delay())
	}
}
