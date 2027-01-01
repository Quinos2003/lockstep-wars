// Package replayfs stores replay files in a directory, keeping the
// directory under a size and file-count budget by deleting the oldest.
package replayfs

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Defaults for the retention budget.
const (
	DefaultMaxFiles = 1000
	DefaultMaxBytes = 1 << 30
)

// Store writes replays under Dir. After each save it deletes the oldest
// replays until at most MaxFiles files and MaxBytes bytes remain.
type Store struct {
	Dir      string
	MaxFiles int   // 0 = DefaultMaxFiles
	MaxBytes int64 // 0 = DefaultMaxBytes

	mu sync.Mutex
}

// staleTemp is how old a leftover temp file must be before New removes it.
const staleTemp = time.Minute

// New creates the directory if needed and removes temp files left by a
// crash between writing and renaming, which prune does not see.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > staleTemp {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	return &Store{Dir: dir}, nil
}

// Save writes data durably and atomically: a synced temp file, a rename,
// then a synced directory, so a crash leaves either the old state or the
// whole new file, never an empty one.
func (s *Store) Save(name string, data []byte) error {
	clean := sanitize(name)
	if clean == "" {
		return fmt.Errorf("replayfs: bad name %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tmp, err := os.CreateTemp(s.Dir, ".tmp-*")
	if err != nil {
		return err
	}
	fail := func(err error) error {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.Dir, clean)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := syncDir(s.Dir); err != nil {
		return err
	}
	if err := s.prune(); err != nil {
		return err
	}
	// prune removes oldest first, so a replay alone over MaxBytes removes
	// itself. Say so instead of losing it silently.
	if _, err := os.Stat(filepath.Join(s.Dir, clean)); os.IsNotExist(err) {
		return fmt.Errorf("replayfs: %s (%d bytes) is over the %d-byte budget and was not kept", clean, len(data), s.budgetBytes())
	}
	return nil
}

func (s *Store) budgetBytes() int64 {
	if s.MaxBytes <= 0 {
		return DefaultMaxBytes
	}
	return s.MaxBytes
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// prune deletes the oldest replays, by modification time then name, until
// the directory is within budget. The caller holds s.mu.
func (s *Store) prune() error {
	maxFiles, maxBytes := s.MaxFiles, s.budgetBytes()
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return err
	}
	type file struct {
		name  string
		size  int64
		mtime int64
	}
	var files []file
	var total int64
	for _, e := range entries {
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, file{e.Name(), info.Size(), info.ModTime().UnixNano()})
		total += info.Size()
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].mtime != files[j].mtime {
			return files[i].mtime < files[j].mtime
		}
		return files[i].name < files[j].name
	})
	for len(files) > 0 && (len(files) > maxFiles || total > maxBytes) {
		if err := os.Remove(filepath.Join(s.Dir, files[0].name)); err != nil && !os.IsNotExist(err) {
			return err
		}
		total -= files[0].size
		files = files[1:]
	}
	return nil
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
