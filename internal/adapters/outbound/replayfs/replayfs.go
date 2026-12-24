// Package replayfs stores replay files in a directory.
package replayfs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Store writes replays under Dir.
type Store struct{ Dir string }

// New creates the directory if needed.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{Dir: dir}, nil
}

// Save writes data atomically: temp file then rename.
func (s *Store) Save(name string, data []byte) error {
	clean := sanitize(name)
	if clean == "" {
		return fmt.Errorf("replayfs: bad name %q", name)
	}
	tmp, err := os.CreateTemp(s.Dir, ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.Dir, clean))
}

// sanitize keeps names inside Dir: letters, digits, '-', '_' and '.'.
func sanitize(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := strings.TrimLeft(b.String(), ".")
	return out
}
