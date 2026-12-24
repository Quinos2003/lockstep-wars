package sim

import (
	"bytes"
	"testing"
)

// Command bytes arrive from other players through the relay, so decoding
// must never panic, and anything accepted must be canonical: re-encoding
// gives back exactly the input bytes.
func FuzzDecodeCommand(f *testing.F) {
	f.Add(Command{Kind: CmdMove, Units: []EntityID{1, 2}, X: 3, Y: 4}.Encode())
	f.Add(Command{Kind: CmdBuild, Units: []EntityID{9}, Build: KindFoundry, X: -1, Y: 1 << 30}.Encode())
	tooMany := make([]EntityID, MaxCmdUnits+1)
	f.Add(Command{Kind: CmdStop, Units: tooMany}.Encode())
	f.Add([]byte{})
	f.Add([]byte{byte(CmdStop), 0xff, 0xff})
	f.Fuzz(func(t *testing.T, b []byte) {
		c, err := DecodeCommand(b)
		if err != nil {
			return
		}
		if len(c.Units) > MaxCmdUnits {
			t.Fatalf("decoded %d units", len(c.Units))
		}
		if !bytes.Equal(c.Encode(), b) {
			t.Fatalf("not canonical: % x", b)
		}
		// applying it to a world must not panic either
		w := New(1, 2)
		w.Step([]Input{{Player: 0, Data: b}})
	})
}
