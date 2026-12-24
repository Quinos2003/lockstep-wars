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

func TestMinEntityBytesIsALowerBound(t *testing.T) {
	var c codec.W
	encodeEntity(&c, &Entity{})
	if len(c.B) < minEntityBytes {
		t.Fatalf("empty entity encodes to %d bytes, bound is %d", len(c.B), minEntityBytes)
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
