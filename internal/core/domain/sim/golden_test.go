package sim

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/rng"
)

// Golden values in this file were computed independently with a Python port
// of rng, generateTerrain, oreSites and FindPath. Two runs in one process
// always agree, so only fixed answers show that a change moved the output.
// If one of these fails, every peer on an older build desyncs: move them
// only on purpose.

func fnv64(b []uint8) uint64 {
	h := uint64(0xcbf29ce484222325)
	for _, x := range b {
		h = (h ^ uint64(x)) * 0x100000001b3
	}
	return h
}

func terrainFor(seed uint64, players int) *Grid {
	g := newGrid(MapSize, MapSize)
	r := rng.New(seed)
	generateTerrain(g, &r, players)
	return g
}

func TestTerrainGolden(t *testing.T) {
	cases := []struct {
		seed    uint64
		players int
		hash    uint64
		rocks   int
	}{
		{1, 2, 0xb9546329c4b6183f, 62},
		{1, 6, 0x08ec4b6cbc76dd41, 24},
		{7, 2, 0xa01ba1b7a02a6e29, 42},
		{7, 6, 0x1a3d2b8159e772b3, 16},
		{42, 2, 0xaf97513fe3b09ec3, 54},
		{42, 6, 0x753efbfe82bd352a, 21},
	}
	for _, c := range cases {
		g := terrainFor(c.seed, c.players)
		rocks := 0
		for _, v := range g.Terrain {
			if v == TerrainRock {
				rocks++
			}
		}
		if h := fnv64(g.Terrain); h != c.hash || rocks != c.rocks {
			t.Errorf("seed %d players %d: hash %#x rocks %d, want %#x %d", c.seed, c.players, h, rocks, c.hash, c.rocks)
		}
	}
}

func TestOreSitesGolden(t *testing.T) {
	g := terrainFor(7, MaxPlayers)
	cases := []struct {
		slot int
		want []Tile
	}{
		{0, []Tile{{10, 10}, {10, 9}, {9, 10}, {10, 8}, {8, 10}, {10, 7}}},
		{2, []Tile{{37, 10}, {38, 10}, {37, 9}, {39, 10}, {37, 8}, {40, 10}}},
		{4, []Tile{{28, 9}, {27, 9}, {26, 9}, {25, 9}, {24, 9}, {23, 9}}},
	}
	for _, c := range cases {
		got := oreSites(g, spawnOrigins[c.slot], 6)
		if len(got) != len(c.want) {
			t.Fatalf("slot %d: %v, want %v", c.slot, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("slot %d: %v, want %v", c.slot, got, c.want)
			}
		}
	}
}

func pathTiles(g *Grid, p []int32) []Tile {
	out := make([]Tile, len(p))
	for i, idx := range p {
		out[i] = g.TileAt(idx)
	}
	return out
}

func rockGrid(w int32, rocks ...Tile) *Grid {
	g := newGrid(w, w)
	for _, r := range rocks {
		g.Terrain[g.Idx(r)] = TerrainRock
	}
	return g
}

