package codec

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	var w W
	w.U8(7)
	w.U16(65000)
	w.U32(4000000000)
	w.U64(1 << 60)
	w.I32(-5)
	w.I64(-1 << 40)
	w.Bool(true)
	w.Bytes([]byte{1, 2, 3})
	w.Str("hub")
	r := R{B: w.B}
	if r.U8() != 7 || r.U16() != 65000 || r.U32() != 4000000000 || r.U64() != 1<<60 ||
		r.I32() != -5 || r.I64() != -1<<40 || !r.Bool() || !bytes.Equal(r.Bytes(), []byte{1, 2, 3}) || r.Str() != "hub" {
		t.Fatal("mismatch")
	}
	if err := r.Done(); err != nil {
		t.Fatal(err)
	}
}

func TestShortBufferSticks(t *testing.T) {
	r := R{B: []byte{1}}
	_ = r.U32()
	if r.Err != ErrShort {
		t.Fatal("expected ErrShort")
	}
	if r.U8() != 0 {
		t.Fatal("reads after error must return zero")
	}
}

func TestHugeLengthPrefix(t *testing.T) {
	var w W
	w.U32(1 << 31)
	r := R{B: w.B}
	if r.Bytes() != nil || r.Err == nil {
		t.Fatal("expected error for oversized length")
	}
}

// TestWireGolden pins the byte layout, computed independently with Python's
// struct.pack('<...'). A symmetric change (both sides switched to big
// endian, say) would pass round-trip but break every stored replay.
func TestWireGolden(t *testing.T) {
	var w W
	w.U8(7)
	w.U16(65000)
	w.U32(4000000000)
	w.U64(1 << 60)
	w.I32(-5)
	w.I64(-1 << 40)
	w.Bool(true)
	w.Bytes([]byte{1, 2, 3})
	w.Str("hub")
	const want = "07e8fd00286bee0000000000000010fbffffff0000000000ffffff010300000001020303000000687562"
	if got := hex.EncodeToString(w.B); got != want {
		t.Fatalf("encoding\n got %s\nwant %s", got, want)
	}
}

func TestBoolIsCanonical(t *testing.T) {
	for b, want := range []bool{false, true} {
		r := R{B: []byte{byte(b)}}
		if got := r.Bool(); got != want || r.Done() != nil {
			t.Fatalf("byte %d: got %v err %v", b, got, r.Done())
		}
	}
	r := R{B: []byte{2}}
	if r.Bool() || r.Err != ErrBadBool {
		t.Fatalf("byte 2: err %v, want ErrBadBool", r.Err)
	}
	r = R{}
	if r.Bool() || r.Err != ErrShort {
		t.Fatalf("empty: err %v, want ErrShort", r.Err)
	}
}

func TestDoneRejectsOneTrailingByte(t *testing.T) {
	r := R{B: []byte{5, 9}}
	_ = r.U8()
	if r.Done() == nil {
		t.Fatal("one trailing byte not reported")
	}
}

func TestBytesMaxChecksPrefixFirst(t *testing.T) {
	var w W
	w.Bytes([]byte("abc"))
	if r := (R{B: w.B}); string(r.BytesMax(3)) != "abc" || r.Done() != nil {
		t.Fatal("at the limit rejected")
	}
	r := R{B: w.B}
	if r.StrMax(2) != "" || r.Err != ErrTooLong {
		t.Fatalf("over the limit: err %v", r.Err)
	}
	// A huge prefix with no body is refused as too long, not as short.
	w = W{}
	w.U32(1 << 30)
	r = R{B: w.B}
	if r.BytesMax(10) != nil || r.Err != ErrTooLong {
		t.Fatalf("huge prefix: err %v", r.Err)
	}
	r = R{B: []byte{1}}
	if r.BytesMax(10) != nil || r.Err != ErrShort {
		t.Fatalf("short prefix: err %v", r.Err)
	}
}

// The hand-written byte order must match little-endian exactly: state
// hashes and replay files depend on it.
func TestLittleEndianLayout(t *testing.T) {
	var w W
	w.U16(0x0102)
	w.U32(0x03040506)
	w.U64(0x0708090a0b0c0d0e)
	want := []byte{2, 1, 6, 5, 4, 3, 0x0e, 0x0d, 0x0c, 0x0b, 0x0a, 9, 8, 7}
	if !bytes.Equal(w.B, want) {
		t.Fatalf("got % x", w.B)
	}
	r := R{B: want}
	if r.U16() != 0x0102 || r.U32() != 0x03040506 || r.U64() != 0x0708090a0b0c0d0e {
		t.Fatal("read back mismatch")
	}
}
