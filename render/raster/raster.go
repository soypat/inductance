// Package raster fills triangles for the software render backend.
//
// Vertices are in screen space with integer subpixel precision, and every coverage decision is
// exact integer arithmetic under the top-left fill rule: triangles that share an edge cover each
// pixel along it exactly once, with no gaps and no overdraw. Painting a screen in bands or tiles
// gives the same pixels as painting it at once, so a microcontroller can paint into a buffer of
// a few rows and send each band to its display while painting the next.
//
// Triangles are opaque and aliased. Depth and vertex colour are interpolated linearly in screen
// space: exact for depth after a perspective divide, affine for colour.
//
// The rasterizer writes through [Target], the method set of kui's software painter targets, so
// the world and the UI paint into the same band buffers.
package raster

import "image/color"

const (
	SubBits  = 4             // Fractional bits of vertex coordinates.
	SubPixel = 1 << SubBits  // Vertex units per pixel.
	MaxCoord = 1 << 20       // Vertex coordinates must lie in [-MaxCoord, MaxCoord], ±65536 pixels.
	Far      = uint16(65535) // Depth that Reset clears to. Nothing at Far depth is drawn.
)

// Target is a band or tile of pixels. Coordinates are relative to its top left pixel. kui's
// software painter targets implement it.
type Target interface {
	// Size returns the width and height of the target in pixels.
	Size() (w, h int)
	// Span composites c over the len(cov) pixels of row y from column x on, each with coverage
	// cov[i]: 0 leaves the pixel as is, 255 covers it fully. cov is valid during the call only.
	Span(y, x int, cov []uint8, c color.NRGBA)
	// Pixels composites the len(rgba)/4 non-premultiplied RGBA pixels in rgba over row y from
	// column x on. rgba is valid during the call only.
	Pixels(y, x int, rgba []byte)
}

// Vertex is a triangle corner in screen space.
type Vertex struct {
	// X and Y are the screen position in 1/SubPixel pixels: the centre of pixel (px, py) is at
	// (SubPixel*px + SubPixel/2, SubPixel*py + SubPixel/2). Y grows down.
	X, Y int32
	// Z is the depth, 0 nearest. A pixel is drawn where it is nearer than the depth buffer.
	Z uint16
	// Color is the vertex colour, used by [Rasterizer.Smooth]. Alpha is ignored.
	Color color.NRGBA
}

// Triangle is a screen-space triangle ready to fill: 56 bytes. It is what a vertex stage hands
// on, and what a store-per-frame list keeps.
type Triangle struct {
	V      [3]Vertex
	Color  color.NRGBA // Flat colour, used when Smooth is false.
	Smooth bool        // Blend the vertex colours instead of filling with Color.
}

// chunk is the most pixels the rasterizer hands to its Target in one call.
const chunk = 64

// Rasterizer fills triangles into one band or tile of a screen. The zero value is ready for
// Reset. It allocates nothing and holds a few hundred bytes of scratch for one row chunk.
type Rasterizer struct {
	dst    Target
	x0, y0 int      // Screen position of dst's top left pixel.
	w, h   int      // Size of dst.
	depth  []uint16 // w*h depths, row major. Nil disables the depth test. Owned by the caller.
	full   [chunk]uint8
	cov    [chunk]uint8
	rgba   [4 * chunk]byte
}

// Reset points the rasterizer at dst, whose top left pixel lies at (x0, y0) on the screen. A
// non-nil depth must hold at least as many values as dst has pixels; Reset clears them to Far
// and the rasterizer tests and writes them until the next Reset. The caller owns dst and depth,
// which must stay valid until then. A nil depth draws triangles in call order, the last on top.
func (r *Rasterizer) Reset(dst Target, x0, y0 int, depth []uint16) {
	w, h := dst.Size()
	if depth != nil {
		if len(depth) < w*h {
			panic("raster: depth buffer smaller than target")
		}
		depth = depth[:w*h]
		for i := range depth {
			depth[i] = Far
		}
	}
	*r = Rasterizer{dst: dst, x0: x0, y0: y0, w: w, h: h, depth: depth}
	for i := range r.full {
		r.full[i] = 255
	}
}

