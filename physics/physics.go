// Package physics has units of measure and the laws that go from one to another: energy, momentum, drag, collisions, how
// things turn, the size of explosions, and what a material withstands. It knows nothing of guns, bodies or games.
// Package physics/projectile builds on it, and package physics/materialconst holds what is known of real materials.
//
// Quantities of a data sheet are integers of a small unit, each with a type of its own: [Mass], [Length], [Area],
// [Density], [Areal], [Energy], [Inertia]. Those that a simulation moves by are of type [fix.Q], in metres, seconds and newton
// seconds. So every function that takes no float64 gives the same result on every machine, allocates nothing and may be
// called in a tick. What does not fit its type becomes the greatest number that does, and never wraps around.
//
// [Material] is the exception. It works with float64, to write tables and to check them. Not every machine rounds those
// alike, so a lockstep simulation must not call it: write what comes out of it as a number, and let a test compare them.
//
// Collisions here means what two things exchange when they meet. Who meets whom is up to the simulation.
package physics

import (
	"math"
	"math/bits"

	"github.com/soypat/inductance/fix"
)

// Mass is a number of milligrams, up to two tonnes. Write it as 95*Gram/10.
type Mass int32

const (
	Milligram Mass = 1
	Gram           = 1000 * Milligram
	Kilogram       = 1000 * Gram
)

// Length is a number of micrometres, up to two kilometres. Write it as 782*Millimetre/100.
type Length int32

const (
	Micrometre Length = 1
	Millimetre        = 1000 * Micrometre
	Centimetre        = 10 * Millimetre
	Metre             = 100 * Centimetre
)

// Area is a number of square micrometres.
type Area int64

const (
	SquareMillimetre Area = 1e6
	SquareMetre           = 1e6 * SquareMillimetre
)

// Energy is a number of millijoules.
type Energy int64

const (
	Joule     Energy = 1000
	Kilojoule        = 1000 * Joule
)

// Inertia is a moment of inertia, a number of g·mm²: how much angular momentum it takes to turn something about an axis.
type Inertia int64

const KilogramSquareMetre Inertia = 1e9

// Density is a number of grams per cubic metre. Package physics/materialconst has those of air and water.
type Density int32

// Areal is a number of grams per square metre, by which sheets and plates are compared.
type Areal int32

// Pressure is a number of pascals.
type Pressure int64

const (
	Pascal     Pressure = 1
	Atmosphere Pressure = 101_325
)

const (
	// Gravity is that of the Earth in m/s².
	Gravity fix.Q = 642_689 // 9.80665

	tntPerGram   = 4184   // Joules,
	burntPerGram = 14_500 // and with those of what is left of it as that burns with the air.
	soundSpeed   = 343 * fix.One
)

// Metres returns l in metres, rounded down.
func (l Length) Metres() fix.Q {
	return Q(MulDiv(uint64(max(l, 0)), uint64(fix.One), uint64(Metre)))
}

// Joules returns e in joules, rounded down.
func (e Energy) Joules() int32 { return Int32(uint64(max(e, 0) / Joule)) }

// Disc returns the area of a disc, such as the section of a round.
func Disc(diameter Length) Area {
	return Area(MulDiv(uint64(diameter)*uint64(diameter), 785398, 1e6))
}

// Sheet returns the mass of so much of a sheet.
func Sheet(areal Areal, size Area) Mass {
	return Mass(Int32(MulDiv(uint64(areal), uint64(size), 1e9)))
}

// KineticEnergy returns that of a mass at a speed in m/s.
func KineticEnergy(m Mass, speed fix.Q) Energy {
	v := uint64(speed.Abs())
	return Energy(min(MulDiv(uint64(m), v*v, 2000<<(2*fix.FracBits)), math.MaxInt64))
}

// Momentum returns that of a mass at a speed in m/s, in newton seconds. It goes the same way.
func Momentum(m Mass, speed fix.Q) fix.Q {
	return scale(speed, uint64(max(m, 0)), uint64(Kilogram))
}

// Stick returns what becomes of the energy of m when it runs into something at rest that it then moves on with.
// Momentum is kept, so a part of the energy moves both, the smaller the more the other weighs. The rest is spent on
// bending and breaking them.
func Stick(e Energy, m, other Mass) (moves, spent Energy) {
	if m <= 0 || e <= 0 {
		return 0, 0
	}
	moves = Energy(MulDiv(uint64(e), uint64(m), uint64(m)+uint64(max(other, 0))))
	return moves, e - moves
}

