//go:build js && wasm

package wasmjs

import (
	"encoding/json"
	"syscall/js"

	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

// Bridge exposes one session to JavaScript as the global object `lsw`.
type Bridge struct {
	s     *session.Session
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

// Install registers the `lsw` global. Call once from main.
func Install() *Bridge {
	b := &Bridge{s: session.New(session.Options{})}
	api := js.Global().Get("Object").New()
	reg := func(name string, f func(args []js.Value) any) {
		fn := js.FuncOf(func(this js.Value, args []js.Value) any { return f(args) })
		b.funcs = append(b.funcs, fn)
		api.Set(name, fn)
	}

	// join(room, name, players, token, spectate, debugCorruptAtTick)
	reg("join", func(a []js.Value) any {
		b.s = session.New(session.Options{DebugCorruptAtTick: uint32(a[5].Int())})
		b.s.Join(a[0].String(), a[1].String(), uint8(a[2].Int()), a[3].String(), a[4].Bool())
		return nil
	})
	// onFrame(Uint8Array) -> "" or error text
	reg("onFrame", func(a []js.Value) any {
		buf := make([]byte, a[0].Get("length").Int())
		js.CopyBytesToGo(buf, a[0])
		if err := b.s.HandleFrame(buf); err != nil {
			return err.Error()
		}
		return ""
	})
	// takeOutbox() -> Array<Uint8Array>
	reg("takeOutbox", func([]js.Value) any {
		out := b.s.TakeOutbox()
		arr := js.Global().Get("Array").New(len(out))
		for i, f := range out {
			arr.SetIndex(i, bytesToJS(f))
		}
		return arr
	})
	// advance(max) -> ticks run
	reg("advance", func(a []js.Value) any { return b.s.Advance(a[0].Int()) })
	// issue(json) -> "" or error text
	reg("issue", func(a []js.Value) any {
		c, err := ParseCommand(a[0].String())
		if err != nil {
			return err.Error()
		}
		if err := b.s.Issue(c); err != nil {
			return err.Error() // the UI must not show a command that was dropped
		}
		return ""
	})
	reg("state", func([]js.Value) any { return toJSON(BuildState(b.s)) })
	reg("map", func([]js.Value) any {
		if w := b.s.World(); w != nil {
			return toJSON(BuildMap(w))
		}
		return js.Null()
	})
	reg("fog", func([]js.Value) any {
		f := Fog(b.s)
		if f == nil {
			return js.Null()
		}
		return bytesToJS(f)
	})
	reg("pending", func([]js.Value) any { return b.s.Pending() })

	js.Global().Set("lsw", api)
	return b
}
