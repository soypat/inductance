package fix

// Vec2 is a 2D vector. Its components should lie in (-32768, 32768): LenSq of a vector with both
// components at Min overflows a Wide.
type Vec2 struct{ X, Y Q }

// Polar returns the vector of length r at angle a.
func Polar(a Angle, r Q) Vec2 { return Vec2{r.Mul(a.Cos()), r.Mul(a.Sin())} }

// Add returns a+b.
func (a Vec2) Add(b Vec2) Vec2 { return Vec2{add(a.X, b.X), add(a.Y, b.Y)} }

// Sub returns a-b.
func (a Vec2) Sub(b Vec2) Vec2 { return Vec2{sub(a.X, b.X), sub(a.Y, b.Y)} }

// Scale returns a with both components multiplied by s.
func (a Vec2) Scale(s Q) Vec2 { return Vec2{a.X.Mul(s), a.Y.Mul(s)} }

// Dot returns the exact dot product of a and b.
func (a Vec2) Dot(b Vec2) Wide { return a.X.MulWide(b.X) + a.Y.MulWide(b.Y) }

// Cross returns the exact z component of the 3D cross product of a and b: positive when b lies
// counterclockwise of a.
func (a Vec2) Cross(b Vec2) Wide { return a.X.MulWide(b.Y) - a.Y.MulWide(b.X) }

// LenSq returns the exact squared length of a. Compare distances with it, not with [Vec2.Len].
func (a Vec2) LenSq() Wide { return a.Dot(a) }

// Len returns the length of a rounded to nearest.
func (a Vec2) Len() Q { return a.LenSq().Sqrt() }

// Angle returns the angle of a as [Atan2] does.
func (a Vec2) Angle() Angle { return Atan2(a.Y, a.X) }

// Rotate returns a rotated by r, rounding each component once.
func (a Vec2) Rotate(r Angle) Vec2 {
	s, c := r.Sin(), r.Cos()
	return Vec2{
		X: (a.X.MulWide(c) - a.Y.MulWide(s)).Q(),
		Y: (a.X.MulWide(s) + a.Y.MulWide(c)).Q(),
	}
}
