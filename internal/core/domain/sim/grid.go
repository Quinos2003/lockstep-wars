package sim

import (
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/rng"
)

// MapSize is the width and height of the map in tiles.
const MapSize = 48

// Terrain values.
const (
	TerrainGround uint8 = 0
	TerrainRock   uint8 = 1
)

// Grid is the static terrain plus the dynamic building occupancy.
type Grid struct {
	W, H    int32
	Terrain []uint8 // static, generated from the seed
	Blocked []uint8 // count of buildings/ore covering each tile
	Version uint32  // bumped whenever Blocked changes; invalidates flow fields
}

func newGrid(w, h int32) *Grid {
	return &Grid{W: w, H: h, Terrain: make([]uint8, w*h), Blocked: make([]uint8, w*h)}
}

// In reports whether a tile is on the map.
func (g *Grid) In(t Tile) bool { return t.X >= 0 && t.Y >= 0 && t.X < g.W && t.Y < g.H }

// Idx returns the flat index of a tile.
func (g *Grid) Idx(t Tile) int32 { return t.Y*g.W + t.X }

// TileAt returns the tile for a flat index.
func (g *Grid) TileAt(i int32) Tile { return Tile{i % g.W, i / g.W} }

// Walkable reports whether a unit can stand on a tile.
func (g *Grid) Walkable(t Tile) bool {
	if !g.In(t) {
		return false
	}
	i := g.Idx(t)
	return g.Terrain[i] == TerrainGround && g.Blocked[i] == 0
}

// FootprintFree reports whether a size x size footprint at origin is
// entirely walkable ground.
func (g *Grid) FootprintFree(origin Tile, size int32) bool {
	for dy := int32(0); dy < size; dy++ {
		for dx := int32(0); dx < size; dx++ {
			if !g.Walkable(Tile{origin.X + dx, origin.Y + dy}) {
				return false
			}
		}
	}
	return true
}

// mark adds delta to the occupancy count of every on-map tile in the
// footprint. A count leaving [0, 255] means a building was removed twice or
// stacked absurdly: that is a sim bug, and wrapping would silently leave a
// tile blocked forever, so it panics (identically on every peer).
func (g *Grid) mark(origin Tile, size int32, delta int) {
	g.Version++
	for dy := int32(0); dy < size; dy++ {
		for dx := int32(0); dx < size; dx++ {
			t := Tile{origin.X + dx, origin.Y + dy}
			if g.In(t) {
				i := g.Idx(t)
				v := int(g.Blocked[i]) + delta
				if v < 0 || v > 255 {
					panic("sim: grid occupancy out of range")
				}
				g.Blocked[i] = uint8(v)
			}
		}
	}
}

// canMark reports whether mark(origin, size, +1) stays within the uint8
// occupancy counter. Only untrusted input (a restored snapshot) can stack
// enough footprints to overflow it.
func (g *Grid) canMark(origin Tile, size int32) bool {
	for dy := int32(0); dy < size; dy++ {
		for dx := int32(0); dx < size; dx++ {
			t := Tile{origin.X + dx, origin.Y + dy}
			if g.In(t) && g.Blocked[g.Idx(t)] == 255 {
				return false
			}
		}
	}
	return true
}

// TileCenter returns the fixed-point centre of a tile.
func TileCenter(t Tile) fixed.Vec {
	return fixed.V(fixed.FromInt(int(t.X))+fixed.Half, fixed.FromInt(int(t.Y))+fixed.Half)
}

// TileOf returns the tile containing a position.
func TileOf(p fixed.Vec) Tile { return Tile{int32(p.X.Int()), int32(p.Y.Int())} }

// footprintCenter returns the centre of a size x size footprint.
func footprintCenter(origin Tile, size int32) fixed.Vec {
	half := fixed.FromInt(int(size)).DivInt(2)
	return fixed.V(fixed.FromInt(int(origin.X))+half, fixed.FromInt(int(origin.Y))+half)
}

// spawnOrigins are the hub top-left tiles for each slot, chosen so that
// 2-player games are diagonal and 6-player games use corners and edges.
var spawnOrigins = [MaxPlayers]Tile{
	{4, 4}, {41, 41}, {41, 4}, {4, 41}, {22, 3}, {22, 42},
}

func generateTerrain(g *Grid, r *rng.R, players int) {
	clusters := 28 + r.Intn(8)
	for c := 0; c < clusters; c++ {
		cx := int32(r.Intn(int(g.W)))
		cy := int32(r.Intn(int(g.H)))
		n := 1 + r.Intn(4)
		for k := 0; k < n; k++ {
			t := Tile{cx + int32(r.Range(-1, 1)), cy + int32(r.Range(-1, 1))}
			if !g.In(t) || nearSpawn(t, players, 9) {
				continue
			}
			g.Terrain[g.Idx(t)] = TerrainRock
		}
	}
}

func nearSpawn(t Tile, players int, dist int32) bool {
	for p := 0; p < players; p++ {
		c := Tile{spawnOrigins[p].X + 1, spawnOrigins[p].Y + 1}
		if abs32(t.X-c.X) <= dist && abs32(t.Y-c.Y) <= dist {
			return true
		}
	}
	return false
}

// oreSites returns up to n ore tiles in a ring around a hub, preferring
// the side facing the map centre. Order is fully determined by the inputs.
func oreSites(g *Grid, hub Tile, n int) []Tile {
	c := Tile{hub.X + 1, hub.Y + 1}
	toCenter := Tile{g.W/2 - c.X, g.H/2 - c.Y}
	type cand struct {
		t   Tile
		dot int32
		idx int32
	}
	var cands []cand
	const ring = 5
	for dy := int32(-ring); dy <= ring; dy++ {
		for dx := int32(-ring); dx <= ring; dx++ {
			if max32(abs32(dx), abs32(dy)) != ring {
				continue
			}
			t := Tile{c.X + dx, c.Y + dy}
			if !g.In(t) {
				continue
			}
			cands = append(cands, cand{t, dx*toCenter.X + dy*toCenter.Y, g.Idx(t)})
		}
	}
	// insertion sort: dot desc, idx asc
	for i := 1; i < len(cands); i++ {
		for j := i; j > 0; j-- {
			a, b := cands[j-1], cands[j]
			if a.dot > b.dot || (a.dot == b.dot && a.idx < b.idx) {
				break
			}
			cands[j-1], cands[j] = b, a
		}
	}
	var out []Tile
	for _, cd := range cands {
		if len(out) == n {
			break
		}
		if g.Walkable(cd.t) {
			out = append(out, cd.t)
		}
	}
	return out
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func max32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}
