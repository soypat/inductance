package physics_test

import (
	"math"
	"testing"

	"github.com/soypat/inductance/fix"
	. "github.com/soypat/inductance/physics"
	"github.com/soypat/inductance/physics/materialconst"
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
		{"backwards", 745 * Gram / 100, -fix.Int(350), 456.3, -2.6075},
		{"rod of a tank gun", 4600 * Gram, fix.Int(1600), 5.888e6, 7360},
		{"splinter", Milligram, fix.Int(2000), 2, .002},
		{"what falls off a table", Kilogram, fix.Ratio(38, 10), 7.22, 3.8},
		{"nothing", 0, fix.Int(100), 0, 0},
		{"more momentum than fits", 2000 * Kilogram, fix.Int(1000), 1e9, float(fix.Max)},
	} {
		if got := float64(KineticEnergy(tc.mass, tc.speed)) / float64(Joule); math.Abs(got-tc.joules) > 1e-3*tc.joules+1e-3 {
			t.Errorf("%s: %v J, want %v", tc.name, got, tc.joules)
		}
		if got := float(Momentum(tc.mass, tc.speed)); math.Abs(got-tc.momentum) > 1e-3*math.Abs(tc.momentum)+1e-4 {
			t.Errorf("%s: %v N·s, want %v", tc.name, got, tc.momentum)
		}
	}
}

// The US Army measured 164.3 dB at 50 feet from an M26 grenade, whose 156 g of Composition B are worth some 200 g of TNT.
func TestExplosionIsHeard(t *testing.T) {
	for _, tc := range []struct {
		name    string
		charge  Mass
		dist    fix.Q
		pascals float64
		level   float64 // dB
	}{
		{"M26 at 50 feet", 200 * Gram, fix.Ratio(1524, 100), 3308, 164.4},
		{"M26 at 100 feet", 200 * Gram, fix.Ratio(3048, 100), 1620, 158.2},
		{"grenade at 3 m", 75 * Gram, fix.Int(3), 16195, 178.2},
		{"mine at 10 m", 5 * Kilogram, fix.Int(10), 22205, 180.9},
		{"where it lies", Kilogram, 0, 8.187e7, 252.2},
		{"ten times as far as the fit goes", Gram, fix.Int(500), 16.8, 118.1},
		{"no charge", 0, fix.Int(3), 0, 0},
	} {
		p := Overpressure(BlastScale(tc.charge), tc.dist)
		if got := float64(p); math.Abs(got-tc.pascals) > .01*tc.pascals+1 {
			t.Errorf("%s: %v Pa, want %v", tc.name, got, tc.pascals)
		}
		if got := float(Loudness(p)); math.Abs(got-tc.level) > .1 {
			t.Errorf("%s: %.2f dB, want %v", tc.name, got, tc.level)
		}
	}
	for _, scale := range []float64{.2, .42, 1.765, 11.4} { // Against the formula itself.
		for _, z := range []float64{.05, .2, .8, 3, 12, 50, 120, 600} {
			want := scale * 6.7 * math.Sqrt(1+math.Pow(z/.23, 4)) / (z * z * math.Cbrt(1+math.Pow(z/1.55, 3)))
			if dist := z * scale; dist < 30_000 {
				if got := float(BlastImpulse(fix.Q(scale*65536), fix.Q(dist*65536))); math.Abs(got-want) > .01*want+1e-4 {
					t.Errorf("%v times the reach, scaled %v m away: %v Pa·s, want %v", scale, z, got, want)
				}
			}
		}
	}
	if BlastImpulse(0, fix.One) != 0 || BlastImpulse(fix.One, 0) <= 0 {
		t.Error("impulse of nothing, or none where it lies")
	}
	for _, p := range []Pressure{1, 2, 3, 1000, 65535, 65536, 8.187e7, 1 << 62} {
		if got, want := float(Loudness(p)), 20*math.Log10(float64(p)/20e-6); math.Abs(got-want) > .001 {
			t.Errorf("%d Pa: %v dB, want %v", p, got, want)
		}
	}
}

