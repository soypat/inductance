package raster

import "image/color"

// Painter fills triangles as a [Rasterizer] with a depth buffer does, into pixels of 32 bits that
// lie in memory. It knows no [Target]: testing, shading and storing a pixel is one loop.
//
// It also keeps, for each block of blockW by blockH pixels, a depth that nothing in the block is
// beyond. A triangle no nearer than that in every block it touches is hidden, and costs a
// comparison for each block instead of its rows and pixels.
//
// The pixels and depths are those of a Rasterizer, bit for bit. Only slivers thinner than 1/256
// pixel may differ, where a Rasterizer draws some in front of what hides them: see maxGrad.
//
// The zero value is ready for Reset. It allocates nothing: all memory is the caller's.
type Painter struct {
	pix    []uint32 // w*h pixels, row major: red in the lowest byte, then green, blue and 255.
	depth  []uint16 // w*h depths.
	blocks []uint32 // What is known of the depths of each block: see scan.
	x0, y0 int      // Screen position of the first pixel.
	w, h   int
	cols   int // Blocks side by side.
}

const (
	blockX, blockY = 4, 3 // Logarithms of the pixels of a block across and down.
	blockW, blockH = 1 << blockX, 1 << blockY

	walkBits = 38        // Fractional bits of an edgeWalk.
	maxSide  = 1<<13 - 1 // The most pixels across and down: see edgeWalk.

	smallW, smallH = 32, 16 // The most pixels of a triangle whose blocks are not worth a closer look.
	longRun        = 32     // Pixels from which on it pays to paint four at once.

	// wideSide is the most pixels a triangle may have across and down for its planes to stay within
	// half an attribute unit of what is exact, as each gradient is rounded to 1<<attrBits parts.
	wideSide = 1 << 14
)

// Blocks returns how many values the blocks of a Painter take for w by h pixels.
func Blocks(w, h int) int {
	return ((w + blockW - 1) >> blockX) * ((h + blockH - 1) >> blockY)
}

// Reset points p at w by h pixels whose first lies at (x0, y0) on the screen, and clears depth to
// Far. pix and depth must hold w*h values, and blocks Blocks(w, h). The caller owns all three,
// which must stay valid until the next Reset. Reset does not touch pix.
func (p *Painter) Reset(pix []uint32, w, h, x0, y0 int, depth []uint16, blocks []uint32) {
	if w < 0 || h < 0 || w > maxSide || h > maxSide {
		panic("raster: picture too large")
	}
	n := Blocks(w, h)
	if len(pix) < w*h || len(depth) < w*h || len(blocks) < n {
		panic("raster: buffer smaller than picture")
	}
	*p = Painter{
		pix: pix[:w*h], depth: depth[:w*h], blocks: blocks[:n],
		x0: x0, y0: y0, w: w, h: h, cols: (w + blockW - 1) >> blockX,
	}
	clearDepth(p.depth)
	for i := range p.blocks {
		p.blocks[i] = uint32(Far)
	}
}

// edgeWalk follows an edge down the rows. Of the pixels of a row, those from at>>walkBits on have
// their centre on the edge or right of it.
//
// That is a fraction rounded up, whose denominator is 16 times the height of the edge: at most
// 1<<25. at is beyond the fraction by at most one in 1<<walkBits for each row. For up to maxSide
// rows that is less than one part of the denominator, so the integer part is exact.
type edgeWalk struct{ at, step int64 }

// walkFrom returns the walk of the edge from a down to b, which is lower, that begins in row py.
func walkFrom(a, b *Vertex, py int) edgeWalk {
	dx, dy := int64(b.X)-int64(a.X), int64(b.Y)-int64(a.Y)
	d := SubPixel * dy
	n := (int64(a.X)-SubPixel/2)*dy + (int64(py)*SubPixel+SubPixel/2-int64(a.Y))*dx + d - 1
	q := floorDiv(n, d)
	return edgeWalk{
		at:   q<<walkBits + int64(uint64(n-q*d)<<walkBits/uint64(d)) + 1,
		step: floorDiv(dx<<walkBits, dy) + 1,
	}
}

