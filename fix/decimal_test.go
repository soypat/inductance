package fix

import (
	"fmt"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		in   string
		want Q
		err  error
	}{
		{"0", 0, nil},
		{"-0", 0, nil},
		{"+1", One, nil},
		{"-1", -One, nil},
		{"2.5", Ratio(5, 2), nil},
		{"0.1", 6554, nil}, // 6553.6 rounds up.
		{"007.50", Ratio(15, 2), nil},
		{"32767.99998", Max, nil},
		{"-32768", Min, nil},
		{"0.00000762939453125", 1, nil},   // Exactly half a unit: away from zero.
		{"-0.00000762939453125", -1, nil}, // Mirror of the above.
		{"0.00000762939453124", 0, nil},   // Just below half a unit.
		{"0.000007629394531249999999", 0, nil},
		{"0.000007629394531250000001", 1, nil}, // Past the 17th digit, above half a unit.
		{"32767.999995", 0, ErrRange},          // Rounds to 32768.
		{"32768", 0, ErrRange},
		{"-32768.00001", 0, ErrRange},
		{"99999999999999999999", 0, ErrRange},
		{"", 0, ErrSyntax},
		{"-", 0, ErrSyntax},
		{".5", 0, ErrSyntax},
		{"1.", 0, ErrSyntax},
		{"1.2.3", 0, ErrSyntax},
		{" 1", 0, ErrSyntax},
		{"1e3", 0, ErrSyntax},
		{"--1", 0, ErrSyntax},
		{"0x10", 0, ErrSyntax},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := Parse([]byte(tt.in))
			if err != tt.err || got != tt.want {
				t.Errorf("Parse(%q) = %v (raw %d), %v; want %v (raw %d), %v", tt.in, got, got, err, tt.want, tt.want, tt.err)
			}
		})
	}
}

func TestFormat(t *testing.T) {
	tests := []struct {
		in   Q
		want string
	}{
		{0, "0"},
		{One, "1"},
		{-One, "-1"},
		{Half, "0.5"},
		{-Half, "-0.5"},
		{Ratio(1, 10), "0.1"},
		{Ratio(-1, 3), "-0.33333"},
		{1, "0.00002"},
		{Max, "32767.99998"},
		{Min, "-32768"},
	}
	for _, tt := range tests {
		if got := tt.in.String(); got != tt.want {
			t.Errorf("Q(%d).String() = %q, want %q", tt.in, got, tt.want)
		}
	}

	// Every fraction formats with the fewest digits that parse back, and every value round trips.
	check := func(q Q) {
		s := q.AppendFormat(nil)
		got, err := Parse(s)
		if err != nil || got != q {
			t.Fatalf("Parse(%q) = %d, %v; want %d", s, got, err, q)
		}
	}
	for f := Q(0); f < One; f++ {
		check(f)
		check(-f)
		check(Int(-12345) + f)
		s := f.AppendFormat(nil)
		digits := len(s) - len("0.")
		for m, pow := 1, uint64(10); m < digits; m, pow = m+1, pow*10 {
			c := (uint64(f)*pow + 1<<15) >> FracBits
			short := fmt.Sprintf("0.%0*d", m, c)
			if c == pow {
				short = "1"
			}
			if got, _ := Parse([]byte(short)); got == f {
				t.Fatalf("%d formats as %s, but %s is shorter and parses back", f, s, short)
			}
		}
	}
	for _, q := range raws(4, 20000) {
		check(q)
	}
}
