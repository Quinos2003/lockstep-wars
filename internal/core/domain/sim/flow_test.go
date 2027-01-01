package sim

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/rng"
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

// BenchmarkSeparateFullPopulation measures separation at the unit cap: six
// players of MaxUnits each, packed around their hubs.
func BenchmarkSeparateFullPopulation(b *testing.B) {
	w := New(1, MaxPlayers)
	for p := PlayerID(0); p < MaxPlayers; p++ {
		o := spawnOrigins[p]
		for i := 0; countKind(w, p, KindDrone) < MaxUnits; i++ {
			t := Tile{min(max(o.X+int32(i%12)-4, 0), MapSize-1), min(max(o.Y+int32(i/12%12)-4, 0), MapSize-1)}
			w.add(&Entity{Owner: p, Kind: KindDrone, HP: 40, Pos: TileCenter(t)})
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w.separate()
	}
}

// The bucketed pair search must find exactly the pairs the all-pairs loop
// does, so separation moves every unit to the same place.
func TestSeparationBucketsMatchAllPairs(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		a := New(seed, 2)
		r := rng.New(seed)
		for i := 0; i < 400; i++ {
			// clustered, so many pairs are close, some exactly stacked
			x := fixed.FromInt(10+r.Intn(6)) + fixed.F(r.Intn(int(fixed.One)))
			y := fixed.FromInt(10+r.Intn(6)) + fixed.F(r.Intn(int(fixed.One)))
			if i%50 == 0 && i > 0 {
				x, y = a.Entities[len(a.Entities)-1].Pos.X, a.Entities[len(a.Entities)-1].Pos.Y
			}
			a.add(&Entity{Owner: PlayerID(i % 2), Kind: KindDrone, HP: 40, Pos: fixed.V(x, y)})
		}
		var units []*Entity
		for _, e := range a.Entities {
			if e.HP > 0 && e.IsUnit() {
				units = append(units, e)
			}
		}
		bucketed := make([]fixed.Vec, len(units))
		a.separationPairs(units, func(i, j int) { pairPush(units, bucketed, i, j) })
		all := make([]fixed.Vec, len(units))
		allPairs(len(units), func(i, j int) { pairPush(units, all, i, j) })
		for i := range all {
			if all[i] != bucketed[i] {
				t.Fatalf("seed %d unit %d: bucketed push %v, all-pairs %v", seed, i, bucketed[i], all[i])
			}
		}
	}
}

// A group sent just across a wall walks round it: arrival counts walking
// distance, not only tiles as the crow flies.
func TestGroupCrossesWallToGoal(t *testing.T) {
	w := testWorld(1, 2)
	for y := int32(0); y < w.Grid.H-1; y++ { // gap in the bottom row
		w.Grid.Terrain[w.Grid.Idx(Tile{20, y})] = TerrainRock
	}
	var group []*Entity
	for y := int32(4); y < 13; y++ {
		group = append(group, addUnit(w, 0, KindWarden, Tile{17, y}))
	}
	step(w, 0, Command{Kind: CmdMove, Units: ids(group...), X: 22, Y: 6})
	run(w, 600)
	for _, u := range group {
		if TileOf(u.Pos).X <= 20 {
			t.Fatalf("unit %d stopped at %v, on the wrong side of the wall", u.ID, TileOf(u.Pos))
		}
		if u.Order != OrderIdle {
			t.Fatalf("unit %d still %v after 600 ticks", u.ID, u.Order)
		}
	}
}

// Flow field costs equal the cost of the A* path from every start tile on
// a rocky grid, and unreachable tiles agree too.
func TestFlowCostMatchesAStar(t *testing.T) {
	for seed := uint64(1); seed <= 5; seed++ {
		g := newGrid(24, 24)
		r := rng.New(seed)
		for i := 0; i < 150; i++ {
			g.Terrain[r.Intn(len(g.Terrain))] = TerrainRock
		}
		goal := Tile{12, 12}
		g.Terrain[g.Idx(goal)] = TerrainGround
		f := g.BuildFlowField(goal)
		for i := 0; i < 80; i++ {
			s := Tile{int32(r.Intn(24)), int32(r.Intn(24))}
			if !g.Walkable(s) || s == goal {
				continue
			}
			path := g.FindPath(s, goal, func(t Tile) bool { return t == goal })
			reached := len(path) > 0 && g.TileAt(path[len(path)-1]) == goal
			got := f.CostAt(g, s)
			if !reached {
				if got != unreachable {
					t.Fatalf("seed %d start %v: A* cannot reach the goal, flow cost %d", seed, s, got)
				}
				continue
			}
			cost, prev := int32(0), s
			for _, idx := range path {
				n := g.TileAt(idx)
				if n.X != prev.X && n.Y != prev.Y {
					cost += costDiagonal
				} else {
					cost += costStraight
				}
				prev = n
			}
			if got != cost {
				t.Fatalf("seed %d start %v: flow cost %d, A* path cost %d", seed, s, got, cost)
			}
		}
	}
}