// Flat fills triangle abc with colour col, ignoring the vertex colours and col's alpha. Both
// windings are filled; cull back faces before calling. Vertices outside MaxCoord panic: clip
// against a guard band first.
func (r *Rasterizer) Flat(a, b, c Vertex, col color.NRGBA) {
	var t tri
	if !r.setup(&t, a, b, c) {
		return
	}
	col.A = 255
	var z plane
	if r.depth != nil {
		z = t.plane(int64(t.v[0].Z), int64(t.v[1].Z), int64(t.v[2].Z))
	}
	for py := t.y0; py <= t.y1; py++ {
		xs, xe := t.span(py)
		if xs > xe {
			continue
		}
		ly, lx, n := py-r.y0, xs-r.x0, xe-xs+1 // Row, first column and length of the span in dst.
		if r.depth == nil {
			for i := 0; i < n; i += chunk {
				r.dst.Span(ly, lx+i, r.full[:min(chunk, n-i)], col)
			}
			continue
		}
		zv := z.at(&t, xs, py)
		depth := r.depth[ly*r.w+lx : ly*r.w+lx+n]
		for i := 0; i < n; i += chunk {
			cov := r.cov[:min(chunk, n-i)]
			for j := range cov {
				if zi := uint16(attr(zv, int64(Far))); zi < depth[i+j] {
					depth[i+j] = zi
					cov[j] = 255
				} else {
					cov[j] = 0
				}
				zv += z.gx
			}
			r.dst.Span(ly, lx+i, cov, col)
		}
	}
}

// Fill fills t now, with [Rasterizer.Smooth] or [Rasterizer.Flat]. t is only read during the
// call. With Fill, a Rasterizer is a sink that fills triangles as they come.
func (r *Rasterizer) Fill(t *Triangle) {
	if t.Smooth {
		r.Smooth(t.V[0], t.V[1], t.V[2])
	} else {
		r.Flat(t.V[0], t.V[1], t.V[2], t.Color)
	}
}

// Smooth fills triangle abc blending the vertex colours across it, ignoring their alpha.
// Otherwise it behaves as [Rasterizer.Flat].
func (r *Rasterizer) Smooth(a, b, c Vertex) {
	var t tri
	if !r.setup(&t, a, b, c) {
		return
	}
	v := &t.v
	pr := t.plane(int64(v[0].Color.R), int64(v[1].Color.R), int64(v[2].Color.R))
	pg := t.plane(int64(v[0].Color.G), int64(v[1].Color.G), int64(v[2].Color.G))
	pb := t.plane(int64(v[0].Color.B), int64(v[1].Color.B), int64(v[2].Color.B))
	var z plane
	if r.depth != nil {
		z = t.plane(int64(v[0].Z), int64(v[1].Z), int64(v[2].Z))
	}
	for py := t.y0; py <= t.y1; py++ {
		xs, xe := t.span(py)
		if xs > xe {
			continue
		}
		ly, lx, n := py-r.y0, xs-r.x0, xe-xs+1 // Row, first column and length of the span in dst.
		rv, gv, bv := pr.at(&t, xs, py), pg.at(&t, xs, py), pb.at(&t, xs, py)
		var depth []uint16
		var zv int64
		if r.depth != nil {
			depth = r.depth[ly*r.w+lx : ly*r.w+lx+n]
			zv = z.at(&t, xs, py)
		}
		buffered, run := 0, 0 // Pixels in r.rgba, and the span index of the first.
		for i := range n {
			pass := true
			if depth != nil {
				if zi := uint16(attr(zv, int64(Far))); zi < depth[i] {
					depth[i] = zi
				} else {
					pass = false
				}
				zv += z.gx
			}
			if pass {
				if buffered == 0 {
					run = i
				}
				p := r.rgba[4*buffered : 4*buffered+4]
				p[0], p[1], p[2], p[3] = uint8(attr(rv, 255)), uint8(attr(gv, 255)), uint8(attr(bv, 255)), 255
				buffered++
			}
			rv, gv, bv = rv+pr.gx, gv+pg.gx, bv+pb.gx
			if buffered > 0 && (!pass || buffered == chunk || i == n-1) {
				r.dst.Pixels(ly, lx+run, r.rgba[:4*buffered])
				buffered = 0
			}
		}
	}
}

