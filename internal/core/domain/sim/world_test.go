package sim

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/rng"
)

// testWorld is a small open map with a hub per player in opposite corners,
// so players stay alive while tests place units by hand.
func testWorld(seed uint64, players int) *World {
	const size = 32
	w := &World{Seed: seed, RNG: rng.New(seed), NextID: 1, Players: make([]Player, players), Grid: newGrid(size, size)}
	w.Fog = newFog(players, size, size)
	corners := []Tile{{0, 0}, {size - 3, size - 3}, {size - 3, 0}, {0, size - 3}}
	for p := 0; p < players; p++ {
		w.Players[p] = Player{Ore: StartOre, Alive: true}
		w.spawnBuilding(PlayerID(p), KindHub, corners[p])
	}
	return w
}

func addUnit(w *World, p PlayerID, k Kind, t Tile) *Entity {
	return w.add(&Entity{Owner: p, Kind: k, HP: StatsOf(k).HP, Pos: TileCenter(t)})
}

func step(w *World, p PlayerID, c Command) { w.Step([]Input{cmd(p, 0, c)}) }

// mirroredFight puts six wardens per side in two facing columns and lets
// them fight. firstOwner's units get the lower IDs. It returns the winner,
// or -1 for a draw.
func mirroredFight(seed uint64, firstOwner PlayerID) int {
	w := testWorld(seed, 2)
	second := 1 - firstOwner
	x := map[PlayerID]int32{0: 14, 1: 17}
	for _, p := range []PlayerID{firstOwner, second} {
		for y := int32(13); y < 19; y++ {
			addUnit(w, p, KindWarden, Tile{x[p], y})
		}
	}
	for i := 0; i < 600; i++ {
		w.Step(nil)
		a, b := countKind(w, 0, KindWarden), countKind(w, 1, KindWarden)
		if a == 0 || b == 0 {
			switch {
			case a > 0:
				return 0
			case b > 0:
				return 1
			}
			return -1
		}
	}
	return -1
}

// TestNoFirstStrikeByID: with damage applied after everyone acts, an even
// trade is decided by the damage rolls, not by which side was created first.
func TestNoFirstStrikeByID(t *testing.T) {
	for _, first := range []PlayerID{0, 1} {
		wins := [2]int{}
		for seed := uint64(1); seed <= 300; seed++ {
			if r := mirroredFight(seed, first); r >= 0 {
				wins[r]++
			}
		}
		// Many even trades end with both sides dying in the same tick;
		// judge only the decisive ones.
		decisive := wins[0] + wins[1]
		if decisive < 40 {
			t.Fatalf("only %d of 300 fights were decisive: %v", decisive, wins)
		}
		if share := wins[first] * 100 / decisive; share < 30 || share > 70 {
			t.Fatalf("lower IDs (player %d) won %d%% of %d decisive fights: %v", first, share, decisive, wins)
		}
		t.Logf("player %d created first: wins %v", first, wins)
	}
}
