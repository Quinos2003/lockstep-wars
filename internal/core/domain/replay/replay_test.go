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
	r.Seal()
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

func TestProtocolAndSimAgreeOnLimits(t *testing.T) {
	if protocol.MaxPlayers != sim.MaxPlayers {
		t.Fatalf("protocol.MaxPlayers %d, sim.MaxPlayers %d", protocol.MaxPlayers, sim.MaxPlayers)
	}
	biggest := sim.Command{Kind: sim.CmdMove, Units: make([]sim.EntityID, sim.MaxCmdUnits)}.Encode()
	if len(biggest) != protocol.MaxCommandBytes {
		t.Fatalf("largest command is %d bytes, protocol.MaxCommandBytes %d", len(biggest), protocol.MaxCommandBytes)
	}
}

func TestSealRecordsCheckpoints(t *testing.T) {
	r, live := record(5, 2, 450)
	if len(r.Checkpoints) != 4 || r.Final != live[len(live)-1] {
		t.Fatalf("%d checkpoints, final %#x want %#x", len(r.Checkpoints), r.Final, live[len(live)-1])
	}
	for i, h := range r.Checkpoints {
		if want := live[(i+1)*CheckpointEvery-1]; h != want {
			t.Fatalf("checkpoint %d: %#x, want %#x", i, h, want)
		}
	}
	if tick, err := r.Verify(); err != nil || tick != -1 {
		t.Fatalf("clean replay: tick %d err %v", tick, err)
	}
}

// A replay that plays a different game reports the first checkpoint it
// misses, instead of quietly showing another match.
func TestVerifyFindsDivergence(t *testing.T) {
	r, _ := record(5, 2, 450)
	r.Checkpoints[2] ^= 1
	if tick, err := r.Verify(); err != ErrDiverged || tick != 300 {
		t.Fatalf("bad checkpoint 3: tick %d err %v", tick, err)
	}
	r, _ = record(5, 2, 450)
	r.Final ^= 1
	if tick, err := r.Verify(); err != ErrDiverged || tick != 450 {
		t.Fatalf("bad final: tick %d err %v", tick, err)
	}
	r, _ = record(5, 2, 450)
	r.Checkpoints = r.Checkpoints[:2]
	if tick, err := r.Verify(); err != ErrDiverged || tick != 300 {
		t.Fatalf("missing checkpoint: tick %d err %v", tick, err)
	}
	// Dropping every input from tick 150 on changes the game from there.
	r, _ = record(5, 2, 450)
	for i := 150; i < len(r.Bundles); i++ {
		r.Bundles[i].Inputs = nil
	}
	if tick, err := r.Verify(); err != ErrDiverged || tick != 200 {
		t.Fatalf("edited inputs: tick %d err %v", tick, err)
	}
}

func TestDecodeRejectsOtherRulesAndRates(t *testing.T) {
	r, _ := record(5, 2, 120)
	good := r.Encode()
	if _, err := Decode(good); err != nil {
		t.Fatal(err)
	}
	// Bytes after magic and file version: rules version (u16), seed (u64),
	// tick rate (u8).
	at := len(magic) + 1
	rules := append([]byte(nil), good...)
	rules[at]++
	if _, err := Decode(rules); err != ErrRulesVersion {
		t.Fatalf("other rules version: err %v", err)
	}
	rate := append([]byte(nil), good...)
	rate[at+2+8]++
	if _, err := Decode(rate); err != ErrBadReplay {
		t.Fatalf("other tick rate: err %v", err)
	}
	r.Checkpoints = append(r.Checkpoints, 1)
	if _, err := Decode(r.Encode()); err != ErrBadReplay {
		t.Fatalf("checkpoint count not matching bundles: err %v", err)
	}
}

func TestDecodeRejectsBadBundleTicks(t *testing.T) {
	for _, edit := range []struct {
		name string
		f    func(r *Replay)
	}{
		{"skipped tick", func(r *Replay) { r.Bundles[5].Tick = 6 }},
		{"repeated tick", func(r *Replay) { r.Bundles[5].Tick = 4 }},
	} {
		r, _ := record(5, 2, 20)
		edit.f(&r)
		if _, err := Decode(r.Encode()); err != ErrBadReplay {
			t.Fatalf("%s: err %v", edit.name, err)
		}
	}
}

func TestDecodeCapsBundleCount(t *testing.T) {
	// Built directly, since sealing 108,000 ticks would take minutes;
	// Decode only checks the checkpoint count, not the values.
	for _, c := range []struct {
		n  int
		ok bool
	}{{protocol.MaxMatchTicks, true}, {protocol.MaxMatchTicks + 1, false}} {
		r := Replay{Seed: 1, TickRate: sim.TickRate, Names: []string{"a", "b"}}
		r.Bundles = make([]protocol.Bundle, c.n)
		for i := range r.Bundles {
			r.Bundles[i].Tick = uint32(i)
		}
		r.Checkpoints = make([]uint64, c.n/CheckpointEvery)
		if _, err := Decode(r.Encode()); (err == nil) != c.ok {
			t.Fatalf("%d bundles: err %v", c.n, err)
		}
	}
}