// tri is a triangle set up for one target: positive winding, edges and the pixels to visit.
type tri struct {
	v      [3]Vertex
	area   int64   // Twice the area in square subpixels, positive.
	e      [3]edge // Edge i is opposite vertex i.
	x0, x1 int     // Screen columns that may hold pixel centres inside, clipped to the target.
	y0, y1 int     // Screen rows that may hold pixel centres inside, clipped to the target.
	ox, oy int64   // Pixel holding vertex 0: the origin of attribute planes.
}

// edge is the half-plane a*px + b*py + c >= 0 of the pixel centres (px, py) inside one edge,
// in screen pixels. The top-left rule is folded into c.
type edge struct{ a, b, c int64 }

// plane is an attribute times 2^attrBits at pixel (ox+i, oy+j): base + gx*i + gy*j. The values
// follow from integer steps of the pixel position alone, never from where painting started, so
// bands and tiles get the very values a whole screen does.
type plane struct{ base, gx, gy int64 }

const (
	attrBits = 16
	// maxGrad bounds plane gradients: 2^24 attribute units per pixel. Only slivers thinner than
	// 1/256 pixel across reach it, and their few pixels are clamped to the attribute range.
	maxGrad = 1 << 40
)

// setup prepares t for triangle abc within r's target and reports whether any pixel row and
// column of it may be covered.
func (r *Rasterizer) setup(t *tri, a, b, c Vertex) bool {
	if !inRange(a) || !inRange(b) || !inRange(c) {
		panic("raster: vertex beyond MaxCoord")
	}
	// Pixel centres within the bounding box, within the target. Rejecting here first makes a
	// triangle outside the band cheap, which matters when every band revisits every triangle.
	minX, maxX := int64(min(a.X, b.X, c.X)), int64(max(a.X, b.X, c.X))
	minY, maxY := int64(min(a.Y, b.Y, c.Y)), int64(max(a.Y, b.Y, c.Y))
	t.x0 = max(r.x0, int(ceilDiv(minX-SubPixel/2, SubPixel)))
	t.x1 = min(r.x0+r.w-1, int(floorDiv(maxX-SubPixel/2, SubPixel)))
	t.y0 = max(r.y0, int(ceilDiv(minY-SubPixel/2, SubPixel)))
	t.y1 = min(r.y0+r.h-1, int(floorDiv(maxY-SubPixel/2, SubPixel)))
	if t.x0 > t.x1 || t.y0 > t.y1 {
		return false
	}
	area := cross(a, b, c)
	if area == 0 {
		return false
	}
	if area < 0 {
		b, c, area = c, b, -area
	}
	t.v = [3]Vertex{a, b, c}
	t.area = area
	t.e = [3]edge{makeEdge(b, c), makeEdge(c, a), makeEdge(a, b)}
	t.ox = floorDiv(int64(a.X), SubPixel)
	t.oy = floorDiv(int64(a.Y), SubPixel)
	return true
}

func inRange(v Vertex) bool {
	return v.X >= -MaxCoord && v.X <= MaxCoord && v.Y >= -MaxCoord && v.Y <= MaxCoord
}

