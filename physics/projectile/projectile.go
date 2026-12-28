// Package projectile has what flies out of a gun, a tube or an explosion: rounds from their data sheets, what they are made
// of and carry, how they fly, the splinters that they leave, and what armour does to them.
//
// It gives physical quantities and knows no health, armour classes or weapons. A game turns energy and momentum into those
// as it likes. There are no kinds of round either: APFSDS is a thin tungsten rod, HEAT a shell with a [Shaped] filler, HESH one with
// a [Squash] filler.
//
// All but [Armour] works on integers. It gives the same result on every machine, allocates nothing and may be called in a
// tick. A round does not change in flight, so work out what follows from it once, when the program starts, and not for each
// shot. [Armour] is for writing tables: see package physics.
package projectile

import (
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/physics"
)

//go:generate stringer -type=Composition,Form,Fuse -linecomment -output=enum_string.go

// Composition is what a solid is made of.
type Composition uint8

const (
	// Jacketed is lead in a full metal jacket.
	Jacketed Composition = iota // jacketed
	// Lead is bare, as in buckshot.
	Lead // lead
	// SoftPoint opens up in a body.
	SoftPoint // soft point
	// Cast is lead hardened with tin, which holds together and goes straight on.
	Cast // cast lead
	// Shell is a thin wall around a filler, which crumples on armour.
	Shell // shell
	// Steel is hardened.
	Steel    // steel
	Tungsten // tungsten
	Uranium  // uranium
	// Splinter is a piece of a steel case, with sharp edges.
	Splinter // splinter

	NumCompositions = iota // none
)

// compositions is how each behaves. The figures are rough, for comparing one with another.
var compositions = [NumCompositions]struct {
	hard    uint16 // Percent of its energy that counts against armour, of what jacketed lead brings to bear.
	flesh   uint16 // Calibers of flesh that take its speed down to 37%. Not lengths, as long bullets tumble.
	flatten uint16 // Percent of its caliber that it is wide after it has struck fibres. See Armour.Limit.
}{
	Jacketed:  {100, 55, 215},
	Lead:      {100, 30, 215},
	SoftPoint: {60, 25, 215},
	Cast:      {110, 90, 215},
	Shell:     {20, 40, 215},
	Steel:     {200, 140, 142},
	Tungsten:  {300, 400, 142},
	Uranium:   {330, 400, 142},
	Splinter:  {200, 15, 142},
}

// Solid is one solid thing.
type Solid struct {
	Mass        physics.Mass
	Caliber     physics.Length
	Composition Composition
}

// Section returns the area that s shows to what is in front of it.
func (s *Solid) Section() physics.Area { return physics.Disc(s.Caliber) }

// Punch returns what s brings to bear on armour at a speed in m/s: joules per cm² of its section, times how hard it is.
// Armour gives way to more than it withstands.
func (s *Solid) Punch(speed fix.Q) int32 {
	hard := uint64(compositions[s.Composition].hard)
	return physics.Int32(physics.MulDiv(uint64(physics.KineticEnergy(s.Mass, speed)), 1000*hard, uint64(max(s.Section(), 1))))
}

// Reach returns the metres of a medium in which the speed of s falls to 37%, for its drag coefficient. See
// physics.RelaxationLength.
func (s *Solid) Reach(drag fix.Q, medium physics.Density) fix.Q {
	return physics.RelaxationLength(s.Mass, s.Section(), drag, medium)
}

// Flesh returns the same for the inside of a body, where s tumbles and opens up.
func (s *Solid) Flesh() fix.Q {
	return physics.Q(physics.MulDiv(uint64(s.Caliber)*uint64(compositions[s.Composition].flesh), uint64(fix.One), uint64(physics.Metre)))
}

// Fuse is when a filler goes off. The simulation finds the moment.
type Fuse uint8

const (
	// FuseImpact is on whatever it touches.
	FuseImpact Fuse = iota // impact
	// FuseDelay is inside of what it got into.
	FuseDelay // delay
	// FuseNear is within Round.Near of a target.
	FuseNear // proximity
	// FuseTime is after some time.
	FuseTime // time
)

// Round is what a data sheet says of a round. The zero value of a field is something that it does not have.
type Round struct {
	Solid         // What flies, once a sabot has dropped off.
	Core    Solid // A hard core in it, which then is all that meets armour.
	Filler  Filler
	Fuse    Fuse
	Near    fix.Q          // Metres, for FuseNear.
	Drag    fix.Q          // Drag coefficient: some 0.3 for a bullet and 0.5 for a ball.
	Speed   fix.Q          // Metres per second out of the test barrel.
	Barrel  physics.Length // The test barrel.
	Burn    physics.Length // The barrel that gives half of the greatest speed. With zero all give the same.
	Powder  physics.Mass   // For recoil only, as is Sabot.
	Sabot   physics.Mass
	Pellets uint8 // Zero counts as 1.
}

const gasSpeed = 1200 * fix.One // Of the powder leaving the muzzle, in m/s.

// SpeedFrom returns the speed in m/s at the muzzle of a barrel, by the curve of Le Duc.
func (r *Round) SpeedFrom(barrel physics.Length) fix.Q {
	if r.Barrel <= 0 || barrel <= 0 {
		return r.Speed
	}
	v := physics.MulDiv(uint64(r.Speed), uint64(barrel), uint64(r.Barrel))
	return physics.Q(physics.MulDiv(v, uint64(r.Barrel)+uint64(r.Burn), uint64(barrel)+uint64(r.Burn)))
}

// Recoil returns the speed in m/s at which a free gun of the given mass kicks back.
func (r *Round) Recoil(barrel physics.Length, gun physics.Mass) fix.Q {
	thrown := uint64(r.Mass)*uint64(max(r.Pellets, 1)) + uint64(r.Sabot)
	momentum := thrown*uint64(r.SpeedFrom(barrel)) + uint64(r.Powder)*uint64(gasSpeed)
	return physics.Q(momentum / uint64(max(gun, 1)))
}

// Punch returns that of what meets armour, the core if there is one, at a speed in m/s. See Solid.Punch.
func (r *Round) Punch(speed fix.Q) int32 {
	if r.Core.Mass > 0 {
		return r.Core.Punch(speed)
	}
	return r.Solid.Punch(speed)
}
