package sim

import "github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"

// Unit separation: overlapping units are pushed apart a little every tick.
// Pushes are computed from positions at the start of the pass and applied
// afterwards (Jacobi style), so the result does not depend on the order
// pairs are visited. Units working in place (mining, constructing) push but
// are not pushed, so they stay within reach of their target.

var (
	separation = fixed.FromRatio(3, 5) // desired minimum distance, tiles
	maxPush    = fixed.FromRatio(1, 10)
)

func pinned(u *Entity) bool {
	return u.Order == OrderConstruct || (u.Order == OrderGather && u.Phase == GatherMining)
}

func (w *World) separate() {
	var units []*Entity
	for _, e := range w.Entities {
		if e.HP > 0 && e.IsUnit() {
			units = append(units, e)
		}
	}
	if len(units) < 2 {
		return
	}
	push := make([]fixed.Vec, len(units))
	w.separationPairs(units, func(i, j int) { pairPush(units, push, i, j) })
	for i, u := range units {
		if pinned(u) || (push[i] == fixed.Vec{}) {
			continue
		}
		np := u.Pos.Add(push[i])
		if w.Grid.Walkable(TileOf(np)) {
			u.Pos = np
		}
	}
}

// separationPairs calls f(i, j), i < j, for every pair of units that can
// be closer than the separation distance. Units are bucketed by tile and
// only neighbouring tiles are compared (separation is under one tile), so
// the cost is linear in the population rather than quadratic. Pushes are
// summed with integer addition, so the order pairs are visited in cannot
// change the result: this finds the same pairs an all-pairs loop would.
func (w *World) separationPairs(units []*Entity, f func(i, j int)) {
	g := w.Grid
	head := make([]int32, g.W*g.H)
	for i := range head {
		head[i] = -1
	}
	next := make([]int32, len(units))
	tiles := make([]Tile, len(units))
	for i, u := range units {
		t := TileOf(u.Pos)
		if !g.In(t) {
			allPairs(len(units), f) // never expected; stay correct anyway
			return
		}
		tiles[i] = t
		c := g.Idx(t)
		next[i] = head[c]
		head[c] = int32(i)
	}
	for i, t := range tiles {
		for dy := int32(-1); dy <= 1; dy++ {
			for dx := int32(-1); dx <= 1; dx++ {
				n := Tile{t.X + dx, t.Y + dy}
				if !g.In(n) {
					continue
				}
				for j := head[g.Idx(n)]; j >= 0; j = next[j] {
					if int(j) > i {
						f(i, int(j))
					}
				}
			}
		}
	}
}

func allPairs(n int, f func(i, j int)) {
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			f(i, j)
		}
	}
}

// pairPush adds the push between units i < j, if they are too close.
func pairPush(units []*Entity, push []fixed.Vec, i, j int) {
	a, b := units[i], units[j]
	d := b.Pos.Sub(a.Pos)
	if d.X.Abs() >= separation || d.Y.Abs() >= separation {
		return
	}
	dsq := d.LenSq()
	if dsq >= separation.Mul(separation) {
		return
	}
	var dir fixed.Vec
	l := dsq.Sqrt()
	if l == 0 {
		// exactly on top of each other: split along x, lower ID left
		dir = fixed.V(fixed.One, 0)
	} else {
		dir = fixed.V(d.X.Div(l), d.Y.Div(l))
	}
	amt := fixed.Min((separation - l).DivInt(2), maxPush)
	step := dir.Scale(amt)
	push[i] = push[i].Sub(step)
	push[j] = push[j].Add(step)
}
