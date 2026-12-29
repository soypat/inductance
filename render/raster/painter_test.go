package raster

import (
	"image/color"
	"math"
	"math/rand/v2"
	"testing"
)

// packedPixels returns the pixels of c as a Painter stores them. Those never written are 0.
func packedPixels(c *canvas) []uint32 {
	pix := make([]uint32, len(c.pix))
	for i, k := range c.pix {
		if c.writes[i] > 0 {
			pix[i] = packed(k)
		}
	}
	return pix
}

// TestPainterAsRasterizer paints random pictures with both, and wants the same pixels and depths.
func TestPainterAsRasterizer(t *testing.T) {
	// corner returns a random corner around (x, y), up to r pixels away across and down.
	corner := func(rng *rand.Rand, x, y, r int) Vertex {
		return Vertex{
			X: px(x-r) + rng.Int32N(px(2*r)+1), Y: px(y-r) + rng.Int32N(px(2*r)+1),
			Z:     uint16(rng.Uint32()),
			Color: color.NRGBA{uint8(rng.Uint32()), uint8(rng.Uint32()), uint8(rng.Uint32()), 0},
		}
	}
	around := func(r int) func(rng *rand.Rand, w, h, i int) Triangle {
		return func(rng *rand.Rand, w, h, i int) Triangle {
			x, y := rng.IntN(w), rng.IntN(h)
			return Triangle{V: [3]Vertex{corner(rng, x, y, r), corner(rng, x, y, r), corner(rng, x, y, r)}}
		}
	}
	tests := []struct {
		name  string
		w, h  int
		bands int // Rows of a band.
		n     int // Triangles of a picture.
		next  func(rng *rand.Rand, w, h, i int) Triangle
	}{
		{"within a few pixels", 53, 41, 41, 400, around(3)},
		{"within a block or two", 53, 41, 41, 200, around(12)},
		{"over many blocks", 150, 70, 70, 80, around(90)},
		{"sides in whole blocks", 64, 32, 32, 80, around(40)},
		{"narrower than a block", 7, 90, 90, 80, around(40)},
		{"bands cutting blocks", 90, 60, 13, 80, around(40)},
		{"bands of a row", 40, 11, 1, 80, around(20)},
		{"no pixels", 0, 5, 5, 1, func(rng *rand.Rand, w, h, i int) Triangle { return around(9)(rng, 1, h, i) }},
		{"near ones first", 120, 64, 64, 200, func(rng *rand.Rand, w, h, i int) Triangle {
			t := around(50)(rng, w, h, i)
			for j := range t.V {
				t.V[j].Z = uint16(200*i + rng.IntN(1000))
			}
			return t
		}},
		{"level depths, often the same", 120, 64, 64, 200, func(rng *rand.Rand, w, h, i int) Triangle {
			t := around(60)(rng, w, h, i)
			z := uint16(65535 - rng.IntN(100))
			t.V[0].Z, t.V[1].Z, t.V[2].Z = z, z, z
			return t
		}},
		// Edges that run through pixel centres on the screen, where the corners at both their ends are at one end of
		// every range.
		{"corners as far as they may be", 90, 60, 60, 6, func(rng *rand.Rand, w, h, i int) Triangle {
			t := around(MaxCoord/SubPixel)(rng, 1, 1, i)
			x, y := px(rng.IntN(w))+SubPixel/2, px(rng.IntN(h))+SubPixel/2
			dx, dy := rng.Int32N(7)-3, rng.Int32N(7)-3
			far := MaxCoord/(3*SubPixel) - rng.Int32N(9) - int32(max(w, h))
			t.V[0].X, t.V[0].Y = x-far*dx*SubPixel, y-far*dy*SubPixel
			t.V[1].X, t.V[1].Y = x+far*dx*SubPixel, y+far*dy*SubPixel
			end := uint8(255 * rng.IntN(2))
			for j := range t.V[:2] {
				t.V[j].Z, t.V[j].Color = uint16(end)*257, color.NRGBA{R: end, G: end, B: end}
			}
			return t
		}},
		// Smooth ones have the colour of their corners there, not their own.
		{"one colour at all corners", 120, 64, 64, 200, func(rng *rand.Rand, w, h, i int) Triangle {
			t := around(50)(rng, w, h, i)
			t.V[1].Color, t.V[2].Color = t.V[0].Color, t.V[0].Color
			t.Color = color.NRGBA{uint8(rng.Uint32()), uint8(rng.Uint32()), uint8(rng.Uint32()), 0}
			return t
		}},
		// They leave no block full, so none hides another.
		{"slivers", 60, 40, 40, 500, func(rng *rand.Rand, w, h, i int) Triangle {
			t := around(30)(rng, w, h, i)
			a, b, c := &t.V[0], &t.V[1], &t.V[2]
			k := rng.Float64()
			c.X = a.X + int32(math.Round(k*float64(b.X-a.X)))
			c.Y = a.Y + int32(math.Round(k*float64(b.Y-a.Y)))
			return t
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(5, 8))
			drawn := 0
			for picture := range 200 {
				tris := make([]Triangle, tt.n)
				for i := range tris {
					tris[i] = tt.next(rng, tt.w, tt.h, i)
					if tris[i].Smooth = rng.IntN(2) == 0; tris[i].Color == (color.NRGBA{}) {
						tris[i].Color = tris[i].V[0].Color
					}
				}
				for y := 0; y < tt.h; y += tt.bands {
					const x = 3 // Of the band on the screen.
					rows := min(tt.bands, tt.h-y)
					want, wantDepth := newCanvas(tt.w, rows), make([]uint16, tt.w*rows)
					got, depth := make([]uint32, tt.w*rows), make([]uint16, tt.w*rows)
					var r Rasterizer
					var p Painter
					r.Reset(want, x, y, wantDepth)
					p.Reset(got, tt.w, rows, x, y, depth, make([]uint32, Blocks(tt.w, rows)))
					for i := range tris {
						r.Fill(&tris[i])
						p.Fill(&tris[i])
					}
					for i, k := range packedPixels(want) {
						if k != 0 {
							drawn++
						}
						if got[i] != k || depth[i] != wantDepth[i] {
							t.Fatalf("picture %d, pixel (%d, %d): %#x at depth %d, want %#x at depth %d",
								picture, i%tt.w, y+i/tt.w, got[i], depth[i], k, wantDepth[i])
						}
					}
				}
			}
			if drawn == 0 && tt.w > 0 {
				t.Error("nothing was drawn")
			}
		})
	}
}

