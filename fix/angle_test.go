package fix

import (
	"math"
	"testing"
)

func TestSinCos(t *testing.T) {
	tests := []struct {
		a        Angle
		sin, cos Q
	}{
		{0, 0, One},
		{Deg90, One, 0},
		{Deg180, 0, -One},
		{Deg270, -One, 0},
	}
	for _, tt := range tests {
		if got := tt.a.Sin(); got != tt.sin {
			t.Errorf("Angle(%d).Sin() = %v, want %v", tt.a, got, tt.sin)
		}
		if got := tt.a.Cos(); got != tt.cos {
			t.Errorf("Angle(%d).Cos() = %v, want %v", tt.a, got, tt.cos)
		}
	}

	// Every angle: within one unit of the exact value, and symmetric under negation.
	for i := 0; i < 1<<16; i++ {
		a := Angle(i)
		exact := math.Sin(2*math.Pi*float64(i)/65536) * float64(One)
		if got := a.Sin(); math.Abs(float64(got)-exact) > 1 {
			t.Fatalf("Angle(%d).Sin() = %d, want %.3f", a, got, exact)
		}
		if a.Sin() != -(-a).Sin() {
			t.Fatalf("Angle(%d).Sin() = %d, but Sin of its negation is %d", a, a.Sin(), (-a).Sin())
		}
		if a.Cos() != (-a).Cos() {
			t.Fatalf("Angle(%d).Cos() = %d, but Cos of its negation is %d", a, a.Cos(), (-a).Cos())
		}
	}
}

func TestAtan2(t *testing.T) {
	tests := []struct {
		name string
		y, x Q
		want Angle
	}{
		{"origin", 0, 0, 0},
		{"+x", 0, One, 0},
		{"+y", One, 0, Deg90},
		{"-x", 0, -One, Deg180},
		{"-y", -One, 0, Deg270},
		{"diagonal", One, One, Deg45},
		{"third quadrant diagonal", -Int(7), -Int(7), Deg180 + Deg45},
		{"largest diagonal", Max, Max, Deg45},
		{"smallest diagonal", Min, Min, Deg180 + Deg45},
		{"tiny vectors keep their angle", 1, -1, Deg180 - Deg45},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Atan2(tt.y, tt.x); got != tt.want {
				t.Errorf("Atan2(%v, %v) = %d, want %d", tt.y, tt.x, got, tt.want)
			}
		})
	}

	// Within one unit of the exact angle, and mirror symmetric.
	qs := raws(5, 300)
	for _, y := range qs {
		for _, x := range qs {
			if x == Min || y == Min || (x == 0 && y == 0) {
				continue // Negating Min overflows; the origin has no mirror image.
			}
			got := Atan2(y, x)
			exact := math.Atan2(float64(y), float64(x)) * 65536 / (2 * math.Pi)
			if d := math.Abs(float64(int16(got - Angle(int64(math.Round(exact)))))); d > 1 {
				t.Fatalf("Atan2(%d, %d) = %d, want %.3f", y, x, got, exact)
			}
			if m := Atan2(-y, x); m != -got {
				t.Fatalf("Atan2(%d, %d) = %d, but Atan2(%d, %d) = %d", y, x, got, -y, x, m)
			}
			if m := Atan2(y, -x); m != Deg180-got {
				t.Fatalf("Atan2(%d, %d) = %d, but Atan2(%d, %d) = %d", y, x, got, y, -x, m)
			}
		}
	}
}

func TestDegrees(t *testing.T) {
	tests := []struct {
		d    Q
		want Angle
	}{
		{0, 0},
		{Int(45), Deg45},
		{Int(90), Deg90},
		{Int(-90), Deg270},
		{Int(360), 0},
		{Int(450), Deg90},
		{Ratio(360, 65536), 1},
	}
	for _, tt := range tests {
		if got := Degrees(tt.d); got != tt.want {
			t.Errorf("Degrees(%v) = %d, want %d", tt.d, got, tt.want)
		}
	}
}
