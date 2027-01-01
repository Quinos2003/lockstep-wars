package sim

// Fog visibility states per tile.
const (
	FogUnexplored uint8 = 0
	FogExplored   uint8 = 1
	FogVisible    uint8 = 2
)

// Fog tracks what each player can see. It is derived from entity positions
// (plus the history of what was explored) and is only used for
// presentation, so it is not part of the state hash.
type Fog struct {
	W, H int32
	Vis  [][]uint8 // [player][tile]
}

func newFog(players int, w, h int32) *Fog {
	f := &Fog{W: w, H: h, Vis: make([][]uint8, players)}
	for p := range f.Vis {
		f.Vis[p] = make([]uint8, w*h)
	}
	return f
}

func (f *Fog) update(w *World) {
	for p := range f.Vis {
		v := f.Vis[p]
		for i := range v {
			if v[i] == FogVisible {
				v[i] = FogExplored
			}
		}
	}
	for _, e := range w.Entities {
		if e.HP <= 0 || e.Owner == Neutral || int(e.Owner) >= len(f.Vis) {
			continue
		}
		f.reveal(f.Vis[e.Owner], TileOf(e.Pos), StatsOf(e.Kind).Sight)
	}
}

func (f *Fog) reveal(v []uint8, c Tile, r int32) {
	r2 := r * r
	for dy := -r; dy <= r; dy++ {
		y := c.Y + dy
		if y < 0 || y >= f.H {
			continue
		}
		for dx := -r; dx <= r; dx++ {
			x := c.X + dx
			if x < 0 || x >= f.W || dx*dx+dy*dy > r2 {
				continue
			}
			v[y*f.W+x] = FogVisible
		}
	}
}

// At returns the fog state of a tile for a player. Out-of-range players
// (spectators) see everything.
func (f *Fog) At(p int, t Tile) uint8 {
	if p < 0 || p >= len(f.Vis) {
		return FogVisible
	}
	if t.X < 0 || t.Y < 0 || t.X >= f.W || t.Y >= f.H {
		return FogUnexplored
	}
	return f.Vis[p][t.Y*f.W+t.X]
}
