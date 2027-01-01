package sim

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
)

func ids(es ...*Entity) []EntityID {
	out := make([]EntityID, len(es))
	for i, e := range es {
		out[i] = e.ID
	}
	return out
}

// --- input gating ---

func TestDeadPlayerInputIgnored(t *testing.T) {
	w := testWorld(1, 2)
	u := addUnit(w, 1, KindDrone, Tile{10, 10})
	w.Players[1].Alive = false
	step(w, 1, Command{Kind: CmdMove, Units: ids(u), X: 12, Y: 10})
	if u.Order != OrderIdle {
		t.Fatalf("dead player's move ran: order %v", u.Order)
	}
}

func TestAttackOnlyEnemies(t *testing.T) {
	w := testWorld(1, 2)
	d := addUnit(w, 0, KindDrone, Tile{10, 10})
	own := addUnit(w, 0, KindDrone, Tile{11, 10})
	ore := w.spawnBuilding(Neutral, KindOre, Tile{12, 12})
	ore.Amount = 100
	enemy := addUnit(w, 1, KindDrone, Tile{13, 10})
	for _, target := range []*Entity{own, ore} {
		step(w, 0, Command{Kind: CmdAttack, Units: ids(d), Target: target.ID})
		if d.Order != OrderIdle {
			t.Fatalf("attack on %v accepted", target.Kind)
		}
	}
	step(w, 0, Command{Kind: CmdAttack, Units: ids(d), Target: enemy.ID})
	if d.Order != OrderAttack || d.Target != enemy.ID {
		t.Fatalf("attack on enemy refused: %v %d", d.Order, d.Target)
	}
	// updateAttack would also drop an own target later in the tick; check
	// the input gate on its own.
	w.idle(d)
	w.apply(0, Command{Kind: CmdAttack, Units: ids(d), Target: own.ID})
	if d.Order != OrderIdle {
		t.Fatal("apply accepted an attack on an own unit")
	}
}

func TestEliminationRemovesUnits(t *testing.T) {
	w := testWorld(1, 2)
	warden := addUnit(w, 1, KindWarden, Tile{16, 16})
	mine := addUnit(w, 0, KindWarden, Tile{5, 16})
	w.Entity(2).HP = 0 // player 1's only building
	w.Step(nil)
	if w.Players[1].Alive || w.Entity(warden.ID) != nil || countKind(w, 1, KindWarden) != 0 {
		t.Fatal("eliminated player's unit survived")
	}
	if w.Entity(mine.ID) == nil || w.Winner() != 0 {
		t.Fatal("winner's units affected")
	}
}

// Two drones finish mining the last of a node in the same tick: the lower
// ID takes it, and the other moves on instead of carrying nothing home.
func TestSecondMinerRetargetsEmptiedNode(t *testing.T) {
	w := testWorld(1, 2)
	ore := w.spawnBuilding(Neutral, KindOre, Tile{4, 1})
	ore.Amount = CarryAmount
	next := w.spawnBuilding(Neutral, KindOre, Tile{8, 4})
	next.Amount = 100
	a := addUnit(w, 0, KindDrone, Tile{3, 1})
	b := addUnit(w, 0, KindDrone, Tile{4, 2})
	step(w, 0, Command{Kind: CmdGather, Units: ids(a, b), Target: ore.ID})
	run(w, MineTicks)
	if a.Carry != CarryAmount {
		t.Fatalf("first miner carry %d", a.Carry)
	}
	if b.Carry != 0 || b.Phase == GatherReturning || b.Target != next.ID {
		t.Fatalf("second miner: carry %d phase %d target %d, want retarget to %d", b.Carry, b.Phase, b.Target, next.ID)
	}
}

func TestGatherOnlyOre(t *testing.T) {
	w := testWorld(1, 2)
	d := addUnit(w, 0, KindDrone, Tile{10, 10})
	enemy := addUnit(w, 1, KindDrone, Tile{13, 10})
	ore := w.spawnBuilding(Neutral, KindOre, Tile{12, 12})
	ore.Amount = 100
	for _, target := range []EntityID{1 /* own hub */, enemy.ID} {
		step(w, 0, Command{Kind: CmdGather, Units: ids(d), Target: target})
		if d.Order != OrderIdle {
			t.Fatalf("gather on entity %d accepted", target)
		}
	}
	step(w, 0, Command{Kind: CmdGather, Units: ids(d), Target: ore.ID})
	if d.Order != OrderGather {
		t.Fatal("gather on ore refused")
	}
}

