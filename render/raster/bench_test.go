package raster

import (
	"image/color"
	"math/rand/v2"
	"testing"
)

// benchScene returns n triangles of about a twelfth of a w×h screen each, scattered over it, with
// random depths and colours: about four layers deep, as a busy 3D view is.
func benchScene(w, h, n int) []triangle {
	rng := rand.New(rand.NewPCG(7, 11))
	tris := make([]triangle, n)
	side := int32(min(w, h) / 3)
	for i := range tris {
		cx, cy := rng.Int32N(px(w)), rng.Int32N(px(h))
		v := func() Vertex {
			return Vertex{
				X:     cx + rng.Int32N(px(int(side))) - px(int(side))/2,
				Y:     cy + rng.Int32N(px(int(side))) - px(int(side))/2,
				Z:     uint16(rng.Uint32()),
				Color: color.NRGBA{uint8(rng.Uint32()), uint8(rng.Uint32()), uint8(rng.Uint32()), 255},
			}
		}
		a := v()
		tris[i] = triangle{a: a, b: v(), c: v(), col: a.Color}
	}
	return tris
}

// benchFill paints a 768×432 screen, 432 lines as zombies' browser picks, and reports the time
// per screen pixel.
func benchFill(b *testing.B, smooth, useDepth bool) {
	const w, h = 768, 432
	img := NewImage(w, h)
	tris := benchScene(w, h, 240)
	for i := range tris {
		tris[i].smooth = smooth
	}
	var depth []uint16
	if useDepth {
		depth = make([]uint16, w*h)
	}
	var r Rasterizer
	for b.Loop() {
		r.Reset(&img, 0, 0, depth)
		draw(&r, tris)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/(w*h), "ns/px")
}

func BenchmarkFlat(b *testing.B)        { benchFill(b, false, true) }
func BenchmarkSmooth(b *testing.B)      { benchFill(b, true, true) }
func BenchmarkFlatNoDepth(b *testing.B) { benchFill(b, false, false) }