func TestFindPathGolden(t *testing.T) {
	var ring []Tile
	for y := int32(4); y <= 6; y++ {
		for x := int32(4); x <= 6; x++ {
			ring = append(ring, Tile{x, y})
		}
	}
	// Found by search on random 12x12 grids: costDiagonal 14 and 15 give
	// different routes here, so the cost itself is pinned.
	var costRocks []Tile
	cg := newGrid(12, 12)
	for _, i := range []int32{18, 20, 21, 25, 51, 85, 96, 117, 128, 131} {
		costRocks = append(costRocks, cg.TileAt(i))
	}
	cases := []struct {
		name        string
		g           *Grid
		start, goal Tile
		want        []Tile
	}{
		// Open grid: many equal-cost orderings of 3 diagonals and 4 straights.
		{"open ties", rockGrid(8), Tile{0, 0}, Tile{7, 3},
			[]Tile{{1, 1}, {2, 2}, {3, 3}, {4, 3}, {5, 3}, {6, 3}, {7, 3}}},
		{"open ties reversed", rockGrid(8), Tile{7, 7}, Tile{0, 4},
			[]Tile{{6, 6}, {5, 5}, {4, 4}, {3, 4}, {2, 4}, {1, 4}, {0, 4}}},
		// Going over or under the block costs the same.
		{"single block", rockGrid(8, Tile{3, 3}), Tile{0, 3}, Tile{6, 3},
			[]Tile{{1, 3}, {2, 2}, {3, 2}, {4, 2}, {5, 3}, {6, 3}}},
		// Goal inside a rock block: four tiles tie for nearest, the lowest
		// index wins whichever side the search starts from.
		{"unreachable ties near", rockGrid(9, ring...), Tile{0, 0}, Tile{5, 5},
			[]Tile{{1, 1}, {2, 2}, {3, 3}, {4, 3}, {5, 3}}},
		{"unreachable ties far", rockGrid(9, ring...), Tile{8, 8}, Tile{5, 5},
			[]Tile{{7, 7}, {7, 6}, {7, 5}, {7, 4}, {7, 3}, {6, 3}, {5, 3}}},
		{"diagonal cost decides", rockGrid(12, costRocks...), Tile{7, 3}, Tile{9, 11},
			[]Tile{{8, 4}, {9, 5}, {9, 6}, {9, 7}, {10, 8}, {10, 9}, {10, 10}, {9, 11}}},
	}
	for _, c := range cases {
		goal := c.goal
		got := pathTiles(c.g, c.g.FindPath(c.start, goal, func(t Tile) bool { return t == goal }))
		if len(got) != len(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: %v, want %v", c.name, got, c.want)
				break
			}
		}
	}
}

// TestSpawnsReachableAcrossSeeds guards against a terrain change walling a
// hub in: every hub must reach slot 0's, and every slot gets 6 ore sites.
func TestSpawnsReachableAcrossSeeds(t *testing.T) {
	for seed := uint64(0); seed < 500; seed++ {
		g := terrainFor(seed, MaxPlayers)
		from := Tile{spawnOrigins[0].X + 1, spawnOrigins[0].Y + 1}
		for p := 0; p < MaxPlayers; p++ {
			if n := len(oreSites(g, spawnOrigins[p], 6)); n != 6 {
				t.Fatalf("seed %d slot %d: %d ore sites", seed, p, n)
			}
			if p == 0 {
				continue
			}
			to := Tile{spawnOrigins[p].X + 1, spawnOrigins[p].Y + 1}
			path := g.FindPath(from, to, func(t Tile) bool { return t == to })
			if len(path) == 0 || g.TileAt(path[len(path)-1]) != to {
				t.Fatalf("seed %d: slot %d unreachable from slot 0", seed, p)
			}
		}
	}
}

// TestSpawnLayout: every 3x3 hub fits on the map, 2-player games are
// diagonal, and the layout mirrors through the map centre.
func TestSpawnLayout(t *testing.T) {
	g := newGrid(MapSize, MapSize)
	mirror := func(v int32) int32 { return MapSize - 3 - v }
	for p, o := range spawnOrigins {
		if !g.In(o) || !g.In(Tile{o.X + 2, o.Y + 2}) {
			t.Fatalf("slot %d hub off the map at %v", p, o)
		}
	}
	s := spawnOrigins
	if s[1] != (Tile{mirror(s[0].X), mirror(s[0].Y)}) {
		t.Fatalf("slots 0 and 1 not diagonal mirrors: %v %v", s[0], s[1])
	}
	if s[3] != (Tile{mirror(s[2].X), mirror(s[2].Y)}) {
		t.Fatalf("slots 2 and 3 not diagonal mirrors: %v %v", s[2], s[3])
	}
	if s[5] != (Tile{s[4].X, mirror(s[4].Y)}) {
		t.Fatalf("slots 4 and 5 not vertical mirrors: %v %v", s[4], s[5])
	}
	if s[2] != (Tile{mirror(s[0].X), s[0].Y}) {
		t.Fatalf("slots 0 and 2 not horizontal mirrors: %v %v", s[0], s[2])
	}
}
