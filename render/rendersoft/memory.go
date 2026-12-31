package rendersoft

import (
	"github.com/soypat/inductance"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
)

var _ Screen = (*Memory)(nil)

// MemorySize returns the bytes a [Memory] needs for screens of up to w by h pixels and worlds of
// up to worldW by worldH: 8 per screen pixel (the frame and the overlay) and 5 per world pixel
// (the smoothed world and its luma).
func MemorySize(w, h, worldW, worldH int) int { return 8*w*h + 5*worldW*worldH }

// Memory is a [Screen] in memory: it composes frames on the CPU, in integers, into an image the
// caller reads. Games use it for tests, screenshots and runs without a window. It is also the
// reference the other Screens are tested against: nearest scaling takes the world pixel under
// each screen pixel's centre, linear scaling blends the four around it with weights in 256ths,
// as GPU samplers do, and the overlay is blended with alpha in 255ths, rounded to nearest.
//
// Its memory is one buffer, the caller's or Allocate's, sized up front by [MemorySize]: nothing
// grows while it runs. The zero value shows nothing: its calls return ErrConfig until Allocate or
// Reset.
type Memory struct {
	frame    raster.Image     // The composed frame, the screen's size. Its pixels are buf's.
	overlay  raster.Image     // The overlay as last given, the screen's size.
	smoothed []byte           // Room for the world after the edge pass.
	aa       raster.Antialias // The edge pass. Its luma buffer is buf's.
	screen   []byte           // Room for the frame and the overlay, 8 bytes per pixel.
	maxW     int              // The largest screen, in pixels: maxW by maxH.
	maxH     int
	worldW   int // The largest world with the edge pass: worldW by worldH.
	worldH   int
}

// Allocate makes the buffer of a Memory for screens of up to w by h pixels and worlds of up to
// worldW by worldH, in one allocation, and configures the edge pass as aa says.
func (m *Memory) Allocate(w, h, worldW, worldH int, aa raster.AntialiasConfig) error {
	if w < 1 || h < 1 || worldW < 1 || worldH < 1 {
		return inductance.ErrConfig
	}
	return m.Reset(make([]byte, MemorySize(w, h, worldW, worldH)), w, h, worldW, worldH, aa)
}

// Reset takes buf, the caller's, of at least MemorySize(w, h, worldW, worldH) bytes, as the
// memory of screens of up to w by h pixels and worlds of up to worldW by worldH, and configures
// the edge pass as aa says. The screen is 0 by 0 until Resize. It returns ErrConfig, and changes
// nothing, if a size is under 1 or buf is short.
func (m *Memory) Reset(buf []byte, w, h, worldW, worldH int, aa raster.AntialiasConfig) error {
	if w < 1 || h < 1 || worldW < 1 || worldH < 1 || len(buf) < MemorySize(w, h, worldW, worldH) {
		return inductance.ErrConfig
	}
	screen, buf := buf[:8*w*h], buf[8*w*h:]
	smoothed, luma := buf[:4*worldW*worldH], buf[4*worldW*worldH:]
	var a raster.Antialias
	if err := a.Reset(luma, worldW, worldH, aa); err != nil {
		return err
	}
	*m = Memory{smoothed: smoothed, aa: a, screen: screen, maxW: w, maxH: h, worldW: worldW, worldH: worldH}
	return nil
}

// Resize makes the screen w by h pixels, at most as large as the memory was made for. When the
// size changes the frame and the overlay are cleared.
func (m *Memory) Resize(w, h int) error {
	if m.screen == nil || w < 0 || h < 0 || w > m.maxW || h > m.maxH {
		return inductance.ErrConfig
	}
	if w == m.frame.W && h == m.frame.H {
		return nil
	}
	n := 4 * w * h
	clear(m.screen[:2*n])
	m.frame = raster.Image{Pix: m.screen[:n], Stride: 4 * w, W: w, H: h}
	m.overlay = raster.Image{Pix: m.screen[n : 2*n], Stride: 4 * w, W: w, H: h}
	return nil
}

// Size implements [Screen].
func (m *Memory) Size() (w, h int) { return m.frame.W, m.frame.H }

// Frame returns the last frame Present composed: opaque, the screen's size. Memory owns it; it
// changes with the next Present or Resize.
func (m *Memory) Frame() *raster.Image { return &m.frame }

