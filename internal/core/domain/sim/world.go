package sim

import (
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/rng"
)

// World is the full simulation state.
type World struct {
	Seed     uint64
	Tick     uint32
	RNG      rng.R
	NextID   EntityID
	Players  []Player
	Entities []*Entity // always sorted by ID
	Grid     *Grid
	Fog      *Fog

	flows []*FlowField // cache, not state: derived from goal and grid
}

// New creates the starting world for a seed and player count.
func New(seed uint64, players int) *World {
	if players < 1 {
		players = 1
	}
	if players > MaxPlayers {
		players = MaxPlayers
	}
	w := &World{
		Seed:    seed,
		RNG:     rng.New(seed),
		NextID:  1,
		Players: make([]Player, players),
		Grid:    newGrid(MapSize, MapSize),
	}
	w.Fog = newFog(players, w.Grid.W, w.Grid.H)
	generateTerrain(w.Grid, &w.RNG, players)
	for p := 0; p < players; p++ {
		w.Players[p] = Player{Ore: StartOre, Alive: true}
		origin := spawnOrigins[p]
		hub := w.spawnBuilding(PlayerID(p), KindHub, origin)
		for _, t := range oreSites(w.Grid, origin, 6) {
			ore := w.spawnBuilding(Neutral, KindOre, t)
			ore.Amount = OrePerNode
		}
		for i := 0; i < 4; i++ {
			w.spawnUnitNear(PlayerID(p), KindDrone, hub)
		}
	}
	w.Fog.update(w)
	return w
}

