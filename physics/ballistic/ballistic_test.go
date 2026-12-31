package ballistic_test

import (
	"math"
	"testing"

	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/physics"
	. "github.com/soypat/inductance/physics/ballistic"
	"github.com/soypat/inductance/physics/materialconst"
)

const (
	gram = physics.Gram
	mm   = physics.Millimetre
)

func parabellum() Round {
	return Round{Solid: Solid{Mass: 745 * gram / 100, Caliber: 9 * mm}, Drag: fix.Ratio(3, 10), Speed: fix.Int(350), Barrel: 100 * mm, Burn: 30 * mm, Powder: 4 * gram / 10}
}

func ball762() Round {
	return Round{Solid: Solid{Mass: 95 * gram / 10, Caliber: 782 * mm / 100}, Drag: fix.Ratio(3, 10), Speed: fix.Int(838), Barrel: 530 * mm, Burn: 120 * mm, Powder: 29 * gram / 10}
}

func TestBarrel(t *testing.T) {
	r := parabellum()
	if v := r.SpeedFrom(r.Barrel); (v - r.Speed).Abs() > 1 {
		t.Errorf("%v m/s from the test barrel", v)
	}
	last, gain := fix.Q(0), fix.Max
	for l := 50 * mm; l <= 400*mm; l += 50 * mm {
		v := r.SpeedFrom(l)
		if v <= last || v-last >= gain {
			t.Errorf("%d mm: %v m/s after %v", l/mm, v, last)
		}
		last, gain = v, v-last
	}
	light, heavy := r.Recoil(r.Barrel, physics.Kilogram), r.Recoil(r.Barrel, 2*physics.Kilogram)
	if light < fix.Int(3) || light > fix.Int(4) || heavy >= light {
		t.Errorf("recoil %v and %v m/s", light, heavy)
	}
}

// What a round is made of decides what it does to armour and flesh, and a core meets armour instead of what is around it.
func TestPunch(t *testing.T) {
	speed := fix.Int(838)
	of := func(c Composition) Round {
		r := ball762()
		r.Composition = c
		return r
	}
	cored := ball762()
	cored.Core = Solid{Mass: 52 * gram / 10, Caliber: 62 * mm / 10, Composition: Steel}
	soft, ball, cast, steel, tungsten := of(SoftPoint), of(Jacketed), of(Cast), of(Steel), of(Tungsten)
	last := int32(0)
	for _, r := range []*Round{&soft, &ball, &cast, &cored, &steel, &tungsten} {
		punch := r.Punch(speed)
		if punch <= last {
			t.Errorf("%v with core %v: %d J/cm² after %d", r.Composition, r.Core, punch, last)
		}
		last = punch
	}
	if got := ball.Punch(speed); got < 6900 || got > 7000 { // 3336 J on 0.480 cm².
		t.Errorf("7.62 has %d J/cm²", got)
	}
}

// A pointed rifle bullet hardly slows down in what it is through before it tumbles, and tumbles in a trunk.
func TestFlesh(t *testing.T) {
	const arm, leg, trunk = 8 * fix.One / 100, 14 * fix.One / 100, fix.One / 4
	for _, tc := range []struct {
		name        string
		made        Composition
		gone, thick fix.Q
		least, most float64 // Of its energy that stays there.
	}{
		{"pointed, arm", Pointed, 0, arm, 0.12, 0.15},
		{"pointed, leg", Pointed, 0, leg, 0.20, 0.25},
		{"pointed, trunk", Pointed, 0, trunk, 0.63, 0.72},
		{"pointed, arm behind a trunk", Pointed, trunk, arm, 0.45, 0.55},
		{"round, arm", Jacketed, 0, arm, 0.27, 0.35},
		{"round, trunk", Jacketed, 0, trunk, 0.63, 0.72},
		{"soft point, arm", SoftPoint, 0, arm, 0.50, 0.60},
		{"steel, trunk", Steel, 0, trunk, 0.33, 0.40},
		{"steel, nothing in the way", Steel, 0, 0, 0, 0},
	} {
		r := ball762()
		r.Composition = tc.made
		f := r.Flesh()
		left := float(f.Slows(tc.gone, tc.thick))
		if stays := 1 - left*left; stays < tc.least || stays > tc.most {
			t.Errorf("%s: %.2f of its energy stays there, want %v to %v", tc.name, stays, tc.least, tc.most)
		}
	}
	if stuck := new(Flesh); stuck.Slows(0, arm) != 0 {
		t.Error("what goes through nothing gets through an arm")
	}
}

