// Package wasmjs bridges the client session to JavaScript. This file holds
// the platform-independent half (JSON view models and command parsing) so
// it can be tested on the host; bridge_js.go holds the syscall/js glue.
package wasmjs

import (
	"errors"
	"strconv"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

// CommandArgs is the command shape the TypeScript client passes in.
type CommandArgs struct {
	Kind   string
	Units  []uint32
	Target uint32
	X, Y   int32
	Build  string
}

var cmdKinds = []struct {
	name string
	kind sim.CmdKind
}{{"move", sim.CmdMove}, {"attack", sim.CmdAttack}, {"gather", sim.CmdGather},
	{"build", sim.CmdBuild}, {"train", sim.CmdTrain}, {"stop", sim.CmdStop}}

var buildKinds = []struct {
	name string
	kind sim.Kind
}{{"", sim.KindNone}, {"foundry", sim.KindFoundry}, {"drone", sim.KindDrone},
	{"warden", sim.KindWarden}, {"spark", sim.KindSpark}}

// ErrBadCommandJSON is returned for unknown command or unit kinds.
var ErrBadCommandJSON = errors.New("wasmjs: bad command")

// ToCommands converts client arguments into sim commands. A selection
// larger than sim.MaxCmdUnits becomes one command per chunk of at most that
// many units, so every selected unit gets the order.
func ToCommands(c CommandArgs) ([]sim.Command, error) {
	cmd, err := ToCommand(c)
	if err != nil {
		return nil, err
	}
	if len(cmd.Units) <= sim.MaxCmdUnits {
		return []sim.Command{cmd}, nil
	}
	var out []sim.Command
	for units := cmd.Units; len(units) > 0; {
		n := min(len(units), sim.MaxCmdUnits)
		part := cmd
		part.Units = units[:n]
		out = append(out, part)
		units = units[n:]
	}
	return out, nil
}

// ToCommand converts client arguments into one sim command, keeping every
// unit; the sim rejects more than MaxCmdUnits, so use ToCommands.
func ToCommand(c CommandArgs) (sim.Command, error) {
	k, ok := sim.CmdNone, false
	for _, ck := range cmdKinds {
		if ck.name == c.Kind {
			k, ok = ck.kind, true
		}
	}
	if !ok {
		return sim.Command{}, ErrBadCommandJSON
	}
	b, ok := sim.KindNone, false
	for _, bk := range buildKinds {
		if bk.name == c.Build {
			b, ok = bk.kind, true
		}
	}
	if !ok {
		return sim.Command{}, ErrBadCommandJSON
	}
	units := make([]sim.EntityID, len(c.Units))
	for i, u := range c.Units {
		units[i] = sim.EntityID(u)
	}
	return sim.Command{Kind: k, Units: units, Target: sim.EntityID(c.Target), X: c.X, Y: c.Y, Build: b}, nil
}

// EntityView is one entity as the renderer sees it. Positions are raw
// Q16.16 values; the client divides by 65536.
type EntityView struct {
	ID       uint32 `json:"id"`
	Owner    int    `json:"owner"`
	Kind     string `json:"kind"`
	X        int64  `json:"x"`
	Y        int64  `json:"y"`
	HP       int32  `json:"hp"`
	MaxHP    int32  `json:"maxHp"`
	Size     int32  `json:"size"`
	OX       int32  `json:"ox"`
	OY       int32  `json:"oy"`
	Order    string `json:"order"`
	Progress int32  `json:"progress"`
	Build    int32  `json:"buildTicks"`
	Queue    int    `json:"queue"`
	QueuePct int32  `json:"queuePct"`
	Carry    int32  `json:"carry"`
	Amount   int32  `json:"amount"`
}

// PlayerView is one player's public state. Ore is -1 for other players
// when viewed by a player, matching what fog of war implies (the data is
// still in the client's memory: lockstep hides nothing from a determined
// player).
type PlayerView struct {
	Name  string `json:"name"`
	Ore   int32  `json:"ore"`
	Alive bool   `json:"alive"`
}

// StateView is everything the renderer needs for one frame.
type StateView struct {
	Phase    string       `json:"phase"`
	Slot     int          `json:"slot"`
	Token    string       `json:"token"`
	Tick     uint32       `json:"tick"`
	Pending  int          `json:"pending"`
	Hash     string       `json:"hash"`
	Players  []PlayerView `json:"players"`
	Entities []EntityView `json:"entities"`
	Winner   int          `json:"winner"`
	Desync   *DesyncView  `json:"desync,omitempty"`
	Error    string       `json:"error,omitempty"`
	RoomSize int          `json:"roomSize"`
	Delay    int          `json:"delay"`
	ViewAs   int          `json:"viewAs"` // whose fog the entities are filtered by; -1 = none
	Replay   *ReplayView  `json:"replay,omitempty"`
}

// ReplayView is replay playback info.
type ReplayView struct {
	Length int `json:"length"`
}

// DesyncView is the relay's report.
type DesyncView struct {
	Tick  uint32   `json:"tick"`
	Lines []string `json:"lines"`
}

// MapView is the static terrain, sent once.
type MapView struct {
	W       int32 `json:"w"`
	H       int32 `json:"h"`
	Terrain []int `json:"terrain"`
}

func phaseName(st session.State) string {
	switch st {
	case session.StateLobby:
		return "lobby"
	case session.StatePlaying:
		return "playing"
	case session.StateFailed:
		return "failed"
	}
	return "connecting"
}

// viewer is the local player, or -1 for spectators (who see everything).
func viewer(s *session.Session) int {
	if s.Slot() == protocol.Spectator {
		return -1
	}
	return int(s.Slot())
}

// perspective is whose fog the view uses. Players always see their own;
// a spectator may pick any player (viewAs) or -1 for everything.
func perspective(s *session.Session, viewAs int) int {
	if me := viewer(s); me >= 0 {
		return me
	}
	if w := s.World(); w != nil && viewAs >= 0 && viewAs < len(w.Players) {
		return viewAs
	}
	return -1
}

// BuildState renders the session from the default perspective.
func BuildState(s *session.Session) StateView { return BuildStateAs(s, -1) }

// BuildStateAs renders the session for the client. Enemy units and
// buildings outside the perspective's current vision are left out (fog of
// war); ore and terrain are shown once explored. viewAs only matters for
// spectators. Other players' ore stays hidden from players only: a
// spectator viewing as a player still sees every player's ore.
func BuildStateAs(s *session.Session, viewAs int) StateView {
	v := StateView{Phase: phaseName(s.State()), Slot: viewer(s), Token: s.Token(), Winner: -1,
		Error: s.Err(), RoomSize: int(s.RoomSize()), Delay: s.Delay(), ViewAs: perspective(s, viewAs)}
	if r := s.Desync(); r != nil {
		v.Desync = &DesyncView{Tick: r.Tick, Lines: r.Lines}
	}
	w := s.World()
	if w == nil {
		return v
	}
	if h := s.LastHash(); h != 0 {
		v.Hash = strconv.FormatUint(h, 16) // computed once per tick, not per frame
	}
	v.Pending = s.Pending()
	fillWorld(&v, w, s.Names(), viewer(s))
	return v
}

// fillWorld adds the world-derived fields. Entities are filtered by the
// fog of v.ViewAs; other players' ore is hidden when hideOreFrom >= 0
// (a player's own view).
func fillWorld(v *StateView, w *sim.World, names []string, hideOreFrom int) {
	v.Tick = w.Tick
	v.Winner = w.Winner()
	me := hideOreFrom
	for i, p := range w.Players {
		name := ""
		if i < len(names) {
			name = names[i]
		}
		ore := p.Ore
		if me >= 0 && i != me {
			ore = -1
		}
		v.Players = append(v.Players, PlayerView{Name: name, Ore: ore, Alive: p.Alive})
	}
	for _, e := range w.Entities {
		fog := w.Fog.At(v.ViewAs, sim.TileOf(e.Pos))
		switch {
		case e.Owner == sim.Neutral:
			if fog == sim.FogUnexplored {
				continue
			}
		case int(e.Owner) != v.ViewAs && fog != sim.FogVisible:
			continue
		}
		st := sim.StatsOf(e.Kind)
		ev := EntityView{ID: uint32(e.ID), Owner: int(e.Owner), Kind: e.Kind.String(),
			X: int64(e.Pos.X), Y: int64(e.Pos.Y), HP: e.HP, MaxHP: st.HP, Size: st.Size,
			OX: e.Origin.X, OY: e.Origin.Y, Order: e.Order.String(), Progress: e.Progress,
			Build: st.TrainTicks, Queue: len(e.Queue), Carry: e.Carry, Amount: e.Amount}
		if e.Owner == sim.Neutral {
			ev.Owner = -1
		}
		if len(e.Queue) > 0 {
			ev.QueuePct = e.QueueProgress * 100 / sim.StatsOf(e.Queue[0]).TrainTicks
		}
		v.Entities = append(v.Entities, ev)
	}
}

// BuildReplayState renders a replay. Any perspective may be chosen; out of
// range means everything. Every player's ore is shown.
func BuildReplayState(p *replay.Player, viewAs int) StateView {
	w := p.World()
	if viewAs < -1 || viewAs >= len(w.Players) {
		viewAs = -1
	}
	v := StateView{Phase: "replay", Slot: -1, Winner: -1, RoomSize: len(w.Players), ViewAs: viewAs,
		Replay: &ReplayView{Length: p.Len()}} // no Hash: state() runs every frame and the viewer does not show it
	fillWorld(&v, w, p.Replay().Names, -1)
	return v
}

// ReplayFog returns the fog grid of a replay from a perspective.
func ReplayFog(p *replay.Player, viewAs int) []uint8 { return fogOf(p.World(), viewAs) }

// BuildMap returns the terrain.
func BuildMap(w *sim.World) MapView {
	t := make([]int, len(w.Grid.Terrain))
	for i, v := range w.Grid.Terrain {
		t[i] = int(v)
	}
	return MapView{W: w.Grid.W, H: w.Grid.H, Terrain: t}
}

// Fog returns the local player's fog grid (all visible for spectators).
func Fog(s *session.Session) []uint8 { return FogAs(s, -1) }

// FogAs returns the fog grid for the chosen perspective.
func FogAs(s *session.Session, viewAs int) []uint8 {
	w := s.World()
	if w == nil {
		return nil
	}
	return fogOf(w, perspective(s, viewAs))
}

func fogOf(w *sim.World, me int) []uint8 {
	if me < 0 || me >= len(w.Fog.Vis) {
		out := make([]uint8, w.Grid.W*w.Grid.H)
		for i := range out {
			out[i] = sim.FogVisible
		}
		return out
	}
	return w.Fog.Vis[me]
}

// AppendJSON writes the state as JSON with the same field names as the
// struct tags above.
func (v StateView) AppendJSON(b []byte) []byte {
	w := jw{b: b}
	w.open('{')
	w.kstr("phase", v.Phase)
	w.kint("slot", int64(v.Slot))
	w.kstr("token", v.Token)
	w.kint("tick", int64(v.Tick))
	w.kint("pending", int64(v.Pending))
	w.kstr("hash", v.Hash)
	w.kopen("players", '[')
	for _, p := range v.Players {
		w.open('{')
		w.kstr("name", p.Name)
		w.kint("ore", int64(p.Ore))
		w.kbool("alive", p.Alive)
		w.close('}')
	}
	w.close(']')
	w.kopen("entities", '[')
	for _, e := range v.Entities {
		w.open('{')
		w.kint("id", int64(e.ID))
		w.kint("owner", int64(e.Owner))
		w.kstr("kind", e.Kind)
		w.kint("x", e.X)
		w.kint("y", e.Y)
		w.kint("hp", int64(e.HP))
		w.kint("maxHp", int64(e.MaxHP))
		w.kint("size", int64(e.Size))
		w.kint("ox", int64(e.OX))
		w.kint("oy", int64(e.OY))
		w.kstr("order", e.Order)
		w.kint("progress", int64(e.Progress))
		w.kint("buildTicks", int64(e.Build))
		w.kint("queue", int64(e.Queue))
		w.kint("queuePct", int64(e.QueuePct))
		w.kint("carry", int64(e.Carry))
		w.kint("amount", int64(e.Amount))
		w.close('}')
	}
	w.close(']')
	w.kint("winner", int64(v.Winner))
	if v.Desync != nil {
		w.kopen("desync", '{')
		w.kint("tick", int64(v.Desync.Tick))
		w.kopen("lines", '[')
		for _, l := range v.Desync.Lines {
			w.sep()
			w.str(l)
		}
		w.close(']')
		w.close('}')
	}
	if v.Error != "" {
		w.kstr("error", v.Error)
	}
	w.kint("roomSize", int64(v.RoomSize))
	w.kint("delay", int64(v.Delay))
	w.kint("viewAs", int64(v.ViewAs))
	if v.Replay != nil {
		w.kopen("replay", '{')
		w.kint("length", int64(v.Replay.Length))
		w.close('}')
	}
	w.close('}')
	return w.b
}

// AppendJSON writes the map as JSON.
func (m MapView) AppendJSON(b []byte) []byte {
	w := jw{b: b}
	w.open('{')
	w.kint("w", int64(m.W))
	w.kint("h", int64(m.H))
	w.kopen("terrain", '[')
	for _, t := range m.Terrain {
		w.sep()
		w.b = strconv.AppendInt(w.b, int64(t), 10)
	}
	w.close(']')
	w.close('}')
	return w.b
}
