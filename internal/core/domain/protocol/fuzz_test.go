package protocol

import (
	"reflect"
	"testing"
)

// Every frame from the network goes through Decode first. It must never
// panic, and whatever it accepts must survive an encode/decode round trip.
func FuzzDecode(f *testing.F) {
	for _, m := range []Message{
		Hello{Room: "r", Name: "n", Players: 2},
		Input{Tick: 1, Seq: 2, Data: []byte{1}},
		Bundle{Tick: 3, Inputs: []BundleInput{{Player: 1, Data: []byte{2}}}},
		Catchup{Bundles: []Bundle{{Tick: 0}, {Tick: 1}}},
		DesyncReport{Tick: 1, Lines: []string{"a"}},
		Snapshot{Tick: 1, Data: []byte{9}},
		Start{Seed: 1, Names: []string{"a", "b"}},
	} {
		f.Add(Encode(m))
	}
	f.Add([]byte{byte(TypeCatchup), 0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := Decode(b)
		if err != nil {
			return
		}
		again, err := Decode(Encode(m))
		if err != nil {
			t.Fatalf("re-encoded %T does not decode: %v", m, err)
		}
		if !reflect.DeepEqual(normalize(again), normalize(m)) {
			t.Fatalf("round trip changed %T", m)
		}
	})
}
