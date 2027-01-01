// Package rng is a deterministic xorshift64* generator. Its whole state is
// one uint64 so it can be hashed and snapshotted with the world.
package rng

// R is the generator state. The zero value is replaced by a fixed non-zero
// seed on first use, because xorshift gets stuck at zero.
type R struct{ State uint64 }

// New seeds a generator. Seed 0 is mapped to a fixed constant.
func New(seed uint64) R {
	r := R{State: mix(seed)}
	if r.State == 0 {
		r.State = 0x9E3779B97F4A7C15
	}
	return r
}

// mix is splitmix64's finaliser; it spreads small seeds over all bits.
func mix(z uint64) uint64 {
	z += 0x9E3779B97F4A7C15
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

// Uint64 returns the next value.
func (r *R) Uint64() uint64 {
	if r.State == 0 {
		r.State = 0x9E3779B97F4A7C15
	}
	x := r.State
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.State = x
	return x * 0x2545F4914F6CDD1D
}

// Intn returns a value in [0, n). It panics if n <= 0, like math/rand:
// a non-positive bound is a caller bug, and silently returning garbage
// would desync peers later instead of failing here.
//
// The modulo has a bias of at most n/2^64, far below anything the sim can
// observe, and it keeps one draw per call so the stream stays predictable.
func (r *R) Intn(n int) int {
	if n <= 0 {
		panic("rng: Intn bound must be positive")
	}
	return int(r.Uint64() % uint64(n))
}

// Range returns a value in [lo, hi]. It panics if hi < lo.
func (r *R) Range(lo, hi int) int {
	return lo + r.Intn(hi-lo+1)
}
