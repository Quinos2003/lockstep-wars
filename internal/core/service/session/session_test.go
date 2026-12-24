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