// Fill fills tris now, in order, as [Rasterizer.Fill] does. tris is only read, during the call.
func (p *Painter) Fill(tris []Triangle) {
	for i := range tris {
		p.fill(&tris[i])
	}
}

func (p *Painter) fill(t *Triangle) {
	a, b, c := &t.V[0], &t.V[1], &t.V[2]
	if !inRange(*a) || !inRange(*b) || !inRange(*c) {
		panic("raster: vertex beyond MaxCoord")
	}
	minX, maxX := min(a.X, b.X, c.X), max(a.X, b.X, c.X)
	top, mid, low := a, b, c // By height.
	if mid.Y < top.Y {
		top, mid = mid, top
	}
	if low.Y < mid.Y {
		mid, low = low, mid
		if mid.Y < top.Y {
			top, mid = mid, top
		}
	}
	// The pixels with their centre within the bounding box, relative to the first pixel: rows y0
	// up to y2, columns x0 up to x1.
	x0 := max(int(minX+SubPixel/2-1)>>SubBits-p.x0, 0)
	x1 := min(int(maxX-SubPixel/2)>>SubBits+1-p.x0, p.w)
	y0 := max(int(top.Y+SubPixel/2-1)>>SubBits-p.y0, 0)
	y2 := min(int(low.Y+SubPixel/2-1)>>SubBits-p.y0, p.h)
	if x0 >= x1 || y0 >= y2 {
		return
	}
	near := uint32(min(a.Z, b.Z, c.Z))
	wide := maxX-minX > wideSide*SubPixel || low.Y-top.Y > wideSide*SubPixel
	if wide {
		near = 0 // Its plane may come nearer than its corners.
	}
	if p.hides(x0, y0, x1, y2, near) {
		return
	}
	area := cross(*a, *b, *c)
	if area == 0 {
		return
	}
	if area < 0 {
		b, c, area = c, b, -area
	}
	y1 := min(max(int(mid.Y+SubPixel/2-1)>>SubBits-p.y0, y0), y2)
	s := shading{
		p: p, x0: x0, x1: x1,
		ox: int(a.X>>SubBits) - p.x0, oy: int(a.Y>>SubBits) - p.y0,
	}
	s.planes(t, a, b, c, area)
	s.wild = s.wild || wide
	s.small = x1-x0 <= smallW && y2-y0 <= smallH && !s.wild
	if s.small {
		p.touch(x0, y0, x1, y2)
	}
	long := walkFrom(top, low, y0+p.y0)
	right := cross(*top, *mid, *low) > 0 // mid is right of the edge from top to low.
	if y0 < y1 {
		short := walkFrom(top, mid, y0+p.y0)
		if right {
			s.rows(y0, y1, long, short)
		} else {
			s.rows(y0, y1, short, long)
		}
		long.at += long.step * int64(y1-y0)
	}
	if y1 < y2 {
		short := walkFrom(mid, low, y1+p.y0)
		if right {
			s.rows(y1, y2, long, short)
		} else {
			s.rows(y1, y2, short, long)
		}
	}
}

// Hides reports whether what is painted so far hides everything that is no nearer than near in the
// pixels from column x0 up to x1 and from row y0 up to y1 of the screen: none of them, as far as they
// are the painter's, is beyond near. What is painted over the picture afterwards, such as smoke or a
// mark on a wall, asks it to leave out what cannot show. It answers for whole blocks, so it may say
// no where only pixels beside the asked ones are far. Depths may have come nearer behind its back,
// as after [Rasterizer.Resume], but not farther.
func (p *Painter) Hides(x0, y0, x1, y1 int, near uint16) bool {
	x0, x1 = max(x0-p.x0, 0), min(x1-p.x0, p.w)
	y0, y1 = max(y0-p.y0, 0), min(y1-p.y0, p.h)
	return x0 >= x1 || y0 >= y1 || p.hides(x0, y0, x1, y1, uint32(near))
}

