package sim

import "testing"

func countKind(w *World, p PlayerID, k Kind) int {
	n := 0
	for _, e := range w.Entities {
		if e.Owner == p && e.Kind == k && e.HP > 0 {
			n++
		}
	}
	return n
}

func find(w *World, p PlayerID, k Kind) *Entity {
	for _, e := range w.Entities {
		if e.Owner == p && e.Kind == k && e.HP > 0 {
			return e
		}
	}
	return nil
}

func cmd(p PlayerID, seq uint32, c Command) Input {
	return Input{Player: p, Seq: seq, Data: c.Encode()}
}

func run(w *World, ticks int) {
	for i := 0; i < ticks; i++ {
		w.Step(nil)
	}
}

func TestNewWorldLayout(t *testing.T) {
	for players := 1; players <= MaxPlayers; players++ {
		w := New(9, players)
		for p := 0; p < players; p++ {
			if countKind(w, PlayerID(p), KindHub) != 1 {
				t.Fatalf("%d players: p%d hubs", players, p)
			}
			if countKind(w, PlayerID(p), KindDrone) != 4 {
				t.Fatalf("%d players: p%d drones", players, p)
			}
			if w.Players[p].Ore != StartOre || !w.Players[p].Alive {
				t.Fatalf("player %d state %+v", p, w.Players[p])
			}
		}
		if got := countKind(w, Neutral, KindOre); got != 6*players {
			t.Fatalf("%d players: %d ore nodes", players, got)
		}
		for i := 1; i < len(w.Entities); i++ {
			if w.Entities[i-1].ID >= w.Entities[i].ID {
				t.Fatal("entities not sorted by ID")
			}
		}
	}
}

func TestCommandRoundTrip(t *testing.T) {
	c := Command{Kind: CmdBuild, Units: []EntityID{3, 9}, Target: 7, X: -2, Y: 40, Build: KindFoundry}
	got, err := DecodeCommand(c.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != c.Kind || len(got.Units) != 2 || got.Units[1] != 9 || got.Target != 7 || got.X != -2 || got.Y != 40 || got.Build != KindFoundry {
		t.Fatalf("got %+v", got)
	}
}

func TestPlayerCannotCommandOthersUnits(t *testing.T) {
	w := New(2, 2)
	enemy := find(w, 1, KindDrone)
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdMove, Units: []EntityID{enemy.ID}, X: 1, Y: 1})})
	if enemy.Order != OrderIdle {
		t.Fatal("player 0 moved player 1's unit")
	}
}

func TestMoveCommand(t *testing.T) {
	w := New(4, 2)
	d := find(w, 0, KindDrone)
	goal := TileOf(d.Pos)
	goal.X += 6
	goal.Y += 6
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdMove, Units: []EntityID{d.ID}, X: goal.X, Y: goal.Y})})
	run(w, 100)
	if TileOf(d.Pos) != goal || d.Order != OrderIdle {
		t.Fatalf("drone at %v order %v, want %v idle", TileOf(d.Pos), d.Order, goal)
	}
}

func TestGatherReturnsOre(t *testing.T) {
	w := New(4, 2)
	var drones []EntityID
	for _, e := range w.Entities {
		if e.Owner == 0 && e.Kind == KindDrone {
			drones = append(drones, e.ID)
		}
	}
	hub := find(w, 0, KindHub)
	var node *Entity
	for _, e := range w.Entities {
		if e.Kind == KindOre && (node == nil || fixedDist(e, hub) < fixedDist(node, hub)) {
			node = e
		}
	}
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdGather, Units: drones, Target: node.ID})})
	run(w, 300)
	if w.Players[0].Ore <= StartOre {
		t.Fatalf("ore did not increase: %d", w.Players[0].Ore)
	}
	if node.Amount >= OrePerNode {
		t.Fatal("node not mined")
	}
}

func fixedDist(a, b *Entity) int64 {
	dx := int64(a.Pos.X - b.Pos.X)
	dy := int64(a.Pos.Y - b.Pos.Y)
	return dx*dx + dy*dy
}

func TestTrainDrone(t *testing.T) {
	w := New(4, 2)
	hub := find(w, 0, KindHub)
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdTrain, Units: []EntityID{hub.ID}, Build: KindDrone})})
	if w.Players[0].Ore != StartOre-StatsOf(KindDrone).Cost {
		t.Fatal("cost not paid")
	}
	run(w, int(StatsOf(KindDrone).TrainTicks)+1)
	if countKind(w, 0, KindDrone) != 5 {
		t.Fatalf("drones = %d", countKind(w, 0, KindDrone))
	}
	// hubs cannot train wardens
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdTrain, Units: []EntityID{hub.ID}, Build: KindWarden})})
	if len(hub.Queue) != 0 {
		t.Fatal("hub queued a warden")
	}
	// Trains is padded with KindNone; a crafted command must not queue it.
	// Before CanTrain it did: a zero-HP "none" unit spawned the same tick,
	// was reaped at once, and silently burned an entity ID.
	ore, before, next := w.Players[0].Ore, len(w.Entities), w.NextID
	w.Step([]Input{cmd(0, 1, Command{Kind: CmdTrain, Units: []EntityID{hub.ID}, Build: KindNone})})
	if len(hub.Queue) != 0 || w.Players[0].Ore != ore || len(w.Entities) != before || w.NextID != next {
		t.Fatalf("hub trained KindNone: queue %v ore %d next id %d -> %d", hub.Queue, w.Players[0].Ore, next, w.NextID)
	}
}

