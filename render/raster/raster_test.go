package raster

import (
	"image/color"
	"math"
	"math/rand/v2"
	"testing"
)

// canvas is a Target over shared RGBA pixels that counts writes per pixel. It panics on writes
// outside itself and on partial coverage or alpha: world triangles are opaque and aliased.
type canvas struct {
	w, h   int
	ox, oy int // Position within the shared pixels, for bands and tiles.
	stride int
	pix    []color.NRGBA
	writes []int
}

func newCanvas(w, h int) *canvas {
	return &canvas{w: w, h: h, stride: w, pix: make([]color.NRGBA, w*h), writes: make([]int, w*h)}
}

// sub returns the w by h part of c with its top left at (x, y), sharing c's pixels.
func (c *canvas) sub(x, y, w, h int) *canvas {
	s := *c
	s.ox, s.oy, s.w, s.h = c.ox+x, c.oy+y, w, h
	return &s
}

func (c *canvas) Size() (w, h int) { return c.w, c.h }

func (c *canvas) Span(y, x int, cov []uint8, col color.NRGBA) {
	if col.A != 255 {
		panic("translucent span")
	}
	for i, cv := range cov {
		switch cv {
		case 0:
		case 255:
			c.set(x+i, y, col)
		default:
			panic("partial coverage")
		}
	}
}

func (c *canvas) Pixels(y, x int, rgba []byte) {
	for i := 0; i+4 <= len(rgba); i += 4 {
		if rgba[i+3] != 255 {
			panic("translucent pixel")
		}
		c.set(x+i/4, y, color.NRGBA{rgba[i], rgba[i+1], rgba[i+2], 255})
	}
}

func (c *canvas) set(x, y int, col color.NRGBA) {
	if x < 0 || x >= c.w || y < 0 || y >= c.h {
		panic("write outside target")
	}
	i := (c.oy+y)*c.stride + c.ox + x
	c.pix[i] = col
	c.writes[i]++
}

// at returns the colour and write count of pixel (x, y).
func (c *canvas) at(x, y int) (color.NRGBA, int) {
	i := (c.oy+y)*c.stride + c.ox + x
	return c.pix[i], c.writes[i]
}

// px returns the subpixel coordinate of pixel edge p.
func px(p int) int32 { return int32(p * SubPixel) }

func vtx(x, y int32) Vertex { return Vertex{X: x, Y: y} }

// triangle is a triangle to draw: Flat with col, or Smooth with the vertex colours.
type triangle struct {
	a, b, c Vertex
	col     color.NRGBA
	smooth  bool
}

func draw(r *Rasterizer, tris []triangle) {
	for _, t := range tris {
		if t.smooth {
			r.Smooth(t.a, t.b, t.c)
		} else {
			r.Flat(t.a, t.b, t.c, t.col)
		}
	}
}

// rect returns the two triangles of the rectangle from (x0, y0) to (x1, y1) in subpixels,
// wound one way or the other.
func rect(x0, y0, x1, y1 int32, clockwise bool, smooth bool) []triangle {
	a, b, c, d := vtx(x0, y0), vtx(x1, y0), vtx(x1, y1), vtx(x0, y1)
	if !clockwise {
		b, d = d, b
	}
	white := color.NRGBA{255, 255, 255, 255}
	return []triangle{{a, b, c, white, smooth}, {a, c, d, white, smooth}}
}

