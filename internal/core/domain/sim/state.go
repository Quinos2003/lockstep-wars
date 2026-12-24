package sim

import (
	"errors"
	"hash/fnv"
	"strconv"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/codec"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
)

// stateVersion is bumped whenever the canonical encoding changes.
const stateVersion = 2

// EncodeState writes the canonical byte form of everything that affects
// future ticks: tick, RNG, ID counter, players and every entity field in ID
// order. The hash is computed over exactly these bytes, and a desync
// snapshot is exactly these bytes, so whatever differs in the hash shows up
// in the diff.
func (w *World) EncodeState() []byte {
	return w.AppendState(make([]byte, 0, 64+len(w.Entities)*96))
}

// AppendState appends the canonical state to b and returns it, so a caller
// encoding every tick can reuse one buffer.
func (w *World) AppendState(b []byte) []byte {
	c := codec.W{B: b}
	c.U8(stateVersion)
	c.U64(w.Seed)
	c.U32(w.Tick)
	c.U64(w.RNG.State)
	c.U32(uint32(w.NextID))
	c.U8(uint8(len(w.Players)))
	for _, p := range w.Players {
		c.I32(p.Ore)
		c.Bool(p.Alive)
	}
	c.U32(uint32(len(w.Entities)))
	for _, e := range w.Entities {
		encodeEntity(&c, e)
	}
	return c.B
}

func encodeEntity(c *codec.W, e *Entity) {
	c.U32(uint32(e.ID))
	c.U8(uint8(e.Owner))
	c.U8(uint8(e.Kind))
	c.I64(int64(e.Pos.X))
	c.I64(int64(e.Pos.Y))
	c.I32(e.HP)
	c.I32(e.Origin.X)
	c.I32(e.Origin.Y)
	c.U8(uint8(e.Order))
	c.U32(uint32(e.Target))
	c.I32(e.Goal.X)
	c.I32(e.Goal.Y)
	c.U8(uint8(e.BuildKind))
	c.U8(e.Phase)
	c.U16(uint16(len(e.Path)))
	for _, p := range e.Path {
		c.I32(p)
	}
	c.Bool(e.Pathed)
	c.Bool(e.Flow)
	c.I32(e.Spread)
	c.I32(e.Repath)
	c.I32(e.Cooldown)
	c.I32(e.Carry)
	c.I32(e.Work)
	c.Bool(e.Auto)
	c.I32(e.Progress)
	c.U8(uint8(len(e.Queue)))
	for _, k := range e.Queue {
		c.U8(uint8(k))
	}
	c.I32(e.QueueProgress)
	c.I32(e.Amount)
}

// minEntityBytes is the size of one encoded entity with an empty path and
// queue, the smallest an entity can be. The decoder uses it to refuse entity
// counts the input could not possibly hold before allocating.
const minEntityBytes = 82

// Hash returns the FNV-1a 64 hash of the canonical state.
func (w *World) Hash() uint64 { return HashBytes(w.EncodeState()) }

// HashBytes hashes an encoded state.
func HashBytes(b []byte) uint64 {
	h := fnv.New64a()
	_, _ = h.Write(b)
	return h.Sum64()
}

// Snapshot is a decoded state, used to diff two diverged worlds.
type Snapshot struct {
	Seed     uint64
	Tick     uint32
	RNG      uint64
	NextID   EntityID
	Players  []Player
	Entities []Entity
}

// ErrBadSnapshot is returned for undecodable snapshot bytes.
var ErrBadSnapshot = errors.New("sim: bad snapshot")

// DecodeSnapshot parses bytes produced by EncodeState.
func DecodeSnapshot(b []byte) (Snapshot, error) {
	r := codec.R{B: b}
	if r.U8() != stateVersion {
		return Snapshot{}, ErrBadSnapshot
	}
	var s Snapshot
	s.Seed = r.U64()
	s.Tick = r.U32()
	s.RNG = r.U64()
	s.NextID = EntityID(r.U32())
	np := int(r.U8())
	if np > MaxPlayers {
		return Snapshot{}, ErrBadSnapshot
	}
	for i := 0; i < np; i++ {
		s.Players = append(s.Players, Player{Ore: r.I32(), Alive: r.Bool()})
	}
	ne := r.U32()
	if uint64(ne)*minEntityBytes > uint64(len(r.B)) {
		return Snapshot{}, ErrBadSnapshot // cap before allocating
	}
	s.Entities = make([]Entity, 0, ne)
	for i := uint32(0); i < ne && r.Err == nil; i++ {
		var e Entity
		e.ID = EntityID(r.U32())
		// EncodeState writes IDs strictly ascending and Diff merges on that
		// order, so anything else is not a snapshot we produced.
		if i > 0 && e.ID <= s.Entities[i-1].ID {
			return Snapshot{}, ErrBadSnapshot
		}
		e.Owner = PlayerID(r.U8())
		e.Kind = Kind(r.U8())
		e.Pos.X = fixed.F(r.I64())
		e.Pos.Y = fixed.F(r.I64())
		e.HP = r.I32()
		e.Origin = Tile{r.I32(), r.I32()}
		e.Order = OrderKind(r.U8())
		e.Target = EntityID(r.U32())
		e.Goal = Tile{r.I32(), r.I32()}
		e.BuildKind = Kind(r.U8())
		e.Phase = r.U8()
		n := int(r.U16())
		for j := 0; j < n && r.Err == nil; j++ {
			e.Path = append(e.Path, r.I32())
		}
		e.Pathed = r.Bool()
		e.Flow = r.Bool()
		e.Spread = r.I32()
		e.Repath = r.I32()
		e.Cooldown = r.I32()
		e.Carry = r.I32()
		e.Work = r.I32()
		e.Auto = r.Bool()
		e.Progress = r.I32()
		nq := int(r.U8())
		for j := 0; j < nq && r.Err == nil; j++ {
			e.Queue = append(e.Queue, Kind(r.U8()))
		}
		e.QueueProgress = r.I32()
		e.Amount = r.I32()
		s.Entities = append(s.Entities, e)
	}
	if err := r.Done(); err != nil {
		return Snapshot{}, ErrBadSnapshot
	}
	return s, nil
}

