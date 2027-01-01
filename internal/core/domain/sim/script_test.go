package sim

import (
	"os"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/codec"
)

// stateHash is a test-local digest of every field that drives the sim. The
// canonical state encoding arrives with the state package; until then this
// pins behaviour.
func stateHash(w *World) uint64 {
	var b codec.W
	b.U32(w.Tick)
	b.U64(w.RNG.State)
	b.U32(uint32(w.NextID))
	for _, p := range w.Players {
		b.I32(p.Ore)
		b.Bool(p.Alive)
	}
	for _, e := range w.Entities {
		b.U32(uint32(e.ID))
		b.U8(uint8(e.Owner))
		b.U8(uint8(e.Kind))
		b.I64(int64(e.Pos.X))
		b.I64(int64(e.Pos.Y))
		b.I32(e.HP)
		b.I32(e.Origin.X)
		b.I32(e.Origin.Y)
		b.U8(uint8(e.Order))
		b.U32(uint32(e.Target))
		b.I32(e.Goal.X)
		b.I32(e.Goal.Y)
		b.U8(uint8(e.BuildKind))
		b.U8(e.Phase)
		b.U32(uint32(len(e.Path)))
		for _, i := range e.Path {
			b.I32(i)
		}
		b.Bool(e.Pathed)
		b.I32(e.Repath)
		b.I32(e.Cooldown)
		b.I32(e.Carry)
		b.I32(e.Work)
		b.Bool(e.Auto)
		b.I32(e.Progress)
		b.U32(uint32(len(e.Queue)))
		for _, k := range e.Queue {
			b.U8(uint8(k))
		}
		b.I32(e.QueueProgress)
		b.I32(e.Amount)
	}
	return fnv64(b.B)
}

func owned(w *World, p PlayerID, k Kind) []EntityID {
	var out []EntityID
	for _, e := range w.Entities {
		if e.Owner == p && e.Kind == k && e.HP > 0 {
			out = append(out, e.ID)
		}
	}
	return out
}

// scriptInputs plays a fixed two-player game that uses every command kind.
func scriptInputs(w *World) []Input {
	var in []Input
	for p := PlayerID(0); p < 2; p++ {
		if !w.Players[p].Alive {
			continue
		}
		hubs := owned(w, p, KindHub)
		drones := owned(w, p, KindDrone)
		var seq uint32
		add := func(c Command) {
			in = append(in, cmd(p, seq, c))
			seq++
		}
		switch {
		case w.Tick == 0:
			for _, d := range drones {
				if ore := w.nearestOwn(w.Entity(d), KindOre, Neutral, OreSearchDist); ore != nil {
					add(Command{Kind: CmdGather, Units: []EntityID{d}, Target: ore.ID})
				}
			}
		case w.Tick == 1 && len(hubs) > 0:
			add(Command{Kind: CmdTrain, Units: hubs[:1], Build: KindDrone})
			add(Command{Kind: CmdTrain, Units: hubs[:1], Build: KindDrone})
		case w.Tick == 250 && len(hubs) > 0 && len(drones) > 0:
			o := w.Entity(hubs[0]).Origin
			x := o.X + 6
			if p == 1 {
				x = o.X - 5
			}
			add(Command{Kind: CmdBuild, Units: drones[:1], Build: KindFoundry, X: x, Y: o.Y})
		case w.Tick%100 == 0 && w.Tick >= 700 && w.Tick < 1300:
			for _, f := range owned(w, p, KindFoundry) {
				add(Command{Kind: CmdTrain, Units: []EntityID{f}, Build: KindWarden})
				add(Command{Kind: CmdTrain, Units: []EntityID{f}, Build: KindSpark})
			}
		case w.Tick == 1400:
			enemy := owned(w, 1-p, KindHub)
			army := append(owned(w, p, KindWarden), owned(w, p, KindSpark)...)
			if len(enemy) > 0 && len(army) > 0 {
				add(Command{Kind: CmdAttack, Units: army, Target: enemy[0]})
			}
		case w.Tick == 1600 && len(drones) > 1:
			add(Command{Kind: CmdStop, Units: drones[:1]})
			add(Command{Kind: CmdMove, Units: drones[1:2], X: 24, Y: 24})
		}
	}
	return in
}

// canonicalAt2000 pins World.Hash, the value peers compare, at the end of
// the scripted game.
const canonicalAt2000 = 0xca7f55ff0a45ba8e

// TestScriptedGameCharacterization is not independent: the hashes were
// recorded from this implementation. It flags any behaviour change, and it
// runs under GOOS=js GOARCH=wasm to show the browser build agrees:
//
//	PATH="$PATH:$(go env GOROOT)/lib/wasm" GOOS=js GOARCH=wasm go test ./internal/core/domain/...
func TestScriptedGameCharacterization(t *testing.T) {
	w := New(3, 2)
	want := map[uint32]uint64{
		1:    0xf0c9498a7f8f85e3,
		100:  0x00ea536516feb14a,
		500:  0xeeed6ddd210baafb,
		2000: 0x8df2a155e252d055,
	}
	got := map[uint32]uint64{}
	for w.Tick < 2000 {
		w.Step(scriptInputs(w))
		switch w.Tick {
		case 1, 100, 500, 2000:
			got[w.Tick] = stateHash(w)
		}
	}
	if os.Getenv("SIM_PRINT_HASHES") != "" {
		t.Logf("hashes %#x", got)
		t.Logf("foundries %d/%d wardens %d/%d sparks %d/%d ore %d/%d alive %v/%v",
			countKind(w, 0, KindFoundry), countKind(w, 1, KindFoundry),
			countKind(w, 0, KindWarden), countKind(w, 1, KindWarden),
			countKind(w, 0, KindSpark), countKind(w, 1, KindSpark),
			w.Players[0].Ore, w.Players[1].Ore, w.Players[0].Alive, w.Players[1].Alive)
	}
	if os.Getenv("SIM_PRINT_HASHES") != "" {
		t.Logf("canonical %#x", w.Hash())
	}
	if h := w.Hash(); h != canonicalAt2000 {
		t.Errorf("canonical hash at 2000: %#x, want %#x", h, uint64(canonicalAt2000))
	}
	for tick, h := range want {
		if got[tick] != h {
			t.Errorf("tick %d: hash %#x, want %#x", tick, got[tick], h)
		}
	}
}
