//go:build js && wasm

// Command wasm is the composition root for the browser: it compiles the
// same Go sim and client session the tests use and exposes them to the
// TypeScript client through the syscall/js bridge.
package main

import (
	"syscall/js"

	"github.com/Quinos2003/lockstep-wars/internal/adapters/inbound/wasmjs"
)

func main() {
	wasmjs.Install()
	if ready := js.Global().Get("lswReady"); ready.Type() == js.TypeFunction {
		ready.Invoke()
	}
	select {} // keep the Go runtime alive for callbacks
}
