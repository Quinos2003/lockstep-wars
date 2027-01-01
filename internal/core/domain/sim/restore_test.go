package sim_test

import (
	"bytes"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim/simbot"
)

// A world restored from a mid-game snapshot must encode to the same bytes
// and then stay hash-identical to the original for the rest of the game.
func TestRestoreContinuesBitIdentically(t *testing.T) {
	const seed, players, ticks, cut = 77, 3, 1500, 640
	log := simbot.Record(seed, players, ticks)
	orig := sim.New(seed, players)
	var restored *sim.World
	for i, in := range log {
		orig.Step(append([]sim.Input(nil), in...))
		if restored != nil {
			restored.Step(append([]sim.Input(nil), in...))
			if restored.Hash() != orig.Hash() {
				t.Fatalf("restored world diverged at tick %d", i)
			}
		}
		if i == cut {
			snap := orig.EncodeState()
			w, err := sim.Restore(snap)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(w.EncodeState(), snap) {
				t.Fatal("restored world does not re-encode to the snapshot")
			}
			restored = w
		}
	}
	if restored.Tick != orig.Tick {
		t.Fatal("tick mismatch")
	}
}

func TestRestoreRejectsBadSnapshots(t *testing.T) {
	w := sim.New(1, 2)
	b := w.EncodeState()
	for _, bad := range [][]byte{nil, b[:10], append(append([]byte(nil), b...), 1)} {
		if _, err := sim.Restore(bad); err == nil {
			t.Errorf("accepted %d bytes", len(bad))
		}
	}
}

// A hostile snapshot stacking more than 255 building footprints on one tile
// must be rejected, not overflow the occupancy counter and panic.
func TestRestoreRejectsStackedBuildings(t *testing.T) {
	w := sim.New(1, 2)
	var base *sim.Entity
	for _, e := range w.Entities {
		if !e.IsUnit() {
			base = e
			break
		}
	}
	if base == nil {
		t.Fatal("no building in a new world")
	}
	add := func(n int) {
		for i := 0; i < n; i++ {
			e := *base
			e.ID = w.NextID
			w.NextID++
			w.Entities = append(w.Entities, &e)
		}
	}
	add(254) // 255 footprints on the base's tiles: the counter's maximum
	if _, err := sim.Restore(w.EncodeState()); err != nil {
		t.Fatalf("255 stacked footprints rejected: %v", err)
	}
	add(1)
	if _, err := sim.Restore(w.EncodeState()); err != sim.ErrBadSnapshot {
		t.Fatalf("256 stacked footprints: err %v", err)
	}
}

func TestRestoreRejectsInvalidEntities(t *testing.T) {
	for name, spoil := range map[string]func(w *sim.World){
		"id at NextID":  func(w *sim.World) { w.Entities[len(w.Entities)-1].ID = w.NextID },
		"owner":         func(w *sim.World) { w.Entities[0].Owner = 2 },
		"kind none":     func(w *sim.World) { w.Entities[0].Kind = sim.KindNone },
		"kind too high": func(w *sim.World) { w.Entities[0].Kind = 200 },
	} {
		w := sim.New(1, 2)
		spoil(w)
		if _, err := sim.Restore(w.EncodeState()); err != sim.ErrBadSnapshot {
			t.Errorf("%s: err %v", name, err)
		}
	}
	if _, err := sim.Restore(sim.New(1, 2).EncodeState()); err != nil {
		t.Fatalf("valid state rejected: %v", err)
	}
}