func TestDecodeLimitsBuildField(t *testing.T) {
	u := []EntityID{1}
	cases := []struct {
		c  Command
		ok bool
	}{
		{Command{Kind: CmdBuild, Units: u, Build: KindFoundry}, true},
		{Command{Kind: CmdBuild, Units: u, Build: KindNone}, false},
		{Command{Kind: CmdBuild, Units: u, Build: KindDrone}, false},
		{Command{Kind: CmdBuild, Units: u, Build: KindHub}, false},
		{Command{Kind: CmdTrain, Units: u, Build: KindDrone}, true},
		{Command{Kind: CmdTrain, Units: u, Build: KindWarden}, true},
		{Command{Kind: CmdTrain, Units: u, Build: KindSpark}, true},
		{Command{Kind: CmdTrain, Units: u, Build: KindNone}, false},
		{Command{Kind: CmdTrain, Units: u, Build: KindFoundry}, false},
		{Command{Kind: CmdMove, Units: u}, true},
		{Command{Kind: CmdMove, Units: u, Build: KindDrone}, false},
		{Command{Kind: CmdStop, Units: u, Build: KindOre}, false},
		{Command{Kind: CmdMove}, false},
	}
	for i, c := range cases {
		if _, err := DecodeCommand(c.c.Encode()); (err == nil) != c.ok {
			t.Errorf("case %d %+v: err %v, want ok=%v", i, c.c, err, c.ok)
		}
	}
}

// --- training ---

func TestTrainQueueCap(t *testing.T) {
	w := testWorld(1, 2)
	w.Players[0].Ore = 10000
	var in []Input
	for i := 0; i <= MaxQueue; i++ {
		in = append(in, cmd(0, uint32(i), Command{Kind: CmdTrain, Units: []EntityID{1}, Build: KindDrone}))
	}
	w.Step(in)
	hub := w.Entity(1)
	if len(hub.Queue) != MaxQueue || w.Players[0].Ore != 10000-MaxQueue*StatsOf(KindDrone).Cost {
		t.Fatalf("queue %d ore %d", len(hub.Queue), w.Players[0].Ore)
	}
}

func TestTrainWithExactOre(t *testing.T) {
	cost := StatsOf(KindDrone).Cost
	for _, c := range []struct {
		ore   int32
		queue int
	}{{cost, 1}, {cost - 1, 0}} {
		w := testWorld(1, 2)
		w.Players[0].Ore = c.ore
		step(w, 0, Command{Kind: CmdTrain, Units: []EntityID{1}, Build: KindDrone})
		if got := len(w.Entity(1).Queue); got != c.queue {
			t.Fatalf("ore %d: queue %d, want %d", c.ore, got, c.queue)
		}
	}
}

func TestUnfinishedFoundryCannotTrain(t *testing.T) {
	w := testWorld(1, 2)
	w.Players[0].Ore = 1000
	f := w.spawnBuilding(0, KindFoundry, Tile{10, 10})
	f.Progress = 0
	step(w, 0, Command{Kind: CmdTrain, Units: ids(f), Build: KindWarden})
	if len(f.Queue) != 0 || w.Players[0].Ore != 1000 {
		t.Fatalf("unfinished foundry queued: %v ore %d", f.Queue, w.Players[0].Ore)
	}
}

// With no free tile the finished unit waits at full progress and spawns the
// tick room appears, instead of starting over.
func TestTrainStallKeepsProgress(t *testing.T) {
	w := testWorld(1, 1)
	for i := range w.Grid.Terrain {
		if t := w.Grid.TileAt(int32(i)); t.X > 2 || t.Y > 2 {
			w.Grid.Terrain[i] = TerrainRock
		}
	}
	step(w, 0, Command{Kind: CmdTrain, Units: []EntityID{1}, Build: KindDrone})
	run(w, int(StatsOf(KindDrone).TrainTicks)+5)
	hub := w.Entity(1)
	if len(hub.Queue) != 1 || hub.QueueProgress != StatsOf(KindDrone).TrainTicks-1 || countKind(w, 0, KindDrone) != 0 {
		t.Fatalf("stalled: queue %v progress %d drones %d", hub.Queue, hub.QueueProgress, countKind(w, 0, KindDrone))
	}
	for i := range w.Grid.Terrain {
		w.Grid.Terrain[i] = TerrainGround
	}
	w.Step(nil)
	if countKind(w, 0, KindDrone) != 1 || len(hub.Queue) != 0 {
		t.Fatal("drone not spawned the tick room appeared")
	}
}

