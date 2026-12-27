package raster

import (
	"image/color"
	"math"
	"math/rand/v2"
	"runtime"
	"testing"

	"github.com/soypat/inductance/internal/cycles"
)

// countCycles counts the user-space cycles and instructions of a benchmark's loop, where the
// system offers counters (internal/cycles): wall time moves with the processor's clock, they do
// not. The function it returns stops counting and reports them per op divided by per, in unit
// with "cycles/" and "instr/" before it.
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
// and cycles per screen pixel.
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
	report := countCycles(b, w*h, "px")
	for b.Loop() {
		r.Reset(&img, 0, 0, depth)
		draw(&r, tris)
	}
	report()
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/(w*h), "ns/px")
}

func BenchmarkFlat(b *testing.B)        { benchFill(b, false, true) }
func BenchmarkSmooth(b *testing.B)      { benchFill(b, true, true) }
func BenchmarkFlatNoDepth(b *testing.B) { benchFill(b, false, false) }

// busyScene returns n triangles scattered over a w×h screen, two thirds of them smooth, shaped
// as a busy indoor view of the zombies game at 768×432 (measured 2026-12): of every 100
// triangles 30 cover no pixel, 8 one, 8 up to 4, 18 up to 16, 16 up to 64, 12 up to 256 and 7
// more, which hold 83% of the pixels. The screen is covered 3.5 times over, and 1.3 of those
// pass the depth test.
func busyScene(w, h, n int) []triangle {
	buckets := []struct {
		share  int     // Triangles per 1000, tuned so that the counts above come out.
		lo, hi float64 // Area in square pixels, log-uniform between.
	}{{345, 0.01, 0.8}, {66, 1, 2}, {66, 2, 5}, {183, 5, 17}, {164, 17, 65}, {108, 65, 257}, {68, 257, 6000}}
	rng := rand.New(rand.NewPCG(7, 11))
	tris := make([]triangle, n)
	for i := range tris {
		k := rng.IntN(1000)
		bk := buckets[0]
		for _, bk = range buckets {
			if k -= bk.share; k < 0 {
				break
			}
		}
		area := bk.lo * math.Pow(bk.hi/bk.lo, rng.Float64())
		// A random shape in the unit square, scaled to the area.
		var shape [3][2]float64
		var scale float64 // Subpixels per unit of the shape.
		for scale == 0 {
			for j := range shape {
				shape[j] = [2]float64{rng.Float64() - 0.5, rng.Float64() - 0.5}
			}
			sa := (shape[1][0]-shape[0][0])*(shape[2][1]-shape[0][1]) - (shape[1][1]-shape[0][1])*(shape[2][0]-shape[0][0])
			if sa = math.Abs(sa) / 2; sa > 0.02 {
				scale = math.Sqrt(area/sa) * SubPixel
			}
		}
		// Depth follows the drawing order in part: the game draws more near than far first.
		zb := 63000 * (0.6*float64(i)/float64(n) + 0.4*rng.Float64())
		cx, cy := rng.Float64()*float64(px(w)), rng.Float64()*float64(px(h))
		v := func(s [2]float64) Vertex {
			return Vertex{
				X:     int32(cx + s[0]*scale),
				Y:     int32(cy + s[1]*scale),
				Z:     uint16(zb + 2000*rng.Float64()),
				Color: color.NRGBA{uint8(rng.Uint32()), uint8(rng.Uint32()), uint8(rng.Uint32()), 255},
			}
		}
		a := v(shape[0])
		tris[i] = triangle{a: a, b: v(shape[1]), c: v(shape[2]), col: a.Color, smooth: i%3 != 0}
	}
	return tris
}

// opaque is a Target that only stores, as a game's own band does when every pixel of its world is
// opaque: the time spent is the rasterizer's.
type opaque struct{ Image }

func (o *opaque) Span(y, x int, cov []uint8, c color.NRGBA) {
	px := o.Pix[y*o.Stride+4*x : y*o.Stride+4*(x+len(cov))]
	for i, cv := range cov {
		if cv != 0 {
			px[4*i], px[4*i+1], px[4*i+2], px[4*i+3] = c.R, c.G, c.B, 255
		}
	}
}

func (o *opaque) Pixels(y, x int, rgba []byte) { copy(o.Pix[y*o.Stride+4*x:], rgba) }

// BenchmarkBusy fills a busy view, depth tested, into a 768×432 screen: most triangles are
// small and cost setup and rows, most pixels lie in a few large ones. It reports the time per
// triangle and per screen pixel, and the cycles per frame.
func BenchmarkBusy(b *testing.B) {
	const w, h, n = 768, 432, 8800
	dst := opaque{NewImage(w, h)}
	depth := make([]uint16, w*h)
	tris := busyScene(w, h, n)
	var r Rasterizer
	report := countCycles(b, 1, "op")
	for b.Loop() {
		r.Reset(&dst, 0, 0, depth)
		draw(&r, tris)
	}
	report()
	ns := float64(b.Elapsed().Nanoseconds()) / float64(b.N)
	b.ReportMetric(ns/n, "ns/tri")
	b.ReportMetric(ns/(w*h), "ns/px")
}
