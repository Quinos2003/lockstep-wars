package sim_test

import (
	"math/rand"
	"sync"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim/simbot"
)

// runHashes plays a recorded input log into a fresh world, shuffling the
// inputs inside every tick, and returns the state hash after each tick.
func runHashes(seed uint64, players int, log [][]sim.Input, shuffleSeed int64) []uint64 {
	w := sim.New(seed, players)
	r := rand.New(rand.NewSource(shuffleSeed))
	hashes := make([]uint64, len(log))
	for t, in := range log {
		tick := append([]sim.Input(nil), in...)
		r.Shuffle(len(tick), func(i, j int) { tick[i], tick[j] = tick[j], tick[i] })
		w.Step(tick)
		hashes[t] = w.Hash()
	}
	return hashes
}

// The core lockstep guarantee: the same seed and inputs produce the same
// hash on every tick, no matter how many worlds run at once, which
// goroutine runs them, or in which order inputs inside a tick arrive.
func TestDeterminismAcrossRunsAndGoroutines(t *testing.T) {
	const runs = 8
	ticks := 3000
	if testing.Short() {
		ticks = 400
	}
	for _, players := range []int{2, 4, 6} {
		seed := uint64(1000 + players)
		log := simbot.Record(seed, players, ticks)
		results := make([][]uint64, runs)
		var wg sync.WaitGroup
		for i := 0; i < runs; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				results[i] = runHashes(seed, players, log, int64(i))
			}(i)
		}
		wg.Wait()
		for i := 1; i < runs; i++ {
			for tick := range results[0] {
				if results[i][tick] != results[0][tick] {
					t.Fatalf("%d players: run %d diverged from run 0 at tick %d", players, i, tick)
				}
			}
		}
	}
}

// Guard against a determinism test that passes because nothing happens:
// the bot game must exercise gathering, building, training and combat.
func TestBotGameExercisesAllSystems(t *testing.T) {
	const seed, players, ticks = 1002, 2, 3000
	log := simbot.Record(seed, players, ticks)
	w := sim.New(seed, players)
	var deaths, foundries, fighters, flowTicks int
	prevIDs := map[sim.EntityID]bool{}
	for _, in := range log {
		w.Step(append([]sim.Input(nil), in...))
		ids := map[sim.EntityID]bool{}
		for _, e := range w.Entities {
			ids[e.ID] = true
			if e.Flow {
				flowTicks++
			}
			if !prevIDs[e.ID] {
				switch e.Kind {
				case sim.KindFoundry:
					foundries++
				case sim.KindWarden, sim.KindSpark:
					fighters++
				}
			}
		}
		for id := range prevIDs {
			if !ids[id] {
				deaths++
			}
		}
		prevIDs = ids
	}
	t.Logf("flowTicks=%d foundries=%d fighters=%d deaths=%d ore=%v winner=%d", flowTicks, foundries, fighters, deaths, w.Players, w.Winner())
	if foundries < 1 || fighters < 4 || deaths < 5 || flowTicks == 0 {
		t.Fatalf("bot game too quiet: flowTicks=%d foundries=%d fighters=%d deaths=%d", flowTicks, foundries, fighters, deaths)
	}
}
