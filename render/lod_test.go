package render

import (
	"math"
	"math/rand/v2"
	"runtime"
	"testing"

	"github.com/soypat/geometry/ms3"
	"github.com/soypat/inductance/internal/cycles"
)

func TestSize(t *testing.T) {
	persp := Camera{Eye: ms3.Vec{X: -4, Y: -6, Z: 9}, Target: ms3.Vec{X: 1, Y: 2}, Up: ms3.Vec{Z: 1}, FovY: 1, Near: 0.5, Far: 300}
	ortho := Camera{Eye: ms3.Vec{X: 3, Z: 20}, Target: ms3.Vec{X: 3, Y: 1}, Up: ms3.Vec{Z: 1}, OrthoHeight: 12, Near: 1, Far: 40}
	tests := []struct {
		name string
		cam  Camera
		h    int
		r, d float32
		seen float32 // Depth at which the camera's projection shows what Pixels should give.
	}{
		{"perspective", persp, 720, 1, 10, 10},
		{"perspective, small screen", persp, 216, 0.3, 2.5, 2.5},
		{"perspective, far", persp, 1080, 2, 250, 250},
		{"perspective, closer than near", persp, 720, 1, 0.1, 0.5},
		{"perspective, behind the eye", persp, 720, 1, -3, 0.5},
		{"orthographic", ortho, 720, 1, 5, 5},
		{"orthographic, far", ortho, 720, 1, 30, 30},
	}
	for _, tt := range tests {
		// A point r above the centre on the screen, at the depth seen, projected by the camera.
		fwd := ms3.Unit(ms3.Sub(tt.cam.Target, tt.cam.Eye))
		up := ms3.Unit(ms3.Sub(tt.cam.Up, ms3.Scale(ms3.Dot(tt.cam.Up, fwd), fwd)))
		vp := tt.cam.ViewProj(16.0 / 9)
		c := ms3.Add(tt.cam.Eye, ms3.Scale(tt.seen, fwd))
		a, aw := vp.MulPositionW(c)
		b, bw := vp.MulPositionW(ms3.Add(c, ms3.Scale(tt.r, up)))
		want := (b.Y/bw - a.Y/aw) / 2 * float32(tt.h)

		got := tt.cam.Size(tt.h).Pixels(tt.r, tt.d)
		if math.Abs(float64(got-want)) > 1e-4*float64(want) {
			t.Errorf("%s: Pixels(%v, %v) = %v, want %v", tt.name, tt.r, tt.d, got, want)
		}
	}
	for _, d := range []float32{-1, 0, 10} {
		if got := (Size{}).Pixels(1, d); got != 0 {
			t.Errorf("zero Size: Pixels(1, %v) = %v, want 0", d, got)
		}
	}
}

func TestPick(t *testing.T) {
	three := LOD{Mesh: [MaxLevels]MeshID{1, 2, 3}, MinPixels: [MaxLevels]uint16{40, 12, 4}, Levels: 3}
	icon := three
	icon.HasIcon, icon.Icon = 1, 9
	tests := []struct {
		name string
		lod  LOD
		px   float32
		want int
	}{
		{"large", three, 100, 0},
		{"at a level's least size", three, 40, 0},
		{"just under it", three, 39.9, 1},
		{"last level", three, 4, 2},
		{"under the last level", three, 3.9, -1},
		{"under the last level, icon", icon, 3.9, 3},
		{"no pixels, icon", icon, 0, 3},
		{"fills the screen", icon, float32(math.Inf(1)), 0},
		{"one level from no pixels", LOD{Levels: 1}, 0, 0},
		{"icon only", LOD{HasIcon: 1}, 100, 0},
		{"zero", LOD{}, 100, -1},
	}
	for _, tt := range tests {
		if got := tt.lod.Pick(tt.px); got != tt.want {
			t.Errorf("%s: Pick(%v) = %v, want %v", tt.name, tt.px, got, tt.want)
		}
	}
}

// BenchmarkLOD compares choosing between two meshes by pixels covered, from the view depth, with
// the distance cutoff it replaces, per instance. Instances are in view, 0.5 to 200 world units
// deep, about one in twenty near enough for the detailed mesh either way.
func BenchmarkLOD(b *testing.B) {
	const n = 4096
	fx, fy := float32(0.6), float32(0.8) // The camera looks along the ground, not along an axis.
	rng := rand.New(rand.NewPCG(3, 5))
	type instance struct{ x, y, r float32 }
	in := make([]instance, n)
	for i := range in {
		d := 0.5 + 199.5*rng.Float32()
		side := d * (2*rng.Float32() - 1) / 2 // Within the field of view of 1 radian.
		in[i] = instance{d*fx - side*fy, d*fy + side*fx, 0.5 + 2.5*rng.Float32()}
	}
	cam := Camera{Up: ms3.Vec{Z: 1}, FovY: 1, Near: 0.1, Far: 300}
	size := cam.Size(720)
	lod := LOD{Mesh: [MaxLevels]MeshID{1, 2}, MinPixels: [MaxLevels]uint16{128, 0}, Levels: 2}
	var sink int
	b.Run("distance", func(b *testing.B) {
		const near = 9
		report := countCycles(b, n, "instance")
		for b.Loop() {
			for _, v := range in {
				if v.x*v.x+v.y*v.y > near*near {
					sink++
				}
			}
		}
		report()
	})
	b.Run("pixels", func(b *testing.B) {
		report := countCycles(b, n, "instance")
		for b.Loop() {
			for _, v := range in {
				sink += lod.Pick(size.Pixels(v.r, v.x*fx+v.y*fy))
			}
		}
		report()
	})
	_ = sink
}

// countCycles counts the user-space cycles and instructions of a benchmark's loop where the system
// offers counters (internal/cycles). The function it returns stops counting and reports them per
// op divided by per, in unit with "cycles/" and "instr/" before it.
func countCycles(b *testing.B, per float64, unit string) (report func()) {
	runtime.LockOSThread()
	var c cycles.Counter
	if c.Open(false) != nil {
		runtime.UnlockOSThread()
		return func() {}
	}
	return func() {
		n, err := c.Read()
		c.Close()
		runtime.UnlockOSThread()
		if err == nil {
			b.ReportMetric(float64(n.Cycles)/float64(b.N)/per, "cycles/"+unit)
			b.ReportMetric(float64(n.Instructions)/float64(b.N)/per, "instr/"+unit)
		}
	}
}
