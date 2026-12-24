package sim

import (
	"bytes"
	"strings"
	"testing"
)

func TestSameSeedSameMap(t *testing.T) {
	a, b := New(5, 4), New(5, 4)
	if !bytes.Equal(a.Grid.Terrain, b.Grid.Terrain) || a.Hash() != b.Hash() {
		t.Fatal("same seed produced different worlds")
	}
	if c := New(6, 4); c.Hash() == a.Hash() {
		t.Fatal("different seeds produced identical worlds")
	}
}

func TestInputOrderIsCanonical(t *testing.T) {
	a, b := New(3, 2), New(3, 2)
	d0 := find(a, 0, KindDrone)
	d1 := find(a, 1, KindDrone)
	in := []Input{
		cmd(1, 0, Command{Kind: CmdMove, Units: []EntityID{d1.ID}, X: 20, Y: 20}),
		cmd(0, 1, Command{Kind: CmdMove, Units: []EntityID{d0.ID}, X: 10, Y: 30}),
		cmd(0, 0, Command{Kind: CmdMove, Units: []EntityID{d0.ID}, X: 30, Y: 10}),
	}
	rev := []Input{in[2], in[0], in[1]}
	a.Step(in)
	b.Step(rev)
	if a.Hash() != b.Hash() {
		t.Fatal("input arrival order changed the result")
	}
	if find(a, 0, KindDrone).Goal != (Tile{10, 30}) {
		t.Fatal("seq 1 should apply after seq 0")
	}
}

func TestSnapshotRoundTripAndDiff(t *testing.T) {
	w := New(8, 3)
	run(w, 20)
	b := w.EncodeState()
	s, err := DecodeSnapshot(b)
	if err != nil {
		t.Fatal(err)
	}
	if s.Tick != w.Tick || len(s.Entities) != len(w.Entities) {
		t.Fatal("snapshot mismatch")
	}
	if d := Diff(s, s, "a", "b"); len(d) != 0 {
		t.Fatalf("self diff not empty: %v", d)
	}
	other := s
	other.Entities = append([]Entity(nil), s.Entities...)
	other.Entities[2].HP -= 5
	other.Entities = other.Entities[:len(other.Entities)-1]
	d := Diff(s, other, "p0", "p1")
	joined := strings.Join(d, "\n")
	if !strings.Contains(joined, "hp: p0=") || !strings.Contains(joined, "missing on p1") {
		t.Fatalf("diff missing expected lines:\n%s", joined)
	}
	if _, err := DecodeSnapshot(b[:len(b)-3]); err == nil {
		t.Fatal("truncated snapshot accepted")
	}
}

func TestGarbageInputDoesNotChangeState(t *testing.T) {
	w := New(1, 2)
	ref := New(1, 2)
	w.Step([]Input{{Player: 0, Data: []byte{0xff, 0xff}}, {Player: 9, Data: Command{Kind: CmdStop}.Encode()}})
	ref.Step(nil)
	if w.Hash() != ref.Hash() {
		t.Fatal("garbage input changed state")
	}
}
