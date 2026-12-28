package projectile_test

import (
	"math"
	"testing"

	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/physics"
	"github.com/soypat/inductance/physics/materialconst"
	. "github.com/soypat/inductance/physics/projectile"
)

// Speeds that were measured on real armour, against those that follow from its material.
func TestLimit(t *testing.T) {
	const foot = .3048
	nine := Solid{Mass: 804 * gram / 100, Caliber: 9 * mm}                                      // Full metal jacket.
	fragment := Solid{Mass: 1102 * gram / 1000, Caliber: 546 * mm / 100, Composition: Splinter} // The 17 grain that simulates one.
	ball := Solid{Mass: 96 * gram / 10, Caliber: 782 * mm / 100}                                // 7.62x51 M80.
	km2, k29, sk76 := materialconst.KevlarKM2(), materialconst.Kevlar29(), materialconst.SK76()
	steel := func(mm, brinell float64) Armour {
		return Armour{Material: physics.Material{Density: 7850, Brinell: brinell}, Areal: 7.85 * mm, Share: 1}
	}
	for _, test := range []struct {
		name   string
		armour Armour
		round  Solid
		want   float64 // m/s
	}{
		// Patent US 7,968,475, examples A to H. Two weaves of the same yarn.
		{"fabric, 28 layers, 9 mm", Armour{km2, 5.23, 1}, nine, 488},
		{"fabric, 26 layers, 9 mm", Armour{km2, 4.88, 1}, nine, 483},
		{"fabric, 35 layers, 9 mm", Armour{km2, 5.28, 1}, nine, 511},
		{"fabric, 31 layers, 9 mm", Armour{km2, 4.68, 1}, nine, 462},
		{"fabric, 28 layers, fragment", Armour{km2, 5.23, 1}, fragment, 577},
		{"fabric, 26 layers, fragment", Armour{km2, 4.88, 1}, fragment, 558},
		{"fabric, 35 layers, fragment", Armour{km2, 5.28, 1}, fragment, 592},
		{"fabric, 31 layers, fragment", Armour{km2, 4.68, 1}, fragment, 565},
		// Patent US 9,307,803, table 1. 18 and 17% of resin.
		{"PASGT helmet, fragment", Armour{k29, 11.2, .82}, fragment, 2100 * foot},
		{"KM2 helmet, fragment", Armour{km2, 9.52, .83}, fragment, 2200 * foot},
		// NTS Chesapeake, 5 December 2019: a plate of 10 by 12 inches and 2.69 pounds. The share is an estimate.
		{"polyethylene plate, 7.62", Armour{sk76, 15.8, .83}, ball, 3264 * foot},
		// UFC 4-023-07, table 5-3, for UL 752 level 5. Not independent: the formula is from there too.
		{"mild steel, 7.62", steel(14.3, 135), ball, 853},
		{"armour steel, 7.62", steel(11.1, 285), ball, 853},
	} {
		got := test.armour.Limit(&test.round)
		t.Logf("%-28s %4.0f m/s, measured %4.0f: %+.0f%%", test.name, got, test.want, 100*(got/test.want-1))
		if math.Abs(got/test.want-1) > .12 {
			t.Errorf("%s: %.0f m/s, want %.0f", test.name, got, test.want)
		}
	}
}

// Of a carbon laminate of 1.4 mm that took 12.92 J, a scan shows 653 mm² that came apart (doi.org/10.3390/aerospace12080669).
// Not all of that is used up, but it must be of that order.
func TestSpentAgainstScan(t *testing.T) {
	a := Armour{physics.Material{Density: 1550, Strength: 134e9 * .0185, Strain: .0185}, 1550 * .0014, 1}
	if got := a.Spent(12.92) * 1e6; got < 653/2 || got > 653 {
		t.Errorf("%.0f mm² are spent of 653 that came apart", got)
	}
}

func TestThrough(t *testing.T) {
	for _, test := range []struct {
		name   string
		spent  float64
		layers int
		want   float64
	}{
		{"whole armour stops what it can", 0, 2, 0},
		{"but not what it cannot", 0, 1, 1},
		{"one of two layers spent somewhere", .1, 2, .19},
		{"thick armour hardly minds", .1, 5, .00046},
		{"nothing left", 1, 5, 1},
		{"nothing left of very thick armour", 1, 1 << 30, 1},
	} {
		if got := float(Through(fix.Q(math.Round(test.spent*65536)), test.layers)); math.Abs(got-test.want) > 1e-4 {
			t.Errorf("%s: %g, want %g", test.name, got, test.want)
		}
	}
	for _, test := range []struct {
		withstands, punch int32
		want              int
	}{{1630, 748, 3}, {1630, 815, 2}, {1630, 1630, 1}, {1630, 6960, 1}, {1630, 0, 1630}} {
		if got := Layers(test.withstands, test.punch); got != test.want {
			t.Errorf("%d against %d: %d layers, want %d", test.punch, test.withstands, got, test.want)
		}
	}
}

// What gets behind armour that holds, against a simulation of a rigid plate in front of a torso (doi.org/10.1101/586594), and what
// that does, against sheep that were struck by a half sphere as wide as the bulge of a vest (Temple University and the US Army, MHSRS 2022).
func TestBlunt(t *testing.T) {
	body, kept := Behind(7426*physics.Joule/10, 56*gram/10, 23_700, 80*mm)
	if j := body.Joules(); j < 30 || j > 44 || body+kept != 7426*physics.Joule/10 {
		t.Errorf("%d J get behind the plate and %d stay, the simulation has 37 of 743", j, kept.Joules())
	}
	if j := BluntLimit(31*physics.Kilogram, 80*mm).Joules(); j < 75 || j > 130 {
		t.Errorf("%d J break the ribs of a sheep, measured 101 and 102", j)
	}
	if j := BluntLimit(75*physics.Kilogram, 80*mm).Joules(); j < 145 || j > 148 {
		t.Errorf("%d J break the ribs of a person", j)
	}
	light, _ := Behind(500*physics.Joule, 8*gram, 5300, 80*mm)
	heavy, _ := Behind(500*physics.Joule, 16*gram, 5300, 80*mm)
	wide, _ := Behind(500*physics.Joule, 8*gram, 5300, 120*mm)
	if heavy <= light || wide >= light {
		t.Errorf("of the same energy a light round passes on %d mJ, a heavy one %d, and one with a wider bulge %d", light, heavy, wide)
	}
}
