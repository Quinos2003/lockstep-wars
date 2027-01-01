//go:build js && wasm

package wasmjs

import (
	"encoding/json"
	"fmt"
	"math"
	"syscall/js"
)

// Bridge exposes one session to JavaScript as the global object `lsw`. It
// only converts js.Values: argument rules and behaviour live in API, which
// is tested on the host.
type Bridge struct {
	api   *API
	funcs []js.Func
}

func toJSON(v any) js.Value {
	b, err := json.Marshal(v)
	if err != nil {
		return js.ValueOf("{}")
	}
	return js.ValueOf(string(b))
}

func bytesToJS(b []byte) js.Value {
	arr := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(arr, b)
	return arr
}

// badArgs describes arguments that do not match the expected JS types.
// Numbers must also be integers that fit an int32, so narrowing later is
// exact; API checks the narrower ranges.
func badArgs(a []js.Value, want ...js.Type) string {
	if len(a) != len(want) {
		return fmt.Sprintf("bad arguments: want %d, got %d", len(want), len(a))
	}
	for i, t := range want {
		if a[i].Type() != t {
			return fmt.Sprintf("bad argument %d: want %v, got %v", i, t, a[i].Type())
		}
		if t == js.TypeNumber {
			f := a[i].Float()
			if f != math.Trunc(f) || f < math.MinInt32 || f > math.MaxInt32 {
				return fmt.Sprintf("bad argument %d: want an integer", i)
			}
		}
	}
	return ""
}

func isUint8Array(v js.Value) bool {
	return v.Type() == js.TypeObject && v.InstanceOf(js.Global().Get("Uint8Array"))
}

// Install registers the `lsw` global. Call once from main.
//
// A panic inside a syscall/js callback ends the Go program and every later
// call fails, so each callback recovers and returns "internal error: ..."
// as text, the same convention as the functions that report errors.
func Install() *Bridge {
	b := &Bridge{api: NewAPI()}
	api := js.Global().Get("Object").New()
	reg := func(name string, f func(args []js.Value) any) {
		fn := js.FuncOf(func(this js.Value, args []js.Value) (out any) {
			defer func() {
				if p := recover(); p != nil {
					out = fmt.Sprintf("internal error in %s: %v", name, p)
				}
			}()
			return f(args)
		})
		b.funcs = append(b.funcs, fn)
		api.Set(name, fn)
	}
	errText := func(err error) any {
		if err != nil {
			return err.Error()
		}
		return ""
	}

	// join(room, name, players, token, spectate, debugCorruptAtTick) -> "" or error text
	reg("join", func(a []js.Value) any {
		if msg := badArgs(a, js.TypeString, js.TypeString, js.TypeNumber, js.TypeString, js.TypeBoolean, js.TypeNumber); msg != "" {
			return msg
		}
		return errText(b.api.Join(a[0].String(), a[1].String(), a[2].Int(), a[3].String(), a[4].Bool(), a[5].Int()))
	})
	// onFrame(Uint8Array) -> "" or error text
	reg("onFrame", func(a []js.Value) any {
		if len(a) != 1 || !isUint8Array(a[0]) {
			return "bad arguments: want one Uint8Array"
		}
		buf := make([]byte, a[0].Get("length").Int())
		js.CopyBytesToGo(buf, a[0])
		return errText(b.api.S.HandleFrame(buf))
	})
	// takeOutbox() -> Array<Uint8Array>
	reg("takeOutbox", func([]js.Value) any {
		out := b.api.S.TakeOutbox()
		arr := js.Global().Get("Array").New(len(out))
		for i, f := range out {
			arr.SetIndex(i, bytesToJS(f))
		}
		return arr
	})
	// advance(max) -> ticks run, at most MaxAdvancePerCall
	reg("advance", func(a []js.Value) any {
		if msg := badArgs(a, js.TypeNumber); msg != "" {
			return msg
		}
		return b.api.Advance(a[0].Int())
	})
	// issue(json) -> "" or error text
	reg("issue", func(a []js.Value) any {
		if msg := badArgs(a, js.TypeString); msg != "" {
			return msg
		}
		return errText(b.api.Issue(a[0].String()))
	})
	reg("state", func([]js.Value) any { return toJSON(BuildState(b.api.S)) })
	reg("map", func([]js.Value) any {
		if w := b.api.S.World(); w != nil {
			return toJSON(BuildMap(w))
		}
		return js.Null()
	})
	reg("fog", func([]js.Value) any {
		f := Fog(b.api.S)
		if f == nil {
			return js.Null()
		}
		return bytesToJS(f)
	})
	reg("pending", func([]js.Value) any { return b.api.S.Pending() })

	js.Global().Set("lsw", api)
	return b
}