func TestCoverage(t *testing.T) {
	const w, h = 12, 10
	tests := []struct {
		name           string
		x0, y0, x1, y1 int32 // Rectangle drawn, in subpixels.
		px0, py0       int   // Pixels expected covered once: [px0, px1) × [py0, py1).
		px1, py1       int
	}{
		{"pixel aligned", px(1), px(2), px(4), px(5), 1, 2, 4, 5},
		{"between pixel centres keeps the top left ones", px(0) + 8, px(0) + 8, px(2) + 8, px(3) + 8, 0, 0, 2, 3},
		{"one subpixel past the centres", px(0) + 9, px(0) + 9, px(2) + 9, px(3) + 9, 1, 1, 3, 4},
		{"thinner than a pixel between centres", px(3) + 9, px(0), px(3) + 15, px(4), 0, 0, 0, 0},
		{"thin but over the centres", px(3) + 7, px(0), px(3) + 9, px(4), 3, 0, 4, 4},
		{"zero area", px(2), px(2), px(2), px(8), 0, 0, 0, 0},
		{"outside", -px(20), -px(20), -px(1), -px(1), 0, 0, 0, 0},
		{"clipped to the target", -px(100), -px(100), px(100), px(100), 0, 0, w, h},
		{"guard band corners", -MaxCoord, -MaxCoord, MaxCoord, MaxCoord, 0, 0, w, h},
	}
	for _, tt := range tests {
		for _, smooth := range []bool{false, true} {
			for _, clockwise := range []bool{false, true} {
				dst := newCanvas(w, h)
				var r Rasterizer
				r.Reset(dst, 0, 0, nil)
				draw(&r, rect(tt.x0, tt.y0, tt.x1, tt.y1, clockwise, smooth))
				for y := range h {
					for x := range w {
						want := 0
						if x >= tt.px0 && x < tt.px1 && y >= tt.py0 && y < tt.py1 {
							want = 1
						}
						if _, got := dst.at(x, y); got != want {
							t.Fatalf("%s (smooth %v, clockwise %v): pixel (%d, %d) written %d times, want %d",
								tt.name, smooth, clockwise, x, y, got, want)
						}
					}
				}
			}
		}
	}
}

// inside reports whether the centre of screen pixel (x, y) lies in triangle abc under the
// top-left rule, evaluated directly: on the same side of each edge as the opposite vertex, or
// exactly on a top edge (horizontal, the triangle below it) or a left edge (the triangle to its
// right). A triangle with no area holds nothing.
func inside(a, b, c Vertex, x, y int) bool {
	p := vtx(px(x)+SubPixel/2, px(y)+SubPixel/2)
	// side returns which side of the line through e0 and e1 the point q lies on.
	side := func(e0, e1, q Vertex) int64 {
		return (int64(q.X)-int64(e0.X))*(int64(e1.Y)-int64(e0.Y)) - (int64(q.Y)-int64(e0.Y))*(int64(e1.X)-int64(e0.X))
	}
	for _, e := range [3][3]Vertex{{a, b, c}, {b, c, a}, {c, a, b}} { // Edge e[0]e[1], opposite vertex e[2].
		o, s := side(e[0], e[1], e[2]), side(e[0], e[1], p)
		switch {
		case o == 0:
			return false
		case s == 0:
			var topLeft bool
			if dy := int64(e[1].Y) - int64(e[0].Y); dy == 0 {
				topLeft = e[2].Y > e[0].Y
			} else {
				topLeft = o*dy > 0 // The opposite vertex, and so the triangle, is right of the edge.
			}
			if !topLeft {
				return false
			}
		case (s > 0) != (o > 0):
			return false
		}
	}
	return true
}

