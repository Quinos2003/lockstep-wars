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
	minSq := separation.Mul(separation)
	for i := 0; i < len(units); i++ {
		a := units[i]
		for j := i + 1; j < len(units); j++ {
			b := units[j]
			d := b.Pos.Sub(a.Pos)
			if d.X.Abs() >= separation || d.Y.Abs() >= separation {
				continue
			}
			dsq := d.LenSq()
			if dsq >= minSq {
				continue
			}
			var dir fixed.Vec
			l := dsq.Sqrt()
			if l == 0 {
				// exactly on top of each other: split along x, lower ID left
				dir = fixed.V(fixed.One, 0)
				l = 0
			} else {
				dir = fixed.V(d.X.Div(l), d.Y.Div(l))
			}
			amt := fixed.Min((separation - l).DivInt(2), maxPush)
			step := dir.Scale(amt)
			push[i] = push[i].Sub(step)
			push[j] = push[j].Add(step)
		}
	}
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
