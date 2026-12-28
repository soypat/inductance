package projectile

import (
	"math"

	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/physics"
)

// Behind returns what becomes of the energy of a round of mass m that soft armour stops. The armour bulges inward, and what
// lies behind has to stop that bulge, a disc of the given width and the round in it: that is body. The rest is kept by the
// armour, which it wears.
//
// For several pellets at once give their energies and masses together, and the width of all of the bulge.
func Behind(e physics.Energy, m physics.Mass, armour physics.Areal, bulge physics.Length) (body, kept physics.Energy) {
	return physics.Stick(e, m, physics.Sheet(armour, physics.Disc(bulge)))
}

// BluntLimit returns the energy of a blunt blow to the chest that breaks two ribs or more in half of the cases, by the Blunt Criterion of
// Sturdivan, for the mass of the person and the width of what strikes.
func BluntLimit(person physics.Mass, wide physics.Length) physics.Energy {
	// ln(E/(W^⅓·T·D)) = 0.37, with joules, kilograms and centimetres, and a chest wall T of 0.711·W^⅓.
	const factor = 102_934                  // 1.02934 J for each kg^⅔ and cm, in millijoules and micrometres.
	w := uint64(physics.BlastScale(person)) // The cube root of kilograms, here too.
	return physics.Energy(physics.MulDiv(w*w, factor*uint64(max(wide, 0)), 1e6<<(2*fix.FracBits)))
}

// Layers returns how many times the punch of a round whole armour withstands, rounded up. With 1 the round gets through.
func Layers(withstands, punch int32) int {
	punch = max(punch, 1)
	return max(int((int64(withstands)+int64(punch)-1)/int64(punch)), 1)
}

// Through returns the chance that a round finds a spot where armour of so many layers no longer stops it: where at most
// one is left, which it breaks by itself. Spent is the share of the armour that is used up, 0 to 1, spread at random. More than 64
// layers count as 64.
func Through(spent fix.Q, layers int) fix.Q {
	if layers <= 1 {
		return fix.One
	}
	layers = min(layers, 64)
	most := fix.One // Spent to the power of layers-1.
	for range layers - 1 {
		most = most.Mul(spent)
	}
	return most.Mul(fix.Int(layers) - fix.Int(layers-1).Mul(spent))
}

// Armour is how armour is made of a material. It is for writing and checking tables, not for the rules of a lockstep
// simulation: see package physics.
type Armour struct {
	Material physics.Material
	Areal    float64 // Areal density, kg/m².
	Share    float64 // Of that mass, what carries load. Resin does not.
}

// Thickness returns that of a plate without resin, in metres.
func (a *Armour) Thickness() float64 { return a.Areal / a.Material.Density }

// Toughness returns the energy that a square metre takes until all of it is broken, in J/m².
func (a *Armour) Toughness() float64 {
	return a.Areal * a.Share * a.Material.Toughness() / a.Material.Density
}

// Limit returns the ballistic limit V50 against s in m/s: at that speed half of them get through whole armour.
//
// Metals go by equation 5-3 of UFC 4-023-07, which does not ask what s is made of. Fibres go by the membrane of Phoenix and Porwal,
// equations 8 to 10 of doi.org/10.6028/jres.125.026. How far s flattens on them is fitted for Jacketed and Splinter, and a guess
// after those for the others. Hard and pointed cores spread fibres apart, which is not in it.
func (a *Armour) Limit(s *Solid) float64 {
	mass, caliber := float64(s.Mass)*1e-6, float64(s.Caliber)*1e-6
	if a.Material.Brinell > 0 { // Solved for the speed, with millimetres and kilograms.
		mm := caliber * 1000
		return 1.125 * mm * math.Sqrt(mm) * math.Log10(a.Material.Brinell) *
			math.Pow(a.Thickness()/caliber, .8) / math.Sqrt(mass)
	}
	flat := float64(compositions[s.Composition].flatten) / 100
	strain := a.Material.Strain
	load := flat * flat * a.Areal * a.Share * section(caliber) / mass // Mass of the armour in the way over that of the round.
	cone := math.Sqrt((1 + load) / (2 * load))                        // Radius of what is moving when the strain is greatest, over that of the round.
	q := math.Sqrt(cone/strain) * (cone - 1)
	peak := math.Exp(-4*load*(cone*cone-1)/(3*(1+load))) * math.Sqrt(cone) * math.Pow(q/math.Log1p(q), 2./3)
	return a.Material.Cunniff() * math.Cbrt(2) * math.Pow(strain, 1./12) * (1 + load) / math.Pow(peak, .75)
}

// Withstands returns the energy over the section of s that whole armour stops, in J/m². That is 10,000 times its Punch, for
// jacketed lead.
func (a *Armour) Withstands(s *Solid) float64 {
	v := a.Limit(s)
	return float64(s.Mass) * 1e-6 * v * v / 2 / section(float64(s.Caliber)*1e-6)
}

// Spent returns the square metres of armour that taking so many joules uses up: as many as break if they take all of it.
// More than that is loosened, which is what an ultrasonic scan shows.
func (a *Armour) Spent(joules float64) float64 { return joules / a.Toughness() }

func section(caliber float64) float64 { return math.Pi / 4 * caliber * caliber }