// RelaxationLength returns the metres in which drag takes the speed of something down to 37%: 2m/(ρ·c·A). Drag is its
// coefficient c, some 0.3 for a bullet and 0.5 for a ball. Zero means that nothing slows it down, as in a vacuum.
func RelaxationLength(m Mass, section Area, drag fix.Q, medium Density) fix.Q {
	if m <= 0 || section <= 0 || drag <= 0 || medium <= 0 {
		return 0
	}
	const squared = 1 << (2 * fix.FracBits)
	return max(Q(MulDiv(uint64(m)*2e9/uint64(medium), squared, MulDiv(uint64(section), uint64(drag), 1))), 1)
}

// Decay returns exp(-dist/length), the share of a speed that is left after some metres of drag, for its relaxation length.
// It is within 1% for half of that, and within 3.5% for all of it. A length of zero is no drag.
func Decay(dist, length fix.Q) fix.Q {
	if length <= 0 || dist <= 0 {
		return fix.One
	}
	x := int64(dist) << 12 / int64(length) // A sixteenth.
	if x >= int64(fix.One) {
		return 0
	}
	f := fix.One - fix.Q(x)
	for range 4 {
		f = f.Mul(f)
	}
	return f
}

// Rod returns the inertia of a thin rod of that mass about one of its ends: ml²/3.
func Rod(m Mass, long Length) Inertia {
	l := uint64(max(long, 0))
	return Inertia(min(MulDiv(l*l, uint64(max(m, 0)), 3e9), math.MaxInt64))
}

// AngularMomentum returns that of something that turns at a speed in rad/s, in newton metre seconds, the same way around. A moment in
// newton metres changes it by as much in each second.
func AngularMomentum(i Inertia, spin fix.Q) fix.Q {
	return scale(spin, uint64(max(i, 0)), uint64(KilogramSquareMetre))
}

// Spin returns the speed in rad/s at which something of that inertia has so much angular momentum.
func Spin(momentum fix.Q, i Inertia) fix.Q {
	return scale(momentum, uint64(KilogramSquareMetre), uint64(max(i, 0)))
}

// Weight returns the force in newtons that holds m up on Earth.
func Weight(m Mass) fix.Q { return Momentum(m, Gravity) }

// Centripetal returns the force in newtons that holds m on a circle at a speed in rad/s: mω²r. It pulls as hard on whoever swings it.
func Centripetal(m Mass, radius Length, spin fix.Q) fix.Q {
	v := uint64(spin.Abs())
	return Q(MulDiv(MulDiv(v*v, uint64(max(radius, 0)), uint64(Metre)<<fix.FracBits), uint64(max(m, 0)), uint64(Kilogram)))
}

// TNT returns the energy of so much of it.
func TNT(m Mass) Energy { return Energy(m) * tntPerGram }

// Burnt returns the energy of so much TNT once what is left of it has burned with the air. In the open that comes too late for the
// wave. Between walls it counts.
func Burnt(m Mass) Energy { return Energy(m) * burntPerGram }

// Confined returns how far the pressure rises where an energy heats the air between walls that let nothing out: (γ-1)·E/V, for a
// volume in cubic metres. Gas that hot has a γ of 1.3.
func Confined(e Energy, volume fix.Q) Pressure {
	if volume <= 0 {
		return 0
	}
	return Pressure(min(MulDiv(uint64(max(e, 0)), 3<<fix.FracBits, uint64(volume)*10*uint64(Joule)), math.MaxInt64))
}

// BlastScale returns the cube root of a charge in kilograms. By the law of Hopkinson and Cranz an explosion of that mass does at
// so many times the distance, and in so many times the time, what one of a kilogram does.
func BlastScale(charge Mass) fix.Q {
	return Q(Root(MulDiv(uint64(max(charge, 0)), 1<<(3*fix.FracBits), uint64(Kilogram)), 3))
}