// TestFillRule checks every pixel of a target, alone or as a band or tile of a larger screen,
// against [inside] for triangles of every kind: each pixel is drawn once if its centre is inside
// and never otherwise.
func TestFillRule(t *testing.T) {
	const w, h = 24, 20
	rng := rand.New(rand.NewPCG(5, 6))
	coord := func(lo, hi int32) int32 { return lo + rng.Int32N(hi-lo+1) }
	centre := func(lo, hi int) int32 { return px(lo+rng.IntN(hi-lo+1)) + SubPixel/2 }
	tests := []struct {
		name string
		tri  func() (a, b, c Vertex)
	}{
		{"small", func() (a, b, c Vertex) {
			x, y := coord(-px(2), px(w+2)), coord(-px(2), px(h+2))
			v := func() Vertex { return vtx(x+coord(-px(4), px(4)), y+coord(-px(4), px(4))) }
			return v(), v(), v()
		}},
		{"reaching past the target", func() (a, b, c Vertex) {
			v := func() Vertex { return vtx(coord(-px(w), px(2*w)), coord(-px(h), px(2*h))) }
			return v(), v(), v()
		}},
		{"vertices on pixel centres", func() (a, b, c Vertex) {
			v := func() Vertex { return vtx(centre(-3, w+3), centre(-3, h+3)) }
			return v(), v(), v()
		}},
		{"axis-aligned edges on pixel centres", func() (a, b, c Vertex) {
			x0, x1, y0, y1 := centre(-3, w+3), centre(-3, w+3), centre(-3, h+3), centre(-3, h+3)
			return vtx(x0, y0), vtx(x1, y0), vtx(x0, y1)
		}},
		{"slivers", func() (a, b, c Vertex) {
			a = vtx(coord(-px(w), px(2*w)), coord(-px(h), px(2*h)))
			b = vtx(coord(-px(w), px(2*w)), coord(-px(h), px(2*h)))
			return a, b, vtx(a.X+coord(-3, 3), a.Y+coord(-3, 3))
		}},
		{"long and almost horizontal", func() (a, b, c Vertex) {
			y := coord(0, px(h))
			return vtx(-MaxCoord, y), vtx(MaxCoord, y+coord(-SubPixel, SubPixel)), vtx(coord(-MaxCoord, MaxCoord), y+coord(-px(3), px(3)))
		}},
		{"long and almost vertical", func() (a, b, c Vertex) {
			x := coord(0, px(w))
			return vtx(x, -MaxCoord), vtx(x+coord(-SubPixel, SubPixel), MaxCoord), vtx(x+coord(-px(3), px(3)), coord(-MaxCoord, MaxCoord))
		}},
		{"guard band", func() (a, b, c Vertex) {
			v := func() Vertex { return vtx(coord(-MaxCoord, MaxCoord), coord(-MaxCoord, MaxCoord)) }
			return v(), v(), v()
		}},
	}
	targets := []struct{ x, y, w, h int }{{0, 0, w, h}, {0, 7, w, 5}, {5, 3, 11, 9}, {-9, -4, w, h}}
	for _, tt := range tests {
		for range 300 {
			a, b, c := tt.tri()
			for _, tg := range targets {
				for _, smooth := range []bool{false, true} {
					dst := newCanvas(tg.w, tg.h)
					var r Rasterizer
					r.Reset(dst, tg.x, tg.y, nil)
					draw(&r, []triangle{{a: a, b: b, c: c, smooth: smooth, col: color.NRGBA{A: 255}}})
					for y := range tg.h {
						for x := range tg.w {
							want := 0
							if inside(a, b, c, tg.x+x, tg.y+y) {
								want = 1
							}
							if _, got := dst.at(x, y); got != want {
								t.Fatalf("%s %v %v %v (smooth %v, target %+v): pixel (%d, %d) drawn %d times, want %d",
									tt.name, a, b, c, smooth, tg, tg.x+x, tg.y+y, got, want)
							}
						}
					}
				}
			}
		}
	}
}

// TestPartition checks the fill rule: meshes that tile a region larger than the target cover
// every pixel of the target exactly once, including centres exactly on shared edges and vertices.
func TestPartition(t *testing.T) {
	const w, h = 40, 32
	rng := rand.New(rand.NewPCG(1, 2))
	// grid returns the triangles of a grid of n×n cells of size cell, the top left at (org, org),
	// each vertex moved by up to jitter subpixels, cells split along a random diagonal.
	grid := func(n int, cell, org, jitter int32) []triangle {
		verts := make([]Vertex, (n+1)*(n+1))
		for j := range n + 1 {
			for i := range n + 1 {
				v := vtx(org+int32(i)*cell, org+int32(j)*cell)
				if jitter > 0 && i > 0 && j > 0 && i < n && j < n {
					v.X += rng.Int32N(2*jitter+1) - jitter
					v.Y += rng.Int32N(2*jitter+1) - jitter
				}
				verts[j*(n+1)+i] = v
			}
		}
		at := func(i, j int) Vertex { return verts[j*(n+1)+i] }
		var tris []triangle
		for j := range n {
			for i := range n {
				a, b, c, d := at(i, j), at(i+1, j), at(i+1, j+1), at(i, j+1)
				if rng.IntN(2) == 0 {
					tris = append(tris, triangle{a: a, b: b, c: c}, triangle{a: a, b: c, c: d})
				} else {
					tris = append(tris, triangle{a: a, b: b, c: d}, triangle{a: b, b: c, c: d})
				}
			}
		}
		return tris
	}
	// fan returns triangles from centre to points along the border of a square around the target.
	fan := func(cx, cy int32, spokes int32) []triangle {
		lo, hi := -px(10), px(60)
		f := func(i int32) int32 { return i * (hi - lo) / spokes }
		var ring []Vertex
		for i := range spokes {
			ring = append(ring, vtx(lo+f(i), lo)) // Top, left to right.
		}
		for i := range spokes {
			ring = append(ring, vtx(hi, lo+f(i))) // Right, top to bottom.
		}
		for i := range spokes {
			ring = append(ring, vtx(hi-f(i), hi)) // Bottom, right to left.
		}
		for i := range spokes {
			ring = append(ring, vtx(lo, hi-f(i))) // Left, bottom to top.
		}
		var tris []triangle
		for i := range ring {
			tris = append(tris, triangle{a: vtx(cx, cy), b: ring[i], c: ring[(i+1)%len(ring)]})
		}
		return tris
	}
	tests := []struct {
		name string
		tris []triangle
	}{
		{"grid on pixel corners", grid(10, px(6), -px(5), 0)},
		{"grid on pixel centres", grid(10, px(6), -px(5)+8, 0)},
		{"grid of odd subpixel cells", grid(13, 59, -px(3)-5, 0)},
		{"jittered grid", grid(12, px(5), -px(6), 13)}, // Small enough that no triangle flips.
		{"fan around a pixel centre", fan(px(20)+8, px(15)+8, 7)},
		{"fan around a pixel corner", fan(px(20), px(15), 11)},
		{"fan around an odd point", fan(px(20)+3, px(15)+13, 5)},
	}
	for _, tt := range tests {
		for _, smooth := range []bool{false, true} {
			for _, depth := range [][]uint16{nil, make([]uint16, w*h)} {
				dst := newCanvas(w, h)
				var r Rasterizer
				r.Reset(dst, 0, 0, depth)
				for _, tr := range tt.tris {
					tr.smooth = smooth
					tr.col = color.NRGBA{1, 2, 3, 255}
					draw(&r, []triangle{tr})
				}
				for i, n := range dst.writes {
					if n != 1 {
						t.Fatalf("%s (smooth %v, depth %v): pixel (%d, %d) written %d times, want 1",
							tt.name, smooth, depth != nil, i%w, i/w, n)
					}
				}
			}
		}
	}
}

