package protocol

import (
	"reflect"
	"testing"
)

func TestRoundTripAllMessages(t *testing.T) {
	b := Bundle{Tick: 9, Inputs: []BundleInput{{Player: 1, Seq: 2, Data: []byte{3, 4}}, {Player: 0, Seq: 0, Data: []byte{}}}}
	msgs := []Message{
		Hello{Room: "demo", Name: "ana", Players: 4, Token: "t", Spectate: true},
		Welcome{Slot: 2, Token: "abc", InputDelay: 3, TickRate: 10, Players: 4},
		Start{Seed: 77, Names: []string{"a", "b"}},
		Input{Tick: 5, Seq: 1, Data: []byte{1, 2, 3}},
		b,
		Hash{Tick: 4, Hash: 0xdeadbeefcafe},
		SnapshotRequest{Tick: 12},
		Snapshot{Tick: 12, Data: []byte{9, 9}},
		DesyncReport{Tick: 12, Lines: []string{"x", "y"}},
		Catchup{Bundles: []Bundle{b, {Tick: 10}}},
		Error{Text: "nope"},
		Checkpoint{Tick: 299, Data: []byte{1, 2, 3}},
		Delay{Ticks: 5},
	}
	for _, m := range msgs {
		got, err := Decode(Encode(m))
		if err != nil {
			t.Fatalf("%T: %v", m, err)
		}
		if !reflect.DeepEqual(normalize(got), normalize(m)) {
			t.Fatalf("%T: got %+v want %+v", m, got, m)
		}
	}
}

// normalize treats nil and empty byte slices as equal.
func normalize(m Message) Message {
	fix := func(in []BundleInput) {
		for i := range in {
			if len(in[i].Data) == 0 {
				in[i].Data = nil
			}
		}
	}
	switch v := m.(type) {
	case Bundle:
		fix(v.Inputs)
		return v
	case Catchup:
		for _, b := range v.Bundles {
			fix(b.Inputs)
		}
		return v
	}
	return m
}

func TestDecodeRejectsGarbage(t *testing.T) {
	bad := [][]byte{
		nil,
		{0},
		{200},
		{byte(TypeHash), 1, 2},
		append(Encode(Hash{Tick: 1}), 0),
		Encode(Input{Data: make([]byte, MaxCommandBytes+1)}),
	}
	for _, b := range bad {
		if _, err := Decode(b); err == nil {
			t.Errorf("accepted % x", b)
		}
	}
}
