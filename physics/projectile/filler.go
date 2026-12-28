package projectile

import (
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/physics"
)

// Form is how a filler works on what the round touches. Every one also makes a blast.
type Form uint8

const (
	Bursting Form = iota // bursting
	// Shaped throws a jet through armour, whatever the speed of the round: HEAT.
	Shaped // shaped
	// Squash spreads on armour and knocks scabs off the inside: HESH.
	Squash // squash
)

// Filler is what a round carries. The zero value is none.
type Filler struct {
	Explosive  physics.Mass // As TNT. See physics.BlastScale for how far it reaches.
	Form       Form
	Case       physics.Mass // Of metal that breaks up,
	Fragments  uint16       // into so many pieces.
	Incendiary physics.Mass
}

const (
	gurney        = 2440 // Gurney's constant of TNT in m/s.
	jetPunch      = 80   // Joules per cm² for each mm² of caliber squared.
	spallPunch    = 40
	jetShare      = 15 // Percent of the energy of the explosive in the jet,
	spallShare    = 5  // and in the spall.
	ballOfSteel   = 243_290_000
	fourPi        = 823_550 // As a Q.
	leastDistance = fix.Half
)

// Directed returns the part of the explosion that a Shaped or Squash filler sends into the armour it touches: its energy, and
// its punch as of Solid.Punch, for the caliber of the round.
func (f *Filler) Directed(caliber physics.Length) (e physics.Energy, punch int32) {
	share, per := physics.Energy(0), uint64(0)
	switch f.Form {
	case Shaped:
		share, per = jetShare, jetPunch
	case Squash:
		share, per = spallShare, spallPunch
	}
	c := uint64(max(caliber, 0))
	return physics.TNT(f.Explosive) * share / 100, physics.Int32(physics.MulDiv(c*c, per, 1e6))
}

// Fragment returns one of the pieces of the case, all being alike, and the speed in m/s that they leave with by Gurney's equation. The
// speed is zero if there are none.
func (f *Filler) Fragment() (piece Solid, speed fix.Q) {
	if f.Fragments == 0 || f.Case <= 0 || f.Explosive <= 0 {
		return Solid{}, 0
	}
	const squared = gurney * gurney << (2 * fix.FracBits)
	speed = physics.Q(physics.Root(physics.MulDiv(squared, 2*uint64(f.Explosive), 2*uint64(f.Case)+uint64(f.Explosive)), 2))
	piece = Solid{Mass: max(f.Case/physics.Mass(f.Fragments), 1), Composition: Splinter}
	piece.Caliber = physics.Length(physics.Root(uint64(piece.Mass)*ballOfSteel, 3))
	return piece, speed
}

// Hits returns how many of count fragments, thrown out evenly, meet something that shows area square metres at dist metres. Roll,
// in [0, 1), settles the fraction: draw it from the random numbers of the simulation.
func Hits(count uint16, dist, area, roll fix.Q) int {
	d := int64(max(dist, leastDistance))
	sphere := d * d >> fix.FracBits * fourPi >> fix.FracBits
	return int((int64(count)*int64(area)<<fix.FracBits/sphere + int64(roll)) >> fix.FracBits)
}

// Sure returns the metres up to which something that shows area square metres meets one of count fragments on average.
func Sure(count uint16, area fix.Q) fix.Q {
	return fix.Wide(int64(count) * int64(area) << fix.FracBits / fourPi << fix.FracBits).Sqrt()
}
