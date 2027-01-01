//go:build js && wasm

package wasmjs

import (
	"strings"
	"syscall/js"
	"testing"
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