// TestResume checks that a Rasterizer goes on over what a Painter painted, tested against its depths.
func TestResume(t *testing.T) {
	const w, h = 20, 10
	flat := func(z uint16, k uint8) *Triangle {
		return &Triangle{Color: color.NRGBA{k, k, k, 255}, V: [3]Vertex{{X: -px(w), Y: -px(h), Z: z}, {X: px(5 * w), Y: -px(h), Z: z}, {X: -px(w), Y: px(5 * h), Z: z}}}
	}
	tests := []struct {
		name  string
		z     uint16
		drawn bool
	}{
		{"nearer", 99, true},
		{"as near", 100, false},
		{"farther", 101, false},
	}
	for _, tt := range tests {
		depth := make([]uint16, w*h)
		var p Painter
		p.Reset(make([]uint32, w*h), w, h, 0, 0, depth, make([]uint32, Blocks(w, h)))
		p.Fill(flat(100, 1))
		dst := newCanvas(w, h)
		var r Rasterizer
		r.Resume(dst, 0, 0, depth)
		r.Fill(flat(tt.z, 2))
		if _, n := dst.at(w/2, h/2); (n > 0) != tt.drawn {
			t.Errorf("%s: drawn %v, want %v", tt.name, n > 0, tt.drawn)
		}
	}
}

