// Package codec is a tiny little-endian binary writer/reader used for the
// canonical state encoding, the wire protocol and replay files.
package codec

import "errors"

// ErrShort is returned when a buffer ends before a value is complete.
var ErrShort = errors.New("codec: short buffer")

// W appends values to a byte slice.
type W struct{ B []byte }

func (w *W) U8(v uint8) { w.B = append(w.B, v) }

// Byte order is written out by hand instead of using encoding/binary,
// which pulls reflect into the WASM build.
func (w *W) U16(v uint16) { w.B = append(w.B, byte(v), byte(v>>8)) }
func (w *W) U32(v uint32) { w.B = append(w.B, byte(v), byte(v>>8), byte(v>>16), byte(v>>24)) }
func (w *W) U64(v uint64) { w.U32(uint32(v)); w.U32(uint32(v >> 32)) }
func (w *W) I32(v int32)  { w.U32(uint32(v)) }
func (w *W) I64(v int64)  { w.U64(uint64(v)) }

// Bool writes 1 or 0.
func (w *W) Bool(v bool) {
	if v {
		w.U8(1)
	} else {
		w.U8(0)
	}
}

// Bytes writes a u32 length prefix and the bytes.
func (w *W) Bytes(b []byte) {
	w.U32(uint32(len(b)))
	w.B = append(w.B, b...)
}

// Str writes a length-prefixed string.
func (w *W) Str(s string) { w.Bytes([]byte(s)) }

// R reads values from a byte slice. The first error sticks; later reads
// return zero values, so callers check Err once at the end.
type R struct {
	B   []byte
	Err error
}

func (r *R) take(n int) []byte {
	if r.Err != nil {
		return nil
	}
	if n < 0 || len(r.B) < n {
		r.Err = ErrShort
		return nil
	}
	v := r.B[:n]
	r.B = r.B[n:]
	return v
}

func (r *R) U8() uint8 {
	b := r.take(1)
	if b == nil {
		return 0
	}
	return b[0]
}

func (r *R) U16() uint16 {
	b := r.take(2)
	if b == nil {
		return 0
	}
	return uint16(b[0]) | uint16(b[1])<<8
}

func (r *R) U32() uint32 {
	b := r.take(4)
	if b == nil {
		return 0
	}
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func (r *R) U64() uint64 {
	b := r.take(8)
	if b == nil {
		return 0
	}
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}

func (r *R) I32() int32 { return int32(r.U32()) }
func (r *R) I64() int64 { return int64(r.U64()) }
func (r *R) Bool() bool { return r.U8() != 0 }

// Bytes reads a length-prefixed byte slice. The result is a copy.
func (r *R) Bytes() []byte {
	n := r.U32()
	if r.Err != nil {
		return nil
	}
	if uint64(n) > uint64(len(r.B)) {
		r.Err = ErrShort
		return nil
	}
	b := r.take(int(n))
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

// Str reads a length-prefixed string.
func (r *R) Str() string { return string(r.Bytes()) }

// Done reports an error if bytes remain unread.
func (r *R) Done() error {
	if r.Err != nil {
		return r.Err
	}
	if len(r.B) != 0 {
		return errors.New("codec: trailing bytes")
	}
	return nil
}