// A group whose goal sits in a sealed pocket cannot follow the field; each
// unit falls back to its own A*, which walks as close as it can.
func TestGroupFallsBackToAStarForSealedGoal(t *testing.T) {
	w := testWorld(1, 2)
	goal := Tile{20, 10}
	for dy := int32(-1); dy <= 1; dy++ {
		for dx := int32(-1); dx <= 1; dx++ {
			if dx != 0 || dy != 0 {
				w.Grid.Terrain[w.Grid.Idx(Tile{goal.X + dx, goal.Y + dy})] = TerrainRock
			}
		}
	}
	a := addUnit(w, 0, KindWarden, Tile{8, 10})
	b := addUnit(w, 0, KindWarden, Tile{8, 11})
	start := fixed.DistSq(a.Pos, TileCenter(goal))
	step(w, 0, Command{Kind: CmdMove, Units: ids(a, b), X: goal.X, Y: goal.Y})
	run(w, 5)
	for _, u := range []*Entity{a, b} {
		if u.Flow {
			t.Fatalf("unit %d still following a field that cannot reach the goal", u.ID)
		}
	}
	run(w, 300)
	for _, u := range []*Entity{a, b} {
		d := TileOf(u.Pos)
		if fixed.DistSq(u.Pos, TileCenter(goal)) >= start || max32(abs32(d.X-goal.X), abs32(d.Y-goal.Y)) > 3 {
			t.Fatalf("unit %d ended at %v, not next to the sealed goal", u.ID, d)
		}
	}
}

// Separation never pushes a unit onto rock.
func TestSeparationDoesNotPushIntoRock(t *testing.T) {
	w := testWorld(1, 2)
	w.Grid.Terrain[w.Grid.Idx(Tile{9, 10})] = TerrainRock
	// Two units stacked just inside the left edge of tile (10,10): the lower
	// ID is pushed left, toward the rock.
	pos := fixed.V(fixed.FromInt(10)+fixed.FromRatio(1, 20), fixed.FromInt(10)+fixed.Half)
	a := w.add(&Entity{Owner: 0, Kind: KindDrone, HP: 40, Pos: pos})
	b := w.add(&Entity{Owner: 0, Kind: KindDrone, HP: 40, Pos: pos})
	w.separate()
	if TileOf(a.Pos) != (Tile{10, 10}) || !w.Grid.Walkable(TileOf(a.Pos)) {
		t.Fatalf("unit pushed onto %v", TileOf(a.Pos))
	}
	if b.Pos.X <= pos.X {
		t.Fatal("the other unit was not pushed apart")
	}
}

// On open ground a unit exactly Spread tiles away on the diagonal sits on
// both arrival bounds at once (Chebyshev == Spread, cost == Spread
// diagonals) and counts as arrived; one tile further out does not.
func TestFlowArrivalBoundaryIsInclusive(t *testing.T) {
	w := testWorld(1, 2)
	goal := Tile{12, 12}
	for y := goal.Y - 5; y <= goal.Y+5; y++ {
		for x := goal.X - 5; x <= goal.X+5; x++ {
			w.Grid.Terrain[w.Grid.Idx(Tile{x, y})] = TerrainGround
		}
	}
	const spread = 2
	for _, c := range []struct {
		at      Tile
		arrived bool
	}{
		{Tile{goal.X + spread, goal.Y + spread}, true},
		{Tile{goal.X - spread, goal.Y + spread}, true},
		{Tile{goal.X + spread, goal.Y}, true},
		{Tile{goal.X + spread + 1, goal.Y + spread}, false},
		{Tile{goal.X, goal.Y - spread - 1}, false},
	} {
		u := addUnit(w, 0, KindWarden, c.at)
		u.Goal, u.Spread, u.Flow = goal, spread, true
		before := u.Pos
		if got := w.flowStep(u); got != c.arrived {
			t.Errorf("unit at %v (goal %v, spread %d): arrived=%v, want %v", c.at, goal, spread, got, c.arrived)
		}
		if c.arrived && u.Pos != before {
			t.Errorf("arrived unit at %v moved", c.at)
		}
	}
}
