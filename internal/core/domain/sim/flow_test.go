package sim

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
)

func TestFlowFieldCostsAndNext(t *testing.T) {
	g := newGrid(10, 10)
	for y := int32(0); y < 9; y++ {
		g.Terrain[g.Idx(Tile{5, y})] = TerrainRock
	}
	goal := Tile{8, 0}
	f := g.BuildFlowField(goal)
	if f.CostAt(g, goal) != 0 {
		t.Fatal("goal cost not zero")
	}
	if f.CostAt(g, Tile{5, 0}) != unreachable {
		t.Fatal("rock should be unreachable")
	}
	// walking the field from the far side must reach the goal through the gap
	cur := Tile{1, 0}
	for steps := 0; cur != goal; steps++ {
		next, ok := f.Next(g, cur)
		if !ok || steps > 40 {
			t.Fatalf("stuck at %v", cur)
		}
		if f.CostAt(g, next) >= f.CostAt(g, cur) {
			t.Fatal("flow step did not lower the cost")
		}
		cur = next
	}
	// the field agrees with A*'s optimal cost from the start
	p := g.FindPath(Tile{1, 0}, goal, func(t Tile) bool { return t == goal })
	cost := int32(0)
	prev := Tile{1, 0}
	for _, i := range p {
		nt := g.TileAt(i)
		if nt.X != prev.X && nt.Y != prev.Y {
			cost += costDiagonal
		} else {
			cost += costStraight
		}
		prev = nt
	}
	if f.CostAt(g, Tile{1, 0}) != cost {
		t.Fatalf("flow cost %d, A* cost %d", f.CostAt(g, Tile{1, 0}), cost)
	}
}

func TestFlowCacheInvalidatedByBuildings(t *testing.T) {
	w := New(3, 2)
	a := w.flowTo(Tile{20, 20})
	if w.flowTo(Tile{20, 20}) != a {
		t.Fatal("cache miss on same goal and grid")
	}
	w.Grid.mark(Tile{24, 24}, 2, 1)
	if w.flowTo(Tile{20, 20}) == a {
		t.Fatal("cache not invalidated by occupancy change")
	}
}

func TestGroupSpread(t *testing.T) {
	for n, want := range map[int]int32{1: 1, 2: 1, 4: 2, 9: 3, 12: 3, 16: 4} {
		if got := groupSpread(n); got != want {
			t.Errorf("groupSpread(%d) = %d, want %d", n, got, want)
		}
	}
}

func TestGroupMoveArrivesAndSpreadsOut(t *testing.T) {
	w := New(4, 2)
	hub := find(w, 0, KindHub)
	var ids []EntityID
	for i := 0; i < 12; i++ {
		e := w.add(&Entity{Owner: 0, Kind: KindWarden, HP: 160, Pos: TileCenter(Tile{hub.Origin.X + 4, hub.Origin.Y + 4})})
		ids = append(ids, e.ID)
	}
	goal := Tile{24, 20}
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdMove, Units: ids, X: goal.X, Y: goal.Y})})
	if !w.Entity(ids[0]).Flow {
		t.Fatal("group move should use the flow field")
	}
	run(w, 400)
	spread := groupSpread(len(ids))
	for _, id := range ids {
		u := w.Entity(id)
		tile := TileOf(u.Pos)
		if u.Order != OrderIdle {
			t.Fatalf("unit %d still %v at %v", id, u.Order, tile)
		}
		if max32(abs32(tile.X-goal.X), abs32(tile.Y-goal.Y)) > spread+1 {
			t.Fatalf("unit %d stopped at %v, too far from %v", id, tile, goal)
		}
	}
	// no two units of the group left stacked on each other
	for i := range ids {
		for j := i + 1; j < len(ids); j++ {
			d := fixed.DistSq(w.Entity(ids[i]).Pos, w.Entity(ids[j]).Pos)
			if d < fixed.FromRatio(1, 16) {
				t.Fatalf("units %d and %d overlap", ids[i], ids[j])
			}
		}
	}
}

func TestSingleUnitMoveStillUsesAStar(t *testing.T) {
	w := New(4, 2)
	d := find(w, 0, KindDrone)
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdMove, Units: []EntityID{d.ID}, X: 20, Y: 20})})
	if d.Flow {
		t.Fatal("single unit should path with A*")
	}
}

func TestSeparationPushesStackedUnitsApart(t *testing.T) {
	w := New(4, 2)
	p := TileCenter(Tile{20, 24})
	a := w.add(&Entity{Owner: 0, Kind: KindWarden, HP: 160, Pos: p})
	b := w.add(&Entity{Owner: 0, Kind: KindWarden, HP: 160, Pos: p})
	run(w, 10)
	if d := fixed.DistSq(a.Pos, b.Pos); d < separation.Mul(separation)-fixed.FromRatio(1, 20) {
		t.Fatalf("still too close: %d", d)
	}
	if a.Pos.X >= b.Pos.X {
		t.Fatal("lower ID should move left on exact overlap")
	}
}

func TestSeparationLeavesMinersInPlace(t *testing.T) {
	w := New(4, 2)
	p := TileCenter(Tile{20, 24})
	miner := w.add(&Entity{Owner: 0, Kind: KindDrone, HP: 40, Pos: p, Order: OrderGather, Phase: GatherMining})
	w.add(&Entity{Owner: 0, Kind: KindWarden, HP: 160, Pos: p})
	w.separate()
	if miner.Pos != p {
		t.Fatal("pinned miner was pushed")
	}
}
