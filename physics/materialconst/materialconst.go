// Package materialconst holds what is known of real materials, for the types of package physics: data sheets of solids as
// [physics.Material], and the densities of the media things fly through and the speed of sound in them.
//
// The media's figures are integers or fixed point, as physics' quantities are, and a lockstep simulation may use them.
// The data sheets are float64, for writing tables and checking them: a lockstep simulation must not call them (see
// package physics).
//
// Sheets are functions, as Go has no constant structs and packages hold no state.
package materialconst

import (
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/physics"
)

// Densities of media, at sea level and 20 °C.
const (
	Air   physics.Density = 1200
	Water physics.Density = 1e6
)

// SoundInAir is the speed of sound in air at 20 °C, in m/s.
const SoundInAir fix.Q = 343 * fix.One

// Kevlar29 returns aramid as yarn. Its heat is that at 100 °C.
func Kevlar29() physics.Material {
	return physics.Material{Density: 1440, Modulus: 70.5e9, Strength: 2.92e9, Strain: .036, Heat: 2010, Conduct: .04, Holds: 427}
}

// KevlarKM2 returns the aramid that newer vests and helmets are made of, as yarn.
func KevlarKM2() physics.Material {
	return physics.Material{Density: 1440, Modulus: 99.5e9, Strength: 3.28e9, Strain: .033, Heat: 2010, Conduct: .04, Holds: 427}
}

// SK76 returns polyethylene of very high molecular weight, known as Dyneema, as yarn.
func SK76() physics.Material {
	return physics.Material{Density: 970, Modulus: 116e9, Strength: 3.6e9, Strain: .038, Holds: 149}
}

// Steel316L returns annealed plate of the stainless steel that vessels for food and medicine are made of. The figures are
// typical ones.
func Steel316L() physics.Material {
	return physics.Material{Density: 7900, Modulus: 193e9, Yield: 250e6, Strength: 560e6, Strain: .45, Brinell: 170, Heat: 500, Conduct: 16, Holds: 1375}
}
