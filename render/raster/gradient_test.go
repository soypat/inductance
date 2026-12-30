package raster

import (
	"image/color"
	"math/rand/v2"
	"testing"
)

// TestBehind paints a gradient behind triangles, cut into strips as workers do: what is painted stays, and every
// other pixel is within a step of the colour between the corners around it, whatever the size of the picture.
func TestBehind(t *testing.T) {
	const stale = 0xdeadbeef
	for _, tc := range []struct {
		name  string
		w, h  int
		tris  int
		strip int // Rows of each.
	}{
		{"empty", 64, 32, 0, 32},
		{"in strips", 64, 48, 12, 16},
		{"no whole cells", 61, 37, 12, 8},
		{"smaller than a cell", 5, 3, 0, 8},
		{"full", 64, 32, -1, 32},
	} {
		r := rand.New(rand.NewPCG(1, 2))
		cols, all := Corners(tc.w, tc.h)
		g := Gradient{Corners: make([]Tone, all), Cols: cols}
		rgb := make([][3]float64, all)
		for i := range rgb {
			for k := range rgb[i] {
				rgb[i][k] = r.Float64()*1.2 - 0.1 // Some are too much, or less than none.
			}
			c := &rgb[i]
			g.Corners[i] = NewTone(float32(c[0]), float32(c[1]), float32(c[2]))
			for k := range c {
				c[k] = min(max(c[k], 0), 1)
			}
		}
		var tris []Triangle
		corner := func() Vertex {
			return Vertex{X: int32(r.IntN(tc.w * SubPixel)), Y: int32(r.IntN(tc.h * SubPixel)), Z: uint16(r.IntN(60000))}
		}
		for range tc.tris {
			tris = append(tris, Triangle{V: [3]Vertex{corner(), corner(), corner()}, Color: color.NRGBA{9, 8, 7, 255}})
		}
		if tc.tris < 0 {
			far := int32(4 * tc.w * SubPixel)
			tris = append(tris, Triangle{V: [3]Vertex{{X: -far, Y: -far}, {X: far, Y: -far}, {Y: far}}, Color: color.NRGBA{9, 8, 7, 255}})
		}
		pix, depth := make([]uint32, tc.w*tc.h), make([]uint16, tc.w*tc.h)
		for i := range pix {
			pix[i] = stale
		}
		var p Painter
		for y := 0; y < tc.h; y += tc.strip {
			h := min(tc.strip, tc.h-y)
			p.Reset(pix[y*tc.w:], tc.w, h, 0, y, depth[y*tc.w:], make([]uint32, Blocks(tc.w, h)))
			p.Fill(tris)
			p.Behind(&g)
		}
		for i, got := range pix {
			x, y := i%tc.w, i/tc.w
			if depth[i] != Far {
				if got != 0xff070809 {
					t.Fatalf("%s: at %d, %d is %08x over a triangle", tc.name, x, y, got)
				}
				continue
			}
			at := y/CellH*cols + x/CellW
			u, v := float64(x%CellW/4)/4, float64(y%CellH/2*2)/CellH
			for k := range 3 {
				up := rgb[at][k]*(1-u) + rgb[at+1][k]*u
				low := rgb[at+cols][k]*(1-u) + rgb[at+cols+1][k]*u
				want := 255 * (up*(1-v) + low*v)
				if d := float64(got>>(8*k)&255) - want; d < -1.01 || d > 1.01 || got>>24 != 255 {
					t.Fatalf("%s: at %d, %d is %08x, want channel %d at %.2f", tc.name, x, y, got, k, want)
				}
			}
		}
	}
}
