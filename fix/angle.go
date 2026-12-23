package fix

// Angle is a binary angle: 65536 units per turn, measured from the +X axis toward the +Y axis.
// Arithmetic wraps around the turn for free, and every value is exact.
type Angle uint16

const (
	Deg45  Angle = 1 << 13
	Deg90  Angle = 1 << 14
	Deg180 Angle = 1 << 15
	Deg270 Angle = 3 << 14
)

// Degrees returns d degrees as an Angle rounded to nearest. Any d wraps around the turn.
func Degrees(d Q) Angle {
	return Angle(divRound(int64(d), 360)) // d/65536 degrees × 65536/360 units per degree.
}

// Sin returns the sine of a, within 1/65536 of the exact value. Sin of 0, 90, 180 and 270
// degrees is exact, and Sin(-a) == -Sin(a).
func (a Angle) Sin() Q {
	// Fold into the first quadrant; a 257-entry table with linear interpolation covers it.
	i := uint32(a) & (1<<14 - 1)
	if a&Deg90 != 0 {
		i = 1<<14 - i
	}
	k, f := i>>6, int32(i&63)
	// Interpolate in units of 2^-26 and round once to Q's 2^-16.
	v := (sinTable[k]<<6 + (sinTable[k+1]-sinTable[k])*f + 1<<9) >> 10
	if a&Deg180 != 0 {
		v = -v
	}
	return Q(v)
}

// Cos returns the cosine of a, with the accuracy of [Angle.Sin]. Cos(-a) == Cos(a).
func (a Angle) Cos() Q { return (a + Deg90).Sin() }

// Atan2 returns the angle of the point (x, y), within one unit of the exact value. Atan2(0, 0)
// is 0. Results are mirror symmetric: Atan2(-y, x) == -Atan2(y, x) and
// Atan2(y, -x) == Deg180 - Atan2(y, x), except at the origin.
func Atan2(y, x Q) Angle {
	ax, ay := absU(x), absU(y)
	var base Angle // Angle of (ax, ay), in the first quadrant.
	switch {
	case ax == 0 && ay == 0:
		return 0
	case ax >= ay:
		base = atanRatio(ay, ax)
	default:
		base = Deg90 - atanRatio(ax, ay)
	}
	switch {
	case x >= 0 && y >= 0:
		return base
	case y >= 0:
		return Deg180 - base
	case x < 0:
		return Deg180 + base
	default:
		return -base
	}
}

// atanRatio returns the arctangent of n/d for 0 <= n <= d, d > 0: an Angle in [0, Deg45].
func atanRatio(n, d uint32) Angle {
	t := (uint64(n)<<16 + uint64(d)/2) / uint64(d) // n/d with 16 fractional bits, in [0, 65536].
	k, f := t>>8, uint32(t&255)
	v := uint32(atanTable[k]) + (uint32(atanTable[k+1]-atanTable[k])*f+128)>>8
	return Angle(v)
}

// absU returns |a| without overflow: |Min| is 1<<31.
func absU(a Q) uint32 {
	if a < 0 {
		return uint32(-int64(a))
	}
	return uint32(a)
}