// Entity returns the entity with an ID, or nil. Binary search keeps lookups
// deterministic and cheap without a map.
func (w *World) Entity(id EntityID) *Entity {
	lo, hi := 0, len(w.Entities)
	for lo < hi {
		m := (lo + hi) / 2
		if w.Entities[m].ID < id {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo < len(w.Entities) && w.Entities[lo].ID == id && w.Entities[lo].HP > 0 {
		return w.Entities[lo]
	}
	return nil
}

func (w *World) add(e *Entity) *Entity {
	e.ID = w.NextID
	w.NextID++
	w.Entities = append(w.Entities, e) // IDs only grow, so order holds
	return e
}

func (w *World) spawnBuilding(owner PlayerID, k Kind, origin Tile) *Entity {
	s := StatsOf(k)
	e := w.add(&Entity{
		Owner:    owner,
		Kind:     k,
		HP:       s.HP,
		Origin:   origin,
		Pos:      footprintCenter(origin, s.Size),
		Progress: s.TrainTicks,
	})
	w.Grid.mark(origin, s.Size, 1)
	return e
}

// freeTileNear finds the first walkable tile in rings around a building,
// scanning in a fixed order.
func (w *World) freeTileNear(b *Entity) (Tile, bool) {
	s := StatsOf(b.Kind)
	for ring := int32(1); ring < 8; ring++ {
		for y := b.Origin.Y - ring; y < b.Origin.Y+s.Size+ring; y++ {
			for x := b.Origin.X - ring; x < b.Origin.X+s.Size+ring; x++ {
				onRing := x == b.Origin.X-ring || y == b.Origin.Y-ring || x == b.Origin.X+s.Size+ring-1 || y == b.Origin.Y+s.Size+ring-1
				if !onRing {
					continue
				}
				t := Tile{x, y}
				if w.Grid.Walkable(t) && !w.unitOn(t) {
					return t, true
				}
			}
		}
	}
	return Tile{}, false
}

func (w *World) unitOn(t Tile) bool {
	for _, e := range w.Entities {
		if e.HP > 0 && e.IsUnit() && TileOf(e.Pos) == t {
			return true
		}
	}
	return false
}

func (w *World) spawnUnitNear(owner PlayerID, k Kind, b *Entity) *Entity {
	t, ok := w.freeTileNear(b)
	if !ok {
		return nil
	}
	s := StatsOf(k)
	return w.add(&Entity{Owner: owner, Kind: k, HP: s.HP, Pos: TileCenter(t)})
}

// Step advances the world by one tick using the inputs scheduled for it.
// The input slice is sorted in place; callers that keep a bundle for replay
// must not rely on its original order.
//
// Every entity alive at the start of the tick acts, in ID order. Damage is
// queued and applied only after all of them have acted, so two units that
// trade blows in the same tick both land them whatever their IDs.
func (w *World) Step(inputs []Input) {
	sortInputs(inputs)
	for _, in := range inputs {
		if int(in.Player) >= len(w.Players) || !w.Players[in.Player].Alive {
			continue
		}
		c, err := DecodeCommand(in.Data)
		if err != nil {
			continue
		}
		w.apply(in.Player, c)
	}
	n := len(w.Entities) // entities spawned this tick act from the next tick
	for i := 0; i < n; i++ {
		e := w.Entities[i]
		if e.HP <= 0 {
			continue
		}
		if e.IsUnit() {
			w.updateUnit(e)
		} else {
			w.updateBuilding(e)
		}
	}
	w.applyDamage()
	w.separate() // after damage, so units killed this tick neither push nor are pushed
	w.removeDead()
	if w.updatePlayers() {
		w.removeDead()
	}
	w.Fog.update(w)
	w.Tick++
}

// applyDamage settles the tick's queued damage and kills depleted ore.
// Ore amounts drop immediately when mined, so the first drone (by ID) to
// finish mining a nearly empty node in a tick takes what is left; the node
// itself only disappears here, after everyone has acted.
func (w *World) applyDamage() {
	for _, e := range w.Entities {
		e.HP -= e.dmg
		e.dmg = 0
		if e.Kind == KindOre && e.Amount <= 0 {
			e.HP = 0
		}
	}
}

func (w *World) removeDead() {
	out := w.Entities[:0]
	for _, e := range w.Entities {
		if e.HP > 0 {
			out = append(out, e)
			continue
		}
		if !e.IsUnit() {
			w.Grid.mark(e.Origin, StatsOf(e.Kind).Size, -1)
		}
	}
	for i := len(out); i < len(w.Entities); i++ {
		w.Entities[i] = nil
	}
	w.Entities = out
}

// updatePlayers eliminates players with no buildings left. Their remaining
// units are removed with them, so an eliminated player cannot keep fighting.
// It reports whether any unit was killed that way.
func (w *World) updatePlayers() bool {
	var has [MaxPlayers]bool
	for _, e := range w.Entities {
		if e.Owner != Neutral && !e.IsUnit() {
			has[e.Owner] = true
		}
	}
	killed := false
	for p := range w.Players {
		if !w.Players[p].Alive || has[p] {
			continue
		}
		w.Players[p].Alive = false
		for _, e := range w.Entities {
			if e.Owner == PlayerID(p) && e.HP > 0 {
				e.HP = 0
				killed = true
			}
		}
	}
	return killed
}

// Winner returns the last player standing, or -1 while the game is on.
// Single-player worlds never have a winner.
func (w *World) Winner() int {
	if len(w.Players) < 2 {
		return -1
	}
	alive, last := 0, -1
	for p, pl := range w.Players {
		if pl.Alive {
			alive++
			last = p
		}
	}
	if alive == 1 {
		return last
	}
	return -1
}

func (w *World) owned(p PlayerID, id EntityID) *Entity {
	e := w.Entity(id)
	if e == nil || e.Owner != p {
		return nil
	}
	return e
}

func (w *World) apply(p PlayerID, c Command) {
	switch c.Kind {
	case CmdMove:
		goal := Tile{c.X, c.Y}
		if !w.Grid.In(goal) {
			return
		}
		var movers []*Entity
		for _, id := range c.Units {
			if u := w.owned(p, id); u != nil && u.IsUnit() {
				movers = append(movers, u)
			}
		}
		for _, u := range movers {
			w.order(u, OrderMove, 0, goal)
			if len(movers) >= GroupMoveMin {
				u.Flow = true
				u.Spread = groupSpread(len(movers))
			}
		}
	case CmdAttack:
		t := w.Entity(c.Target)
		if t == nil || t.Owner == p || t.Owner == Neutral {
			return
		}
		for _, id := range c.Units {
			if u := w.owned(p, id); u != nil && u.IsUnit() {
				w.order(u, OrderAttack, t.ID, TileOf(t.Pos))
			}
		}
	case CmdGather:
		t := w.Entity(c.Target)
		if t == nil || t.Kind != KindOre {
			return
		}
		for _, id := range c.Units {
			if u := w.owned(p, id); u != nil && u.Kind == KindDrone {
				w.order(u, OrderGather, t.ID, t.Origin)
				u.Phase = GatherToNode
				if u.Carry >= CarryAmount {
					u.Phase = GatherReturning
				}
			}
		}
	case CmdBuild:
		// DecodeCommand already limits Build to KindFoundry; keep the
		// check so apply stays safe on its own.
		if len(c.Units) == 0 || c.Build != KindFoundry {
			return
		}
		u := w.owned(p, c.Units[0])
		origin := Tile{c.X, c.Y}
		if u == nil || u.Kind != KindDrone || !w.Grid.In(origin) {
			return
		}
		w.order(u, OrderBuild, 0, origin)
		u.BuildKind = c.Build
	case CmdTrain:
		if len(c.Units) == 0 {
			return
		}
		b := w.owned(p, c.Units[0])
		if b == nil || b.IsUnit() || !b.Complete() || len(b.Queue) >= MaxQueue || !canTrain(b.Kind, c.Build) {
			return
		}
		if w.population(p) >= MaxUnits {
			return
		}
		cost := StatsOf(c.Build).Cost
		if w.Players[p].Ore < cost {
			return
		}
		w.Players[p].Ore -= cost
		b.Queue = append(b.Queue, c.Build)
	case CmdStop:
		for _, id := range c.Units {
			if u := w.owned(p, id); u != nil && u.IsUnit() {
				w.order(u, OrderIdle, 0, Tile{})
			}
		}
	}
}

// population counts a player's live units plus units queued for training.
func (w *World) population(p PlayerID) int {
	n := 0
	for _, e := range w.Entities {
		if e.Owner != p || e.HP <= 0 {
			continue
		}
		if e.IsUnit() {
			n++
		} else {
			n += len(e.Queue)
		}
	}
	return n
}

// canTrain uses Stats.CanTrain so the KindNone padding in Trains is never
// trainable from a network command.
func canTrain(building, unit Kind) bool { return StatsOf(building).CanTrain(unit) }

func (w *World) order(u *Entity, o OrderKind, target EntityID, goal Tile) {
	u.Order = o
	u.Target = target
	u.Goal = goal
	u.Path = nil
	u.Pathed = false
	u.Flow = false
	u.Spread = 0
	u.Repath = 0
	u.Work = 0
	u.Auto = false
	u.BuildKind = KindNone
}

// stepAlongPath moves a unit along its path. It returns true when the path
// is used up.
func (w *World) stepAlongPath(u *Entity) bool {
	speed := StatsOf(u.Kind).Speed
	for speed > 0 && len(u.Path) > 0 {
		next := w.Grid.TileAt(u.Path[0])
		if !w.Grid.Walkable(next) {
			u.Path = nil // something was built in the way; repath next tick
			u.Pathed = false
			return false
		}
		target := TileCenter(next)
		before := u.Pos
		var reached bool
		u.Pos, reached = fixed.MoveToward(u.Pos, target, speed)
		if !reached {
			return false
		}
		speed -= fixed.DistSq(before, target).Sqrt()
		u.Path = u.Path[1:]
	}
	return len(u.Path) == 0
}

// pathTo computes a path toward goal finishing on a tile for which done is
// true.
func (w *World) pathTo(u *Entity, goal Tile, done func(Tile) bool) {
	u.Path = w.Grid.FindPath(TileOf(u.Pos), goal, done)
	u.Pathed = true
	u.Repath = RepathTicks
}

// adjacentTo returns a predicate true for tiles touching (8-neighbour) a
// footprint.
func adjacentTo(origin Tile, size int32) func(Tile) bool {
	return func(t Tile) bool {
		return t.X >= origin.X-1 && t.X <= origin.X+size && t.Y >= origin.Y-1 && t.Y <= origin.Y+size &&
			!(t.X >= origin.X && t.X < origin.X+size && t.Y >= origin.Y && t.Y < origin.Y+size)
	}
}

// inReach reports whether u is within dist of the edge of target. For
// buildings the edge is the footprint rectangle; for units it is a circle.
func inReach(u, target *Entity, dist fixed.F) bool {
	s := StatsOf(target.Kind)
	if s.Building {
		lo := fixed.V(fixed.FromInt(int(target.Origin.X)), fixed.FromInt(int(target.Origin.Y)))
		hi := lo.Add(fixed.V(fixed.FromInt(int(s.Size)), fixed.FromInt(int(s.Size))))
		closest := fixed.V(fixed.Clamp(u.Pos.X, lo.X, hi.X), fixed.Clamp(u.Pos.Y, lo.Y, hi.Y))
		return fixed.DistSq(u.Pos, closest) <= dist.Mul(dist)
	}
	r := dist + target.Radius()
	return fixed.DistSq(u.Pos, target.Pos) <= r.Mul(r)
}

var touchDist = fixed.FromRatio(9, 10)