// --- economy ---

func gatherSetup(amount int32) (*World, *Entity, *Entity) {
	w := testWorld(1, 2)
	ore := w.spawnBuilding(Neutral, KindOre, Tile{4, 1})
	ore.Amount = amount
	d := addUnit(w, 0, KindDrone, Tile{3, 1}) // touches both the hub and the ore
	step(w, 0, Command{Kind: CmdGather, Units: ids(d), Target: ore.ID})
	return w, d, ore
}

func TestMiningTakesMineTicks(t *testing.T) {
	w, d, ore := gatherSetup(1000)
	run(w, MineTicks-1)
	if d.Carry != 0 {
		t.Fatalf("carrying %d before MineTicks", d.Carry)
	}
	w.Step(nil)
	if d.Carry != CarryAmount || ore.Amount != 1000-CarryAmount {
		t.Fatalf("carry %d amount %d", d.Carry, ore.Amount)
	}
}

func TestEmptiedOreIsRemoved(t *testing.T) {
	w, _, ore := gatherSetup(CarryAmount)
	run(w, MineTicks)
	if w.Entity(ore.ID) != nil || !w.Grid.Walkable(ore.Origin) {
		t.Fatal("empty ore node still present")
	}
}

func TestReturnAddsWhatWasCarried(t *testing.T) {
	w, _, _ := gatherSetup(3)
	run(w, MineTicks+3)
	if w.Players[0].Ore != StartOre+3 {
		t.Fatalf("ore %d, want %d", w.Players[0].Ore, StartOre+3)
	}
}

func buildSetup(ore int32) (*World, *Entity) {
	w := testWorld(1, 2)
	w.Players[0].Ore = ore
	d := addUnit(w, 0, KindDrone, Tile{10, 10})
	step(w, 0, Command{Kind: CmdBuild, Units: ids(d), Build: KindFoundry, X: 12, Y: 10})
	return w, d
}

func TestBuildPaysCost(t *testing.T) {
	w, _ := buildSetup(200)
	run(w, 50)
	if find(w, 0, KindFoundry) == nil || w.Players[0].Ore != 200-StatsOf(KindFoundry).Cost {
		t.Fatalf("foundry %v ore %d", find(w, 0, KindFoundry), w.Players[0].Ore)
	}
	w, d := buildSetup(StatsOf(KindFoundry).Cost - 1)
	run(w, 50)
	if find(w, 0, KindFoundry) != nil || d.Order != OrderIdle || w.Players[0].Ore != StatsOf(KindFoundry).Cost-1 {
		t.Fatal("foundry placed without enough ore")
	}
}

func TestBuildBlockedByUnitOnSite(t *testing.T) {
	w := testWorld(1, 2)
	addUnit(w, 0, KindDrone, Tile{13, 10})
	d := addUnit(w, 0, KindDrone, Tile{10, 10})
	step(w, 0, Command{Kind: CmdBuild, Units: ids(d), Build: KindFoundry, X: 12, Y: 10})
	run(w, 50)
	if find(w, 0, KindFoundry) != nil || d.Order != OrderIdle {
		t.Fatal("foundry placed on a unit")
	}
}

func TestConstructionAddsOnePerTick(t *testing.T) {
	w, _ := buildSetup(500)
	var f *Entity
	for i := 0; i < 50 && f == nil; i++ {
		w.Step(nil)
		f = find(w, 0, KindFoundry)
	}
	if f == nil {
		t.Fatal("foundry not placed")
	}
	w.Step(nil) // the builder switches to construct and reaches the site
	p := f.Progress
	run(w, 10)
	if f.Progress != p+10 {
		t.Fatalf("progress %d after 10 ticks from %d", f.Progress, p)
	}
	run(w, int(StatsOf(KindFoundry).TrainTicks))
	if !f.Complete() {
		t.Fatal("foundry never completed")
	}
}

