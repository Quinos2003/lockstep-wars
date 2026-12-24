package wasmjs

import (
	"encoding/json"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

func TestParseCommand(t *testing.T) {
	c, err := ParseCommand(`{"kind":"build","units":[4],"x":10,"y":12,"build":"foundry"}`)
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != sim.CmdBuild || c.Units[0] != 4 || c.X != 10 || c.Build != sim.KindFoundry {
		t.Fatalf("%+v", c)
	}
	for _, bad := range []string{`{"kind":"fly"}`, `{"kind":"train","build":"dragon"}`, `nope`} {
		if _, err := ParseCommand(bad); err == nil {
			t.Errorf("accepted %s", bad)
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
	if _, err := json.Marshal(v); err != nil {
		t.Fatal(err)
	}
	m, _ := json.Marshal(BuildMap(s.World()))
	if len(m) < sim.MapSize*sim.MapSize {
		t.Fatal("terrain not encoded as a number array")
	}
}
