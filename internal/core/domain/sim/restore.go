package sim

import "github.com/Quinos2003/lockstep-wars/internal/core/domain/rng"

// Restore rebuilds a world from bytes produced by EncodeState. Terrain is
// regenerated from the seed; every entity, the RNG, the ID counter and the
// players come from the snapshot; building occupancy is recomputed. The
// restored world encodes to exactly the input bytes, so it continues
// bit-identically to the world that produced them.
//
// Fog of war is not part of the state: a restored world knows what is
// visible now but has forgotten what was explored earlier.
func Restore(state []byte) (*World, error) {
	s, err := DecodeSnapshot(state)
	if err != nil {
		return nil, err
	}
	players := len(s.Players)
	if players < 1 {
		return nil, ErrBadSnapshot
	}
	w := &World{
		Seed:    s.Seed,
		Tick:    s.Tick,
		RNG:     rng.R{State: s.RNG},
		NextID:  s.NextID,
		Players: append([]Player(nil), s.Players...),
		Grid:    newGrid(MapSize, MapSize),
	}
	terrainRNG := rng.New(s.Seed)
	generateTerrain(w.Grid, &terrainRNG, players)
	w.Entities = make([]*Entity, len(s.Entities))
	for i := range s.Entities {
		e := s.Entities[i]
		if i > 0 && e.ID <= s.Entities[i-1].ID {
			return nil, ErrBadSnapshot
		}
		if e.ID >= w.NextID || (e.Owner != Neutral && int(e.Owner) >= players) || e.Kind == KindNone || e.Kind >= kindCount {
			return nil, ErrBadSnapshot
		}
		w.Entities[i] = &e
		if !e.IsUnit() {
			size := StatsOf(e.Kind).Size
			if !w.Grid.canMark(e.Origin, size) {
				return nil, ErrBadSnapshot // mark would panic on a stacked footprint
			}
			w.Grid.mark(e.Origin, size, 1)
		}
	}
	w.Fog = newFog(players, w.Grid.W, w.Grid.H)
	w.Fog.update(w)
	return w, nil
}
