package archtest

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The Docker build must use the Go release go.mod asks for; an older
// image fails the build, a newer one silently changes the toolchain.
func TestDockerfileGoMatchesGoMod(t *testing.T) {
	root := repoRoot(t)
	df, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if os.IsNotExist(err) {
		t.Skip("no Dockerfile in this tree")
	}
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	want := regexp.MustCompile(`(?m)^go (\d+\.\d+)`).FindSubmatch(mod)
	got := regexp.MustCompile(`(?m)^FROM golang:(\d+\.\d+)`).FindSubmatch(df)
	if want == nil || got == nil || string(want[1]) != string(got[1]) {
		t.Fatalf("Dockerfile golang image %q, go.mod go %q", got, want)
	}
}

// Behind Fly's proxy every connection comes from the proxy, so fly.toml
// must name the header that carries the client address.
func TestFlyConfigTrustsClientIPHeader(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "fly.toml"))
	if os.IsNotExist(err) {
		t.Skip("no fly.toml in this tree")
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, re := range []string{`(?m)^\s*CLIENT_IP_HEADER = "Fly-Client-IP"`, `(?m)^kill_timeout = "\d+s"`} {
		if !regexp.MustCompile(re).Match(b) {
			t.Errorf("fly.toml lacks %s", re)
		}
	}
}