func TestTrainNeedsOre(t *testing.T) {
	w := New(4, 2)
	hub := find(w, 0, KindHub)
	var in []Input
	for i := 0; i < 5; i++ {
		in = append(in, cmd(0, uint32(i), Command{Kind: CmdTrain, Units: []EntityID{hub.ID}, Build: KindDrone}))
	}
	w.Step(in)
	if len(hub.Queue) != 4 || w.Players[0].Ore != 0 {
		t.Fatalf("queue %d ore %d", len(hub.Queue), w.Players[0].Ore)
	}
}

func TestBuildFoundryAndTrainWarden(t *testing.T) {
	w := New(4, 2)
	d := find(w, 0, KindDrone)
	hub := find(w, 0, KindHub)
	site := Tile{hub.Origin.X + 5, hub.Origin.Y}
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdBuild, Units: []EntityID{d.ID}, Build: KindFoundry, X: site.X, Y: site.Y})})
	run(w, 200)
	f := find(w, 0, KindFoundry)
	if f == nil || !f.Complete() {
		t.Fatalf("foundry not built: %+v", f)
	}
	if w.Players[0].Ore != StartOre-StatsOf(KindFoundry).Cost {
		t.Fatalf("ore %d", w.Players[0].Ore)
	}
	w.Players[0].Ore = 500
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdTrain, Units: []EntityID{f.ID}, Build: KindWarden})})
	run(w, int(StatsOf(KindWarden).TrainTicks)+1)
	if countKind(w, 0, KindWarden) != 1 {
		t.Fatal("warden not trained")
	}
}

func TestCombatKillsAndAutoTargets(t *testing.T) {
	w := New(4, 2)
	hub := find(w, 0, KindHub)
	t0, _ := w.freeTileNear(hub)
	warden := w.add(&Entity{Owner: 0, Kind: KindWarden, HP: StatsOf(KindWarden).HP, Pos: TileCenter(t0)})
	victim := w.add(&Entity{Owner: 1, Kind: KindDrone, HP: StatsOf(KindDrone).HP, Pos: TileCenter(Tile{t0.X + 3, t0.Y})})
	vid := victim.ID
	run(w, 100)
	if w.Entity(vid) != nil {
		t.Fatal("idle warden did not auto-attack the nearby drone")
	}
	if warden.Order != OrderIdle {
		t.Fatalf("warden should go idle after kill, is %v", warden.Order)
	}
}

func TestDestroyingAllBuildingsEliminates(t *testing.T) {
	w := New(4, 2)
	for _, e := range w.Entities {
		if e.Owner == 1 && !e.IsUnit() {
			e.HP = 0
		}
	}
	w.Step(nil)
	if w.Players[1].Alive || w.Winner() != 0 {
		t.Fatalf("winner %d alive %v", w.Winner(), w.Players[1].Alive)
	}
	// destroyed buildings free their tiles
	if !w.Grid.Walkable(spawnOrigins[1]) {
		t.Fatal("hub footprint still blocked")
	}
}

func TestFog(t *testing.T) {
	w := New(4, 2)
	hub := find(w, 0, KindHub)
	if w.Fog.At(0, TileOf(hub.Pos)) != FogVisible {
		t.Fatal("own hub not visible")
	}
	enemy := find(w, 1, KindHub)
	if w.Fog.At(0, TileOf(enemy.Pos)) != FogUnexplored {
		t.Fatal("enemy hub visible at start")
	}
	d := find(w, 0, KindDrone)
	far := Tile{TileOf(d.Pos).X + 12, TileOf(d.Pos).Y + 12}
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdMove, Units: []EntityID{d.ID}, X: far.X, Y: far.Y})})
	run(w, 150)
	if w.Fog.At(0, far) != FogVisible {
		t.Fatal("destination not visible")
	}
	w.Step([]Input{cmd(0, 0, Command{Kind: CmdMove, Units: []EntityID{d.ID}, X: TileOf(hub.Pos).X, Y: TileOf(hub.Pos).Y + 3})})
	run(w, 150)
	if w.Fog.At(0, far) != FogExplored {
		t.Fatalf("left area should be explored, got %d", w.Fog.At(0, far))
	}
	if w.Fog.At(-1, far) != FogVisible {
		t.Fatal("spectator should see everything")
	}
}

func TestDecodeCommandRejectsGarbage(t *testing.T) {
	bad := [][]byte{nil, {1}, {99, 0, 0}, append(Command{Kind: CmdMove}.Encode(), 0)}
	for _, b := range bad {
		if _, err := DecodeCommand(b); err == nil {
			t.Errorf("accepted %v", b)
		}
	}
}
