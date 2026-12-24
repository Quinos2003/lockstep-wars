// Package wasmjs bridges the client session to JavaScript. This file holds
// the platform-independent half (JSON view models and command parsing) so
// it can be tested on the host; bridge_js.go holds the syscall/js glue.
package wasmjs

import (
	"encoding/json"
	"errors"
	"strconv"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

// CommandJSON is the command shape the TypeScript client sends.
type CommandJSON struct {
	Kind   string   `json:"kind"`
	Units  []uint32 `json:"units"`
	Target uint32   `json:"target"`
	X      int32    `json:"x"`
	Y      int32    `json:"y"`
	Build  string   `json:"build"`
}

var cmdKinds = map[string]sim.CmdKind{
	"move": sim.CmdMove, "attack": sim.CmdAttack, "gather": sim.CmdGather,
	"build": sim.CmdBuild, "train": sim.CmdTrain, "stop": sim.CmdStop,
}

var kindByName = map[string]sim.Kind{
	"": sim.KindNone, "foundry": sim.KindFoundry, "drone": sim.KindDrone,
	"warden": sim.KindWarden, "spark": sim.KindSpark,
}

// ErrBadCommandJSON is returned for unknown command or unit kinds.
var ErrBadCommandJSON = errors.New("wasmjs: bad command")

// ParseCommands converts client JSON into sim commands. A selection larger
// than sim.MaxCmdUnits becomes one command per chunk of at most that many
// units, so every selected unit gets the order.
func ParseCommands(raw string) ([]sim.Command, error) {
	c, err := ParseCommand(raw)
	if err != nil {
		return nil, err
	}
	if len(c.Units) <= sim.MaxCmdUnits {
		return []sim.Command{c}, nil
	}
	var out []sim.Command
	for units := c.Units; len(units) > 0; {
		n := min(len(units), sim.MaxCmdUnits)
		part := c
		part.Units = units[:n]
		out = append(out, part)
		units = units[n:]
	}
	return out, nil
}

// ParseCommand converts client JSON into one sim command, keeping every
// unit; the sim rejects more than MaxCmdUnits, so use ParseCommands.
func ParseCommand(raw string) (sim.Command, error) {
	var c CommandJSON
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return sim.Command{}, err
	}
	k, ok := cmdKinds[c.Kind]
	if !ok {
		return sim.Command{}, ErrBadCommandJSON
	}
	b, ok := kindByName[c.Build]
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

var phaseNames = map[session.State]string{
	session.StateConnecting: "connecting", session.StateLobby: "lobby",
	session.StatePlaying: "playing", session.StateFailed: "failed",
}

// viewer is the local player, or -1 for spectators (who see everything).
func viewer(s *session.Session) int {
	if s.Slot() == protocol.Spectator {
		return -1
	}
	return int(s.Slot())
}

// BuildState renders the session for the client. Enemy units and buildings
// outside the local player's current vision are left out (fog of war); ore
// and terrain are shown once explored.
func BuildState(s *session.Session) StateView {
	v := StateView{Phase: phaseNames[s.State()], Slot: viewer(s), Token: s.Token(), Winner: -1,
		Error: s.Err(), RoomSize: int(s.RoomSize()), Delay: s.Delay()}
	if r := s.Desync(); r != nil {
		v.Desync = &DesyncView{Tick: r.Tick, Lines: r.Lines}
	}
	w := s.World()
	if w == nil {
		return v
	}
	v.Tick = w.Tick
	if h := s.LastHash(); h != 0 {
		v.Hash = strconv.FormatUint(h, 16) // computed once per tick, not per frame
	}
	v.Pending = s.Pending()
	v.Winner = w.Winner()
	names := s.Names()
	me := viewer(s)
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
		fog := w.Fog.At(me, sim.TileOf(e.Pos))
		switch {
		case e.Owner == sim.Neutral:
			if fog == sim.FogUnexplored {
				continue
			}
		case int(e.Owner) != me && fog != sim.FogVisible:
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
	return v
}

// BuildMap returns the terrain.
func BuildMap(w *sim.World) MapView {
	t := make([]int, len(w.Grid.Terrain))
	for i, v := range w.Grid.Terrain {
		t[i] = int(v)
	}
	return MapView{W: w.Grid.W, H: w.Grid.H, Terrain: t}
}

// Fog returns the local player's fog grid (all visible for spectators).
func Fog(s *session.Session) []uint8 {
	w := s.World()
	if w == nil {
		return nil
	}
	me := viewer(s)
	if me < 0 || me >= len(w.Fog.Vis) {
		out := make([]uint8, w.Grid.W*w.Grid.H)
		for i := range out {
			out[i] = sim.FogVisible
		}
		return out
	}
	return w.Fog.Vis[me]
}