func TestAbandonedFoundryResumes(t *testing.T) {
	w := testWorld(1, 2)
	f := w.spawnBuilding(0, KindFoundry, Tile{12, 10})
	f.Progress = 5
	d := addUnit(w, 0, KindDrone, Tile{10, 10})
	step(w, 0, Command{Kind: CmdBuild, Units: ids(d), Build: KindFoundry, X: 12, Y: 10})
	run(w, int(StatsOf(KindFoundry).TrainTicks)+20)
	if !f.Complete() || w.Players[0].Ore != StartOre || countKind(w, 0, KindFoundry) != 1 {
		t.Fatalf("progress %d ore %d foundries %d", f.Progress, w.Players[0].Ore, countKind(w, 0, KindFoundry))
	}
}

// --- combat ---

func TestDamageRollsAroundBase(t *testing.T) {
	w := testWorld(1, 2)
	hub := w.Entity(2)
	u := addUnit(w, 0, KindWarden, Tile{28, 30}) // touching player 1's hub
	step(w, 0, Command{Kind: CmdAttack, Units: ids(u), Target: hub.ID})
	seen := map[int32]bool{}
	for i := 0; i < 300; i++ {
		before := hub.HP
		w.Step(nil)
		if d := before - hub.HP; d > 0 {
			seen[d] = true
		}
	}
	base := StatsOf(KindWarden).Damage
	if len(seen) != 3 || !seen[base-1] || !seen[base] || !seen[base+1] {
		t.Fatalf("damage values %v, want %d±1", seen, base)
	}
}

func TestDamageIsAtLeastOne(t *testing.T) {
	w := testWorld(1, 2)
	target := addUnit(w, 1, KindWarden, Tile{10, 10})
	hub := w.Entity(1) // Damage 0, so rolls of -1, 0 and +1 all clamp to 1
	for i := 0; i < 20; i++ {
		w.hit(hub, target)
	}
	if target.dmg != 20 {
		t.Fatalf("20 minimum hits queued %d damage", target.dmg)
	}
}

func TestRetaliation(t *testing.T) {
	w := testWorld(1, 2)
	a := addUnit(w, 0, KindWarden, Tile{10, 10})
	drone := addUnit(w, 1, KindDrone, Tile{11, 10})
	warden := addUnit(w, 1, KindWarden, Tile{10, 11})
	doomed := addUnit(w, 1, KindWarden, Tile{11, 11})
	doomed.HP = 1
	w.hit(a, drone)
	w.hit(a, warden)
	w.hit(a, doomed)
	if drone.Order != OrderIdle {
		t.Fatal("drone retaliated")
	}
	if warden.Order != OrderAttack || warden.Target != a.ID || !warden.Auto {
		t.Fatalf("warden did not retaliate: %v %d %v", warden.Order, warden.Target, warden.Auto)
	}
	if doomed.Order != OrderIdle {
		t.Fatal("a unit killed by the hit was given an order")
	}
}

func TestNearestEnemyEdgeAndTies(t *testing.T) {
	w := testWorld(1, 2)
	u := addUnit(w, 0, KindWarden, Tile{10, 10})
	edge := addUnit(w, 1, KindDrone, Tile{19, 10}) // exactly 9 tiles
	if got := w.nearestEnemy(u, 9); got != edge {
		t.Fatalf("enemy at exactly the radius not found: %v", got)
	}
	edge.Pos.X++
	if got := w.nearestEnemy(u, 9); got != nil {
		t.Fatal("enemy one raw unit past the radius found")
	}
	low := addUnit(w, 1, KindDrone, Tile{10, 15})
	addUnit(w, 1, KindDrone, Tile{15, 10})
	if got := w.nearestEnemy(u, 9); got != low {
		t.Fatalf("tie not broken by lowest ID: got %d want %d", got.ID, low.ID)
	}
}

func TestAutoAttackLeash(t *testing.T) {
	sight := StatsOf(KindWarden).Sight // leash is 1.5x sight = 10.5 tiles
	for _, c := range []struct {
		dist int32
		auto bool
		idle bool
	}{{10, true, false}, {11, true, true}, {11, false, false}} {
		w := testWorld(1, 2)
		u := addUnit(w, 0, KindWarden, Tile{5, 10})
		e := addUnit(w, 1, KindDrone, Tile{5 + c.dist, 10})
		w.order(u, OrderAttack, e.ID, TileOf(e.Pos))
		u.Auto = c.auto
		w.Step(nil)
		if (u.Order == OrderIdle) != c.idle {
			t.Fatalf("sight %d, dist %d auto %v: order %v", sight, c.dist, c.auto, u.Order)
		}
	}
}

