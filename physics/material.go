package physics

import "math"

// Material is what tests of a sample tell of it, in SI units. Not for the rules of a lockstep simulation: see the package
// comment.
type Material struct {
	Density  float64 // kg/m³
	Modulus  float64 // Of elasticity, Pa.
	Yield    float64 // Stress at which it begins to flow, Pa. Zero if it stretches in proportion until it breaks, as fibres do.
	Strength float64 // Tensile, Pa.
	Strain   float64 // At which it breaks, as a fraction of its length.
	Brinell  float64 // Hardness in kgf/mm², for metals only.

	// Zero is not known.
	Heat    float64 // Specific heat, J/kg·K.
	Conduct float64 // Heat conductivity, W/m·K.
	Holds   float64 // Up to so many °C. Then it melts or decomposes.
}

// Kevlar29 returns aramid as yarn. Its heat is that at 100 °C.
func Kevlar29() Material {
	return Material{Density: 1440, Modulus: 70.5e9, Strength: 2.92e9, Strain: .036, Heat: 2010, Conduct: .04, Holds: 427}
}

// KevlarKM2 returns the aramid that newer vests and helmets are made of, as yarn.
func KevlarKM2() Material {
	return Material{Density: 1440, Modulus: 99.5e9, Strength: 3.28e9, Strain: .033, Heat: 2010, Conduct: .04, Holds: 427}
}

// SK76 returns polyethylene of very high molecular weight, known as Dyneema, as yarn.
func SK76() Material {
	return Material{Density: 970, Modulus: 116e9, Strength: 3.6e9, Strain: .038, Holds: 149}
}

// Steel316L returns annealed plate of the stainless steel that vessels for food and medicine are made of. The figures are typical ones.
func Steel316L() Material {
	return Material{Density: 7900, Modulus: 193e9, Yield: 250e6, Strength: 560e6, Strain: .45, Brinell: 170, Heat: 500, Conduct: 16, Holds: 1375}
}

// Toughness returns the energy that a cubic metre takes until it breaks, in J/m³: the area under its stress-strain curve.
func (m *Material) Toughness() float64 { return (m.Yield + m.Strength) / 2 * m.Strain }

// WaveSpeed returns how fast a pull runs along it, in m/s. The faster, the more of it helps to stop a round.
func (m *Material) WaveSpeed() float64 { return math.Sqrt(m.Modulus / m.Density) }

// Cunniff returns the speed in m/s by which fibres compare as armour: the cube root of toughness per kilogram times
// WaveSpeed.
func (m *Material) Cunniff() float64 {
	return math.Cbrt(m.Toughness() / m.Density * m.WaveSpeed())
}

// Soak returns the seconds that heat takes to get through so many metres of it, or 0 when that is not known.
func (m *Material) Soak(thick float64) float64 {
	if m.Conduct == 0 {
		return 0
	}
	return thick * thick * m.Density * m.Heat / m.Conduct
}
