package replayfs

import (
	"os"
	"path/filepath"
	"testing"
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
