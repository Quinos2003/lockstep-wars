package relay_test

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/relay"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

func fastForward(c *client) int {
	ran := 0
	for c.s.Advance(1) == 1 {
		w := c.s.World()
		c.hashes[w.Tick-1] = w.Hash()
		ran++
	}
	return ran
}

// With checkpoints, a reconnect late in a long match replays at most one
// checkpoint interval of bundles, not the whole match, and still ends up
// bit-identical.
func TestReconnectFromCheckpointIsFlat(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.CheckpointEvery = 100
	h := newHarnessWith(t, cfg)
	a := h.join("cp", "a", 2, "", false, session.Options{})
	b := h.join("cp", "b", 2, "", false, session.Options{})
	h.steps(1000)
	token := b.s.Token()
	h.disconnect(b)
	h.steps(60)
	h.relay.WaitForSaves() // the sealer builds checkpoints in the background

	b2 := h.join("cp", "b", 2, token, false, session.Options{})
	limit := int(cfg.CheckpointEvery) + 2*int(cfg.InputDelay) + 70
	if p := b2.s.Pending(); p > limit || p == 0 {
		t.Fatalf("reconnect buffered %d ticks, want 1..%d", p, limit)
	}
	if ran := fastForward(b2); ran > limit {
		t.Fatalf("replayed %d ticks", ran)
	}
	if b2.s.World().Hash() != a.s.World().Hash() {
		t.Fatal("state after checkpoint restore + fast-forward differs")
	}
	h.pump()
	h.steps(100)
	if h.assertAgree(a, b2) < 100 || a.s.Desync() != nil {
		t.Fatal("clients disagree after checkpoint reconnect")
	}
}

func TestLateSpectatorUsesCheckpoint(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.CheckpointEvery = 50
	h := newHarnessWith(t, cfg)
	a := h.join("cps", "a", 2, "", false, session.Options{})
	h.join("cps", "b", 2, "", false, session.Options{})
	h.steps(400)
	h.relay.WaitForSaves()
	s := h.join("cps", "w", 0, "", false, session.Options{})
	s.bot = false
	if p := s.s.Pending(); p > 120 {
		t.Fatalf("spectator buffered %d ticks", p)
	}
	h.steps(5)
	if s.s.World().Hash() != a.s.World().Hash() {
		t.Fatal("spectator state differs")
	}
}

// Checkpoints come from the relay's own replay of the input log. A player
// pushing a fake snapshot (solicited or not) can never become what a late
// joiner restores, even when that player is the only one connected.
func TestClientSnapshotNeverBecomesCheckpoint(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.CheckpointEvery = 50
	h := newHarnessWith(t, cfg)
	a := h.join("forge", "a", 2, "", false, session.Options{})
	b := h.join("forge", "b", 2, "", false, session.Options{})
	h.steps(120)
	h.disconnect(b) // a is the lone connected player
	for tick := uint32(0); tick < 200; tick += 10 {
		h.relay.HandleFrame(a.p, protocol.Encode(protocol.Snapshot{Tick: tick, Data: []byte("forged")}))
	}
	for _, f := range a.p.take() {
		if m, _ := protocol.Decode(f); m != nil {
			if _, ok := m.(protocol.SnapshotRequest); ok {
				t.Fatal("relay asked a client for a checkpoint snapshot")
			}
		}
		if err := a.s.HandleFrame(f); err != nil {
			t.Fatal(err)
		}
	}
	h.steps(40)
	h.relay.WaitForSaves()
	s := h.join("forge", "w", 0, "", false, session.Options{})
	s.bot = false
	if p := s.s.Pending(); p == 0 || p > 100 {
		t.Fatalf("spectator buffered %d ticks, want a checkpoint restore", p)
	}
	fastForward(s)
	if s.s.World().Hash() != a.s.World().Hash() {
		t.Fatal("spectator restored a state that differs from the true one")
	}
}

// Checkpoints sit exactly on CheckpointEvery boundaries, and catch-up
// resumes on the tick right after the checkpoint with no duplicate bundle.
func TestCatchupStartsRightAfterCheckpoint(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.CheckpointEvery = 50
	h := newHarnessWith(t, cfg)
	h.join("cf", "a", 2, "", false, session.Options{})
	h.join("cf", "b", 2, "", false, session.Options{})
	h.steps(230)
	h.relay.WaitForSaves()
	p := &peer{}
	h.relay.HandleFrame(p, protocol.Encode(protocol.Hello{Room: "cf", Name: "w", Spectate: true}))
	var cp *protocol.Checkpoint
	var first *protocol.Bundle
	for _, f := range p.take() {
		m, err := protocol.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		switch m := m.(type) {
		case protocol.Checkpoint:
			cp = &m
		case protocol.Catchup:
			if first == nil && len(m.Bundles) > 0 {
				first = &m.Bundles[0]
			}
		}
	}
	if cp == nil || first == nil {
		t.Fatalf("checkpoint %v, first bundle %v", cp != nil, first != nil)
	}
	if (cp.Tick+1)%cfg.CheckpointEvery != 0 || cp.Tick < 99 {
		t.Fatalf("checkpoint at tick %d, want k*%d-1", cp.Tick, cfg.CheckpointEvery)
	}
	if first.Tick != cp.Tick+1 {
		t.Fatalf("catch-up starts at tick %d after a checkpoint at %d", first.Tick, cp.Tick)
	}
}