// Overpressure returns how far the wave of an explosion raises the pressure of the air, at so many metres from a charge in the open
// whose BlastScale is given. It is the fit of Kinney and Graham to charges of TNT. Zero comes from no charge.
func Overpressure(scale, dist fix.Q) Pressure {
	if scale <= 0 {
		return 0
	}
	const far = 500 * fix.One // Beyond, it fades with the distance alone.
	z := max(MulDiv(uint64(max(dist, 0)), uint64(fix.One), uint64(scale)), 1)
	near := min(z, uint64(far))
	// one returns 1 + (near/by)², for by in thousandths, with the bits of a fix.Q.
	one := func(by uint64) uint64 {
		x := near * 1000 / by
		return x*x>>fix.FracBits + uint64(fix.One)
	}
	p := MulDiv(808*uint64(Atmosphere), one(4500), uint64(fix.One))
	for _, by := range [...]uint64{48, 320, 1350} {
		p = MulDiv(p, uint64(fix.One), Root(one(by)<<fix.FracBits, 2))
	}
	return Pressure(MulDiv(p, near, z))
}

// BlastImpulse returns how many pascal seconds such a wave does to what it passes, until the pressure is back to that of the air. It is
// another fit of Kinney and Graham.
func BlastImpulse(scale, dist fix.Q) fix.Q {
	if scale <= 0 {
		return 0
	}
	z := max(MulDiv(uint64(max(dist, 0)), uint64(fix.One), uint64(scale)), uint64(fix.One)/100)
	// 6.7·√(1 + (z/0.23)⁴) / (z²·∛(1 + (z/1.55)³)), all with the bits of a fix.Q.
	const one = uint64(fix.One)
	mul := func(a, b uint64) uint64 { return MulDiv(a, b, one) }
	near, far := z*1000/230, z*1000/1550
	top, under := mul(near, near), far
	if top < 1<<31 { // Beyond, the 1 is lost.
		top = Root(top*top+one*one, 2)
	}
	if cube := mul(mul(far, far), far); cube < 1<<31 {
		under = Root((cube+one)<<(2*fix.FracBits), 3)
	}
	return Q(MulDiv(MulDiv(67*top, one, max(10*mul(mul(z, z), under), 1)), uint64(scale), one))
}

// FrontSpeed returns how many metres a second a wave covers that raises the pressure so far. The faint ones go at the speed of sound.
func FrontSpeed(p Pressure) fix.Q {
	const squared = 1 << (2 * fix.FracBits)
	return Q(MulDiv(Root(squared+MulDiv(uint64(max(p, 0)), 6*squared, 7*uint64(Atmosphere)), 2), uint64(soundSpeed), uint64(fix.One)))
}

// Loudness returns the level of a peak of pressure in decibels above 20 µPa, the faintest that people hear, or zero if it is fainter.
func Loudness(p Pressure) fix.Q {
	if p <= 0 {
		return 0
	}
	n := uint64(p)
	whole := bits.Len64(n) - 1
	x := n << (63 - whole) >> 32 // From 1 to 2, with 31 bits.
	log := uint64(whole)
	for range fix.FracBits { // Its square is twice as far, and tells the next bit of the logarithm.
		x = x * x >> 31
		log = log<<1 | x>>32
		x >>= x >> 32
	}
	return Q(log*60206/10000) + 6_159_034 // 6.0206 for each doubling, on top of the 93.979 of a pascal.
}

// scale returns v*a/c with the sign of v, rounded toward zero, or the greatest number of that sign if it does not fit or c is zero.
func scale(v fix.Q, a, c uint64) fix.Q {
	switch {
	case v > 0:
		return Q(MulDiv(uint64(v), a, c))
	case v < 0:
		return -Q(MulDiv(uint64(-int64(v)), a, c))
	}
	return 0
}

// Q returns n, in units of 1/65536, as a fix.Q, or the greatest one if it does not fit.
func Q(n uint64) fix.Q { return fix.Q(min(n, math.MaxInt32)) }

// Int32 returns n, or the greatest int32 if it does not fit.
func Int32(n uint64) int32 { return int32(min(n, math.MaxInt32)) }

// MulDiv returns a*b/c rounded down, with a product of 128 bits. It returns the greatest number when the result does not fit or c is
// zero.
func MulDiv(a, b, c uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	if hi >= c {
		return math.MaxUint64
	}
	q, _ := bits.Div64(hi, lo, c)
	return q
}

// Root returns the square or cube root of n, for a degree of 2 or 3, rounded down.
func Root(n uint64, degree int) uint64 {
	r := uint64(0)
	for bit := uint64(1) << (63 / degree); bit > 0; bit >>= 1 {
		t := r | bit
		most := n / t // Division cannot overflow, where the power of t could.
		if degree == 3 {
			most /= t
		}
		if t <= most {
			r = t
		}
	}
	return r
}
