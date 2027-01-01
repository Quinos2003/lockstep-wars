package replayhttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func setup(t *testing.T) (*http.ServeMux, string) {
	root := t.TempDir()
	dir := filepath.Join(root, "replays")
	os.Mkdir(dir, 0o755)
	os.WriteFile(filepath.Join(root, "secret.lswr"), []byte("outside"), 0o644)
	old := filepath.Join(dir, "a-1.lswr")
	os.WriteFile(old, []byte("LSWRold"), 0o644)
	os.Chtimes(old, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	os.WriteFile(filepath.Join(dir, "b-2.lswr"), []byte("LSWRnew"), 0o644)
	os.WriteFile(filepath.Join(dir, ".tmp-123"), []byte("partial"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)
	mux := http.NewServeMux()
	(&Handler{Dir: dir}).Register(mux)
	return mux, dir
}

func get(mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func TestListNewestFirstAndOnlyReplays(t *testing.T) {
	mux, _ := setup(t)
	var got []Entry
	if err := json.Unmarshal(get(mux, "/api/replays").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "b-2.lswr" || got[1].Name != "a-1.lswr" {
		t.Fatalf("listing %+v", got)
	}
}

func TestGetServesFileAndRefusesOthers(t *testing.T) {
	mux, _ := setup(t)
	if rec := get(mux, "/replays/b-2.lswr"); rec.Code != 200 || rec.Body.String() != "LSWRnew" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	for _, p := range []string{"/replays/..%2Fsecret.lswr", "/replays/.tmp-123", "/replays/notes.txt", "/replays/missing.lswr"} {
		if rec := get(mux, p); rec.Code == 200 {
			t.Errorf("%s served: %q", p, rec.Body.String())
		}
	}
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"room-abc.lswr": true, "../x.lswr": false, "a/b.lswr": false, ".lswr": false, "x.txt": false, "x y.lswr": false,
	} {
		if ValidName(name) != want {
			t.Errorf("ValidName(%q) = %v", name, !want)
		}
	}
}

// These routes bypass the static handler, so they set nosniff themselves.
func TestNosniff(t *testing.T) {
	mux, _ := setup(t)
	for _, p := range []string{"/api/replays", "/replays/b-2.lswr"} {
		if rec := get(mux, p); rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: code %d, headers %v", p, rec.Code, rec.Header())
		}
	}
}
