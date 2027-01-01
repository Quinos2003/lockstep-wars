package replayfs

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestSaveAndSanitize(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save("../../etc/room-1.lswr", []byte("data")); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("expected one file, got %d", len(entries))
	}
	got, _ := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if string(got) != "data" || entries[0].Name() != "_.._etc_room-1.lswr" {
		t.Fatalf("got %q in %s", got, entries[0].Name())
	}
	if err := s.Save("...", nil); err == nil {
		t.Fatal("empty name accepted")
	}
}

func TestRetentionDeletesOldest(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.MaxFiles = 3
	s.MaxBytes = 250
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 5; i++ {
		name := "r" + strconv.Itoa(i) + ".lswr"
		if err := s.Save(name, make([]byte, 60)); err != nil {
			t.Fatal(err)
		}
		// Distinct, increasing times so age order is unambiguous.
		ts := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(filepath.Join(dir, name), ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	names := func() []string {
		entries, _ := os.ReadDir(dir)
		var out []string
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}
	if got := names(); len(got) != 3 || got[0] != "r2.lswr" {
		t.Fatalf("kept %v, want the newest three", got)
	}
	// A big file pushes the byte total over budget: older ones go.
	if err := s.Save("big.lswr", make([]byte, 200)); err != nil {
		t.Fatal(err)
	}
	if got := names(); len(got) != 1 || got[0] != "big.lswr" {
		t.Fatalf("kept %v, want only the new big file", got)
	}
}

func TestOversizeReplayIsReported(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.MaxBytes = 100
	if err := s.Save("big.lswr", make([]byte, 101)); err == nil {
		t.Fatal("a replay over the whole budget was dropped without an error")
	}
	if err := s.Save("ok.lswr", make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
}

func TestNewRemovesStaleTemps(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, ".tmp-123")
	fresh := filepath.Join(dir, ".tmp-456")
	for _, p := range []string{old, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("stale temp file kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("a temp file that may still be in use was removed")
	}
}
