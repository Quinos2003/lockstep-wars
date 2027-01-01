//go:build js && wasm

package wasmjs

import (
	"strings"
	"syscall/js"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/protocol"
	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

// Bad arguments from JavaScript come back as error text and leave the Go
// program running; a panic in a callback would end it for good.
func TestBridgeSurvivesBadArguments(t *testing.T) {
	Install()
	lsw := js.Global().Get("lsw")
	cases := []struct {
		fn   string
		args []any
	}{
		{"join", []any{"room"}},
		{"join", []any{"r", "n", "4", "", false, 0}},
		{"join", []any{"r", "n", 2.5, "", false, 0}},
		{"join", []any{"r", "n", 300, "", false, 0}},
		{"join", []any{"r", "n", 2, "", false, -1}},
		{"onFrame", []any{nil}},
		{"onFrame", []any{"not bytes"}},
		{"advance", nil},
		{"advance", []any{"many"}},
		{"issue", []any{42}},
		{"issue", []any{"{not json"}},
		{"issue", nil},
		{"viewAs", nil},
		{"loadReplay", nil},
		{"loadReplay", []any{"not bytes"}},
		{"replayStep", []any{"many"}},
		{"replaySeek", []any{1.5}},
		{"viewAs", []any{"1"}},
		{"viewAs", []any{0.5}},
	}
	for _, c := range cases {
		got := lsw.Call(c.fn, c.args...)
		if got.Type() != js.TypeString || got.String() == "" {
			t.Errorf("%s%v: got %v, want error text", c.fn, c.args, got)
		}
	}
	// Still alive: a valid join works afterwards.
	if got := lsw.Call("join", "r", "n", 2, "", false, 0); got.String() != "" {
		t.Fatalf("valid join after bad calls: %q", got.String())
	}
	if got := lsw.Call("pending"); got.Int() != 0 {
		t.Fatalf("pending %v", got)
	}
	if s := lsw.Call("state").String(); !strings.Contains(s, `"phase":"connecting"`) {
		t.Fatalf("state %s", s)
	}
}

func tooMany() []any {
	u := make([]any, sim.MaxUnits+1)
	for i := range u {
		u[i] = i + 1
	}
	return u
}

// A valid command object goes out as inputs; optional fields may be left
// out.
func TestBridgeIssuesCommandObjects(t *testing.T) {
	Install()
	lsw := js.Global().Get("lsw")
	if got := lsw.Call("join", "r", "n", 2, "", false, 0); got.String() != "" {
		t.Fatal(got.String())
	}
	lsw.Call("takeOutbox")
	for _, f := range [][]byte{
		protocol.Encode(protocol.Welcome{Slot: 0, Token: "x", InputDelay: 3, TickRate: 10, Players: 2}),
		protocol.Encode(protocol.Start{Seed: 3, Names: []string{"a", "b"}}),
	} {
		arr := js.Global().Get("Uint8Array").New(len(f))
		js.CopyBytesToJS(arr, f)
		if got := lsw.Call("onFrame", arr); got.String() != "" {
			t.Fatal(got.String())
		}
	}
	units := make([]any, 150)
	for i := range units {
		units[i] = i + 1
	}
	if got := lsw.Call("issue", map[string]any{"kind": "stop", "units": units}); got.String() != "" {
		t.Fatalf("valid issue: %q", got.String())
	}
	if n := lsw.Call("takeOutbox").Length(); n != 3 {
		t.Fatalf("%d inputs for 150 units, want 3 chunks", n)
	}
	// Malformed objects are refused by the bridge itself, on a session that
	// would otherwise accept the order, and send nothing.
	for _, bad := range []map[string]any{
		{"kind": 7, "units": []any{1}},
		{"kind": "stop", "units": []any{1}, "build": false},
		{"kind": "stop", "units": "1,2"},
		{"kind": "stop", "units": map[string]any{"length": 1, "0": 1}},
		{"kind": "stop", "units": []any{1, 2.5}},
		{"kind": "stop", "units": []any{-1}},
		{"kind": "move", "units": []any{1}, "x": 1e12},
		{"kind": "move", "units": []any{1}, "y": 0.5},
		{"kind": "attack", "units": []any{1}, "target": "3"},
		{"kind": "stop", "units": tooMany()},
	} {
		got := lsw.Call("issue", bad).String()
		if !strings.HasPrefix(got, "bad command") {
			t.Errorf("issue(%v) = %q, want a bad command error", bad, got)
		}
		if n := lsw.Call("takeOutbox").Length(); n != 0 {
			t.Errorf("issue(%v) sent %d inputs", bad, n)
		}
	}
}