// hides reports whether everything painted so far hides what is no nearer than near and within these pixels.
func (p *Painter) hides(x0, y0, x1, y1 int, near uint32) bool {
	c0, c1 := x0>>blockX, (x1-1)>>blockX
	for r := y0 >> blockY; r <= (y1-1)>>blockY; r++ {
		row := p.blocks[r*p.cols:][:p.cols]
		for c := c0; c <= c1; c++ {
			if k := row[c]; near < k&0xffff && (near < k>>16 || !p.scan(c, r, near)) {
				return false
			}
		}
	}
	return true
}

// touch notes that something is painted in these pixels: no pixel of their blocks is known to be far.
func (p *Painter) touch(x0, y0, x1, y1 int) {
	c0, c1 := x0>>blockX, (x1-1)>>blockX
	for r := y0 >> blockY; r <= (y1-1)>>blockY; r++ {
		row := p.blocks[r*p.cols:][:p.cols]
		for c := c0; c <= c1; c++ {
			row[c] &= 0xffff
		}
	}
}

// scan reports whether all pixels of a block are at near or nearer, and keeps in blocks what it
// learns. The lower half is a depth that none of them is beyond. The upper half is the depth of one
// of them, or 0 if something was painted there since: what is nearer than that need not ask again.
func (p *Painter) scan(col, row int, near uint32) bool {
	x0, x1 := col<<blockX, min((col+1)<<blockX, p.w)
	k := &p.blocks[row*p.cols+col]
	// Four depths share a word. Adding lift to two of them, each with 32 bits to itself, carries
	// into the bits above those beyond near.
	const each = 1<<32 | 1
	const low = 0xffff * each
	lift := uint64(0xffff-near) * each
	for y := row << blockY; y < min((row+1)<<blockY, p.h); y++ {
		d := p.depth[y*p.w+x0 : y*p.w+x1]
		if len(d) == blockW {
			d := (*[blockW]uint16)(d)
			a := uint64(d[0]) | uint64(d[1])<<16 | uint64(d[2])<<32 | uint64(d[3])<<48
			b := uint64(d[4]) | uint64(d[5])<<16 | uint64(d[6])<<32 | uint64(d[7])<<48
			c := uint64(d[8]) | uint64(d[9])<<16 | uint64(d[10])<<32 | uint64(d[11])<<48
			e := uint64(d[12]) | uint64(d[13])<<16 | uint64(d[14])<<32 | uint64(d[15])<<48
			over := (a&low + lift) | (a>>16&low + lift) | (b&low + lift) | (b>>16&low + lift) |
				(c&low + lift) | (c>>16&low + lift) | (e&low + lift) | (e>>16&low + lift)
			if over&(each<<16) == 0 {
				continue
			}
		}
		for _, v := range d {
			if uint32(v) > near {
				*k = *k&0xffff | uint32(v)<<16
				return false
			}
		}
	}
	*k = near
	return true
}

// shading is what the rows of a triangle have in common. Two attributes share the 64 bits of a
// plane, 32 for each. Within the triangle they are in their range once rounded, so neither carries
// into the other: planes that are not exact enough for that are wild.
type shading struct {
	p       *Painter
	x0, x1  int // Columns within the bounding box.
	ox, oy  int // The pixel at which the planes begin.
	smooth  bool
	small   bool // Its blocks are not worth a closer look.
	wild    bool
	flat    uint32
	zg, rb  plane // Depth and green, and blue and red, with the half that rounds them.
	z       plane // Depth on its own.
	r, g, b plane // On their own, if smooth.
}

