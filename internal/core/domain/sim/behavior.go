package sim

import "github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"

func (w *World) updateUnit(u *Entity) {
	if u.Cooldown > 0 {
		u.Cooldown--
	}
	if u.Repath > 0 {
		u.Repath--
	}
	switch u.Order {
	case OrderIdle:
		if u.Kind != KindDrone {
			if t := w.nearestEnemy(u, StatsOf(u.Kind).Sight); t != nil {
				w.order(u, OrderAttack, t.ID, TileOf(t.Pos))
				u.Auto = true
			}
		}
	case OrderMove:
		w.updateMove(u)
	case OrderAttack:
		w.updateAttack(u)
	case OrderGather:
		w.updateGather(u)
	case OrderBuild:
		w.updateBuild(u)
	case OrderConstruct:
		w.updateConstruct(u)
	}
}

func (w *World) idle(u *Entity) { w.order(u, OrderIdle, 0, Tile{}) }

// walk moves u toward goal, (re)computing the path when needed. It
// returns true once a computed path has been fully walked.
func (w *World) walk(u *Entity, goal Tile, done func(Tile) bool, repath bool) bool {
	if !u.Pathed || (repath && u.Repath == 0) {
		w.pathTo(u, goal, done)
	}
	if !w.stepAlongPath(u) {
		return false
	}
	return u.Pathed
}

func (w *World) updateMove(u *Entity) {
	goal := u.Goal
	if u.Flow {
		if w.flowStep(u) {
			w.idle(u)
		}
		return
	}
	if w.walk(u, goal, func(t Tile) bool { return t == goal }, false) {
		w.idle(u)
	}
}

func (w *World) updateAttack(u *Entity) {
	t := w.Entity(u.Target)
	if t == nil || t.Owner == u.Owner || t.Owner == Neutral {
		w.idle(u)
		return
	}
	s := StatsOf(u.Kind)
	if inReach(u, t, s.Range) {
		u.Path = nil
		u.Pathed = false
		if u.Cooldown == 0 {
			w.hit(u, t)
			u.Cooldown = s.Cooldown
		}
		return
	}
	if u.Auto {
		leash := fixed.FromInt(int(s.Sight) * 3 / 2)
		if fixed.DistSq(u.Pos, t.Pos) > leash.Mul(leash) {
			w.idle(u)
			return
		}
	}
	rng := s.Range
	if w.walk(u, TileOf(t.Pos), func(tile Tile) bool {
		probe := Entity{Pos: TileCenter(tile)}
		return inReach(&probe, t, rng)
	}, true) {
		u.Pathed = false // keep chasing next tick
	}
}

func (w *World) hit(attacker, target *Entity) {
	dmg := StatsOf(attacker.Kind).Damage + int32(w.RNG.Range(-1, 1))
	if dmg < 1 {
		dmg = 1
	}
	target.dmg += dmg // applied after every entity has acted
	if target.HP-target.dmg > 0 && target.IsUnit() && target.Kind != KindDrone && target.Order == OrderIdle {
		w.order(target, OrderAttack, attacker.ID, TileOf(attacker.Pos))
		target.Auto = true
	}
}

// nearestEnemy returns the closest enemy within radius tiles, ties broken
// by lowest ID (entities are scanned in ID order and only a strictly closer
// one replaces the current best).
func (w *World) nearestEnemy(u *Entity, radius int32) *Entity {
	r := fixed.FromInt(int(radius))
	best := (*Entity)(nil)
	bestD := r.Mul(r) + 1
	for _, e := range w.Entities {
		if e.HP <= 0 || e.Owner == u.Owner || e.Owner == Neutral {
			continue
		}
		d := fixed.DistSq(u.Pos, e.Pos)
		if d < bestD {
			best, bestD = e, d
		}
	}
	return best
}

func (w *World) nearestOwn(u *Entity, kind Kind, owner PlayerID, maxDist int32) *Entity {
	best := (*Entity)(nil)
	var bestD fixed.F = -1
	limit := fixed.FromInt(int(maxDist))
	for _, e := range w.Entities {
		if e.HP <= 0 || e.Kind != kind || e.Owner != owner || !e.Complete() {
			continue
		}
		if kind == KindOre && e.Amount <= 0 {
			continue
		}
		d := fixed.DistSq(u.Pos, e.Pos)
		if maxDist > 0 && d > limit.Mul(limit) {
			continue
		}
		if bestD < 0 || d < bestD {
			best, bestD = e, d
		}
	}
	return best
}

