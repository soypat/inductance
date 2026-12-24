package render

import (
	"math"
	"testing"

	"github.com/soypat/geometry/ms3"
)

func TestTransform(t *testing.T) {
	const tol = 1e-5
	quarterZ := ms3.Rotation(math.Pi/2, ms3.Vec{Z: 1})
	tests := []struct {
		name string
		t    Transform
		p    ms3.Vec // Model point.
		want ms3.Vec // World point.
	}{
		{"identity", NewTransform(ms3.Vec{}, ms3.QuatIdent(), 1), ms3.Vec{X: 1, Y: 2, Z: 3}, ms3.Vec{X: 1, Y: 2, Z: 3}},
		{"translate", NewTransform(ms3.Vec{X: 5, Z: -1}, ms3.QuatIdent(), 1), ms3.Vec{X: 1}, ms3.Vec{X: 6, Z: -1}},
		{"scale", NewTransform(ms3.Vec{}, ms3.QuatIdent(), 3), ms3.Vec{X: 1, Y: -2}, ms3.Vec{X: 3, Y: -6}},
		{"quarter turn about z", NewTransform(ms3.Vec{}, quarterZ, 1), ms3.Vec{X: 1}, ms3.Vec{Y: 1}},
		{"scale, rotate, then translate", NewTransform(ms3.Vec{X: 10}, quarterZ, 2), ms3.Vec{X: 1, Z: 1}, ms3.Vec{X: 10, Y: 2, Z: 2}},
	}
	for _, tt := range tests {
		if got := tt.t.Apply(tt.p); !ms3.EqualElem(got, tt.want, tol) {
			t.Errorf("%s: Apply(%v) = %v, want %v", tt.name, tt.p, got, tt.want)
		}
		if got := tt.t.Mat4().MulPosition(tt.p); !ms3.EqualElem(got, tt.want, tol) {
			t.Errorf("%s: Mat4().MulPosition(%v) = %v, want %v", tt.name, tt.p, got, tt.want)
		}
	}
}

func TestCamera(t *testing.T) {
	const tol = 1e-5
	tests := []struct {
		name string
		cam  Camera
	}{
		{"perspective", Camera{Eye: ms3.Vec{X: -4, Y: -6, Z: 9}, Target: ms3.Vec{X: 1, Y: 2}, Up: ms3.Vec{Z: 1}, FovY: 1, Near: 0.5, Far: 50}},
		{"orthographic", Camera{Eye: ms3.Vec{X: 3, Z: 20}, Target: ms3.Vec{X: 3, Y: 1}, Up: ms3.Vec{Z: 1}, OrthoHeight: 12, Near: 1, Far: 40}},
	}
	for _, tt := range tests {
		vp := tt.cam.ViewProj(16.0 / 9)
		c, w := vp.MulPositionW(tt.cam.Target)
		if got := ms3.Scale(1/w, c); math.Abs(float64(got.X)) > tol || math.Abs(float64(got.Y)) > tol {
			t.Errorf("%s: target projects to %v, want the screen centre", tt.name, got)
		}
	}

	// Orthographic: moving a point along the view direction does not move it on screen.
	cam := tests[1].cam
	vp := cam.ViewProj(1)
	dir := ms3.Unit(ms3.Sub(cam.Target, cam.Eye))
	p := ms3.Vec{X: 5, Y: -2, Z: 1}
	a, _ := vp.MulPositionW(p)
	b, _ := vp.MulPositionW(ms3.Add(p, ms3.Scale(7, dir)))
	if math.Abs(float64(a.X-b.X)) > tol || math.Abs(float64(a.Y-b.Y)) > tol {
		t.Errorf("orthographic screen position changes with depth: %v then %v", a, b)
	}
}

func TestTransformLerp(t *testing.T) {
	const tol = 1e-5
	about := func(deg float64, axis ms3.Vec) ms3.Quat { return ms3.Rotation(float32(deg*math.Pi/180), axis) }
	z, x := ms3.Vec{Z: 1}, ms3.Vec{X: 1}
	a := NewTransform(ms3.Vec{}, ms3.QuatIdent(), 1)
	b := NewTransform(ms3.Vec{X: 4, Y: -2, Z: 6}, about(90, z), 3)
	bNeg := b
	bNeg.Rot = b.Rot.Scale(-1) // The same rotation as b.
	tests := []struct {
		name string
		a, b Transform
		f    float32
		want Transform
	}{
		{"start", a, b, 0, a},
		{"end", a, b, 1, b},
		{"midpoint", a, b, 0.5, NewTransform(ms3.Vec{X: 2, Y: -1, Z: 3}, about(45, z), 2)},
		{"negated quaternion, same midpoint", a, bNeg, 0.5, NewTransform(ms3.Vec{X: 2, Y: -1, Z: 3}, about(45, z), 2)},
		{"symmetric about identity", NewTransform(ms3.Vec{}, about(60, x), 1), NewTransform(ms3.Vec{}, about(-60, x), 1), 0.5, a},
		// 170° to 190° about z passes through 180°, not back through 0°.
		{"shorter arc", NewTransform(ms3.Vec{}, about(170, z), 1), NewTransform(ms3.Vec{}, about(-170, z), 1), 0.5, NewTransform(ms3.Vec{}, about(180, z), 1)},
	}
	probes := []ms3.Vec{{X: 1}, {Y: 1}, {X: -2, Y: 1, Z: 3}}
	for _, tt := range tests {
		got := tt.a.Lerp(tt.b, tt.f)
		for _, p := range probes {
			if g, w := got.Apply(p), tt.want.Apply(p); !ms3.EqualElem(g, w, tol) {
				t.Errorf("%s: interpolated transform moves %v to %v, want %v", tt.name, p, g, w)
			}
		}
	}
}
