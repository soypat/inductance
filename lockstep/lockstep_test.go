package lockstep

import (
	"strconv"
	"testing"

	"github.com/soypat/inductance/rng"
)

func words(n int, seed uint64) []uint32 {
	r := rng.New(seed)
	w := make([]uint32, n)
	for i := range w {
		w[i] = r.Uint32()
	}
	return w
}

// States that differ sum differently: in any one bit, in the top bits of two words (which cancel
// in plain FNV-1a), or in the order of two words.
func TestSumTellsStatesApart(t *testing.T) {
	for _, n := range []int{1, 2, 5, 64} {
		w := words(n, uint64(n))
		base := Sum(w)
		if Sum(append([]uint32(nil), w...)) != base {
			t.Fatalf("%d words: equal states sum differently", n)
		}
		for i := range w {
			for bit := range 32 {
				w[i] ^= 1 << bit
				if Sum(w) == base {
					t.Errorf("%d words: flipping bit %d of word %d keeps the sum", n, bit, i)
				}
				w[i] ^= 1 << bit
			}
		}
		for i := range w {
			for j := i + 1; j < len(w); j++ {
				w[i], w[j] = w[i]^1<<31, w[j]^1<<31
				if Sum(w) == base {
					t.Errorf("%d words: flipping the top bits of words %d and %d keeps the sum", n, i, j)
				}
				w[i], w[j] = w[i]^1<<31, w[j]^1<<31
				if w[i] != w[j] {
					w[i], w[j] = w[j], w[i]
					if Sum(w) == base {
						t.Errorf("%d words: swapping words %d and %d keeps the sum", n, i, j)
					}
					w[i], w[j] = w[j], w[i]
				}
			}
		}
	}
}

// Words views a plain state, and refuses a type whose words would be cut or misaligned.
func TestWords(t *testing.T) {
	type plain struct {
		A uint32
		B [2]uint16
	}
	s := plain{A: 1, B: [2]uint16{2, 3}}
	if w := Words(&s); len(w) != 2 || w[0] != 1 || w[1] != 2|3<<16 {
		t.Errorf("words of %+v: %#x", s, w)
	}
	if b := Bytes(&s); len(b) != 8 || b[4] != 2 || b[6] != 3 {
		t.Errorf("bytes of %+v: %v", s, b)
	}
	for _, tc := range []struct {
		name  string
		words func()
	}{
		{"size not a multiple of 4", func() { Words(new([3]uint8)) }},
		{"aligned to bytes", func() { Words(new([4]uint8)) }},
		{"aligned to half words", func() { Words(new([2]uint16)) }},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", tc.name)
				}
			}()
			tc.words()
		}()
	}
}

// The ring answers for the latest ticks it was given and for no others.
func TestRing(t *testing.T) {
	var r Ring
	if r.Configure(nil) == nil {
		t.Error("a ring of no entries was configured")
	}
	r.Configure(make([]Entry, 4))
	if _, ok := r.Get(0); ok {
		t.Error("an empty ring holds tick 0")
	}
	for _, tick := range []uint32{1, 2, 3, 5, 6, 8} {
		r.Put(tick, tick*10)
	}
	for _, tc := range []struct {
		tick uint32
		ok   bool
	}{{8, true}, {5, true}, {7, false}, {4, false}, {3, false}, {9, false}, {0, false}} {
		sum, ok := r.Get(tc.tick)
		if ok != tc.ok || ok && sum != tc.tick*10 {
			t.Errorf("tick %d: got %d %v, want ok %v", tc.tick, sum, ok, tc.ok)
		}
	}
	r.Reset()
	if _, ok := r.Get(8); ok {
		t.Error("a reset ring holds tick 8")
	}
}

func BenchmarkSum(b *testing.B) {
	for _, kb := range []int{1, 16, 256} {
		words := make([]uint32, kb*256)
		for i := range words {
			words[i] = uint32(i) * 0x01000193
		}
		b.Run(strconv.Itoa(kb)+"KB", func(b *testing.B) {
			b.SetBytes(int64(4 * len(words)))
			for b.Loop() {
				sink = Sum(words)
			}
		})
	}
}

var sink uint32