// The pressure in a closed room goes with the charge over its volume, and strong waves outrun sound.
func TestConfined(t *testing.T) {
	for _, tc := range []struct {
		charge  Mass
		volume  fix.Q
		pascals float64
	}{{Kilogram, fix.Int(1000), 4350}, {5500 * Gram, fix.Int(57), 419_737}, {75 * Gram, fix.Int(30), 10_875}, {Kilogram, 0, 0}, {0, fix.One, 0}} {
		if got := float64(Confined(Burnt(tc.charge), tc.volume)); math.Abs(got-tc.pascals) > .001*tc.pascals {
			t.Errorf("%d g in %v m³: %v Pa, want %v", tc.charge/Gram, float(tc.volume), got, tc.pascals)
		}
	}
	for _, tc := range []struct {
		p     Pressure
		speed float64
	}{{0, 343}, {-5, 343}, {Atmosphere, 467.5}, {419_737, 731}, {10 * Atmosphere, 1061}} {
		if got := float(FrontSpeed(tc.p)); math.Abs(got-tc.speed) > 1 {
			t.Errorf("%d Pa: %.1f m/s, want %v", tc.p, got, tc.speed)
		}
	}
}

func TestTurning(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mass     Mass
		long     Length
		spin     fix.Q // rad/s
		inertia  float64
		momentum float64 // N·m·s
		pull     float64 // N, of all its mass in the middle.
	}{
		{"rifle", 4 * Kilogram, 800 * Millimetre, fix.Int(5), .85333, 4.2667, 40},
		{"recoilless rifle", 20 * Kilogram, 850 * Millimetre, fix.Int(3), 4.81667, 14.45, 76.5},
		{"backwards", 20 * Kilogram, 850 * Millimetre, -fix.Int(3), 4.81667, -14.45, 76.5},
		{"clock hand", 10 * Gram, 100 * Millimetre, fix.Ratio(105, 1000), 3.3333e-5, 3.5e-6, 5.5e-6},
		{"at rest", Kilogram, Metre, 0, .33333, 0, 0},
		{"nothing", 0, Metre, fix.Int(9), 0, 0, 0},
		{"without inertia", 0, 0, -fix.Int(2), 0, 0, 0},
		{"faster than fits", 2000 * Kilogram, 100 * Metre, fix.Int(30000), 6.66667e6, float(fix.Max), float(fix.Max)},
	} {
		i := Rod(tc.mass, tc.long)
		if got := float64(i) / float64(KilogramSquareMetre); math.Abs(got-tc.inertia) > 1e-4*tc.inertia {
			t.Errorf("%s: %v kg·m², want %v", tc.name, got, tc.inertia)
		}
		l := AngularMomentum(i, tc.spin)
		if got := float(l); math.Abs(got-tc.momentum) > 1e-3*math.Abs(tc.momentum)+2e-5 {
			t.Errorf("%s: %v N·m·s, want %v", tc.name, got, tc.momentum)
		}
		if back := float(Spin(l, i)); math.Abs(tc.momentum) > 1 && l < fix.Max && math.Abs(back-float(tc.spin)) > 1e-3 {
			t.Errorf("%s: %v rad/s from its momentum, want %v", tc.name, back, float(tc.spin))
		}
		if got := float(Centripetal(tc.mass, tc.long/2, tc.spin)); math.Abs(got-tc.pull) > 1e-3*tc.pull+2e-5 {
			t.Errorf("%s: pulls with %v N, want %v", tc.name, got, tc.pull)
		}
	}
	if left, right := Spin(-fix.One, 0), Spin(fix.One, 0); left != -fix.Max || right != fix.Max || Spin(0, 0) != 0 {
		t.Errorf("without inertia: %v and %v rad/s", float(left), float(right))
	}
	if got := float(Weight(Kilogram)); math.Abs(got-9.80665) > 1e-4 {
		t.Errorf("a kilogram weighs %v N", got)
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
		{"air", fix.Ratio(3, 10), materialconst.Air, 650.6},
		{"twice the drag", fix.Ratio(6, 10), materialconst.Air, 325.3},
		{"thin air", fix.Ratio(3, 10), materialconst.Air / 2, 1301.2},
		{"water", fix.Ratio(3, 10), materialconst.Water, .7807},
		{"vacuum", fix.Ratio(3, 10), 0, 0},
		{"no drag", 0, materialconst.Air, 0},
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
	kevlar, steel, unknown := materialconst.KevlarKM2(), materialconst.Steel316L(), materialconst.SK76()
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
