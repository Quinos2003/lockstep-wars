package relay_test

import (
	"strings"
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

// A snapshot whose hash does not match what every player agreed on must
// never become the checkpoint.
func TestForgedCheckpointIsRejected(t *testing.T) {
	cfg := relay.DefaultConfig()
	cfg.CheckpointEvery = 50
	h := newHarnessWith(t, cfg)
	a := h.join("forge", "a", 2, "", false, session.Options{})
	h.join("forge", "b", 2, "", false, session.Options{})
	h.steps(49)
	h.pump()
	h.relay.Tick() // tick 50 closes: checkpoint requested from slot 0
	frames := a.p.take()
	var req *protocol.SnapshotRequest
	for _, f := range frames {
		if m, _ := protocol.Decode(f); m != nil {
			if r, ok := m.(protocol.SnapshotRequest); ok {
				req = &r
			}
		}
	}
	if req == nil {
		t.Fatal("no checkpoint request sent")
	}
	h.relay.HandleFrame(a.p, protocol.Encode(protocol.Snapshot{Tick: req.Tick, Data: []byte("forged")}))
	for _, f := range frames {
		if err := a.s.HandleFrame(f); err != nil {
			t.Fatal(err)
		}
	}
	h.pump()
	s := h.join("forge", "w", 0, "", false, session.Options{})
	if p := s.s.Pending(); p < 50 {
		t.Fatalf("spectator got a checkpoint (%d ticks buffered); forged snapshot accepted", p)
	}
	found := false
	for _, l := range h.log.lines {
		if strings.Contains(l, "checkpoint for tick %d rejected") {
			found = true
		}
	}
	if !found {
		t.Fatal("rejection not logged")
	}
}
