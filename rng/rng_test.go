package rng

import (
	"math"
	"math/bits"
	"testing"
)

// ref is PCG32 written plainly, with its state in one uint64.
type ref struct{ state uint64 }

func (r *ref) next() uint32 {
	old := r.state
	r.state = old*mul + inc
	return bits.RotateLeft32(uint32((old>>18^old)>>27), -int(old>>59))
}

// The two words hold the state the reference holds in one, and a copy goes on where its original
// was, as a snapshot does.
func TestSequence(t *testing.T) {
	for _, seed := range []uint64{0, 1, 42, 1 << 32, math.MaxUint64} {
		g := New(seed)
		r := ref{state: uint64(g[0]) | uint64(g[1])<<32}
		for i := range 10000 {
			if i == 5000 {
				c := g
				for range 100 {
					if c.Uint32() != g.Uint32() {
						t.Fatalf("seed %d: a copy did not continue the sequence", seed)
					}
				}
				r = ref{state: uint64(g[0]) | uint64(g[1])<<32}
			}
			if got, want := g.Uint32(), r.next(); got != want {
				t.Fatalf("seed %d draw %d: got %#x, want %#x", seed, i, got, want)
			}
		}
	}
}

// Nearby seeds start sequences that share nothing.
func TestSeedsDiffer(t *testing.T) {
	for _, seeds := range [][2]uint64{{0, 1}, {1, 2}, {1 << 32, 1<<32 + 1}, {7, 7 << 32}} {
		a, b := New(seeds[0]), New(seeds[1])
		for i := range 4 {
			if a.Uint32() == b.Uint32() {
				t.Errorf("seeds %d and %d: draw %d equal", seeds[0], seeds[1], i)
			}
		}
	}
}

// IntN stays in range and spreads its draws evenly; out of range n gives 0.
func TestIntN(t *testing.T) {
	tooBig := int64(1)<<31 + 1 // Negative once it is an int on a 32-bit target, and 0 all the same.
	for _, tc := range []struct {
		n       int
		buckets int // Of the range, to count draws in; 0 checks that every draw is 0.
	}{
		{1, 1}, {2, 2}, {3, 3}, {7, 7}, {10, 10}, {1000, 10}, {math.MaxInt32, 16},
		{0, 0}, {-5, 0}, {int(tooBig), 0},
	} {
		g := New(uint64(tc.n))
		const draws = 70000
		count := make([]int, max(tc.buckets, 1))
		for range draws {
			v := g.IntN(tc.n)
			if tc.buckets == 0 {
				if v != 0 {
					t.Fatalf("n %d: got %d, want 0", tc.n, v)
				}
				continue
			}
			if v < 0 || v >= tc.n {
				t.Fatalf("n %d: %d out of range", tc.n, v)
			}
			count[int(uint64(v)*uint64(tc.buckets)/uint64(tc.n))]++
		}
		// Each bucket holds draws/buckets give or take five standard deviations.
		want := float64(draws) / float64(len(count))
		for b, c := range count {
			if tc.buckets > 0 && math.Abs(float64(c)-want) > 5*math.Sqrt(want) {
				t.Errorf("n %d: bucket %d has %d draws, want about %.0f", tc.n, b, c, want)
			}
		}
	}
}