// cross returns twice the signed area of abc: positive when abc turns clockwise on screen.
func cross(a, b, c Vertex) int64 {
	return (int64(b.X)-int64(a.X))*(int64(c.Y)-int64(a.Y)) - (int64(b.Y)-int64(a.Y))*(int64(c.X)-int64(a.X))
}

// makeEdge returns the edge from p to q of a positively wound triangle. A pixel centre exactly
// on the edge is inside only on a top edge (horizontal, triangle below) or a left edge (triangle
// to its right). An edge shared by two triangles runs opposite ways in each, so exactly one of
// them owns such a centre.
func makeEdge(p, q Vertex) edge {
	dx, dy := int64(q.X)-int64(p.X), int64(q.Y)-int64(p.Y)
	bias := int64(-1) // Integer edge values: >= 0 with bias -1 means > 0.
	if dy < 0 || (dy == 0 && dx > 0) {
		bias = 0
	}
	// dx*(Py-p.Y) - dy*(Px-p.X) with the pixel centre Px = SubPixel*px + SubPixel/2, likewise Py.
	return edge{
		a: -SubPixel * dy,
		b: SubPixel * dx,
		c: dx*(SubPixel/2-int64(p.Y)) - dy*(SubPixel/2-int64(p.X)) + bias,
	}
}

// span returns the first and last screen column of row py with pixel centres inside t, first
// greater than last when none is.
func (t *tri) span(py int) (first, last int) {
	lo, hi := int64(t.x0), int64(t.x1)
	for i := range t.e {
		e := &t.e[i]
		c := e.b*int64(py) + e.c
		switch {
		case e.a > 0:
			lo = max(lo, ceilDiv(-c, e.a))
		case e.a < 0:
			hi = min(hi, floorDiv(c, -e.a))
		case c < 0:
			return 1, 0
		}
	}
	return int(lo), int(hi)
}

// plane returns the plane of the attribute with values s0, s1 and s2 at t's vertices.
func (t *tri) plane(s0, s1, s2 int64) plane {
	v := &t.v
	d1x, d1y := int64(v[1].X)-int64(v[0].X), int64(v[1].Y)-int64(v[0].Y)
	d2x, d2y := int64(v[2].X)-int64(v[0].X), int64(v[2].Y)-int64(v[0].Y)
	// Derivatives per subpixel are n/area; scaled per pixel and by 2^attrBits.
	nx := (s1-s0)*d2y - (s2-s0)*d1y
	ny := (s2-s0)*d1x - (s1-s0)*d2x
	gx := clampGrad(floorDiv(nx<<(attrBits+SubBits)+t.area/2, t.area))
	gy := clampGrad(floorDiv(ny<<(attrBits+SubBits)+t.area/2, t.area))
	// Offset of the centre of pixel (ox, oy) from vertex 0, in subpixels: within ±SubPixel/2.
	fx := t.ox*SubPixel + SubPixel/2 - int64(v[0].X)
	fy := t.oy*SubPixel + SubPixel/2 - int64(v[0].Y)
	return plane{base: s0<<attrBits + (gx*fx+gy*fy)>>SubBits, gx: gx, gy: gy}
}

// at returns the plane's value at pixel (px, py) of the screen.
func (p *plane) at(t *tri, px, py int) int64 {
	return p.base + p.gx*(int64(px)-t.ox) + p.gy*(int64(py)-t.oy)
}

// attr rounds a plane value to an attribute in [0, hi].
func attr(v, hi int64) int64 {
	return min(max((v+1<<(attrBits-1))>>attrBits, 0), hi)
}

func clampGrad(g int64) int64 { return min(max(g, -maxGrad), maxGrad) }

// floorDiv returns n/d rounded down. d must be positive.
func floorDiv(n, d int64) int64 {
	q := n / d
	if n%d != 0 && n < 0 {
		q--
	}
	return q
}

// ceilDiv returns n/d rounded up. d must be positive.
func ceilDiv(n, d int64) int64 { return -floorDiv(-n, d) }