// planes sets up the attributes of t, whose corners in positive winding are a, b and c.
func (s *shading) planes(t *Triangle, a, b, c *Vertex, area int64) {
	tr := tri{v: [3]Vertex{*a, *b, *c}, area: area, ox: int64(a.X >> SubBits), oy: int64(a.Y >> SubBits)}
	const half = 1 << (attrBits - 1)
	s.z = tr.plane(int64(a.Z), int64(b.Z), int64(c.Z))
	s.smooth, s.flat = t.Smooth, packed(t.Color)
	if s.smooth && a.Color == b.Color && b.Color == c.Color { // One colour all over: the same pixels for less.
		s.smooth, s.flat = false, packed(a.Color)
	}
	if !s.smooth {
		s.zg = plane{(s.z.base + half) << 32, s.z.gx << 32, s.z.gy << 32}
		s.wild = s.z.wild()
		return
	}
	s.r = tr.plane(int64(a.Color.R), int64(b.Color.R), int64(c.Color.R))
	s.g = tr.plane(int64(a.Color.G), int64(b.Color.G), int64(c.Color.G))
	s.b = tr.plane(int64(a.Color.B), int64(b.Color.B), int64(c.Color.B))
	s.wild = s.z.wild() || s.r.wild() || s.g.wild() || s.b.wild()
	s.zg = plane{(s.z.base+half)<<32 + s.g.base + half, s.z.gx<<32 + s.g.gx, s.z.gy<<32 + s.g.gy}
	s.rb = plane{(s.b.base+half)<<32 + s.r.base + half, s.b.gx<<32 + s.r.gx, s.b.gy<<32 + s.r.gy}
}

// wild reports whether a gradient of p was clamped.
func (p *plane) wild() bool {
	return p.gx >= maxGrad || p.gx <= -maxGrad || p.gy >= maxGrad || p.gy <= -maxGrad
}

// packed returns the pixel of c, opaque.
func packed(c color.NRGBA) uint32 {
	return uint32(c.R) | uint32(c.G)<<8 | uint32(c.B)<<16 | 255<<24
}

// rows fills the rows from y0 up to y1 between two edges, one row of blocks after the other.
func (s *shading) rows(y0, y1 int, left, right edgeWalk) {
	p := s.p
	left.at -= int64(p.x0) << walkBits
	right.at -= int64(p.x0) << walkBits
	if s.small {
		s.strip(y0, y1, s.x0, s.x1, left, right)
		return
	}
	for y := y0; y < y1; {
		end := min(y|(blockH-1)+1, y1)
		n := int64(end - y - 1)
		// Between two rows an edge runs one way: its columns lie between those of the first and the last.
		l0, l1 := int(left.at>>walkBits), int((left.at+left.step*n)>>walkBits)
		r0, r1 := int(right.at>>walkBits), int((right.at+right.step*n)>>walkBits)
		x0, x1 := max(min(l0, l1), s.x0), min(max(r0, r1), s.x1)
		if x0 < x1 {
			x0, x1 = s.cover(y, end, x0, x1, max(l0, l1), min(r0, r1))
		}
		switch {
		case x0 >= x1:
		case s.wild:
			s.wildRows(y, end, x0, x1, left, right)
		default:
			s.strip(y, end, x0, x1, left, right)
		}
		left.at += left.step * (n + 1)
		right.at += right.step * (n + 1)
		y = end
	}
}

// cover returns the columns from x0 up to x1 without the hidden blocks at either end, for rows that
// lie in one row of blocks. It leaves in the blocks between what is known of them once the triangle
// is painted, which fills the columns from in0 up to in1 in all of these rows.
func (s *shading) cover(y0, y1, x0, x1, in0, in1 int) (int, int) {
	p := s.p
	row := p.blocks[y0>>blockY*p.cols:][:p.cols]
	c0, c1 := x0>>blockX, (x1-1)>>blockX
	// The nearest and the farthest that the plane gets within each block.
	top, bottom := s.z.gy*int64(y0-s.oy), s.z.gy*int64(y1-1-s.oy)
	const half = 1 << (attrBits - 1)
	near := s.z.base + half + min(top, bottom) + s.z.gx*int64(c0<<blockX-s.ox)
	far := near - min(top, bottom) + max(top, bottom)
	if across := s.z.gx * (blockW - 1); across < 0 {
		near += across
	} else {
		far += across
	}
	step := s.z.gx * blockW
	for ; c0 <= c1; c0++ {
		if !p.behind(row, c0, y0>>blockY, near>>attrBits) {
			break
		}
		near += step
		far += step
		x0 = (c0 + 1) << blockX
	}
	if c0 > c1 {
		return 0, 0
	}
	for last := near + step*int64(c1-c0); c1 > c0; c1-- {
		if !p.behind(row, c1, y0>>blockY, last>>attrBits) {
			break
		}
		last -= step
		x1 = c1 << blockX
	}
	whole := y1-y0 == blockH || y0&(blockH-1) == 0 && y1 == p.h
	for c := c0; c <= c1; c++ {
		if whole && c<<blockX >= in0 && min(c<<blockX+blockW, p.w) <= in1 {
			row[c] = uint32(min(max(far>>attrBits, 0), int64(row[c]&0xffff)))
		} else {
			row[c] &= 0xffff
		}
		far += step
	}
	return x0, x1
}

