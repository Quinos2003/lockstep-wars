package sim

// A* on the tile grid. Integer costs (10 straight, 14 diagonal), no corner
// cutting, and the open set is ordered by (f, h, tile index) so equal-cost
// ties always resolve the same way on every machine.

const (
	costStraight = 10
	costDiagonal = 14
	maxExpand    = MapSize * MapSize
)

// neighbour offsets in a fixed order.
var dirs = [8]Tile{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, 1}, {1, -1}, {-1, 1}, {-1, -1}}

type pnode struct {
	f, h, idx int32
}

type pheap []pnode

func (h pheap) less(a, b int) bool {
	x, y := h[a], h[b]
	if x.f != y.f {
		return x.f < y.f
	}
	if x.h != y.h {
		return x.h < y.h
	}
	return x.idx < y.idx
}

func (h *pheap) push(n pnode) {
	*h = append(*h, n)
	i := len(*h) - 1
	for i > 0 {
		p := (i - 1) / 2
		if !h.less(i, p) {
			break
		}
		(*h)[i], (*h)[p] = (*h)[p], (*h)[i]
		i = p
	}
}

func (h *pheap) pop() pnode {
	old := *h
	top := old[0]
	last := len(old) - 1
	old[0] = old[last]
	*h = old[:last]
	i := 0
	for {
		l, r := 2*i+1, 2*i+2
		m := i
		if l < last && h.less(l, m) {
			m = l
		}
		if r < last && h.less(r, m) {
			m = r
		}
		if m == i {
			break
		}
		(*h)[i], (*h)[m] = (*h)[m], (*h)[i]
		i = m
	}
	return top
}

func octile(a, b Tile) int32 {
	dx, dy := abs32(a.X-b.X), abs32(a.Y-b.Y)
	if dx < dy {
		dx, dy = dy, dx
	}
	return costStraight*(dx-dy) + costDiagonal*dy
}

// FindPath returns tile indices from start (exclusive) to the walkable
// tile nearest goal that satisfies done. If no tile satisfies done, it
// returns a path to the reachable tile with the smallest heuristic, so units
// always get as close as they can. It returns nil if start is off the map
// or done is nil.
func (g *Grid) FindPath(start, goal Tile, done func(Tile) bool) []int32 {
	if !g.In(start) || done == nil {
		return nil
	}
	n := g.W * g.H
	gScore := make([]int32, n)
	from := make([]int32, n)
	closed := make([]bool, n)
	for i := range gScore {
		gScore[i] = -1
		from[i] = -1
	}
	si := g.Idx(start)
	gScore[si] = 0
	open := pheap{{f: octile(start, goal), h: octile(start, goal), idx: si}}
	best, bestH := si, octile(start, goal)
	found := int32(-1)
	expanded := 0
	for len(open) > 0 && expanded < maxExpand {
		cur := open.pop()
		if closed[cur.idx] {
			continue
		}
		closed[cur.idx] = true
		expanded++
		ct := g.TileAt(cur.idx)
		if done(ct) {
			found = cur.idx
			break
		}
		if cur.h < bestH || (cur.h == bestH && cur.idx < best) {
			best, bestH = cur.idx, cur.h
		}
		for _, d := range dirs {
			nt := Tile{ct.X + d.X, ct.Y + d.Y}
			if !g.Walkable(nt) {
				continue
			}
			cost := int32(costStraight)
			if d.X != 0 && d.Y != 0 {
				// no corner cutting
				if !g.Walkable(Tile{ct.X + d.X, ct.Y}) || !g.Walkable(Tile{ct.X, ct.Y + d.Y}) {
					continue
				}
				cost = costDiagonal
			}
			ni := g.Idx(nt)
			if closed[ni] {
				continue
			}
			ng := gScore[cur.idx] + cost
			if gScore[ni] == -1 || ng < gScore[ni] {
				gScore[ni] = ng
				from[ni] = cur.idx
				h := octile(nt, goal)
				open.push(pnode{f: ng + h, h: h, idx: ni})
			}
		}
	}
	end := found
	if end == -1 {
		end = best
	}
	var rev []int32
	for i := end; i != si && i != -1; i = from[i] {
		rev = append(rev, i)
	}
	path := make([]int32, len(rev))
	for i := range rev {
		path[i] = rev[len(rev)-1-i]
	}
	return path
}