// TestHides checks that a Painter says of what stands before something that it hides it, never of what does not, and
// that it knows of what a Rasterizer painted nearer behind its back.
func TestHides(t *testing.T) {
	const w, h, y0 = 64, 40, 16 // A band that begins at row 16 of the screen.
	wall := func(x0, y0, x1, y1 int32, z uint16) [2]Triangle {
		v := func(x, y int32) Vertex { return Vertex{X: px(int(x)), Y: px(int(y)), Z: z} }
		return [2]Triangle{{V: [3]Vertex{v(x0, y0), v(x1, y0), v(x0, y1)}}, {V: [3]Vertex{v(x1, y0), v(x1, y1), v(x0, y1)}}}
	}
	tests := []struct {
		name           string
		x0, y0, x1, y1 int // On the screen.
		near           uint16
		want           bool
	}{
		{"behind the wall", 4, 20, 28, 36, 5000, true},
		{"as near as the wall", 4, 20, 28, 36, 1000, true},
		{"before the wall", 4, 20, 28, 36, 999, false},
		{"beside the wall", 40, 20, 60, 36, 5000, false},
		{"half beside it", 20, 20, 44, 36, 5000, false},
		{"behind what a Rasterizer painted later", 48, 40, 64, 48, 5000, true}, // It looks at the depths where it has to.
		{"before what a Rasterizer painted later", 48, 40, 64, 48, 500, false},
		{"a block of which a part is free", 32, 24, 48, 32, 5000, false},
		{"at the very back", 40, 20, 60, 36, Far, true},
		{"out of the band", 4, 0, 28, 16, 0, true},
		{"nothing", 10, 20, 10, 30, 0, true},
	}
	for _, tt := range tests {
		depth := make([]uint16, w*h)
		var p Painter
		p.Reset(make([]uint32, w*h), w, h, 0, y0, depth, make([]uint32, Blocks(w, h)))
		for _, tri := range wall(0, 16, 32, 40, 1000) {
			p.Fill(&tri)
		}
		var r Rasterizer
		r.Resume(newCanvas(w, h), 0, y0, depth)
		for _, late := range [][2]Triangle{wall(48, 40, 64, 48, 1000), wall(32, 24, 40, 32, 1000)} {
			for _, tri := range late {
				r.Fill(&tri)
			}
		}
		got := p.Hides(tt.x0, tt.y0, tt.x1, tt.y1, tt.near)
		if got != tt.want {
			t.Errorf("%s: hides %v, want %v", tt.name, got, tt.want)
		}
		if !got {
			continue
		}
		for y := max(tt.y0-y0, 0); y < min(tt.y1-y0, h); y++ {
			for x := max(tt.x0, 0); x < min(tt.x1, w); x++ {
				if depth[y*w+x] > tt.near {
					t.Fatalf("%s: hidden, but pixel %d, %d is at %d", tt.name, x, y, depth[y*w+x])
				}
			}
		}
	}
}

func TestPainterPanics(t *testing.T) {
	tests := []struct {
		name               string
		w, h               int
		pix, depth, blocks int
		x                  int32 // Of a corner.
		ok                 bool
	}{
		{name: "exact", w: 17, h: 9, pix: 153, depth: 153, blocks: 4, ok: true},
		{name: "few pixels", w: 17, h: 9, pix: 152, depth: 153, blocks: 4},
		{name: "few depths", w: 17, h: 9, pix: 153, depth: 152, blocks: 4},
		{name: "few blocks", w: 17, h: 9, pix: 153, depth: 153, blocks: 3},
		{name: "too wide", w: maxSide + 1, h: 1, pix: 1 << 14, depth: 1 << 14, blocks: 1 << 10},
		{name: "too high", w: 1, h: maxSide + 1, pix: 1 << 14, depth: 1 << 14, blocks: 1 << 11},
		{name: "corner too far", w: 17, h: 9, pix: 153, depth: 153, blocks: 4, x: MaxCoord + 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if got := recover(); (got == nil) != tt.ok {
					t.Errorf("recovered %v, want a panic: %v", got, !tt.ok)
				}
			}()
			var p Painter
			p.Reset(make([]uint32, tt.pix), tt.w, tt.h, 0, 0, make([]uint16, tt.depth), make([]uint32, tt.blocks))
			p.Fill(&Triangle{V: [3]Vertex{{X: tt.x}, {X: 100}, {Y: 100}}})
		})
	}
}