func TestIdleFightersAutoAttack(t *testing.T) {
	w := testWorld(1, 2)
	warden := addUnit(w, 0, KindWarden, Tile{10, 10})
	drone := addUnit(w, 0, KindDrone, Tile{10, 12})
	e := addUnit(w, 1, KindDrone, Tile{14, 10})
	w.Step(nil)
	if warden.Order != OrderAttack || warden.Target != e.ID || !warden.Auto {
		t.Fatalf("idle warden did not engage: %v", warden.Order)
	}
	if drone.Order != OrderIdle {
		t.Fatal("idle drone engaged")
	}
}

func TestInReachBoundary(t *testing.T) {
	rng := StatsOf(KindWarden).Range
	u := &Entity{Kind: KindWarden}
	target := &Entity{Kind: KindDrone}
	r := rng + target.Radius()
	u.Pos = fixed.V(0, 0)
	target.Pos = fixed.V(r, 0)
	if !inReach(u, target, rng) {
		t.Fatal("unit at exactly range plus radius out of reach")
	}
	target.Pos.X += 2
	if inReach(u, target, rng) {
		t.Fatal("unit past range plus radius in reach")
	}
	hub := &Entity{Kind: KindHub, Origin: Tile{5, 5}}
	u.Pos = fixed.V(fixed.FromInt(5)-rng, fixed.FromInt(6))
	if !inReach(u, hub, rng) {
		t.Fatal("unit at exactly range from a building edge out of reach")
	}
	u.Pos.X -= 2
	if inReach(u, hub, rng) {
		t.Fatal("unit past range from a building edge in reach")
	}
	if touchDist != fixed.FromRatio(9, 10) {
		t.Fatalf("touchDist %d", touchDist)
	}
}

// --- movement and fog ---

func TestPathRecheckedWhenBlocked(t *testing.T) {
	w := testWorld(1, 2)
	u := addUnit(w, 0, KindDrone, Tile{10, 10})
	step(w, 0, Command{Kind: CmdMove, Units: ids(u), X: 15, Y: 10})
	if len(u.Path) == 0 {
		t.Fatal("no path")
	}
	w.Grid.mark(w.Grid.TileAt(u.Path[0]), 1, 1)
	pos := u.Pos
	w.Step(nil)
	if u.Pos != pos || u.Pathed {
		t.Fatalf("walked into a blocked tile: pos %v pathed %v", u.Pos, u.Pathed)
	}
	run(w, 40)
	if TileOf(u.Pos) != (Tile{15, 10}) {
		t.Fatalf("did not route around the new block: at %v", TileOf(u.Pos))
	}
}

func TestFogRadiusEdge(t *testing.T) {
	f := newFog(1, 32, 32)
	f.reveal(f.Vis[0], Tile{16, 16}, 5)
	for _, c := range []struct {
		t   Tile
		vis bool
	}{{Tile{21, 16}, true}, {Tile{22, 16}, false}, {Tile{20, 19}, true}, {Tile{20, 20}, false}, {Tile{16, 11}, true}} {
		if got := f.At(0, c.t) == FogVisible; got != c.vis {
			t.Errorf("tile %v visible %v, want %v", c.t, got, c.vis)
		}
	}
}

func TestFogVisibleBecomesExplored(t *testing.T) {
	w := testWorld(1, 2)
	u := addUnit(w, 0, KindWarden, Tile{20, 20})
	w.Fog.update(w)
	if w.Fog.At(0, Tile{20, 20}) != FogVisible {
		t.Fatal("unit tile not visible")
	}
	u.Pos = TileCenter(Tile{20, 5})
	w.Fog.update(w)
	if got := w.Fog.At(0, Tile{20, 20}); got != FogExplored {
		t.Fatalf("left tile is %d, want explored", got)
	}
	if got := w.Fog.At(0, Tile{20, 31}); got != FogUnexplored {
		t.Fatalf("never-seen tile is %d", got)
	}
}

// --- input order ---

