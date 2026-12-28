package physics_test

import (
	"math"
	"testing"

	"github.com/soypat/inductance/fix"
	. "github.com/soypat/inductance/physics"
)

func TestEnergyAndMomentum(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mass     Mass
		speed    fix.Q
		joules   float64
		momentum float64 // N·s
	}{
		{"9 mm", 745 * Gram / 100, fix.Int(350), 456.3, 2.6075},
		{"backwards", 745 * Gram / 100, -fix.Int(350), 456.3, 0},
		{"rod of a tank gun", 4600 * Gram, fix.Int(1600), 5.888e6, 7360},
		{"splinter", Milligram, fix.Int(2000), 2, .002},
		{"what falls off a table", Kilogram, fix.Ratio(38, 10), 7.22, 3.8},
		{"nothing", 0, fix.Int(100), 0, 0},
		{"more momentum than fits", 2000 * Kilogram, fix.Int(1000), 1e9, float(fix.Max)},
	} {
		if got := float64(KineticEnergy(tc.mass, tc.speed)) / float64(Joule); math.Abs(got-tc.joules) > 1e-3*tc.joules+1e-3 {
			t.Errorf("%s: %v J, want %v", tc.name, got, tc.joules)
		}
		if got := float(Momentum(tc.mass, tc.speed)); math.Abs(got-tc.momentum) > 1e-3*tc.momentum+1e-4 {
			t.Errorf("%s: %v N·s, want %v", tc.name, got, tc.momentum)
		}
	}
}

// What sticks to something moves on with it. Energy and momentum are the same before and after.
func TestStick(t *testing.T) {
	for _, tc := range []struct {
		name     string
		m, other Mass
		moves    Energy
	}{
		{"into nothing", 8 * Gram, 0, 500 * Joule},
		{"into as much", 8 * Gram, 8 * Gram, 250 * Joule},
		{"into a vest", 8 * Gram, 24 * Gram, 125 * Joule},
		{"into a wall", 8 * Gram, 2000 * Kilogram, 1},
		{"nothing", 0, Gram, 0},
	} {
		e := 500 * Joule
		moves, spent := Stick(e, tc.m, tc.other)
		if moves != tc.moves {
			t.Errorf("%s: %d mJ move on, want %d", tc.name, moves, tc.moves)
		}
		if tc.m == 0 {
			continue
		}
		if moves+spent != e {
			t.Errorf("%s: %d and %d mJ of %d", tc.name, moves, spent, e)
		}
		before, after := math.Sqrt(float64(e)*float64(tc.m)), math.Sqrt(float64(moves)*(float64(tc.m)+float64(tc.other)))
		if tc.moves > Joule && math.Abs(after/before-1) > 1e-3 {
			t.Errorf("%s: %.3f of the momentum is left", tc.name, after/before)
		}
	}
}

func TestDrag(t *testing.T) {
	nine := Disc(9 * Millimetre)
	for _, tc := range []struct {
		name   string
		drag   fix.Q
		medium Density
		metres float64
	}{
		{"air", fix.Ratio(3, 10), Air, 650.6},
		{"twice the drag", fix.Ratio(6, 10), Air, 325.3},
		{"thin air", fix.Ratio(3, 10), Air / 2, 1301.2},
		{"water", fix.Ratio(3, 10), Water, .7807},
		{"vacuum", fix.Ratio(3, 10), 0, 0},
		{"no drag", 0, Air, 0},
	} {
		if got := float(RelaxationLength(745*Gram/100, nine, tc.drag, tc.medium)); math.Abs(got-tc.metres) > 1e-3*tc.metres {
			t.Errorf("%s: %v m, want %v", tc.name, got, tc.metres)
		}
	}
	length := fix.Int(200)
	for _, tc := range []struct{ dist, within float64 }{{0, 0}, {20, .001}, {100, .01}, {200, .035}, {400, .13}} {
		want := math.Exp(-tc.dist / 200)
		if got := float(Decay(fix.Q(tc.dist*65536), length)); math.Abs(got/want-1) > tc.within+1e-4 {
			t.Errorf("after %v m of 200 there is %v left, want %v", tc.dist, got, want)
		}
	}
	if Decay(fix.Int(4000), length) != 0 || Decay(fix.Int(4000), 0) != fix.One {
		t.Error("twenty lengths leave something, or a vacuum takes something")
	}
}

func TestBlastScale(t *testing.T) {
	for _, tc := range []struct {
		charge Mass
		want   float64
	}{{Kilogram, 1}, {8 * Kilogram, 2}, {Gram, .1}, {1000 * Kilogram, 10}, {0, 0}, {-Gram, 0}} {
		if got := float(BlastScale(tc.charge)); math.Abs(got-tc.want) > 1e-4 {
			t.Errorf("%d g: %v, want %v", tc.charge/Gram, got, tc.want)
		}
	}
	if got := TNT(75 * Gram); got != 313_800*Joule {
		t.Errorf("75 g of TNT have %d J", got.Joules())
	}
}

func TestSheet(t *testing.T) {
	if got := Sheet(5300, SquareMetre); got != 5300*Gram {
		t.Errorf("a square metre of 5.3 kg/m² weighs %d mg", got)
	}
	if got := Sheet(5300, Disc(8*Centimetre)); got < 26_600 || got > 26_700 {
		t.Errorf("a disc of 8 cm of 5.3 kg/m² weighs %d mg", got)
	}
	if got := Sheet(math.MaxInt32, math.MaxInt64); got != math.MaxInt32 {
		t.Errorf("too much weighs %d mg", got)
	}
}

func TestIntegers(t *testing.T) {
	const most = math.MaxUint64
	for _, tc := range []struct{ a, b, c, want uint64 }{
		{7, 3, 2, 10}, {most, most, most, most}, {most, 2, 1, most}, {1, 1, 0, most}, {1 << 40, 1 << 40, 1 << 50, 1 << 30}, {0, 5, 1, 0},
	} {
		if got := MulDiv(tc.a, tc.b, tc.c); got != tc.want {
			t.Errorf("%d*%d/%d is %d, want %d", tc.a, tc.b, tc.c, got, tc.want)
		}
	}
	for _, tc := range []struct {
		n      uint64
		degree int
		want   uint64
	}{{0, 2, 0}, {99, 2, 9}, {100, 2, 10}, {most, 2, 1<<32 - 1}, {26, 3, 2}, {27, 3, 3}, {most, 3, 2642245}} {
		if got := Root(tc.n, tc.degree); got != tc.want {
			t.Errorf("root %d of %d is %d, want %d", tc.degree, tc.n, got, tc.want)
		}
	}
	if Length(1500*Millimetre).Metres() != 3*fix.Half || Length(-1).Metres() != 0 || Energy(-5).Joules() != 0 {
		t.Error("metres or joules")
	}
}

// Heat that lies on a vest for as long as a lump of phosphorus burns gets nowhere, and gets through a pan.
func TestSoak(t *testing.T) {
	kevlar, steel, unknown := KevlarKM2(), Steel316L(), SK76()
	if got := kevlar.Soak(.0037); got < 600 {
		t.Errorf("it takes %.0f s through a vest", got)
	}
	if got := steel.Soak(.001); got > 1 {
		t.Errorf("it takes %.1f s through a millimetre of steel", got)
	}
	if unknown.Soak(.01) != 0 {
		t.Error("something is known of polyethylene")
	}
}

func float(q fix.Q) float64 { return float64(q) / float64(fix.One) }
