// Package fixed implements Q16.16 fixed-point arithmetic stored in an int64.
//
// Every operation is defined purely in terms of Go integer semantics
// (two's complement, arithmetic right shift, truncating division), so the
// result is identical on every platform, including WebAssembly. The sim must
// never use floats; this type is what it uses instead.
//
// Range. Nothing here checks for overflow; callers keep values inside it.
// Mul forms the raw product in int64 before shifting, so |a*b| must stay
// below 2^31 (about 32768 squared). LenSq and DistSq square their inputs,
// so world coordinates and distances must stay under about 32k, and Sqrt
// takes inputs below 2^32 (raw below 2^48). Go wraps silently on overflow,
// identically on every platform, so a breach desyncs nothing but produces
// wrong physics: keep maps and speeds well inside these bounds.
//
// Rounding. Mul floors (toward negative infinity) while Div and DivInt
// truncate (toward zero). The two differ by one raw unit for negative
// results, so repeated negative Mul drifts down by up to 2^-16 per call.
// That bias is deterministic and tiny; do not "fix" one side without the
// other, since it changes every replay.
package fixed

// FracBits is the number of fractional bits.
const FracBits = 16

// One is the fixed-point value 1.0.
const One F = 1 << FracBits

// Half is the fixed-point value 0.5.
const Half F = One / 2

// F is a Q16.16 fixed-point number.
type F int64

// FromInt converts an integer to fixed-point.
func FromInt(i int) F { return F(int64(i) << FracBits) }

// FromRatio returns num/den as fixed-point, truncated toward zero.
func FromRatio(num, den int) F { return F((int64(num) << FracBits) / int64(den)) }

// Int returns the integer part, rounding toward negative infinity.
func (a F) Int() int { return int(int64(a) >> FracBits) }

// Round returns the nearest integer, halves rounding up.
func (a F) Round() int { return int((int64(a) + int64(Half)) >> FracBits) }

// Frac returns the fractional part, always in [0, One).
func (a F) Frac() F { return a & (One - 1) }

// Mul multiplies two fixed-point numbers. The product is shifted
// arithmetically, so it rounds toward negative infinity.
func (a F) Mul(b F) F { return F((int64(a) * int64(b)) >> FracBits) }

// Div divides a by b, truncating toward zero. It panics if b is zero,
// like integer division.
func (a F) Div(b F) F { return F((int64(a) << FracBits) / int64(b)) }

// MulInt multiplies by a plain integer.
func (a F) MulInt(i int) F { return a * F(i) }

// DivInt divides by a plain integer, truncating toward zero.
func (a F) DivInt(i int) F { return a / F(i) }

// Abs returns the absolute value.
func (a F) Abs() F {
	if a < 0 {
		return -a
	}
	return a
}

// Min returns the smaller of a and b.
func Min(a, b F) F {
	if a < b {
		return a
	}
	return b
}

// Max returns the larger of a and b.
func Max(a, b F) F {
	if a > b {
		return a
	}
	return b
}

// Clamp limits a to [lo, hi].
func Clamp(a, lo, hi F) F { return Max(lo, Min(a, hi)) }

// Sqrt returns the square root of a, truncated. Negative inputs return 0.
// It works on the raw bits: sqrt(a * 2^16) gives the Q16.16 root.
func (a F) Sqrt() F {
	if a <= 0 {
		return 0
	}
	return F(isqrt(uint64(a) << FracBits))
}

// isqrt is the bit-by-bit integer square root (floor).
func isqrt(n uint64) uint64 {
	var res uint64
	bit := uint64(1) << 62
	for bit > n {
		bit >>= 2
	}
	for bit != 0 {
		if n >= res+bit {
			n -= res + bit
			res = (res >> 1) + bit
		} else {
			res >>= 1
		}
		bit >>= 2
	}
	return res
}

// Vec is a 2D fixed-point vector.
type Vec struct{ X, Y F }

// V builds a vector.
func V(x, y F) Vec { return Vec{x, y} }

// Add returns a+b.
func (a Vec) Add(b Vec) Vec { return Vec{a.X + b.X, a.Y + b.Y} }

// Sub returns a-b.
func (a Vec) Sub(b Vec) Vec { return Vec{a.X - b.X, a.Y - b.Y} }

// Scale multiplies both components by s.
func (a Vec) Scale(s F) Vec { return Vec{a.X.Mul(s), a.Y.Mul(s)} }

// Dot returns the dot product.
func (a Vec) Dot(b Vec) F { return a.X.Mul(b.X) + a.Y.Mul(b.Y) }

// LenSq returns the squared length.
func (a Vec) LenSq() F { return a.Dot(a) }

// Len returns the length.
func (a Vec) Len() F { return a.LenSq().Sqrt() }

// DistSq returns the squared distance between a and b.
func DistSq(a, b Vec) F { return a.Sub(b).LenSq() }

// MoveToward moves from a toward b by at most step. It returns the new
// position and whether b was reached.
func MoveToward(a, b Vec, step F) (Vec, bool) {
	d := b.Sub(a)
	l := d.Len()
	if l <= step || l == 0 {
		return b, true
	}
	return Vec{a.X + d.X.Mul(step).Div(l), a.Y + d.Y.Mul(step).Div(l)}, false
}
