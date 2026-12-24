//go:build js && wasm

package wasmjs

import (
	"syscall/js"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/replay"
	"github.com/Quinos2003/lockstep-wars/internal/core/service/session"
)

// Bridge exposes one session to JavaScript as the global object `lsw`.
type Bridge struct {
	s      *session.Session
	viewAs int            // spectator perspective, -1 = everything
	rp     *replay.Player // set in replay mode
	funcs  []js.Func
}

// jsonString hands a hand-written JSON document to JS as a string.
func jsonString(b []byte) js.Value { return js.ValueOf(string(b)) }

func bytesToJS(b []byte) js.Value {
	arr := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(arr, b)
	return arr
}

// Install registers the `lsw` global. Call once from main.
func Install() *Bridge {
	b := &Bridge{s: session.New(session.Options{}), viewAs: -1}
	api := js.Global().Get("Object").New()
	reg := func(name string, f func(args []js.Value) any) {
		fn := js.FuncOf(func(this js.Value, args []js.Value) any { return f(args) })
		b.funcs = append(b.funcs, fn)
		api.Set(name, fn)
	}

	// join(room, name, players, token, spectate, injectDesyncAt)
	reg("join", func(a []js.Value) any {
		b.s = session.New(session.Options{InjectDesyncAt: uint32(a[5].Int())})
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
	// issue({kind, units, target, x, y, build}) -> "" or error text
	reg("issue", func(a []js.Value) any {
		o := a[0]
		str := func(k string) string {
			if v := o.Get(k); v.Type() == js.TypeString {
				return v.String()
			}
			return ""
		}
		num := func(k string) int {
			if v := o.Get(k); v.Type() == js.TypeNumber {
				return v.Int()
			}
			return 0
		}
		args := CommandArgs{Kind: str("kind"), Build: str("build"), Target: uint32(num("target")),
			X: int32(num("x")), Y: int32(num("y"))}
		if u := o.Get("units"); u.Type() == js.TypeObject {
			n := u.Length()
			if n > 64 {
				n = 64
			}
			for i := 0; i < n; i++ {
				args.Units = append(args.Units, uint32(u.Index(i).Int()))
			}
		}
		c, err := ToCommand(args)
		if err != nil {
			return err.Error()
		}
		b.s.Issue(c)
		return ""
	})
	reg("state", func([]js.Value) any {
		if b.rp != nil {
			return jsonString(BuildReplayState(b.rp, b.viewAs).AppendJSON(nil))
		}
		return jsonString(BuildStateAs(b.s, b.viewAs).AppendJSON(nil))
	})
	// loadReplay(Uint8Array) -> "" or error text; switches to replay mode
	reg("loadReplay", func(a []js.Value) any {
		buf := make([]byte, a[0].Get("length").Int())
		js.CopyBytesToGo(buf, a[0])
		r, err := replay.Decode(buf)
		if err != nil {
			return err.Error()
		}
		b.rp = replay.NewPlayer(r)
		b.viewAs = -1
		return ""
	})
	reg("replayStep", func(a []js.Value) any {
		if b.rp == nil {
			return 0
		}
		return b.rp.Step(a[0].Int())
	})
	reg("replaySeek", func(a []js.Value) any {
		if b.rp != nil {
			b.rp.Seek(a[0].Int())
		}
		return nil
	})
	// viewAs(player) picks a spectator's perspective; -1 shows everything.
	reg("viewAs", func(a []js.Value) any { b.viewAs = a[0].Int(); return nil })
	reg("map", func([]js.Value) any {
		if b.rp != nil {
			return jsonString(BuildMap(b.rp.World()).AppendJSON(nil))
		}
		if w := b.s.World(); w != nil {
			return jsonString(BuildMap(w).AppendJSON(nil))
		}
		return js.Null()
	})
	reg("fog", func([]js.Value) any {
		var f []uint8
		if b.rp != nil {
			f = ReplayFog(b.rp, b.viewAs)
		} else {
			f = FogAs(b.s, b.viewAs)
		}
		if f == nil {
			return js.Null()
		}
		return bytesToJS(f)
	})
	reg("pending", func([]js.Value) any { return b.s.Pending() })

	js.Global().Set("lsw", api)
	return b
}