// scene returns random overlapping triangles reaching past a w×h screen, flat and smooth, with
// random depths and colours.
func scene(seed uint64, w, h int) []triangle {
	rng := rand.New(rand.NewPCG(seed, 3))
	v := func() Vertex {
		return Vertex{
			X:     rng.Int32N(px(w+20)) - px(10),
			Y:     rng.Int32N(px(h+20)) - px(10),
			Z:     uint16(rng.Uint32()),
			Color: color.NRGBA{uint8(rng.Uint32()), uint8(rng.Uint32()), uint8(rng.Uint32()), 255},
		}
	}
	tris := make([]triangle, 60)
	for i := range tris {
		a := v()
		tris[i] = triangle{a: a, b: v(), c: v(), col: a.Color, smooth: i%2 == 0}
	}
	return tris
}

func TestBands(t *testing.T) {
	const w, h = 53, 41
	tests := []struct {
		name   string
		tw, th int // Band or tile size.
	}{
		{"rows", w, 1},
		{"bands of 7", w, 7},
		{"tiles of 13 by 5", 13, 5},
		{"columns", 1, h},
		{"whole", w, h},
	}
	tris := scene(1, w, h)
	for _, useDepth := range []bool{false, true} {
		want := newCanvas(w, h)
		var r Rasterizer
		r.Reset(want, 0, 0, depthOf(useDepth, w*h))
		draw(&r, tris)
		for _, tt := range tests {
			got := newCanvas(w, h)
			depth := depthOf(useDepth, tt.tw*tt.th) // Reused by every tile, as on a microcontroller.
			for y := 0; y < h; y += tt.th {
				for x := 0; x < w; x += tt.tw {
					r.Reset(got.sub(x, y, min(tt.tw, w-x), min(tt.th, h-y)), x, y, depth)
					draw(&r, tris)
				}
			}
			for i := range want.pix {
				if got.pix[i] != want.pix[i] || got.writes[i] != want.writes[i] {
					t.Fatalf("%s (depth %v): pixel (%d, %d) is %v written %d times, want %v written %d times",
						tt.name, useDepth, i%w, i/w, got.pix[i], got.writes[i], want.pix[i], want.writes[i])
				}
			}
		}
	}
}

func depthOf(use bool, n int) []uint16 {
	if !use {
		return nil
	}
	return make([]uint16, n)
}

