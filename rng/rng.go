// Package rng implements the random numbers of the deterministic simulation: PCG32 (XSH RR, 64-bit
// state, 32-bit output), the generator Recoil uses for its synced and unsynced streams.
//
// A [PCG32] is a plain value of two words, so it lives inside sim state: snapshots copy it with
// the rest, and every peer draws the same numbers. The view keeps a separate instance.
package rng

import "math/bits"

const (
	mul = 6364136223846793005
	inc = 1442695040888963407
)

// PCG32 is the state of a generator: two words, low first. It is not a uint64 because a uint64
// is aligned to 8 bytes on 64-bit targets and to 4 on 32-bit ones, which would change the layout
// of the state that holds it.
type PCG32 [2]uint32

// New returns a generator seeded with seed, as the PCG reference seeds one: every seed, 0
// included, starts a well mixed sequence.
func New(seed uint64) PCG32 {
	s := inc + seed
	s = s*mul + inc
	return PCG32{uint32(s), uint32(s >> 32)}
}

// Uint32 returns the next number.
func (r *PCG32) Uint32() uint32 {
	old := uint64(r[0]) | uint64(r[1])<<32
	next := old*mul + inc
	r[0], r[1] = uint32(next), uint32(next>>32)
	return bits.RotateLeft32(uint32((old>>18^old)>>27), -int(old>>59))
}

// IntN returns a number in [0, n), by multiplying and shifting. Its bias, below n/2^32, is the
// same on every peer. n must lie in [1, 2^31]; for any other n it returns 0.
func (r *PCG32) IntN(n int) int {
	if n <= 0 || uint64(n) > 1<<31 {
		return 0
	}
	return int(uint64(r.Uint32()) * uint64(n) >> 32)
}
