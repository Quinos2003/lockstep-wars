package wasmjs

import (
	"encoding/json"
	"reflect"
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
	many := make([]uint32, 100)
	if c, _ := ToCommand(CommandArgs{Kind: "stop", Units: many}); len(c.Units) != sim.MaxCmdUnits {
		t.Fatal("unit list not capped")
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

func TestSpectatorCanViewAsAPlayerButPlayersCannot(t *testing.T) {
	spec := playing(t, protocol.Spectator)
	asP1 := BuildStateAs(spec, 1)
	if asP1.ViewAs != 1 {
		t.Fatalf("viewAs %d", asP1.ViewAs)
	}
	for _, e := range asP1.Entities {
		if e.Owner == 0 {
			t.Fatal("player 0 visible from player 1's start position")
		}
	}
	if FogAs(spec, 1)[0] == sim.FogVisible && FogAs(spec, -1)[0] != sim.FogVisible {
		t.Fatal("fog perspective mixed up")
	}
	p0 := playing(t, 0)
	if v := BuildStateAs(p0, 1); v.ViewAs != 0 {
		t.Fatal("a player switched perspective")
	}
	if BuildStateAs(spec, 9).ViewAs != -1 {
		t.Fatal("out-of-range perspective not clamped to all")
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
