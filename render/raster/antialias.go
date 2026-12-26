package raster

import "unsafe"

//go:generate stringer -type=Error -linecomment -output=error_string.go

// Error is an error of this package. It never allocates.
type Error uint8

const (
	_         Error = iota
	ErrConfig       // raster: invalid configuration
)

func (e Error) Error() string { return e.String() }

// Defaults of [AntialiasConfig], also those of the WebGPU pass that mirrors [Antialias].
const (
	AntialiasContrast = 21 // Least luma range that counts as an edge: 1/12 of the range, FXAA's "quality" minimum.
	AntialiasReach    = 8  // Most pixels walked along an edge to each side.
)

// AntialiasConfig sets what counts as an edge and how far [Antialias] looks along one.
type AntialiasConfig struct {
	// Contrast is the least range of luma, among a pixel and its four neighbours, that makes it
	// an edge. A range under an eighth of the brightest of them does not either. 0 means
	// AntialiasContrast.
	Contrast uint8
	// Reach is the most pixels walked along an edge to each side to find its ends. Longer walks
	// smooth longer, flatter steps. 0 means AntialiasReach.
	Reach uint8
}

// Antialias smooths the steps along the edges of a painted image, in the manner of FXAA, with
// integers only. It reads src and writes dst, so the pixels it reads never change under it. A
// game runs it on the world picture before drawing text over it, so text stays sharp.
//
// For each pixel it finds the luma range among the pixel and its four neighbours. Below the
// contrast the pixel is copied. Otherwise it takes the edge as running across or along the rows,
// whichever its second differences favour, and the neighbour across it with the steeper step. It
// walks along the edge, up to Reach pixels each way, to where the step ends, and blends the pixel
// toward that neighbour the more the nearer it lies to an end, as a stair step's pixels lie on a
// slope. A pixel much unlike its surroundings, as on a thin line, is blended a little whatever the
// walk finds. Every step is integer arithmetic on bytes, so the WebGPU pass that mirrors it gives
// the very same pixels.
//
// It is the reference that GPU passes are tested against, and the path of screens without a GPU.
// Its memory is one luma byte per pixel, in a buffer the caller gives to Reset or Allocate makes.
// The zero value smooths nothing until then: its calls panic.
type Antialias struct {
	luma     []uint8 // A luma per pixel of the image being smoothed, row major.
	w, h     int     // The largest image it takes.
	contrast int     // Least luma range of an edge, as AntialiasConfig.Contrast.
	reach    int     // Most pixels walked to each side, as AntialiasConfig.Reach.
}

// Allocate makes the luma buffer for images of up to w×h pixels, in one allocation, and
// configures a as cfg says. It returns ErrConfig, and changes nothing, unless w and h are at
// least 1.
func (a *Antialias) Allocate(w, h int, cfg AntialiasConfig) error {
	if w < 1 || h < 1 {
		return ErrConfig
	}
	return a.Reset(make([]uint8, w*h), w, h, cfg)
}

// Reset takes luma, the caller's, as the buffer for images of up to w×h pixels, and configures a
// as cfg says. It returns ErrConfig, and changes nothing, unless w and h are at least 1 and luma
// holds w*h bytes.
func (a *Antialias) Reset(luma []uint8, w, h int, cfg AntialiasConfig) error {
	if w < 1 || h < 1 || len(luma) < w*h {
		return ErrConfig
	}
	contrast, reach := int(cfg.Contrast), int(cfg.Reach)
	if contrast == 0 {
		contrast = AntialiasContrast
	}
	if reach == 0 {
		reach = AntialiasReach
	}
	*a = Antialias{luma: luma[:w*h], w: w, h: h, contrast: contrast, reach: reach}
	return nil
}

// Apply smooths src into dst: Luma, then Blend, over every row, on one thread.
func (a *Antialias) Apply(dst, src *Image) {
	a.Luma(src, 0, src.H)
	a.Blend(dst, src, 0, src.H)
}

// Luma works out the luma of rows y0 to y1-1 of src, which Blend reads. Workers may take
// disjoint ranges of rows at once.
func (a *Antialias) Luma(src *Image, y0, y1 int) {
	a.fits(src)
	for y := y0; y < y1; y++ {
		row := src.Pix[y*src.Stride : y*src.Stride+4*src.W]
		l := a.luma[y*src.W : (y+1)*src.W]
		for x := range l {
			l[x] = luma(row[4*x], row[4*x+1], row[4*x+2])
		}
	}
}

// Blend writes rows y0 to y1-1 of dst from those of src, smoothing their edges. It reads the
// luma of every row within Reach of them, so Luma must have covered all of src first. Workers may
// take disjoint ranges of rows at once. dst and src must be the same size and must not share
// pixels.
func (a *Antialias) Blend(dst, src *Image, y0, y1 int) {
	a.fits(src)
	if dst.W != src.W || dst.H != src.H {
		panic("raster: antialias images of different sizes")
	}
	if overlap(dst, src) {
		panic("raster: antialias dst shares pixels with src")
	}
	w, h := src.W, src.H
	for y := y0; y < y1; y++ {
		d := dst.Pix[y*dst.Stride : y*dst.Stride+4*w]
		s := src.Pix[y*src.Stride : y*src.Stride+4*w]
		copy(d, s) // Most pixels are no edge's: copy them all, then blend the few that are.
		ln := a.luma[clampTo(y-1, h)*w:][:w]
		lm := a.luma[y*w:][:w]
		ls := a.luma[clampTo(y+1, h)*w:][:w]
		for x := range w {
			// Most pixels fail this contrast test and keep their copy.
			xm, xp := max(x-1, 0), min(x+1, w-1)
			m, n, so, wl, e := int(lm[x]), int(ln[x]), int(ls[x]), int(lm[xm]), int(lm[xp])
			hi := max(m, n, so, wl, e)
			span := hi - min(m, n, so, wl, e)
			if span < max(a.contrast, hi>>3) {
				continue
			}
			f, ox, oy := a.offset(ln, lm, ls, x, y, w, h, span)
			if f == 0 {
				continue
			}
			nx, ny := clampTo(x+ox, w), clampTo(y+oy, h)
			o := src.Pix[ny*src.Stride+4*nx:]
			for c := range 4 {
				d[4*x+c] = uint8((int(s[4*x+c])*(256-f) + int(o[c])*f + 128) >> 8)
			}
		}
	}
}

