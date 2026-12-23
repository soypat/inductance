package fix

import (
	"math"
	"math/rand/v2"
	"testing"
)

// raws returns n seeded Q values mixing the whole range, small magnitudes and the extremes.
func raws(seed uint64, n int) []Q {
	rng := rand.New(rand.NewPCG(seed, 1))
	qs := []Q{0, 1, -1, Half, -Half, One, -One, Max, Min, Max - 1, Min + 1}
	for len(qs) < n {
		switch rng.IntN(3) {
		case 0:
			qs = append(qs, Q(rng.Uint32()))
		case 1:
			qs = append(qs, Q(rng.Int32N(1<<20)-1<<19)) // Within ±8.
		default:
			qs = append(qs, Q(rng.Int32N(1<<10)-1<<9)) // A few units of the last place.
		}
	}
	return qs
}

func TestMul(t *testing.T) {
	tests := []struct {
		name string
		a, b Q
		want Q
	}{
		{"integers", Int(3), Int(-4), Int(-12)},
		{"half", Int(5), Half, Ratio(5, 2)},
		{"identity", Max, One, Max},
		{"by zero", Min, 0, 0},
		{"tie rounds up", 1, Half, 1},              // 0.5 units.
		{"negative tie rounds down", -1, Half, -1}, // -0.5 units: away from zero, mirroring the above.
		{"below tie rounds to zero", 1, Half - 1, 0},
		{"above negative tie rounds to zero", -1, Half - 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a.Mul(tt.b); got != tt.want {
				t.Errorf("%v.Mul(%v) = %v (raw %d), want %v (raw %d)", tt.a, tt.b, got, got, tt.want, tt.want)
			}
		})
	}

	// Every product is within half a unit of the exact one, ties away from zero, and negating an
	// operand negates the product.
	qs := raws(1, 400)
	for _, a := range qs {
		for _, b := range qs {
			p := int64(a) * int64(b)
			if q := p >> FracBits; q <= math.MinInt32 || q >= math.MaxInt32 {
				continue // The product or its negation may not fit a Q.
			}
			got := a.Mul(b)
			diff := int64(got)<<FracBits - p
			if diff > 1<<15 || diff < -1<<15 || (diff == 1<<15 && p < 0) || (diff == -1<<15 && p > 0) {
				t.Fatalf("%d.Mul(%d) = %d: %d/65536 units off the exact product", a, b, got, diff)
			}
			if a != Min && (-a).Mul(b) != -got {
				t.Fatalf("(-%d).Mul(%d) = %d, want %d", a, b, (-a).Mul(b), -got)
			}
		}
	}
}

func TestDiv(t *testing.T) {
	tests := []struct {
		name string
		a, b Q
		want Q
	}{
		{"integers", Int(12), Int(-4), Int(-3)},
		{"to half", One, Int(2), Half},
		{"identity", Min, One, Min},
		{"third", One, Int(3), Ratio(1, 3)},
		{"tie rounds up", 1, Int(2), 1},
		{"negative tie rounds down", -1, Int(2), -1},
		{"two thirds of a unit rounds up", 2, Int(3), 1},
		{"one third of a unit rounds to zero", 1, Int(3), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a.Div(tt.b); got != tt.want {
				t.Errorf("%v.Div(%v) = %v (raw %d), want %v (raw %d)", tt.a, tt.b, got, got, tt.want, tt.want)
			}
		})
	}

	// got*b is within |b|/2 of a*2^16, ties away from zero, and negation is symmetric.
	qs := raws(2, 400)
	for _, a := range qs {
		for _, b := range qs {
			if b == 0 {
				continue
			}
			n := int64(a) << FracBits
			if q := n / int64(b); q <= math.MinInt32 || q >= math.MaxInt32 {
				continue // The quotient or its negation may not fit a Q.
			}
			got := a.Div(b)
			diff := int64(got)*int64(b) - n
			ad, ab := diff, int64(b)
			if ad < 0 {
				ad = -ad
			}
			if ab < 0 {
				ab = -ab
			}
			awayFromZero := (diff > 0) == (n > 0)
			if 2*ad > ab || (2*ad == ab && !awayFromZero) {
				t.Fatalf("%d.Div(%d) = %d: off by %d/%d units", a, b, got, diff, b)
			}
			if a != Min && (-a).Div(b) != -got {
				t.Fatalf("(-%d).Div(%d) = %d, want %d", a, b, (-a).Div(b), -got)
			}
		}
	}
}

func TestSqrt(t *testing.T) {
	tests := []struct {
		a, want Q
	}{
		{0, 0},
		{One, One},
		{Int(4), Int(2)},
		{Ratio(1, 4), Half},
		{Int(2), 92682}, // √2 = 1.41421356 = 92681.9/65536.
		{1, 256},        // √(2^-16) = 2^-8.
		{-One, 0},       // Negative input returns 0 outside fixcheck builds.
	}
	for _, tt := range tests {
		if tt.a < 0 && checked {
			continue
		}
		if got := tt.a.Sqrt(); got != tt.want {
			t.Errorf("%v.Sqrt() = %v (raw %d), want %v (raw %d)", tt.a, got, got, tt.want, tt.want)
		}
	}

	// The result r is the nearest Q: (r-1/2)² <= a <= (r+1/2)², all in units of 2^-32.
	for _, a := range raws(3, 20000) {
		if a < 0 {
			continue
		}
		r := uint64(a.Sqrt())
		n4 := uint64(a) << (FracBits + 2)
		if (r > 0 && (2*r-1)*(2*r-1) > n4) || (2*r+1)*(2*r+1) < n4 {
			t.Fatalf("%d.Sqrt() = %d is not the nearest", a, r)
		}
	}
}

func TestRounding(t *testing.T) {
	tests := []struct {
		a            Q
		floor, round int
	}{
		{0, 0, 0},
		{Int(3), 3, 3},
		{Int(3) + Half - 1, 3, 3},
		{Int(3) + Half, 3, 4},
		{-Int(3) - Half + 1, -4, -3},
		{-Int(3) - Half, -4, -4},
		{Max, 32767, 32768},
		{Min, -32768, -32768},
	}
	for _, tt := range tests {
		if got := tt.a.Floor(); got != tt.floor {
			t.Errorf("%v.Floor() = %d, want %d", tt.a, got, tt.floor)
		}
		if got := tt.a.Round(); got != tt.round {
			t.Errorf("%v.Round() = %d, want %d", tt.a, got, tt.round)
		}
	}
}

func TestAllocs(t *testing.T) {
	src := []byte("-1234.56789")
	var dst [32]byte
	allocs := testing.AllocsPerRun(100, func() {
		q, _ := Parse(src)
		_, _ = Parse(src[:6]) // "-1234.", a syntax error: the error value must not allocate either.
		_ = q.AppendFormat(dst[:0])
	})
	if allocs != 0 {
		t.Errorf("Parse and AppendFormat allocated %v times, want 0", allocs)
	}
}
