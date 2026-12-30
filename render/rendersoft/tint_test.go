package rendersoft

import (
	"image/color"
	"math"
	"testing"

	"github.com/soypat/geometry/ms3"
	"github.com/soypat/inductance/par"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
)

// TestTints draws one mesh, flat and smooth, whole and cut by the edge of the view, under each material: only that
// says what its colours become, and nothing does before there are tints.
func TestTints(t *testing.T) {
	plain := color.NRGBA{200, 100, 50, 255}
	tints := make([]Tint, 2)
	tints[0].Set(0.5, 1, 3)
	tints[1].Set(-1, 0, 0.1)
	smooth := quad(-1, -1, 1, 1, plain)
	smooth.Face, smooth.Color = nil, []color.NRGBA{plain, plain, plain, plain}
	meshes := []Mesh{*quad(-1, -1, 1, 1, plain), *smooth}
	cam := render.Camera{Eye: ms3.Vec{Z: 4}, Up: ms3.Vec{Y: 1}, FovY: math.Pi / 3, Near: 0.1, Far: 10}
	for _, tc := range []struct {
		name  string
		m     render.MaterialID
		tints []Tint
		want  color.NRGBA
	}{
		{"none", 0, tints, plain},
		{"first", 1, tints, color.NRGBA{100, 100, 150, 255}},
		{"second", 2, tints, color.NRGBA{0, 0, 5, 255}},
		{"no tints", 2, nil, plain},
	} {
		for mesh := range meshes {
			for _, cut := range [...]bool{false, true} { // The second time it goes past the eye.
				t0 := at(ms3.Vec{})
				if cut {
					t0 = render.NewTransform(ms3.Vec{X: 0.3, Z: 3.7}, ms3.Rotation(-1.3, ms3.Vec{Y: 1}), 1)
				}
				var l render.DrawList
				l.Reset(make([]render.Item, 0, 1))
				l.Add(render.NewKey(0, tc.m, render.MeshID(mesh)), 0)
				poses := &strictPoses{t: t, poses: []render.Transform{t0}}
				var s Stages
				if err := s.Configure(StagesConfig{Config: Config{Width: 64, Height: 64, MaxVertices: 4}, Workers: 1, Lanes: 1}); err != nil {
					t.Fatal(err)
				}
				var out List
				out.Reset(make([]raster.Triangle, 0, 64))
				s.SetTints(tc.tints)
				s.Begin(cam.ViewProj(1))
				s.Submit(new(par.Pool), &l, meshes, poses, []Sink{&out})
				if out.Len() == 0 || s.Stats().Clipped > 0 != cut {
					t.Fatalf("%s: mesh %d, cut %v: %+v", tc.name, mesh, cut, s.Stats())
				}
				for _, tri := range out.tris {
					got := [3]color.NRGBA{tri.Color, tri.Color, tri.Color}
					if tri.Smooth {
						got = [3]color.NRGBA{tri.V[0].Color, tri.V[1].Color, tri.V[2].Color}
					}
					if got != [3]color.NRGBA{tc.want, tc.want, tc.want} {
						t.Errorf("%s: mesh %d, cut %v: has %v, want %v", tc.name, mesh, cut, got, tc.want)
					}
				}
			}
		}
	}
}
