// Package entropy supplies seeds and tokens from crypto/rand.
package entropy

import (
	"crypto/rand"
	"encoding/binary"
)

// Crypto implements ports.Entropy.
type Crypto struct{}

// Uint64 returns a random value. crypto/rand.Read never fails on
// supported platforms.
func (Crypto) Uint64() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.LittleEndian.Uint64(b[:])
}
