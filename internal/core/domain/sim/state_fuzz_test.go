package sim

import (
	"bytes"
	"runtime"
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/codec"
)

// Snapshots arrive from players during desync reports (decoded by the
// relay). Decoding must never panic, must reject trailing bytes, and a
// decoded snapshot must not hold more entities than its bytes could encode.
func FuzzDecodeSnapshot(f *testing.F) {
	w := New(3, 2)
	for i := 0; i < 30; i++ {
		w.Step(nil)
	}
	good := w.EncodeState()
	f.Add(good)
	f.Add(append(append([]byte(nil), good...), 0))
	f.Add(good[:len(good)/2])
	f.Add([]byte{stateVersion, 0, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := DecodeSnapshot(b)
		if err != nil {
			return
		}
		if len(s.Entities)*minEntityBytes > len(b) {
			t.Fatalf("%d entities from %d bytes", len(s.Entities), len(b))
		}
		if bytes.Equal(b, good) && len(s.Entities) != len(w.Entities) {
			t.Fatal("good snapshot decoded wrong")
		}
	})
}

func TestDecodeSnapshotRejectsTrailingBytes(t *testing.T) {
	b := New(1, 2).EncodeState()
	if _, err := DecodeSnapshot(append(b, 0)); err == nil {
		t.Fatal("trailing byte accepted")
	}
}

// The cap must equal the real minimum: larger rejects valid snapshots,
// smaller (or zero) lets a bogus count through to the allocation.
func TestMinEntityBytesIsExact(t *testing.T) {
	var c codec.W
	encodeEntity(&c, &Entity{})
	if len(c.B) != minEntityBytes {
		t.Fatalf("empty entity encodes to %d bytes, minEntityBytes is %d", len(c.B), minEntityBytes)
	}
}

// snapshotHeader writes a version-1 header with no players.
func snapshotHeader(players uint8) codec.W {
	var c codec.W
	c.U8(stateVersion)
	c.U64(1)
	c.U32(0)
	c.U64(1)
	c.U32(1)
	c.U8(players)
	for i := uint8(0); i < players; i++ {
		c.I32(0)
		c.Bool(true)
	}
	return c
}

func TestDecodeSnapshotHugeCountAllocatesNothing(t *testing.T) {
	c := snapshotHeader(0)
	c.U32(1 << 31)
	c.B = append(c.B, make([]byte, 16)...)
	allocs := testing.AllocsPerRun(20, func() {
		if _, err := DecodeSnapshot(c.B); err != ErrBadSnapshot {
			t.Fatalf("err %v", err)
		}
	})
	if allocs != 0 {
		t.Fatalf("%v allocations for a 2^31 entity count", allocs)
	}
}

func TestDecodeSnapshotPlayerCap(t *testing.T) {
	for _, c := range []struct {
		n  uint8
		ok bool
	}{{MaxPlayers, true}, {MaxPlayers + 1, false}} {
		w := snapshotHeader(c.n)
		w.U32(0)
		if _, err := DecodeSnapshot(w.B); (err == nil) != c.ok {
			t.Fatalf("%d players: err %v", c.n, err)
		}
	}
}

func TestDecodeSnapshotRejectsUnsortedIDs(t *testing.T) {
	w := New(1, 2)
	b := w.EncodeState()
	if _, err := DecodeSnapshot(b); err != nil {
		t.Fatal(err)
	}
	w.Entities[0].ID, w.Entities[1].ID = w.Entities[1].ID, w.Entities[0].ID
	if _, err := DecodeSnapshot(w.EncodeState()); err != ErrBadSnapshot {
		t.Fatalf("descending IDs: err %v", err)
	}
	w.Entities[0].ID = w.Entities[1].ID
	if _, err := DecodeSnapshot(w.EncodeState()); err != ErrBadSnapshot {
		t.Fatalf("duplicate IDs: err %v", err)
	}
}

// A hostile entity count must be refused before allocating for it.
func TestDecodeSnapshotCapsAllocation(t *testing.T) {
	var c codec.W
	c.U8(stateVersion)
	c.U64(1)
	c.U32(0)
	c.U64(1)
	c.U32(1)
	c.U8(0)
	const body = 1 << 20
	c.U32(body) // claims one entity per remaining byte
	c.B = append(c.B, make([]byte, body)...)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := DecodeSnapshot(c.B)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("accepted")
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 8<<20 {
		t.Fatalf("decoder allocated %d bytes for a bogus count", grew)
	}
}
