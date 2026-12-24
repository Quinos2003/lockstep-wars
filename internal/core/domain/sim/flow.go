package sim

// Flow fields for group moves. One Dijkstra pass from the goal gives every
// tile its integer cost to the goal; each unit then steps to its cheapest
// neighbour. A field is a pure function of (goal, terrain, occupancy), so it
// is cached outside the hashed state and rebuilt whenever occupancy
// changes. Two clients may cache differently and still move units
// identically.

// GroupMoveMin is the smallest Move command that uses a flow field instead
// of per-unit A*.
const GroupMoveMin = 2

// maxFlowCache bounds memory; eviction order does not affect results.
const maxFlowCache = 16

const unreachable = int32(-1)

// FlowField holds the cost-to-goal for every tile.
type FlowField struct {
	Goal    Tile
	Version uint32
	Cost    []int32
}

// BuildFlowField runs Dijkstra outward from goal over walkable tiles with
// the same costs and corner rules as A*. The goal itself may be blocked
// (a building or rock); it still seeds the search.
func (g *Grid) BuildFlowField(goal Tile) *FlowField {
	n := g.W * g.H
	f := &FlowField{Goal: goal, Version: g.Version, Cost: make([]int32, n)}
	for i := range f.Cost {
		f.Cost[i] = unreachable
	}
	if !g.In(goal) {
		return f
	}
	gi := g.Idx(goal)
	f.Cost[gi] = 0
	open := pheap{{f: 0, idx: gi}}
	done := make([]bool, n)
	for len(open) > 0 {
		cur := open.pop()
		if done[cur.idx] {
			continue
		}
		done[cur.idx] = true
		ct := g.TileAt(cur.idx)
		for _, d := range dirs {
			nt := Tile{ct.X + d.X, ct.Y + d.Y}
			if !g.Walkable(nt) {
				continue
			}
			cost := int32(costStraight)
			if d.X != 0 && d.Y != 0 {
				if !g.Walkable(Tile{ct.X + d.X, ct.Y}) || !g.Walkable(Tile{ct.X, ct.Y + d.Y}) {
					continue
				}
				cost = costDiagonal
			}
			ni := g.Idx(nt)
			nc := f.Cost[cur.idx] + cost
			if f.Cost[ni] == unreachable || nc < f.Cost[ni] {
				f.Cost[ni] = nc
				open.push(pnode{f: nc, idx: ni})
			}
		}
	}
	return f
}

// CostAt returns the cost to the goal, or -1 if unreachable.
func (f *FlowField) CostAt(g *Grid, t Tile) int32 {
	if !g.In(t) {
		return unreachable
	}
	return f.Cost[g.Idx(t)]
}

// Next returns the neighbour of t that is cheapest to the goal, scanning
// directions in a fixed order so ties resolve identically everywhere. ok is
// false when t cannot reach the goal or is the goal.
func (f *FlowField) Next(g *Grid, t Tile) (Tile, bool) {
	here := f.CostAt(g, t)
	best, bestCost := t, here
	if here == unreachable {
		// standing on a blocked tile (e.g. pushed into a new building's
		// footprint): accept any reachable neighbour
		bestCost = 1 << 30
	}
	for _, d := range dirs {
		nt := Tile{t.X + d.X, t.Y + d.Y}
		c := f.CostAt(g, nt)
		if c == unreachable || !g.Walkable(nt) {
			continue
		}
		if d.X != 0 && d.Y != 0 && (!g.Walkable(Tile{t.X + d.X, t.Y}) || !g.Walkable(Tile{t.X, t.Y + d.Y})) {
			continue
		}
		if c < bestCost {
			best, bestCost = nt, c
		}
	}
	return best, best != t
}

// flowTo returns a cached field for goal at the current grid version.
func (w *World) flowTo(goal Tile) *FlowField {
	for _, f := range w.flows {
		if f.Goal == goal && f.Version == w.Grid.Version {
			return f
		}
	}
	f := w.Grid.BuildFlowField(goal)
	if len(w.flows) >= maxFlowCache {
		copy(w.flows, w.flows[1:])
		w.flows = w.flows[:len(w.flows)-1]
	}
	w.flows = append(w.flows, f)
	return f
}

// groupSpread is how close (Chebyshev tiles) a unit of a group of n must
// get to the goal to count as arrived: groups settle in a blob around the
// goal instead of fighting over one tile.
func groupSpread(n int) int32 {
	r := int32(0)
	for (r+1)*(r+1) <= int32(n) {
		r++
	}
	return r
}
