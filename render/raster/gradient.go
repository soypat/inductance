package raster

// Gradient is a picture whose colours change slowly, such as a sky: one for each corner of cells of
// CellW by CellH pixels, and between corners what lies between them. The caller owns Corners.
type Gradient struct {
	Corners []Tone // Row major. See Corners for how many.
	Cols    int    // How many in a row.
}

// Size of a cell of a [Gradient] in pixels.
const (
	CellW = blockW
	CellH = blockH
)

// Corners returns how many corners a [Gradient] over w by h pixels has in a row, and in all.
func Corners(w, h int) (cols, all int) {
	cols = (w+CellW-1)/CellW + 1
	return cols, cols * ((h+CellH-1)/CellH + 1)
}

// Tone is a colour with 256 steps between those of a pixel, so that dark ones can change slowly too.
// Red is in its lowest bits, then green and blue, [ToneBits] apart: 16 for the colour and 5 of room,
// in which tones can be added, as in a*(8-f) + b*f, before one shift for all three.
type Tone uint64

const (
	ToneBits = 21
	ToneFull = 255 * 256 // A channel that is 255 in a pixel.
	ToneMask = (1<<16 - 1) * toneOnes

	toneOnes = 1 | 1<<ToneBits | 1<<(2*ToneBits)
)

// NewTone returns the tone of a colour whose channels go from 0 to 1. What is beyond is as at the end.
func NewTone(r, g, b float32) Tone {
	q := func(v float32) Tone { return Tone(min(max(v, 0), 1)*ToneFull + 0.5) }
	return q(r) | q(g)<<ToneBits | q(b)<<(2*ToneBits)
}

const (
	washShift = 8 + blockY + 2 // Of a channel, once blended down a cell and across its four parts.
	washStep  = (1<<washShift - 1<<(blockY+2)) / 15 * toneOnes
)

// bayer is where each part of a block rounds up, for the steps of a colour not to show as bands.
var bayer = [4][4]Tone{
	{0, 8 * washStep, 2 * washStep, 10 * washStep}, {12 * washStep, 4 * washStep, 14 * washStep, 6 * washStep},
	{3 * washStep, 11 * washStep, washStep, 9 * washStep}, {15 * washStep, 7 * washStep, 13 * washStep, 5 * washStep},
}

// Behind paints g on the pixels that nothing was painted on since Reset, and leaves their depths. It
// costs a comparison for each block that is full, and about 9 instructions a pixel of the others: so
// it comes last, before what one sees through. g covers the screen from its first pixel on, and p has
// to begin in its first column and in the first row of a cell. g is only read.
func (p *Painter) Behind(g *Gradient) {
	if p.x0 != 0 || p.y0&(CellH-1) != 0 {
		panic("raster: a gradient has to begin with a cell")
	}
	first := p.y0 >> blockY
	for r := 0; r<<blockY < p.h; r++ {
		up, low := g.Corners[(first+r)*g.Cols:][:p.cols+1], g.Corners[(first+r+1)*g.Cols:][:p.cols+1]
		for c, k := range p.blocks[r*p.cols:][:p.cols] {
			if k&0xffff == uint32(Far) {
				p.wash(c, r, up[c], up[c+1], low[c], low[c+1])
			}
		}
	}
}

// wash paints what is left of a block between four corners. Its colours change every four pixels across
// and two down.
func (p *Painter) wash(col, row int, a, b, c, d Tone) {
	x0, y0, y1 := col<<blockX, row<<blockY, min((row+1)<<blockY, p.h)
	left, right := a<<blockY, b<<blockY
	dl, dr := 2*(c-a), 2*(d-b) // These may borrow between channels, which the sums give back.
	for y := y0; y < y1; y += 2 {
		dark := &bayer[(y+p.y0)>>1&3]
		k, step := left<<2, right-left
		c0 := washed(k + dark[0])
		k += step
		c1 := washed(k + dark[1])
		k += step
		c2 := washed(k + dark[2])
		k += step
		c3 := washed(k + dark[3])
		left += dl
		right += dr
		if at := y*p.w + x0; x0+blockW <= p.w && y+2 <= y1 {
			d0, d1 := (*[blockW]uint16)(p.depth[at:]), (*[blockW]uint16)(p.depth[at+p.w:])
			if empty(d0) && empty(d1) {
				run := [blockW]uint32{c0, c0, c0, c0, c1, c1, c1, c1, c2, c2, c2, c2, c3, c3, c3, c3}
				*(*[blockW]uint32)(p.pix[at:]) = run
				*(*[blockW]uint32)(p.pix[at+p.w:]) = run
				continue
			}
		}
		run := [blockW / 4]uint32{c0, c1, c2, c3}
		for y := y; y < min(y+2, y1); y++ {
			depth := p.depth[y*p.w+x0 : y*p.w+min(x0+blockW, p.w)]
			pix := p.pix[y*p.w+x0:][:len(depth)]
			for i, z := range depth {
				if z == Far {
					pix[i] = run[i>>2&3]
				}
			}
		}
	}
}

// washed returns a tone blended in a block as a pixel, opaque.
func washed(t Tone) uint32 {
	return uint32(t>>washShift)&0xff | uint32(t>>(ToneBits+washShift-8))&0xff00 | uint32(t>>(2*ToneBits+washShift-16))&0xff0000 | 0xff000000
}

// empty reports whether nothing was painted on a row of a block.
func empty(d *[blockW]uint16) bool {
	return d[0]&d[1]&d[2]&d[3]&d[4]&d[5]&d[6]&d[7]&d[8]&d[9]&d[10]&d[11]&d[12]&d[13]&d[14]&d[15] == Far
}
