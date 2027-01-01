// Package codec is a tiny little-endian binary writer/reader used for the
// canonical state encoding, the wire protocol and replay files.
package codec

import (
	"encoding/binary"
	"errors"
)

// ErrShort is returned when a buffer ends before a value is complete.
var ErrShort = errors.New("codec: short buffer")

// ErrBadBool is returned when a bool byte is neither 0 nor 1. Accepting
// other values would give one state two encodings and two hashes.
var ErrBadBool = errors.New("codec: bool byte not 0 or 1")

// ErrTooLong is returned when a length prefix exceeds the caller's limit.
var ErrTooLong = errors.New("codec: length over limit")

// W appends values to a byte slice.
type W struct{ B []byte }

func (w *W) U8(v uint8)   { w.B = append(w.B, v) }
func (w *W) U16(v uint16) { w.B = binary.LittleEndian.AppendUint16(w.B, v) }
func (w *W) U32(v uint32) { w.B = binary.LittleEndian.AppendUint32(w.B, v) }
func (w *W) U64(v uint64) { w.B = binary.LittleEndian.AppendUint64(w.B, v) }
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
	return binary.LittleEndian.Uint16(b)
}

func (r *R) U32() uint32 {
	b := r.take(4)
	if b == nil {
		return 0
	}
	return binary.LittleEndian.Uint32(b)
}

func (r *R) U64() uint64 {
	b := r.take(8)
	if b == nil {
		return 0
	}
	return binary.LittleEndian.Uint64(b)
}

func (r *R) I32() int32 { return int32(r.U32()) }
func (r *R) I64() int64 { return int64(r.U64()) }

// Bool reads a byte that must be 0 or 1.
func (r *R) Bool() bool {
	b := r.take(1)
	if b == nil {
		return false
	}
	if b[0] > 1 {
		r.Err = ErrBadBool
		return false
	}
	return b[0] == 1
}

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

// BytesMax is Bytes with a limit checked on the length prefix, before
// anything is copied.
func (r *R) BytesMax(max int) []byte {
	if r.Err != nil {
		return nil
	}
	if len(r.B) >= 4 && uint64(binary.LittleEndian.Uint32(r.B)) > uint64(max) {
		r.Err = ErrTooLong
		return nil
	}
	return r.Bytes()
}

// StrMax is Str with a byte limit checked on the length prefix.
func (r *R) StrMax(max int) string { return string(r.BytesMax(max)) }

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