func TestSortInputs(t *testing.T) {
	in := []Input{
		{Player: 1, Seq: 0, Data: []byte{1}},
		{Player: 0, Seq: 2},
		{Player: 1, Seq: 0, Data: []byte{2}},
		{Player: 0, Seq: 1},
		{Player: 2, Seq: 0},
	}
	sortInputs(in)
	want := []struct {
		p    PlayerID
		seq  uint32
		data byte
	}{{0, 1, 0}, {0, 2, 0}, {1, 0, 1}, {1, 0, 2}, {2, 0, 0}}
	for i, w := range want {
		var d byte
		if len(in[i].Data) > 0 {
			d = in[i].Data[0]
		}
		if in[i].Player != w.p || in[i].Seq != w.seq || d != w.data {
			t.Fatalf("position %d: %+v, want %+v", i, in[i], w)
		}
	}
}

func TestGatherWithFullLoadReturnsFirst(t *testing.T) {
	w := testWorld(1, 2)
	ore := w.spawnBuilding(Neutral, KindOre, Tile{12, 12})
	ore.Amount = 100
	for _, c := range []struct {
		carry int32
		phase uint8
	}{{CarryAmount, GatherReturning}, {CarryAmount - 1, GatherToNode}} {
		d := addUnit(w, 0, KindDrone, Tile{20, 20})
		d.Carry = c.carry
		w.apply(0, Command{Kind: CmdGather, Units: ids(d), Target: ore.ID})
		if d.Phase != c.phase {
			t.Fatalf("carry %d: phase %d, want %d", c.carry, d.Phase, c.phase)
		}
	}
}

func TestNewClampsPlayers(t *testing.T) {
	for _, c := range []struct{ in, want int }{{-3, 1}, {0, 1}, {1, 1}, {6, 6}, {7, 6}, {100, 6}} {
		if got := len(New(1, c.in).Players); got != c.want {
			t.Errorf("New(players=%d) made %d players, want %d", c.in, got, c.want)
		}
	}
}

// freeTileNear searches rings out to 7 around a building, so a hub whose
// first three rings are full still gets its units.
func TestSpawnSearchesOuterRings(t *testing.T) {
	w := testWorld(1, 1)
	hub := w.Entity(1)
	for y := int32(0); y < 6; y++ {
		for x := int32(0); x < 6; x++ {
			if x > 2 || y > 2 {
				w.Grid.Terrain[w.Grid.Idx(Tile{x, y})] = TerrainRock
			}
		}
	}
	u := w.spawnUnitNear(0, KindDrone, hub)
	if u == nil {
		t.Fatal("no spawn with the first three rings blocked")
	}
	if got := TileOf(u.Pos); got.X < 6 && got.Y < 6 {
		t.Fatalf("spawned inside the blocked rings at %v", got)
	}
}

func TestPopulationCap(t *testing.T) {
	w := testWorld(1, 2)
	w.Players[0].Ore = 100000
	for i := 0; i < MaxUnits-2; i++ {
		addUnit(w, 0, KindDrone, Tile{10 + int32(i%10), 10 + int32(i/10)})
	}
	var in []Input
	for i := 0; i < 4; i++ {
		in = append(in, cmd(0, uint32(i), Command{Kind: CmdTrain, Units: []EntityID{1}, Build: KindDrone}))
	}
	w.Step(in)
	if q := len(w.Entity(1).Queue); q != 2 {
		t.Fatalf("queued %d with room for 2", q)
	}
	if w.population(0) != MaxUnits || w.population(1) != 0 {
		t.Fatalf("population %d/%d", w.population(0), w.population(1))
	}
}

// At the cap, six players whose every unit is walking a 96-tile route (twice
// the map width; open-map routes are at most about 48) still encode under
// the protocol's 1 MiB snapshot limit.
func TestFullPopulationSnapshotSize(t *testing.T) {
	w := New(1, MaxPlayers)
	for p := PlayerID(0); p < MaxPlayers; p++ {
		for countKind(w, p, KindDrone) < MaxUnits {
			u := addUnit(w, p, KindDrone, Tile{24, 24})
			u.Path = make([]int32, 2*MapSize) // a path across the whole map
		}
	}
	const snapshotLimit = 1 << 20 // protocol.MaxSnapshotBytes
	if n := len(w.EncodeState()); n > snapshotLimit {
		t.Fatalf("full population encodes to %d bytes", n)
	} else {
		t.Logf("full population snapshot: %d KB", n/1024)
	}
}
