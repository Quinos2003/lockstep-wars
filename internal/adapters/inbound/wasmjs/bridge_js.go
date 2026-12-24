//go:build js && wasm

package wasmjs

import (
	"math"
	"strconv"
	"syscall/js"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/sim"
)

// Bridge exposes one session to JavaScript as the global object `lsw`. It
// only converts js.Values: argument rules and behaviour live in API, which
// is tested on the host. fmt and encoding/json are kept out (they double
// the WASM size; see archtest), so text is built with strconv.
type Bridge struct {
	api    *API
	viewAs int // spectator perspective, -1 = everything
	funcs  []js.Func
}

// jsonString hands a hand-written JSON document to JS as a string.
func jsonString(b []byte) js.Value { return js.ValueOf(string(b)) }

func bytesToJS(b []byte) js.Value {
	arr := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(arr, b)
	return arr
}

// isInt reports whether v is a JS number holding an integer in [lo, hi].
func isInt(v js.Value, lo, hi float64) bool {
	if v.Type() != js.TypeNumber {
		return false
	}
	f := v.Float()
	return f == math.Trunc(f) && f >= lo && f <= hi
}

// badArgs describes arguments that do not match the expected JS types.
// Numbers must also be integers that fit an int32, so narrowing later is
// exact; API checks the narrower ranges.
func badArgs(a []js.Value, want ...js.Type) string {
	if len(a) != len(want) {
		return "bad arguments: want " + strconv.Itoa(len(want)) + ", got " + strconv.Itoa(len(a))
	}
	for i, t := range want {
		if a[i].Type() != t {
			return "bad argument " + strconv.Itoa(i) + ": want " + t.String() + ", got " + a[i].Type().String()
		}
		if t == js.TypeNumber && !isInt(a[i], math.MinInt32, math.MaxInt32) {
			return "bad argument " + strconv.Itoa(i) + ": want an integer"
		}
	}
	return ""
}

func isUint8Array(v js.Value) bool {
	return v.Type() == js.TypeObject && v.InstanceOf(js.Global().Get("Uint8Array"))
}

// commandArgs reads {kind, units, target, x, y, build} from a JS object.
// Missing fields take their zero value; a field of the wrong type, a
// non-integer or out-of-range number, or more than sim.MaxUnits units is
// an error, never silently coerced.
func commandArgs(o js.Value) (CommandArgs, string) {
	var c CommandArgs
	if o.Type() != js.TypeObject {
		return c, "bad argument: want a command object"
	}
	str := func(k string, dst *string) string {
		switch v := o.Get(k); v.Type() {
		case js.TypeUndefined:
		case js.TypeString:
			*dst = v.String()
		default:
			return "bad command: " + k + " must be a string"
		}
		return ""
	}
	num := func(k string, lo, hi float64) (int64, string) {
		v := o.Get(k)
		if v.Type() == js.TypeUndefined {
			return 0, ""
		}
		if !isInt(v, lo, hi) {
			return 0, "bad command: " + k + " must be an integer"
		}
		return int64(v.Float()), ""
	}
	if msg := str("kind", &c.Kind); msg != "" {
		return c, msg
	}
	if msg := str("build", &c.Build); msg != "" {
		return c, msg
	}
	t, msg := num("target", 0, math.MaxUint32)
	if msg != "" {
		return c, msg
	}
	x, msg := num("x", math.MinInt32, math.MaxInt32)
	if msg != "" {
		return c, msg
	}
	y, msg := num("y", math.MinInt32, math.MaxInt32)
	if msg != "" {
		return c, msg
	}
	c.Target, c.X, c.Y = uint32(t), int32(x), int32(y)
	switch u := o.Get("units"); {
	case u.Type() == js.TypeUndefined:
	case !js.Global().Get("Array").Call("isArray", u).Bool():
		return c, "bad command: units must be an array"
	default:
		n := u.Length()
		if n > sim.MaxUnits {
			return c, "bad command: more than " + strconv.Itoa(sim.MaxUnits) + " units"
		}
		c.Units = make([]uint32, n)
		for i := range c.Units {
			if !isInt(u.Index(i), 0, math.MaxUint32) {
				return c, "bad command: unit ids must be integers"
			}
			c.Units[i] = uint32(u.Index(i).Float())
		}
	}
	return c, ""
}