func (w *World) updateGather(u *Entity) {
	node := w.Entity(u.Target)
	if node != nil && node.Amount <= 0 {
		node = nil // emptied earlier this tick; removed in applyDamage
	}
	if node == nil && u.Phase != GatherReturning {
		next := w.nearestOwn(u, KindOre, Neutral, OreSearchDist)
		if next == nil {
			w.idle(u)
			return
		}
		u.Target = next.ID
		u.Phase = GatherToNode
		u.Pathed = false
		node = next
	}
	switch u.Phase {
	case GatherToNode:
		if inReach(u, node, touchDist) {
			u.Phase = GatherMining
			u.Work = 0
			u.Path = nil
			u.Pathed = false
			return
		}
		if w.walk(u, node.Origin, adjacentTo(node.Origin, 1), false) && !inReach(u, node, touchDist) {
			w.idle(u) // unreachable
		}
	case GatherMining:
		u.Work++
		if u.Work < MineTicks {
			return
		}
		amt := int32(CarryAmount)
		if node.Amount < amt {
			amt = node.Amount
		}
		node.Amount -= amt // the node is removed in applyDamage once empty
		u.Carry = amt
		u.Work = 0
		u.Phase = GatherReturning
		u.Pathed = false
	case GatherReturning:
		hub := w.nearestOwn(u, KindHub, u.Owner, 0)
		if hub == nil {
			w.idle(u)
			return
		}
		if inReach(u, hub, touchDist) {
			w.Players[u.Owner].Ore += u.Carry
			u.Carry = 0
			u.Phase = GatherToNode
			u.Path = nil
			u.Pathed = false
			return
		}
		if w.walk(u, hub.Origin, adjacentTo(hub.Origin, StatsOf(KindHub).Size), false) && !inReach(u, hub, touchDist) {
			w.idle(u)
		}
	}
}

func (w *World) updateBuild(u *Entity) {
	k := u.BuildKind
	s := StatsOf(k)
	origin := u.Goal
	site := Entity{Kind: k, Origin: origin}
	if !inReach(u, &site, touchDist) {
		if w.walk(u, origin, adjacentTo(origin, s.Size), false) && !inReach(u, &site, touchDist) {
			w.idle(u) // could not get there
		}
		return
	}
	// An own unfinished building of this kind already on the site (its
	// builder died) is resumed rather than blocking the tiles forever.
	if b := w.siteAt(u.Owner, k, origin); b != nil {
		w.order(u, OrderConstruct, b.ID, origin)
		return
	}
	if !w.Grid.FootprintFree(origin, s.Size) || w.unitsOnFootprint(origin, s.Size) || w.Players[u.Owner].Ore < s.Cost {
		w.idle(u)
		return
	}
	w.Players[u.Owner].Ore -= s.Cost
	b := w.spawnBuilding(u.Owner, k, origin)
	b.Progress = 0
	w.order(u, OrderConstruct, b.ID, origin)
}

func (w *World) siteAt(owner PlayerID, k Kind, origin Tile) *Entity {
	for _, e := range w.Entities {
		if e.HP > 0 && e.Owner == owner && e.Kind == k && e.Origin == origin && !e.Complete() {
			return e
		}
	}
	return nil
}

func (w *World) unitsOnFootprint(origin Tile, size int32) bool {
	for _, e := range w.Entities {
		if e.HP <= 0 || !e.IsUnit() {
			continue
		}
		t := TileOf(e.Pos)
		if t.X >= origin.X && t.X < origin.X+size && t.Y >= origin.Y && t.Y < origin.Y+size {
			return true
		}
	}
	return false
}

func (w *World) updateConstruct(u *Entity) {
	b := w.Entity(u.Target)
	if b == nil || b.Complete() {
		w.idle(u)
		return
	}
	if inReach(u, b, touchDist) {
		b.Progress++
		return
	}
	if w.walk(u, b.Origin, adjacentTo(b.Origin, StatsOf(b.Kind).Size), false) && !inReach(u, b, touchDist) {
		w.idle(u)
	}
}

func (w *World) updateBuilding(b *Entity) {
	if b.Kind == KindOre || !b.Complete() || len(b.Queue) == 0 {
		return
	}
	b.QueueProgress++
	if b.QueueProgress < StatsOf(b.Queue[0]).TrainTicks {
		return
	}
	if w.spawnUnitNear(b.Owner, b.Queue[0], b) == nil {
		b.QueueProgress-- // no room; try again next tick
		return
	}
	b.Queue = append([]Kind(nil), b.Queue[1:]...)
	b.QueueProgress = 0
}

// flowStep moves a group member one tick along the shared flow field. It
// returns true on arrival. A unit that cannot reach the goal through the
// field drops back to its own A* path.
func (w *World) flowStep(u *Entity) bool {
	t := TileOf(u.Pos)
	f := w.flowTo(u.Goal)
	// Arrival needs both: near the goal as the crow flies, and near it by
	// walking. A tile just across a wall is close in tiles but far by path,
	// and a group stopping there would never cross.
	if c := f.CostAt(w.Grid, t); c != unreachable && c <= u.Spread*costDiagonal &&
		max32(abs32(t.X-u.Goal.X), abs32(t.Y-u.Goal.Y)) <= u.Spread {
		return true
	}
	next, ok := f.Next(w.Grid, t)
	if !ok {
		u.Flow = false
		u.Pathed = false
		return false
	}
	u.Pos, _ = fixed.MoveToward(u.Pos, TileCenter(next), StatsOf(u.Kind).Speed)
	return false
}