// Overlay implements [Screen]: it copies rows y0 to y1-1 of img.
func (m *Memory) Overlay(img *raster.Image, y0, y1 int) error {
	if m.screen == nil {
		return inductance.ErrConfig
	}
	if img.W != m.overlay.W || img.H != m.overlay.H || y0 < 0 || y1 > img.H || y0 > y1 {
		return inductance.ErrConfig
	}
	row := 4 * img.W
	for y := y0; y < y1; y++ {
		copy(m.overlay.Pix[y*m.overlay.Stride:][:row], img.Pix[y*img.Stride:][:row])
	}
	return nil
}

// Present implements [Screen]: it composes world, smoothed and scaled as c says, with the overlay
// over it, into the frame. The edge pass takes worlds up to the size the memory was made for;
// a larger one returns ErrConfig.
func (m *Memory) Present(world *raster.Image, c render.Compose) error {
	if m.screen == nil || c.Filter > render.FilterNearest || c.Antialias > render.AntialiasEdge {
		return inductance.ErrConfig
	}
	if m.frame.W == 0 || m.frame.H == 0 || world.W <= 0 || world.H <= 0 {
		return nil
	}
	pic := world
	var smoothed raster.Image
	if c.Antialias == render.AntialiasEdge {
		if world.W > m.worldW || world.H > m.worldH {
			return inductance.ErrConfig
		}
		smoothed = raster.Image{Pix: m.smoothed[:4*world.W*world.H], Stride: 4 * world.W, W: world.W, H: world.H}
		m.aa.Apply(&smoothed, world)
		pic = &smoothed
	}
	compose(&m.frame, pic, &m.overlay, c)
	return nil
}

// compose writes into dst pic scaled to dst's size and made grey as how says, with over, dst's size,
// blended over it.
func compose(dst, pic, over *raster.Image, how render.Compose) {
	w, h := dst.W, dst.H
	for y := range h {
		d := dst.Pix[y*dst.Stride:][:4*w]
		o := over.Pix[y*over.Stride:][:4*w]
		for x := range w {
			var c [3]int
			if how.Filter == render.FilterNearest {
				c = nearest(pic, x, y, w, h)
			} else {
				c = linear(pic, x, y, w, h)
			}
			if grey := int(how.Grey); grey > 0 {
				luma := (77*c[0] + 150*c[1] + 29*c[2]) >> 8 // As raster.Antialias has it.
				for i := range c {
					c[i] = (c[i]*(255-grey) + luma*grey + 127) / 255
				}
			}
			a := int(o[4*x+3])
			for i := range 3 {
				d[4*x+i] = uint8((c[i]*(255-a) + int(o[4*x+i])*a + 127) / 255)
			}
			d[4*x+3] = 255
		}
	}
}

// nearest returns the colour of the pixel of pic under the centre of pixel (x, y) of a w by h
// screen.
func nearest(pic *raster.Image, x, y, w, h int) [3]int {
	p := pic.Pix[(2*y+1)*pic.H/(2*h)*pic.Stride+4*((2*x+1)*pic.W/(2*w)):]
	return [3]int{int(p[0]), int(p[1]), int(p[2])}
}

// linear returns the colour at the centre of pixel (x, y) of a w by h screen, blended from the
// four pixels of pic around it with weights in 256ths, the edges clamped.
func linear(pic *raster.Image, x, y, w, h int) [3]int {
	// Positions in 256ths of a pic pixel, from the centre of its first pixel.
	u := (2*x+1)*pic.W*128/w - 128
	v := (2*y+1)*pic.H*128/h - 128
	fu, fv := u&255, v&255
	x0, y0 := u>>8, v>>8
	x1, y1 := min(x0+1, pic.W-1), min(y0+1, pic.H-1)
	x0, y0 = max(x0, 0), max(y0, 0)
	r0, r1 := pic.Pix[y0*pic.Stride:], pic.Pix[y1*pic.Stride:]
	var c [3]int
	for i := range 3 {
		top := int(r0[4*x0+i])*(256-fu) + int(r0[4*x1+i])*fu
		bot := int(r1[4*x0+i])*(256-fu) + int(r1[4*x1+i])*fu
		c[i] = (top*(256-fv) + bot*fv + 32768) >> 16
	}
	return c
}