// panicText describes a recovered panic without fmt.
func panicText(p any) string {
	switch v := p.(type) {
	case error:
		return v.Error()
	case string:
		return v
	}
	return "panic"
}

// Install registers the `lsw` global. Call once from main.
//
// A panic inside a syscall/js callback ends the Go program and every later
// call fails, so each callback recovers and returns "internal error: ..."
// as text, the same convention as the functions that report errors.
func Install() *Bridge {
	b := &Bridge{api: NewAPI(), viewAs: -1}
	api := js.Global().Get("Object").New()
	reg := func(name string, f func(args []js.Value) any) {
		fn := js.FuncOf(func(this js.Value, args []js.Value) (out any) {
			defer func() {
				if p := recover(); p != nil {
					out = "internal error in " + name + ": " + panicText(p)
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
	// issue({kind, units, target, x, y, build}) -> "" or error text
	reg("issue", func(a []js.Value) any {
		if len(a) != 1 {
			return "bad arguments: want one command object"
		}
		c, msg := commandArgs(a[0])
		if msg != "" {
			return msg
		}
		return errText(b.api.Issue(c))
	})
	reg("state", func([]js.Value) any {
		if b.api.RP != nil {
			return jsonString(BuildReplayState(b.api.RP, b.viewAs).AppendJSON(nil))
		}
		return jsonString(BuildStateAs(b.api.S, b.viewAs).AppendJSON(nil))
	})
	// loadReplay(Uint8Array) -> "" or error text; switches to replay mode
	reg("loadReplay", func(a []js.Value) any {
		if len(a) != 1 || !isUint8Array(a[0]) {
			return "bad arguments: want one Uint8Array"
		}
		n := a[0].Get("length").Int()
		if n > MaxReplayBytes {
			return ErrBadArgs.Error()
		}
		buf := make([]byte, n)
		js.CopyBytesToGo(buf, a[0])
		if err := b.api.LoadReplay(buf); err != nil {
			return err.Error()
		}
		b.viewAs = -1
		return ""
	})
	// replayStep(n) -> ticks run, at most MaxAdvancePerCall
	reg("replayStep", func(a []js.Value) any {
		if msg := badArgs(a, js.TypeNumber); msg != "" {
			return msg
		}
		return b.api.ReplayStep(a[0].Int())
	})
	// replaySeek(tick) -> ticks still to go; call again until 0
	reg("replaySeek", func(a []js.Value) any {
		if msg := badArgs(a, js.TypeNumber); msg != "" {
			return msg
		}
		return b.api.ReplaySeek(a[0].Int())
	})
	// viewAs(player) picks a spectator's perspective; -1 shows everything.
	// Out-of-range values show everything; players always see their own.
	reg("viewAs", func(a []js.Value) any {
		if msg := badArgs(a, js.TypeNumber); msg != "" {
			return msg
		}
		b.viewAs = a[0].Int()
		return ""
	})
	reg("map", func([]js.Value) any {
		if b.api.RP != nil {
			return jsonString(BuildMap(b.api.RP.World()).AppendJSON(nil))
		}
		if w := b.api.S.World(); w != nil {
			return jsonString(BuildMap(w).AppendJSON(nil))
		}
		return js.Null()
	})
	reg("fog", func([]js.Value) any {
		var f []uint8
		if b.api.RP != nil {
			f = ReplayFog(b.api.RP, b.viewAs)
		} else {
			f = FogAs(b.api.S, b.viewAs)
		}
		if f == nil {
			return js.Null()
		}
		return bytesToJS(f)
	})
	reg("pending", func([]js.Value) any { return b.api.S.Pending() })

	js.Global().Set("lsw", api)
	return b
}