type field struct{ name, val string }

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func entityFields(e Entity) []field {
	path := ""
	for i, p := range e.Path {
		if i > 0 {
			path += ","
		}
		path += itoa(int64(p))
	}
	queue := ""
	for i, k := range e.Queue {
		if i > 0 {
			queue += ","
		}
		queue += k.String()
	}
	return []field{
		{"owner", itoa(int64(e.Owner))},
		{"kind", e.Kind.String()},
		{"pos", itoa(int64(e.Pos.X)) + "," + itoa(int64(e.Pos.Y))},
		{"hp", itoa(int64(e.HP))},
		{"origin", itoa(int64(e.Origin.X)) + "," + itoa(int64(e.Origin.Y))},
		{"order", e.Order.String()},
		{"target", itoa(int64(e.Target))},
		{"goal", itoa(int64(e.Goal.X)) + "," + itoa(int64(e.Goal.Y))},
		{"buildKind", e.BuildKind.String()},
		{"phase", itoa(int64(e.Phase))},
		{"path", path},
		{"pathed", strconv.FormatBool(e.Pathed)},
		{"flow", strconv.FormatBool(e.Flow)},
		{"spread", itoa(int64(e.Spread))},
		{"repath", itoa(int64(e.Repath))},
		{"cooldown", itoa(int64(e.Cooldown))},
		{"carry", itoa(int64(e.Carry))},
		{"work", itoa(int64(e.Work))},
		{"auto", strconv.FormatBool(e.Auto)},
		{"progress", itoa(int64(e.Progress))},
		{"queue", queue},
		{"queueProgress", itoa(int64(e.QueueProgress))},
		{"amount", itoa(int64(e.Amount))},
	}
}

// Diff lists every difference between two snapshots, one line each, in a
// deterministic order: header fields, players, then entities by ID.
func Diff(a, b Snapshot, nameA, nameB string) []string {
	var out []string
	cmp := func(what, x, y string) {
		if x != y {
			out = append(out, what+": "+nameA+"="+x+" "+nameB+"="+y)
		}
	}
	// The encoding version is not compared: DecodeSnapshot only accepts
	// stateVersion, so two decoded snapshots always share it.
	cmp("seed", strconv.FormatUint(a.Seed, 10), strconv.FormatUint(b.Seed, 10))
	cmp("tick", itoa(int64(a.Tick)), itoa(int64(b.Tick)))
	cmp("rng", strconv.FormatUint(a.RNG, 16), strconv.FormatUint(b.RNG, 16))
	cmp("nextID", itoa(int64(a.NextID)), itoa(int64(b.NextID)))
	cmp("players", itoa(int64(len(a.Players))), itoa(int64(len(b.Players))))
	for i := 0; i < len(a.Players) && i < len(b.Players); i++ {
		p := "player " + itoa(int64(i))
		cmp(p+" ore", itoa(int64(a.Players[i].Ore)), itoa(int64(b.Players[i].Ore)))
		cmp(p+" alive", strconv.FormatBool(a.Players[i].Alive), strconv.FormatBool(b.Players[i].Alive))
	}
	i, j := 0, 0
	for i < len(a.Entities) || j < len(b.Entities) {
		switch {
		case j >= len(b.Entities) || (i < len(a.Entities) && a.Entities[i].ID < b.Entities[j].ID):
			e := a.Entities[i]
			out = append(out, "entity "+itoa(int64(e.ID))+" ("+e.Kind.String()+"): missing on "+nameB)
			i++
		case i >= len(a.Entities) || b.Entities[j].ID < a.Entities[i].ID:
			e := b.Entities[j]
			out = append(out, "entity "+itoa(int64(e.ID))+" ("+e.Kind.String()+"): missing on "+nameA)
			j++
		default:
			ea, eb := a.Entities[i], b.Entities[j]
			fa, fb := entityFields(ea), entityFields(eb)
			for k := range fa {
				cmp("entity "+itoa(int64(ea.ID))+" ("+ea.Kind.String()+") "+fa[k].name, fa[k].val, fb[k].val)
			}
			i++
			j++
		}
	}
	return out
}
