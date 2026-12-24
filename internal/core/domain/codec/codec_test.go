package codec

import (
	"bytes"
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
