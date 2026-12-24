package archtest

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The browser downloads the WASM build, so packages that roughly double
// its size are kept out of it: encoding/json, fmt, reflect, os and time
// (measured: 4.7 MB with them, 2.3 MB without).
var wasmBanned = []string{"encoding/json", "fmt", "reflect", "os", "time"}

func TestWasmBuildStaysLean(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./cmd/wasm")
	cmd.Dir = repoRoot(t)
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "matched no packages") || strings.Contains(string(out), "cannot find") {
			t.Skip("no cmd/wasm in this tree")
		}
		t.Fatalf("go list: %v\n%s", err, out)
	}
	deps := map[string]bool{}
	for _, p := range strings.Fields(string(out)) {
		deps[p] = true
	}
	for _, b := range wasmBanned {
		if deps[b] {
			t.Errorf("cmd/wasm depends on %s", b)
		}
	}
}