// offset returns how far, in 256ths, pixel (x, y) of a w×h image blends toward its neighbour
// at (x+ox, y+oy). The pixel passed the contrast test with a luma range of span; ln, lm and ls
// are the lumas of its row and of those above and below it, clamped to the image.
func (a *Antialias) offset(ln, lm, ls []uint8, x, y, w, h, span int) (f, ox, oy int) {
	xm, xp := max(x-1, 0), min(x+1, w-1)
	m, n, s, wl, e := int(lm[x]), int(ln[x]), int(ls[x]), int(lm[xm]), int(lm[xp])
	nw, ne, sw, se := int(ln[xm]), int(ln[xp]), int(ls[xm]), int(ls[xp])

	// An edge along the rows has its step between a row and the next: steep second differences
	// down the columns.
	along := abs(nw+sw-2*wl) + 2*abs(n+s-2*m) + abs(ne+se-2*e)
	across := abs(nw+ne-2*n) + 2*abs(wl+e-2*m) + abs(sw+se-2*s)
	horizontal := along >= across

	// The neighbour across the edge, on the side of the steeper step.
	var other, grad int
	if horizontal {
		ox, oy, other, grad = 0, -1, n, abs(n-m)
		if g := abs(s - m); g > grad {
			oy, other, grad = 1, s, g
		}
	} else {
		ox, oy, other, grad = -1, 0, wl, abs(wl-m)
		if g := abs(e - m); g > grad {
			ox, other, grad = 1, e, g
		}
	}

	// Walk along the edge both ways to where the pair of pixels across it no longer averages what
	// it does here: the ends of the step. Past the image's border the pair repeats the border's,
	// as if clamped, so a walk stops there without finding an end.
	local := m + other
	i := y*w + x
	var distN, deltaN, distP, deltaP int
	if horizontal {
		across := clampTo(y+oy, h)*w + x - i
		distN, deltaN = a.walk(i, across, -1, x, local, grad)
		distP, deltaP = a.walk(i, across, 1, w-1-x, local, grad)
	} else {
		across := clampTo(x+ox, w) - x
		distN, deltaN = a.walk(i, across, -w, y, local, grad)
		distP, deltaP = a.walk(i, across, w, h-1-y, local, grad)
	}
	dist, delta := distP, deltaP
	if distN < distP {
		dist, delta = distN, deltaN
	}
	edge := 0
	// Blend only where the step's end goes the other way from this pixel: it lies on the slope.
	if smaller := 2*m < local; (delta < 0) != smaller {
		edge = 128 - dist*256/(distN+distP)
	}

	// A pixel unlike its surroundings blends whatever the walk found, as on a thin line.
	avg12 := 2*(n+s+wl+e) + nw + ne + sw + se
	o1 := min(abs(avg12-12*m)*256/(12*span), 256)
	o2 := (768 - 2*o1) * o1 * o1 >> 16
	sub := o2 * o2 * 192 >> 16
	return max(edge, sub), ox, oy
}

// walk steps from luma index i by step, at most room times and at most Reach, until the luma
// there and across from it differ from local by half of grad. It returns how many steps it took,
// Reach if it found no end, and that difference.
func (a *Antialias) walk(i, across, step, room, local, grad int) (dist, delta int) {
	for k := 1; k <= min(a.reach, room); k++ {
		i += step
		delta = int(a.luma[i]) + int(a.luma[i+across]) - local
		if 2*abs(delta) >= grad {
			return k, delta
		}
	}
	return a.reach, delta
}

// fits panics unless a can take img.
func (a *Antialias) fits(img *Image) {
	if img.W > a.w || img.H > a.h {
		panic("raster: image larger than the antialias buffer")
	}
}

// luma returns the brightness of an sRGB colour, 0 to 255, by Rec. 601 weights.
func luma(r, g, b uint8) uint8 { return uint8((77*uint32(r) + 150*uint32(g) + 29*uint32(b)) >> 8) }

// overlap reports whether the pixels of a and b share memory.
func overlap(a, b *Image) bool {
	if len(a.Pix) == 0 || len(b.Pix) == 0 {
		return false
	}
	a0 := uintptr(unsafe.Pointer(unsafe.SliceData(a.Pix)))
	b0 := uintptr(unsafe.Pointer(unsafe.SliceData(b.Pix)))
	return a0 < b0+uintptr(len(b.Pix)) && b0 < a0+uintptr(len(a.Pix))
}

func clampTo(v, n int) int { return min(max(v, 0), n-1) }

func abs(v int) int { return max(v, -v) }