// Fragments leave as fast as Gurney's equation says, faster the more filler there is for each gram of the case.
func TestFragment(t *testing.T) {
	for _, tc := range []struct {
		name        string
		filler      Filler
		speed, size float64 // Metres per second and millimetres.
	}{
		{"as much filler as case", Filler{Explosive: 100 * gram, Case: 100 * gram, Fragments: 100}, 1992, 6.2},
		{"thick case", Filler{Explosive: 100 * gram, Case: 400 * gram, Fragments: 400}, 1150, 6.2},
		{"thick case in large pieces", Filler{Explosive: 100 * gram, Case: 400 * gram, Fragments: 50}, 1150, 12.5},
		{"no case", Filler{Explosive: 100 * gram}, 0, 0},
	} {
		piece, v := tc.filler.Fragment()
		speed, size := float(v), 1000*float(piece.Caliber.Metres())
		if math.Abs(speed-tc.speed) > .01*tc.speed || math.Abs(size-tc.size) > .03*tc.size {
			t.Errorf("%s: %v m/s and %v mm, want %v and %v", tc.name, speed, size, tc.speed, tc.size)
		}
	}
	const area = fix.One * 6 / 10
	sure := Sure(850, area)
	if near, far := Hits(850, sure-fix.One/8, area, 0), Hits(850, sure+fix.One/8, area, 0); near != 1 || far != 0 {
		t.Errorf("%d and %d hits around the distance of one", near, far)
	}
	if whole, half := Hits(850, fix.Int(2), area, 0), Hits(850, fix.Int(4), area, 0); whole/4 != half {
		t.Errorf("%d hits at 2 m and %d at 4", whole, half)
	}
}

func TestDirected(t *testing.T) {
	heat := Filler{Explosive: 45 * gram, Form: Shaped}
	e, punch := heat.Directed(40 * mm)
	if e.Joules() != 28_242 || punch != 128_000 {
		t.Errorf("a jet of %d J and %d J/cm²", e.Joules(), punch)
	}
	if _, wide := heat.Directed(80 * mm); wide != 4*punch {
		t.Errorf("%d J/cm² for twice the caliber, after %d", wide, punch)
	}
	heat.Form = Bursting
	if e, punch := heat.Directed(40 * mm); e != 0 || punch != 0 {
		t.Errorf("a burst throws a jet of %d mJ and %d J/cm²", e, punch)
	}
}

// Flights of a second or less in ticks, against the equations of motion.
func TestFlight(t *testing.T) {
	const hz = 60
	r := ball762()
	reach := r.Reach(r.Drag, materialconst.Air)
	for _, tc := range []struct {
		name  string
		vel   Vec
		reach fix.Q
		wind  Vec
		fall  fix.Q
		want  [3]float64 // Metres after a second.
	}{
		{"thrown in a vacuum", Vec{X: fix.Int(10), Z: fix.Int(5)}, 0, Vec{}, physics.Gravity, [3]float64{10, 0, 5 - 9.80665/2}},
		{"slowed down by air", Vec{X: fix.Int(838)}, reach, Vec{}, 0, [3]float64{logged(838, reach), 0, 0}},
		{"the other way", Vec{Y: -fix.Int(838)}, reach, Vec{}, 0, [3]float64{0, -logged(838, reach), 0}},
		{"carried by wind", Vec{}, fix.Int(5), Vec{X: fix.Int(10)}, 0, [3]float64{10 - logged(10, fix.Int(5)), 0, 0}},
		{"with the wind", Vec{X: fix.Int(10)}, fix.Int(5), Vec{X: fix.Int(10)}, 0, [3]float64{10, 0, 0}},
	} {
		f := Flight{Vel: tc.vel}
		for range hz {
			f.Step(tc.reach, tc.wind, tc.fall, hz)
		}
		for i, got := range [3]fix.Q{f.Pos.X, f.Pos.Y, f.Pos.Z} {
			if math.Abs(float(got)-tc.want[i]) > 2e-3*math.Abs(tc.want[i])+5e-3 {
				t.Errorf("%s: %v along axis %d, want %.3f", tc.name, got, i, tc.want[i])
			}
		}
	}
	f := Flight{Vel: Vec{X: fix.Int(2000)}} // A tick in water, which is many lengths.
	f.Step(fix.One/2, Vec{}, 0, hz)
	if f.Vel.X <= 0 || f.Vel.X > fix.Int(40) {
		t.Errorf("%v m/s after a tick in water", f.Vel.X)
	}
}

