package sim

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/rng"
)

func TestPathfindingAroundRock(t *testing.T) {
	g := newGrid(10, 10)
	for y := int32(0); y < 9; y++ {
		g.Terrain[g.Idx(Tile{5, y})] = TerrainRock
	}
	goal := Tile{8, 0}
	p := g.FindPath(Tile{1, 0}, goal, func(t Tile) bool { return t == goal })
	if len(p) == 0 || g.TileAt(p[len(p)-1]) != goal {
		t.Fatalf("no path: %v", p)
	}
	for _, i := range p {
		if !g.Walkable(g.TileAt(i)) {
			t.Fatal("path crosses rock")
		}
		if g.TileAt(i).X == 5 && g.TileAt(i).Y != 9 {
			t.Fatal("path goes through wall")
		}
	}
	p2 := g.FindPath(Tile{1, 0}, goal, func(t Tile) bool { return t == goal })
	if len(p) != len(p2) {
		t.Fatal("pathfinding not deterministic")
	}
	for i := range p {
		if p[i] != p2[i] {
			t.Fatal("pathfinding not deterministic")
		}
	}
}

func TestPathfindingNoCornerCutting(t *testing.T) {
	g := newGrid(4, 4)
	g.Terrain[g.Idx(Tile{1, 0})] = TerrainRock
	goal := Tile{1, 1}
	p := g.FindPath(Tile{0, 0}, goal, func(t Tile) bool { return t == goal })
	if len(p) != 2 {
		t.Fatalf("expected detour of 2 steps, got %v", p)
	}
}

func TestPathfindingUnreachableGetsClose(t *testing.T) {
	g := newGrid(10, 10)
	for y := int32(0); y < 10; y++ {
		g.Terrain[g.Idx(Tile{5, y})] = TerrainRock
	}
	goal := Tile{8, 5}
	p := g.FindPath(Tile{0, 5}, goal, func(t Tile) bool { return t == goal })
	if len(p) == 0 || g.TileAt(p[len(p)-1]) != (Tile{4, 5}) {
		t.Fatalf("expected to stop next to the wall, got %v", p)
	}
}

func TestFootprintAndBlocking(t *testing.T) {
	g := newGrid(8, 8)
	o := Tile{2, 2}
	if !g.FootprintFree(o, 2) {
		t.Fatal("empty grid footprint not free")
	}
	g.mark(o, 2, 1)
	if g.Walkable(Tile{3, 3}) || g.FootprintFree(Tile{3, 3}, 2) {
		t.Fatal("marked tiles still walkable")
	}
	g.mark(o, 2, -1)
	if !g.Walkable(Tile{3, 3}) {
		t.Fatal("unmarked tile still blocked")
	}
	if g.Walkable(Tile{-1, 0}) || g.Walkable(Tile{8, 0}) {
		t.Fatal("off-map tile walkable")
	}
}

func TestTerrainIsSeededAndKeepsSpawnsClear(t *testing.T) {
	a, b := newGrid(MapSize, MapSize), newGrid(MapSize, MapSize)
	ra, rb := rng.New(7), rng.New(7)
	generateTerrain(a, &ra, MaxPlayers)
	generateTerrain(b, &rb, MaxPlayers)
	rocks := 0
	for i := range a.Terrain {
		if a.Terrain[i] != b.Terrain[i] {
			t.Fatal("same seed, different terrain")
		}
		if a.Terrain[i] == TerrainRock {
			rocks++
			if nearSpawn(a.TileAt(int32(i)), MaxPlayers, 9) {
				t.Fatal("rock inside a spawn area")
			}
		}
	}
	if rocks == 0 {
		t.Fatal("no rocks generated")
	}
	for p := 0; p < MaxPlayers; p++ {
		if got := len(oreSites(a, spawnOrigins[p], 6)); got != 6 {
			t.Fatalf("spawn %d has %d ore sites", p, got)
		}
	}
}

func TestFindPathRejectsBadInput(t *testing.T) {
	g := newGrid(4, 4)
	goal := Tile{3, 3}
	done := func(t Tile) bool { return t == goal }
	for _, s := range []Tile{{-1, 0}, {4, 0}, {0, 4}, {45, 45}} {
		if p := g.FindPath(s, goal, done); p != nil {
			t.Fatalf("start %v off the map gave %v", s, p)
		}
	}
	if p := g.FindPath(Tile{0, 0}, goal, nil); p != nil {
		t.Fatalf("nil done gave %v", p)
	}
}

func TestMarkPanicsOutsideCountRange(t *testing.T) {
	expectPanic := func(name string, f func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s did not panic", name)
			}
		}()
		f()
	}
	g := newGrid(4, 4)
	expectPanic("unmark never marked", func() { g.mark(Tile{1, 1}, 1, -1) })
	if g.Blocked[g.Idx(Tile{1, 1})] != 0 {
		t.Fatal("failed unmark changed the count")
	}
	for i := 0; i < 255; i++ {
		g.mark(Tile{2, 2}, 1, 1)
	}
	expectPanic("256th mark", func() { g.mark(Tile{2, 2}, 1, 1) })
	if g.Blocked[g.Idx(Tile{2, 2})] != 255 {
		t.Fatal("failed mark changed the count")
	}
	g.mark(Tile{2, 2}, 1, -255)
	if !g.Walkable(Tile{2, 2}) {
		t.Fatal("fully unmarked tile still blocked")
	}
}

// Unit and building positions start from these centres, so a wrong one
// shifts every spawn.
func TestCentres(t *testing.T) {
	h := fixed.Half
	if got := TileCenter(Tile{3, 4}); got != fixed.V(fixed.FromInt(3)+h, fixed.FromInt(4)+h) {
		t.Fatalf("TileCenter(3,4) = %v", got)
	}
	if got := footprintCenter(Tile{2, 2}, 3); got != fixed.V(fixed.FromRatio(7, 2), fixed.FromRatio(7, 2)) {
		t.Fatalf("footprintCenter(2,2,3) = %v", got)
	}
	if got := footprintCenter(Tile{2, 2}, 2); got != fixed.V(fixed.FromInt(3), fixed.FromInt(3)) {
		t.Fatalf("footprintCenter(2,2,2) = %v", got)
	}
}