// behind reports whether all painted so far in a block hides what is no nearer than near.
func (p *Painter) behind(row []uint32, col, r int, near int64) bool {
	k := row[col]
	return near >= int64(k&0xffff) || near >= int64(k>>16) && p.scan(col, r, uint32(near))
}

// strip fills the pixels of some rows between two edges and from x0 up to x1.
func (s *shading) strip(y0, y1, x0, x1 int, left, right edgeWalk) {
	p := s.p
	zg, dzg := s.zg.base+s.zg.gy*int64(y0-s.oy)-s.zg.gx*int64(s.ox), s.zg.gx
	rb, drb := s.rb.base+s.rb.gy*int64(y0-s.oy)-s.rb.gx*int64(s.ox), s.rb.gx
	for from := y0 * p.w; y0 < y1; y0++ {
		lo, hi := max(int(left.at>>walkBits), x0), min(int(right.at>>walkBits), x1)
		left.at += left.step
		right.at += right.step
		if n := hi - lo; n > 0 {
			depth, pix := p.depth[from+lo:from+hi], p.pix[from+lo:from+hi]
			zg, rb := zg+dzg*int64(lo), rb+drb*int64(lo)
			switch {
			case n >= longRun && s.smooth:
				paintSmooth(pix, depth, zg, rb, dzg, drb)
			case n >= longRun:
				paintFlat(pix, depth, zg, dzg, s.flat)
			case s.smooth:
				for i := range depth {
					if z := uint64(zg) >> 48; z < uint64(depth[i]) {
						depth[i] = uint16(z)
						pix[i] = uint32(rb>>16)&0xff | uint32(zg>>8)&0xff00 | uint32(rb>>32)&0xff0000 | 0xff000000
					}
					zg += dzg
					rb += drb
				}
			default:
				k := s.flat
				for i := range depth {
					if z := uint64(zg) >> 48; z < uint64(depth[i]) {
						depth[i] = uint16(z)
						pix[i] = k
					}
					zg += dzg
				}
			}
		}
		from += p.w
		zg += s.zg.gy
		rb += s.rb.gy
	}
}

// paintSmooth paints a run of pixels. Go's WebAssembly goes through a table at every jump, so four
// pixels at once, each with a choice instead of a branch, are much faster there.
func paintSmooth(pix []uint32, depth []uint16, zg, rb, dzg, drb int64) {
	for len(depth) >= 4 && len(pix) >= 4 {
		d0, d1, d2, d3 := depth[0], depth[1], depth[2], depth[3]
		k0, k1, k2, k3 := pix[0], pix[1], pix[2], pix[3]
		c := uint32(rb>>16)&0xff | uint32(zg>>8)&0xff00 | uint32(rb>>32)&0xff0000 | 0xff000000
		if z := uint16(uint64(zg) >> 48); z < d0 {
			d0, k0 = z, c
		}
		zg, rb = zg+dzg, rb+drb
		c = uint32(rb>>16)&0xff | uint32(zg>>8)&0xff00 | uint32(rb>>32)&0xff0000 | 0xff000000
		if z := uint16(uint64(zg) >> 48); z < d1 {
			d1, k1 = z, c
		}
		zg, rb = zg+dzg, rb+drb
		c = uint32(rb>>16)&0xff | uint32(zg>>8)&0xff00 | uint32(rb>>32)&0xff0000 | 0xff000000
		if z := uint16(uint64(zg) >> 48); z < d2 {
			d2, k2 = z, c
		}
		zg, rb = zg+dzg, rb+drb
		c = uint32(rb>>16)&0xff | uint32(zg>>8)&0xff00 | uint32(rb>>32)&0xff0000 | 0xff000000
		if z := uint16(uint64(zg) >> 48); z < d3 {
			d3, k3 = z, c
		}
		zg, rb = zg+dzg, rb+drb
		depth[0], depth[1], depth[2], depth[3] = d0, d1, d2, d3
		pix[0], pix[1], pix[2], pix[3] = k0, k1, k2, k3
		depth, pix = depth[4:], pix[4:]
	}
	pix = pix[:len(depth)]
	for i, d := range depth {
		if z := uint64(zg) >> 48; z < uint64(d) {
			depth[i] = uint16(z)
			pix[i] = uint32(rb>>16)&0xff | uint32(zg>>8)&0xff00 | uint32(rb>>32)&0xff0000 | 0xff000000
		}
		zg += dzg
		rb += drb
	}
}