// logged is how far something gets in a second of drag.
func logged(speed float64, reach fix.Q) float64 {
	l := float(reach)
	return l * math.Log(1+speed/l)
}

// Drop is what comes out of Flight.Step for a flat shot.
func TestDrop(t *testing.T) {
	const hz = 1000
	nine, ball := parabellum(), ball762()
	for _, tc := range []struct {
		name string
		r    *Round
		drag fix.Q
		dist fix.Q
	}{
		{"9 mm at 25 m", &nine, nine.Drag, fix.Int(25)},
		{"9 mm at 300 m", &nine, nine.Drag, fix.Int(300)},
		{"7.62 at 300 m", &ball, ball.Drag, fix.Int(300)},
		{"7.62 at 1000 m", &ball, ball.Drag, fix.Int(1000)},
		{"7.62 at 300 m on the moon, but for its gravity", &ball, 0, fix.Int(300)},
	} {
		reach := tc.r.Reach(tc.drag, materialconst.Air)
		f := Flight{Vel: Vec{X: tc.r.Speed}}
		var was Flight
		ticks := 0
		for ; f.Pos.X < tc.dist; ticks++ {
			was = f
			f.Step(reach, Vec{}, physics.Gravity, hz)
		}
		part := float((tc.dist - was.Pos.X).Div(f.Pos.X - was.Pos.X))
		wantDrop := -(float(was.Pos.Z) + part*float((f.Pos.Z-was.Pos.Z)))
		wantTime := (float64(ticks-1) + part) / hz
		drop, seconds := Drop(tc.dist, tc.r.Speed, reach)
		t.Logf("%s: %v m in %v s", tc.name, drop, seconds)
		if math.Abs(float(drop)/wantDrop-1) > .015 || math.Abs(float(seconds)/wantTime-1) > .01 {
			t.Errorf("%s: %v m in %v s, want %.3f in %.3f", tc.name, drop, seconds, wantDrop, wantTime)
		}
	}
	if far, _ := Drop(fix.Int(30000), fix.Int(300), fix.One); far < 0 {
		t.Errorf("rises %v m", -far)
	}
}

// Nothing that a simulation calls allocates.
func TestAllocations(t *testing.T) {
	r, f := ball762(), Flight{Vel: Vec{X: fix.Int(838)}}
	var sum fix.Q
	n := testing.AllocsPerRun(10, func() {
		f.Step(r.Reach(r.Drag, materialconst.Air), Vec{}, physics.Gravity, 60)
		drop, _ := Drop(fix.Int(100), r.Speed, 0)
		body, _ := Behind(500*physics.Joule, r.Mass, 5300, 80*mm)
		sum += drop + fix.Q(body) + Through(fix.Half, 3) + fix.Q(r.Punch(r.Speed))
	})
	if n != 0 {
		t.Errorf("%v allocations", n)
	}
}

func BenchmarkStep(b *testing.B) {
	f := Flight{Vel: Vec{X: fix.Int(838), Z: fix.One}}
	for range b.N {
		f.Step(fix.Int(1100), Vec{Y: fix.One}, physics.Gravity, 60)
		if f.Vel.X < fix.Int(100) {
			f = Flight{Vel: Vec{X: fix.Int(838)}}
		}
	}
}

func BenchmarkDrop(b *testing.B) {
	for range b.N {
		sink, _ = Drop(fix.Int(100), fix.Int(838), fix.Int(1100))
	}
}

func BenchmarkBehind(b *testing.B) {
	for i := range b.N {
		e, _ := Behind(physics.Energy(500_000+i&255), 8*gram, 5300, 80*mm)
		sink = fix.Q(e)
	}
}

var sink fix.Q

func float(q fix.Q) float64 { return float64(q) / float64(fix.One) }
