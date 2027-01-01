package wasmjs

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

func TestToCommand(t *testing.T) {
	c, err := ToCommand(CommandArgs{Kind: "build", Units: []uint32{4}, X: 10, Y: 12, Build: "foundry"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != sim.CmdBuild || c.Units[0] != 4 || c.X != 10 || c.Build != sim.KindFoundry {
		t.Fatalf("%+v", c)
	}
	for _, bad := range []CommandArgs{{Kind: "fly"}, {Kind: "train", Build: "dragon"}, {}} {
		if _, err := ToCommand(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func playing(t *testing.T, slot uint8) *session.Session {
	s := session.New(session.Options{})
	for _, m := range []protocol.Message{
		protocol.Welcome{Slot: slot, Token: "x", InputDelay: 3, TickRate: 10, Players: 2},
		protocol.Start{Seed: 3, Names: []string{"a", "b"}},
	} {
		if err := s.HandleFrame(protocol.Encode(m)); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestStateHidesEnemiesInFog(t *testing.T) {
	s := playing(t, 0)
	v := BuildState(s)
	if v.Phase != "playing" || len(v.Players) != 2 {
		t.Fatalf("%+v", v)
	}
	for _, e := range v.Entities {
		if e.Owner == 1 {
			t.Fatal("enemy visible through fog at start")
		}
	}
	spec := BuildState(playing(t, protocol.Spectator))
	enemies := 0
	for _, e := range spec.Entities {
		if e.Owner == 1 {
			enemies++
		}
	}
	if enemies == 0 {
		t.Fatal("spectator should see every player")
	}
	var m MapView
	if err := json.Unmarshal(BuildMap(s.World()).AppendJSON(nil), &m); err != nil {
		t.Fatal(err)
	}
	if m.W != sim.MapSize || len(m.Terrain) != sim.MapSize*sim.MapSize {
		t.Fatal("terrain not encoded as a number array")
	}
}

// The hand-written JSON must decode, with encoding/json, to exactly the
// struct it was written from, including hostile strings.
func TestHandWrittenJSONMatchesStruct(t *testing.T) {
	s := playing(t, 0)
	for i := uint32(0); i < 30; i++ {
		if err := s.HandleFrame(protocol.Encode(protocol.Bundle{Tick: i})); err != nil {
			t.Fatal(err)
		}
	}
	s.Advance(100)
	v := BuildState(s)
	v.Players[0].Name = "q\"uote \\ back\x01\x1fctl \u2028ls <tag> \xff bad"
	v.Desync = &DesyncView{Tick: 3, Lines: []string{"a\nb", ""}}
	v.Error = "e"
	var got StateView
	if err := json.Unmarshal(v.AppendJSON(nil), &got); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	want := v
	want.Players = append([]PlayerView(nil), v.Players...)
	want.Players[0].Name = strings.ToValidUTF8(v.Players[0].Name, "\ufffd")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch\n got %+v\nwant %+v", got, want)
	}
	empty := BuildState(session.New(session.Options{}))
	var e StateView
	if err := json.Unmarshal(empty.AppendJSON(nil), &e); err != nil || e.Phase != "connecting" {
		t.Fatalf("empty state: %v %+v", err, e)
	}
}

func ids(n int) []uint32 {
	units := make([]uint32, n)
	for i := range units {
		units[i] = uint32(i + 1)
	}
	return units
}

func TestToCommandsChunksLargeSelections(t *testing.T) {
	cmds, err := ToCommands(CommandArgs{Kind: "move", Units: ids(150), X: 3, Y: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 3 || len(cmds[0].Units) != 64 || len(cmds[1].Units) != 64 || len(cmds[2].Units) != 22 {
		t.Fatalf("chunks %d", len(cmds))
	}
	if cmds[2].Units[21] != 150 || cmds[1].X != 3 || cmds[2].Y != 4 {
		t.Fatal("chunk contents wrong")
	}
}

func TestAPIIssueSendsEveryChunk(t *testing.T) {
	a := &API{S: playing(t, 0)}
	a.S.TakeOutbox()
	if err := a.Issue(CommandArgs{Kind: "stop", Units: ids(150)}); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for _, f := range a.S.TakeOutbox() {
		m, _ := protocol.Decode(f)
		in := m.(protocol.Input)
		c, err := sim.DecodeCommand(in.Data)
		if err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, len(c.Units))
	}
	if len(sizes) != 3 || sizes[0] != 64 || sizes[1] != 64 || sizes[2] != 22 {
		t.Fatalf("inputs with %v units", sizes)
	}
	if err := a.Issue(CommandArgs{Kind: "stop", Units: []uint32{}}); err == nil {
		t.Fatal("an order with no units was not reported")
	}
	if err := a.Issue(CommandArgs{Kind: "stop", Units: ids(sim.MaxUnits + 1)}); err != ErrBadArgs {
		t.Fatalf("selection over sim.MaxUnits: err %v", err)
	}
	if len(a.S.TakeOutbox()) != 0 {
		t.Fatal("a refused order still sent inputs")
	}
}

func TestAPIJoinChecksRanges(t *testing.T) {
	a := NewAPI()
	bad := []struct {
		players, corrupt int
		room, token      string
	}{
		{-1, 0, "r", ""}, {sim.MaxPlayers + 1, 0, "r", ""}, {2, -1, "r", ""},
		{2, protocol.MaxMatchTicks, "r", ""}, {2, 0, strings.Repeat("r", protocol.MaxNameBytes+1), ""},
		{2, 0, "r", strings.Repeat("t", protocol.MaxTokenLen+1)},
	}
	for _, b := range bad {
		if err := a.Join(b.room, "n", b.players, b.token, false, b.corrupt); err != ErrBadArgs {
			t.Errorf("join %+v: err %v", b, err)
		}
	}
	if err := a.Join("r", "n", 2, "", false, 0); err != nil || len(a.S.TakeOutbox()) != 1 {
		t.Fatalf("valid join: %v", err)
	}
}

func TestAPIAdvanceIsClamped(t *testing.T) {
	a := &API{S: playing(t, 0)}
	for i := uint32(0); i < 200; i++ {
		if err := a.S.HandleFrame(protocol.Encode(protocol.Bundle{Tick: i})); err != nil {
			t.Fatal(err)
		}
	}
	if n := a.Advance(1000); n != MaxAdvancePerCall {
		t.Fatalf("ran %d ticks in one call", n)
	}
	if n := a.Advance(-5); n != 0 {
		t.Fatalf("negative max ran %d", n)
	}
}

// TestStateView covers the view rules one by one.
func TestStateView(t *testing.T) {
	// Phase names for each session state.
	s := session.New(session.Options{})
	if v := BuildState(s); v.Phase != "connecting" || v.Slot != -1 || v.Winner != -1 || v.Hash != "" {
		t.Fatalf("fresh: %+v", v)
	}
	_ = s.HandleFrame(protocol.Encode(protocol.Welcome{Slot: 0, Players: 2}))
	if BuildState(s).Phase != "lobby" {
		t.Fatal("lobby phase")
	}
	_ = s.HandleFrame(protocol.Encode(protocol.Start{Seed: 3, Names: []string{"a", "b"}}))
	v := BuildState(s)
	if v.Phase != "playing" || v.Slot != 0 || v.RoomSize != 2 {
		t.Fatalf("playing: %+v", v)
	}
	// Other players' ore is hidden from a player, shown to spectators.
	if v.Players[0].Ore != sim.StartOre || v.Players[1].Ore != -1 {
		t.Fatalf("ore %+v", v.Players)
	}
	if spec := BuildState(playing(t, protocol.Spectator)); spec.Players[1].Ore != sim.StartOre {
		t.Fatal("spectator ore hidden")
	}
	// Hash comes from the last executed tick.
	_ = s.HandleFrame(protocol.Encode(protocol.Bundle{Tick: 0}))
	s.Advance(1)
	if v := BuildState(s); v.Hash != strconv.FormatUint(s.World().Hash(), 16) {
		t.Fatalf("hash %s", v.Hash)
	}
	// Own entities always shown; enemies only where visible; ore once
	// explored.
	w := s.World()
	var myHub, enemyHub, farOre *sim.Entity
	for _, e := range w.Entities {
		switch {
		case e.Owner == 0 && e.Kind == sim.KindHub:
			myHub = e
		case e.Owner == 1 && e.Kind == sim.KindHub:
			enemyHub = e
		case e.Kind == sim.KindOre && w.Fog.At(0, sim.TileOf(e.Pos)) == sim.FogUnexplored:
			farOre = e
		}
	}
	shown := func(id sim.EntityID) bool {
		for _, e := range BuildState(s).Entities {
			if e.ID == uint32(id) {
				return true
			}
		}
		return false
	}
	if !shown(myHub.ID) || shown(enemyHub.ID) || farOre == nil || shown(farOre.ID) {
		t.Fatal("visibility rules broken at start")
	}
	// Explored but not visible: ore shows, an enemy does not.
	t0 := sim.TileOf(enemyHub.Pos)
	w.Fog.Vis[0][t0.Y*w.Grid.W+t0.X] = sim.FogExplored
	to := sim.TileOf(farOre.Pos)
	w.Fog.Vis[0][to.Y*w.Grid.W+to.X] = sim.FogExplored
	if shown(enemyHub.ID) || !shown(farOre.ID) {
		t.Fatal("explored-tile rules broken")
	}
	w.Fog.Vis[0][t0.Y*w.Grid.W+t0.X] = sim.FogVisible
	if !shown(enemyHub.ID) {
		t.Fatal("visible enemy hidden")
	}
	// Training progress as a percentage.
	myHub.Queue = []sim.Kind{sim.KindDrone}
	myHub.QueueProgress = sim.StatsOf(sim.KindDrone).TrainTicks / 4
	for _, e := range BuildState(s).Entities {
		if e.ID == uint32(myHub.ID) && (e.QueuePct != 25 || e.Queue != 1) {
			t.Fatalf("queue %d pct %d", e.Queue, e.QueuePct)
		}
	}
	// Winner and desync report.
	w.Players[1].Alive = false
	_ = s.HandleFrame(protocol.Encode(protocol.DesyncReport{Tick: 7, Lines: []string{"x"}}))
	if v := BuildState(s); v.Winner != 0 || v.Desync == nil || v.Desync.Tick != 7 || v.Desync.Lines[0] != "x" {
		t.Fatalf("winner %d desync %+v", v.Winner, v.Desync)
	}
	// Failed phase and error text.
	_ = s.HandleFrame(protocol.Encode(protocol.Error{Text: "gone"}))
	if v := BuildState(s); v.Phase != "failed" || v.Error != "gone" {
		t.Fatalf("failed: %+v", v)
	}
}

func TestFogAndMap(t *testing.T) {
	if Fog(session.New(session.Options{})) != nil {
		t.Fatal("fog before start")
	}
	p := playing(t, 0)
	f := Fog(p)
	if len(f) != sim.MapSize*sim.MapSize || &f[0] != &p.World().Fog.Vis[0][0] {
		t.Fatal("player fog is not their own grid")
	}
	spec := Fog(playing(t, protocol.Spectator))
	for _, v := range spec {
		if v != sim.FogVisible {
			t.Fatal("spectator fog not all visible")
		}
	}
	m := BuildMap(p.World())
	if m.W != sim.MapSize || m.H != sim.MapSize || len(m.Terrain) != sim.MapSize*sim.MapSize {
		t.Fatalf("map %dx%d with %d tiles", m.W, m.H, len(m.Terrain))
	}
}

func TestSpectatorCanViewAsAPlayerButPlayersCannot(t *testing.T) {
	spec := playing(t, protocol.Spectator)
	asP1 := BuildStateAs(spec, 1)
	if asP1.ViewAs != 1 {
		t.Fatalf("viewAs %d", asP1.ViewAs)
	}
	sawOwn := false
	for _, e := range asP1.Entities {
		if e.Owner == 0 {
			t.Fatal("player 0 visible from player 1's start position")
		}
		sawOwn = sawOwn || e.Owner == 1
	}
	if !sawOwn {
		t.Fatal("player 1's own units hidden from their perspective")
	}
	if &FogAs(spec, 1)[0] != &spec.World().Fog.Vis[1][0] {
		t.Fatal("spectator viewing as player 1 does not get player 1's fog")
	}
	if FogAs(spec, -1)[0] != sim.FogVisible {
		t.Fatal("spectator default fog not all visible")
	}
	if asP1.Players[0].Ore != sim.StartOre {
		t.Fatal("spectator lost sight of other players' ore")
	}
	p0 := playing(t, 0)
	if v := BuildStateAs(p0, 1); v.ViewAs != 0 || &FogAs(p0, 1)[0] != &p0.World().Fog.Vis[0][0] {
		t.Fatal("a player switched perspective")
	}
	for _, bad := range []int{9, 2, -5} {
		if BuildStateAs(spec, bad).ViewAs != -1 {
			t.Fatalf("out-of-range perspective %d not clamped to all", bad)
		}
	}
	if v := BuildStateAs(session.New(session.Options{}), 1); v.ViewAs != -1 {
		t.Fatalf("viewAs %d before the match started", v.ViewAs)
	}
}

func TestReplayState(t *testing.T) {
	r := replay.Replay{Seed: 4, TickRate: 10, Names: []string{"a", "b", "c"}}
	for i := uint32(0); i < 40; i++ {
		r.Bundles = append(r.Bundles, protocol.Bundle{Tick: i})
	}
	p := replay.NewPlayer(r)
	p.Seek(25)
	v := BuildReplayState(p, -1)
	if v.Phase != "replay" || v.Tick != 25 || v.Replay.Length != 40 || len(v.Players) != 3 || v.Players[2].Name != "c" {
		t.Fatalf("%+v", v)
	}
	all := len(v.Entities)
	if as := BuildReplayState(p, 2); as.ViewAs != 2 || len(as.Entities) >= all {
		t.Fatal("perspective not applied in replay")
	}
	if BuildReplayState(p, 7).ViewAs != -1 {
		t.Fatal("bad perspective not clamped")
	}
	var got StateView
	if err := json.Unmarshal(v.AppendJSON(nil), &got); err != nil || got.Replay == nil || got.Replay.Length != 40 {
		t.Fatalf("replay JSON: %v %+v", err, got.Replay)
	}
	if len(ReplayFog(p, -1)) != sim.MapSize*sim.MapSize {
		t.Fatal("fog size")
	}
}

func replayBytes(ticks int) []byte {
	r := replay.Replay{Seed: 3, TickRate: sim.TickRate, Names: []string{"a", "b"}}
	for i := 0; i < ticks; i++ {
		r.Bundles = append(r.Bundles, protocol.Bundle{Tick: uint32(i)})
	}
	r.Seal()
	return r.Encode()
}

func TestAPIReplayMode(t *testing.T) {
	a := NewAPI()
	if a.ReplayStep(5) != 0 || a.ReplaySeek(5) != 0 {
		t.Fatal("replay calls did something outside replay mode")
	}
	if err := a.LoadReplay(make([]byte, MaxReplayBytes+1)); err != ErrBadArgs {
		t.Fatalf("oversize replay: err %v", err)
	}
	if err := a.LoadReplay([]byte("garbage")); err == nil || a.RP != nil {
		t.Fatalf("garbage replay: err %v", err)
	}
	if err := a.LoadReplay(replayBytes(700)); err != nil {
		t.Fatal(err)
	}
	if n := a.ReplayStep(1000); n != MaxAdvancePerCall {
		t.Fatalf("replayStep ran %d", n)
	}
	if a.ReplayStep(-3) != 0 {
		t.Fatal("negative step ran ticks")
	}
	if left := a.ReplaySeek(650); left != 650-MaxAdvancePerCall-MaxSeekPerCall || a.RP.Tick() != MaxAdvancePerCall+MaxSeekPerCall {
		t.Fatalf("seek left %d at tick %d", left, a.RP.Tick())
	}
	for a.ReplaySeek(650) != 0 {
	}
	if a.RP.Tick() != 650 {
		t.Fatalf("seek ended at %d", a.RP.Tick())
	}
	v := BuildReplayState(a.RP, 1)
	if v.Hash != "" {
		t.Fatal("replay view hashes the world on every state() call")
	}
	if v.Phase != "replay" || v.ViewAs != 1 || v.Replay == nil || v.Replay.Length != 700 || v.Tick != 650 {
		t.Fatalf("replay state %+v", v)
	}
	if v.Players[0].Ore != sim.StartOre || v.Players[1].Ore != sim.StartOre || v.Players[0].Name != "a" {
		t.Fatalf("replay players %+v", v.Players)
	}
	for _, bad := range []int{2, 9, -2} {
		if BuildReplayState(a.RP, bad).ViewAs != -1 {
			t.Fatalf("perspective %d not clamped", bad)
		}
	}
	if &ReplayFog(a.RP, 1)[0] != &a.RP.World().Fog.Vis[1][0] || ReplayFog(a.RP, -1)[0] != sim.FogVisible {
		t.Fatal("replay fog perspective wrong")
	}
	var got StateView
	if err := json.Unmarshal(v.AppendJSON(nil), &got); err != nil || got.Replay == nil || got.Replay.Length != 700 {
		t.Fatalf("replay JSON: %v %+v", err, got.Replay)
	}
	if err := a.Join("r", "n", 2, "", false, 0); err != nil || a.RP != nil {
		t.Fatalf("join did not leave replay mode: %v", err)
	}
}