func TestDepth(t *testing.T) {
	red := color.NRGBA{255, 0, 0, 255}
	blue := color.NRGBA{0, 0, 255, 255}
	// full returns a triangle covering the whole 8×8 target with depth z0 at its left edge and
	// z1 at its right corner, varying along x only.
	full := func(z0, z1 uint16, col color.NRGBA) triangle {
		return triangle{
			a:   Vertex{X: -px(8), Y: -px(8), Z: z0},
			b:   Vertex{X: px(24), Y: px(4), Z: z1},
			c:   Vertex{X: -px(8), Y: px(16), Z: z0},
			col: col,
		}
	}
	tests := []struct {
		name          string
		depth         bool
		first, second triangle
		left, right   color.NRGBA // Expected colours of pixels (0, 4) and (7, 4).
	}{
		{"near drawn last wins", true, full(1000, 1000, red), full(10, 10, blue), blue, blue},
		{"near drawn first wins", true, full(10, 10, blue), full(1000, 1000, red), blue, blue},
		{"equal depth keeps the first", true, full(500, 500, red), full(500, 500, blue), red, red},
		{"no depth buffer: last wins", false, full(10, 10, red), full(1000, 1000, blue), blue, blue},
		{"far plane is never drawn", true, full(Far, Far, red), full(Far, Far, blue), color.NRGBA{}, color.NRGBA{}},
		{"intersecting", true, full(0, 3000, red), full(1000, 1000, blue), red, blue},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dst := newCanvas(8, 8)
			var r Rasterizer
			r.Reset(dst, 0, 0, depthOf(tt.depth, 64))
			draw(&r, []triangle{tt.first, tt.second})
			if got, _ := dst.at(0, 4); got != tt.left {
				t.Errorf("left pixel is %v, want %v", got, tt.left)
			}
			if got, _ := dst.at(7, 4); got != tt.right {
				t.Errorf("right pixel is %v, want %v", got, tt.right)
			}
		})
	}
}

// TestInterpolation checks every pixel of random triangles against the exact barycentric
// interpolation of depth and colour at the pixel centre. The target is wider than the chunks
// the rasterizer hands its Target, so spans are cut.
func TestInterpolation(t *testing.T) {
	const w, h = 3 * chunk / 2, 24
	rng := rand.New(rand.NewPCG(7, 8))
	for i := range 600 {
		tr := scene(rng.Uint64(), w, h)[0]
		tr.smooth = i%4 != 0
		one := i%4 == 2 // One colour at all corners: exactly that colour everywhere.
		switch i % 4 {
		case 2:
			tr.b.Color, tr.c.Color = tr.a.Color, tr.a.Color
		case 3: // Two corners of one colour, each pair in turn: still blended.
			v := [3]*Vertex{&tr.a, &tr.b, &tr.c}
			v[i/4%3].Color = v[(i/4+1)%3].Color
		}
		area := float64(cross(tr.a, tr.b, tr.c))
		if math.Abs(area) < SubPixel*SubPixel {
			continue // Slivers may clamp their gradients.
		}
		dst := newCanvas(w, h)
		depth := make([]uint16, w*h)
		var r Rasterizer
		r.Reset(dst, 0, 0, depth)
		draw(&r, []triangle{tr})
		for y := range h {
			for x := range w {
				col, n := dst.at(x, y)
				if n == 0 {
					continue
				}
				if want := (color.NRGBA{tr.a.Color.R, tr.a.Color.G, tr.a.Color.B, 255}); one && col != want {
					t.Fatalf("triangle %+v: pixel (%d, %d) is %v, want %v", tr, x, y, col, want)
				}
				// Barycentric weights of the pixel centre.
				p := vtx(px(x)+SubPixel/2, px(y)+SubPixel/2)
				la := float64(cross(p, tr.b, tr.c)) / area
				lb := float64(cross(tr.a, p, tr.c)) / area
				lc := float64(cross(tr.a, tr.b, p)) / area
				lerp := func(a, b, c uint8) float64 { return la*float64(a) + lb*float64(b) + lc*float64(c) }
				want := color.NRGBA{tr.col.R, tr.col.G, tr.col.B, 255} // Flat.
				if tr.smooth {
					want = color.NRGBA{
						uint8(math.Round(lerp(tr.a.Color.R, tr.b.Color.R, tr.c.Color.R))),
						uint8(math.Round(lerp(tr.a.Color.G, tr.b.Color.G, tr.c.Color.G))),
						uint8(math.Round(lerp(tr.a.Color.B, tr.b.Color.B, tr.c.Color.B))),
						255,
					}
				}
				checks := []struct {
					name      string
					got, want float64
				}{
					{"depth", float64(depth[y*w+x]), la*float64(tr.a.Z) + lb*float64(tr.b.Z) + lc*float64(tr.c.Z)},
					{"red", float64(col.R), float64(want.R)},
					{"green", float64(col.G), float64(want.G)},
					{"blue", float64(col.B), float64(want.B)},
				}
				for _, c := range checks {
					if math.Abs(c.got-c.want) > 1 {
						t.Fatalf("triangle %+v: pixel (%d, %d) %s is %v, want %.3f", tr, x, y, c.name, c.got, c.want)
					}
				}
			}
		}
	}
}

