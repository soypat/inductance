package projectile

import (
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/physics"
)

// Vec is a place in metres or a speed in m/s. Z is up.
type Vec struct{ X, Y, Z fix.Q }

// Flight is the state of something in the air: 24 bytes without pointers, to live in the world of whoever moves it.
type Flight struct{ Pos, Vel Vec }

// Step moves f on by a tick, of which there are hz in a second, up to 2000. Reach is as of Solid.Reach, or zero for no drag: give another
// one in each tick to something whose drag coefficient changes with its speed. Wind is the speed of the air, and gravity
// pulls down in m/s². What f meets on the way is up to the caller.
//
// Of drag alone the speed comes out exactly, however long the tick is, so f never swings or flies backwards.
func (f *Flight) Step(reach fix.Q, wind Vec, gravity fix.Q, hz int) {
	const bits = 20
	rate, keep := int64(hz), int64(1)<<bits
	x, y, z := int64(f.Vel.X-wind.X), int64(f.Vel.Y-wind.Y), int64(f.Vel.Z-wind.Z)
	if reach > 0 {
		whole := int64(reach) * rate
		keep = whole << bits / (whole + int64(fix.Wide(x*x+y*y+z*z).Sqrt()))
	}
	was := f.Vel
	f.Vel.X = wind.X + fix.Q(near(x*keep, 1<<bits))
	f.Vel.Y = wind.Y + fix.Q(near(y*keep, 1<<bits))
	f.Vel.Z = wind.Z + fix.Q(near(z*keep, 1<<bits)-near(int64(gravity), rate))
	f.Pos.X += fix.Q(near(int64(was.X)+int64(f.Vel.X), 2*rate))
	f.Pos.Y += fix.Q(near(int64(was.Y)+int64(f.Vel.Y), 2*rate))
	f.Pos.Z += fix.Q(near(int64(was.Z)+int64(f.Vel.Z), 2*rate))
}

// near returns n/d rounded to nearest, ties away from zero, for d above zero.
func near(n, d int64) int64 {
	if n < 0 {
		return -((d/2 - n) / d)
	}
	return (n + d/2) / d
}

// Drop returns how many metres something has fallen below the line along which it left, and how many seconds have gone by, after
// dist metres. Speed is that at the start in m/s, and reach as of Solid.Reach, or zero for no drag. It is for flat shots, of which a game
// does not follow each step, and for sights. It is within 1% up to a distance of reach, where two thirds of the speed are gone, and too
// little from there on.
func Drop(dist, speed, reach fix.Q) (fallen, seconds fix.Q) {
	if dist <= 0 || speed <= 0 {
		return 0, 0
	}
	u := fix.Q(0)
	if reach > 0 {
		u = min(dist, 4*min(reach, fix.Max/4)).Div(reach)
	}
	// The series of (exp(2u)-1-2u)/2u² and of (exp(u)-1)/u.
	const one = fix.One
	fell := one + u.Mul(2*one/3+u.Mul(one/3+u.Mul(2*one/15+u.Mul(2*one/45+u.Mul(4*one/315)))))
	took := one + u.Mul(one/2+u.Mul(one/6+u.Mul(one/24+u.Mul(one/120))))
	d, v := uint64(dist), uint64(speed)
	fallen = physics.Q(physics.MulDiv(d*d, uint64(physics.Gravity), 2*v*v))
	seconds = physics.Q(physics.MulDiv(d, uint64(took), v))
	return physics.Q(physics.MulDiv(uint64(fallen), uint64(fell), uint64(one))), seconds
}
