package replay

import (
	"strings"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim/simbot"
)

func record(seed uint64, players, ticks int) (Replay, []uint64) {
	log := simbot.Record(seed, players, ticks)
	r := Replay{Seed: seed, TickRate: sim.TickRate}
	for p := 0; p < players; p++ {
		r.Names = append(r.Names, "p"+string(rune('0'+p)))
	}
	w := sim.New(seed, players)
	var hashes []uint64
	for t, in := range log {
		b := protocol.Bundle{Tick: uint32(t)}
		for _, i := range in {
			b.Inputs = append(b.Inputs, protocol.BundleInput{Player: uint8(i.Player), Seq: i.Seq, Data: i.Data})
		}
		r.Bundles = append(r.Bundles, b)
		w.Step(append([]sim.Input(nil), in...))
		hashes = append(hashes, w.Hash())
	}
	return r, hashes
}

// A replay written to bytes and read back must reproduce the live match
// hash-for-hash on every tick.
func TestReplayRoundTrip(t *testing.T) {
	r, live := record(31, 3, 1200)
	data := r.Encode()
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	var replayed []uint64
	got.Play(func(w *sim.World) { replayed = append(replayed, w.Hash()) })
	if len(replayed) != len(live) {
		t.Fatalf("tick count %d vs %d", len(replayed), len(live))
	}
	if i := FirstDivergence(live, replayed); i != -1 {
		t.Fatalf("replay diverged at tick %d", i)
	}
	if string(got.Encode()) != string(data) {
		t.Fatal("re-encoding changed the bytes")
	}
	t.Logf("replay of %d ticks is %d bytes", len(r.Bundles), len(data))
}

func TestDecodeRejectsBadFiles(t *testing.T) {
	r, _ := record(1, 2, 20)
	data := r.Encode()
	for _, bad := range [][]byte{nil, []byte("XXXX"), data[:len(data)-1], append(append([]byte(nil), data...), 0)} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("accepted bad replay of %d bytes", len(bad))
		}
	}
}

// Desync detection at the domain level: corrupt one world mid-game and the
// hash logs must first disagree exactly at that tick, with a diff naming
// the corrupted entity and field.
func TestDesyncDetectedAtFirstDivergingTick(t *testing.T) {
	const corruptAt = 137
	r, _ := record(5, 2, 300)
	var good, bad []uint64
	var goodSnap, badSnap []byte
	r.Play(func(w *sim.World) {
		good = append(good, w.Hash())
		if int(w.Tick) == corruptAt+1 {
			goodSnap = w.EncodeState()
		}
	})
	r.Play(func(w *sim.World) {
		if int(w.Tick) == corruptAt+1 {
			w.Entities[3].HP-- // the divergence
			badSnap = w.EncodeState()
		}
		bad = append(bad, w.Hash())
	})
	if got := FirstDivergence(good, bad); got != corruptAt {
		t.Fatalf("first divergence %d, want %d", got, corruptAt)
	}
	a, err := sim.DecodeSnapshot(goodSnap)
	if err != nil {
		t.Fatal(err)
	}
	b, err := sim.DecodeSnapshot(badSnap)
	if err != nil {
		t.Fatal(err)
	}
	diff := sim.Diff(a, b, "good", "bad")
	if len(diff) != 1 || !strings.Contains(diff[0], "hp: good=") {
		t.Fatalf("diff = %v", diff)
	}
}