// TestDepthClamp checks that depths rounding outside [0, Far] are clamped, never wrapped: past Far
// nothing is drawn, below 0 everything is.
func TestDepthClamp(t *testing.T) {
	const unit = 1 << attrBits // A depth step in plane units.
	tests := []struct {
		name   string
		zv, gx int64 // Plane value of the first pixel, and the step to the next.
		want   []uint16
	}{
		{"inside", 10 * unit, unit, []uint16{10, 11, 12}},
		{"rounds to Far", int64(Far)*unit - unit/2, 0, []uint16{Far, Far, Far}},
		{"rounds past Far", int64(Far)*unit + unit/2, 0, []uint16{Far, Far, Far}},
		{"climbs past Far", int64(Far-1) * unit, unit, []uint16{Far - 1, Far, Far}},
		{"below zero", -unit, unit, []uint16{0, 0, 1}},
		{"just below zero", -unit/2 - 1, 0, []uint16{0, 0, 0}},
	}
	for _, tt := range tests {
		depth := []uint16{Far, Far, Far}
		var cov [3]uint8
		depthTest(depth, cov[:], tt.zv, tt.gx)
		for i, want := range tt.want {
			drawn := want < Far
			if depth[i] != want || (cov[i] == 255) != drawn {
				t.Errorf("%s: pixel %d has depth %d, drawn %v; want %d, drawn %v", tt.name, i, depth[i], cov[i] == 255, want, drawn)
			}
		}
	}
}

// TestShadeClamp checks the colours of a run, rounded to the nearest and clamped to [0, 255],
// whether the run takes the loop without clamps or the one with.
func TestShadeClamp(t *testing.T) {
	const unit = 1 << attrBits // A colour step in plane units.
	tests := []struct {
		name           string
		rv, rx, gv, gx int64 // Red and green at the first pixel, and their steps to the next. Blue is 0.
		want           [3][4]uint8
	}{
		{name: "inside", rv: 10 * unit, rx: unit,
			want: [3][4]uint8{{10, 0, 0, 255}, {11, 0, 0, 255}, {12, 0, 0, 255}}},
		{name: "rounds up from half", rv: 10*unit + unit/2,
			want: [3][4]uint8{{11, 0, 0, 255}, {11, 0, 0, 255}, {11, 0, 0, 255}}},
		{name: "rounds to 255", rv: 255*unit - unit/2,
			want: [3][4]uint8{{255, 0, 0, 255}, {255, 0, 0, 255}, {255, 0, 0, 255}}},
		{name: "rounds past 255", rv: 255*unit + unit/2,
			want: [3][4]uint8{{255, 0, 0, 255}, {255, 0, 0, 255}, {255, 0, 0, 255}}},
		{name: "climbs past 255", gv: 254 * unit, gx: unit,
			want: [3][4]uint8{{0, 254, 0, 255}, {0, 255, 0, 255}, {0, 255, 0, 255}}},
		{name: "below zero", rv: -unit, rx: unit,
			want: [3][4]uint8{{0, 0, 0, 255}, {0, 0, 0, 255}, {1, 0, 0, 255}}},
	}
	for _, tt := range tests {
		var rgba [12]byte
		shade(rgba[:], tt.rv, tt.gv, 0, tt.rx, tt.gx, 0)
		for i, want := range tt.want {
			if got := [4]uint8(rgba[4*i:]); got != want {
				t.Errorf("%s: pixel %d is %v, want %v", tt.name, i, got, want)
			}
		}
	}
}

func TestAllocs(t *testing.T) {
	const w, h = 64, 16
	dst := newCanvas(w, h)
	depth := make([]uint16, w*h)
	tris := scene(2, w, h)
	var r Rasterizer
	allocs := testing.AllocsPerRun(10, func() {
		r.Reset(dst, 0, 0, depth)
		draw(&r, tris)
	})
	if allocs != 0 {
		t.Errorf("painting allocated %v times, want 0", allocs)
	}
}