// paintFlat is paintSmooth for a triangle of one colour.
func paintFlat(pix []uint32, depth []uint16, z, dz int64, k uint32) {
	for len(depth) >= 4 && len(pix) >= 4 {
		d0, d1, d2, d3 := depth[0], depth[1], depth[2], depth[3]
		k0, k1, k2, k3 := pix[0], pix[1], pix[2], pix[3]
		if z := uint16(uint64(z) >> 48); z < d0 {
			d0, k0 = z, k
		}
		z += dz
		if z := uint16(uint64(z) >> 48); z < d1 {
			d1, k1 = z, k
		}
		z += dz
		if z := uint16(uint64(z) >> 48); z < d2 {
			d2, k2 = z, k
		}
		z += dz
		if z := uint16(uint64(z) >> 48); z < d3 {
			d3, k3 = z, k
		}
		z += dz
		depth[0], depth[1], depth[2], depth[3] = d0, d1, d2, d3
		pix[0], pix[1], pix[2], pix[3] = k0, k1, k2, k3
		depth, pix = depth[4:], pix[4:]
	}
	pix = pix[:len(depth)]
	for i, d := range depth {
		if zi := uint64(z) >> 48; zi < uint64(d) {
			depth[i] = uint16(zi)
			pix[i] = k
		}
		z += dz
	}
}

// wildRows is strip for a triangle with wild planes. Along a row a plane is a straight line: if both
// ends are within the range of every attribute, so are all pixels between. Other rows are clamped
// pixel by pixel.
func (s *shading) wildRows(y0, y1, x0, x1 int, left, right edgeWalk) {
	p := s.p
	for y := y0; y < y1; y++ {
		lo, hi := max(int(left.at>>walkBits), x0), min(int(right.at>>walkBits), x1)
		if lo < hi && s.tame(lo, y) && s.tame(hi-1, y) {
			s.strip(y, y+1, x0, x1, left, right)
			lo = hi
		}
		left.at += left.step
		right.at += right.step
		for x := lo; x < hi; x++ {
			i := y*p.w + x
			z := uint16(attr(s.at(&s.z, x, y), int64(Far)))
			if z >= p.depth[i] {
				continue
			}
			p.depth[i], p.pix[i] = z, s.flat
			if s.smooth {
				r, g, b := attr(s.at(&s.r, x, y), 255), attr(s.at(&s.g, x, y), 255), attr(s.at(&s.b, x, y), 255)
				p.pix[i] = packed(color.NRGBA{R: uint8(r), G: uint8(g), B: uint8(b)})
			}
		}
	}
}

// at returns the value of a plane of s at a pixel.
func (s *shading) at(q *plane, x, y int) int64 {
	return q.base + q.gx*int64(x-s.ox) + q.gy*int64(y-s.oy)
}

// tame reports whether every attribute is within its range at a pixel, once rounded.
func (s *shading) tame(x, y int) bool {
	const half = 1 << (attrBits - 1)
	if uint64(s.at(&s.z, x, y)+half)>>attrBits > uint64(Far) {
		return false
	}
	if !s.smooth {
		return true
	}
	r, g, b := s.at(&s.r, x, y)+half, s.at(&s.g, x, y)+half, s.at(&s.b, x, y)+half
	return uint64(r|g|b)>>attrBits <= 255
}
