//go:build js

package presentdom

import (
	"errors"
	"syscall/js"

	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
	"github.com/soypat/inductance/render/rendersoft"
)

var _ rendersoft.Screen = (*Screen)(nil)

var (
	errCompose = errors.New("presentdom: unknown filter or antialias")
	errOverlay = errors.New("presentdom: overlay rows out of the screen or image of another size")
	errConfig  = errors.New("presentdom: invalid canvas or size")
)

// ScreenConfig configures a [Screen].
type ScreenConfig struct {
	// Canvas is the HTMLCanvasElement shown. Required.
	Canvas js.Value
	// Antialias configures the edge pass, raster.Antialias.
	Antialias raster.AntialiasConfig
}

// offscreen is a canvas not in the page, and the ImageData its pixels are put through.
type offscreen struct {
	canvas, ctx js.Value
	array       js.Value // The Uint8ClampedArray holding data's pixels.
	data        js.Value // ImageData of the canvas's size.
	w, h        int
}

// size makes o a w by h canvas, if it is not.
func (o *offscreen) size(w, h int) {
	if o.w == w && o.h == h {
		return
	}
	if o.canvas.IsUndefined() {
		o.canvas = js.Global().Get("document").Call("createElement", "canvas")
	}
	o.canvas.Set("width", w)
	o.canvas.Set("height", h)
	o.ctx = o.canvas.Call("getContext", "2d")
	o.array = js.Global().Get("Uint8ClampedArray").New(4 * w * h)
	o.data = js.Global().Get("ImageData").New(o.array, w, h)
	o.w, o.h = w, h
}

// Screen implements [rendersoft.Screen] on an HTML canvas through its 2D context, for browsers
// without WebGPU, where presentwgpu.Screen is the first choice. The world goes through an
// offscreen canvas the world's size and is drawn scaled with one drawImage, the browser's filter
// set by Compose.Filter; the overlay goes through an offscreen canvas the screen's size and is
// drawn over it. Compose.Grey is a rectangle blended over the world before that is scaled, as a
// browser that paints on the CPU takes 3 ns for each pixel of it. Antialias runs raster.Antialias
// on the CPU, on one thread: about 4 ns a pixel of a flat world in wasm, 18 of a busy one (DESIGN
// section 24).
//
// The smoothed world and the antialias buffer are the Screen's, made in one allocation when the
// world grows. Like every syscall/js user it allocates in the calls it makes to JavaScript.
type Screen struct {
	ctx      js.Value // The canvas's 2D context.
	w, h     int
	world    offscreen
	overlay  offscreen
	aaCfg    raster.AntialiasConfig
	aa       raster.Antialias
	smoothed raster.Image // The world smoothed, raster.Antialias's output.
	packed   []byte       // Rows of images whose stride has padding, packed for copying.
}

// Configure takes cfg.Canvas and its 2D context. Set the canvas's width and height, then call
// [Screen.Resize] with them, before the first frame.
func (s *Screen) Configure(cfg ScreenConfig) error {
	if cfg.Canvas.IsNull() || cfg.Canvas.IsUndefined() {
		return errConfig
	}
	ctx := cfg.Canvas.Call("getContext", "2d")
	if ctx.IsNull() {
		return errors.New("presentdom: canvas has no 2D context")
	}
	*s = Screen{ctx: ctx, aaCfg: cfg.Antialias}
	return nil
}

// Resize implements rendersoft.Screen: the canvas's backing store is w by h pixels, as the host set
// its width and height. The overlay is made that size, cleared, when the size changes. A size of
// zero shows nothing until the next Resize.
func (s *Screen) Resize(w, h int) error {
	if s.ctx.IsUndefined() || w < 0 || h < 0 {
		return errConfig
	}
	if w == s.w && h == s.h {
		return nil
	}
	s.w, s.h = w, h
	if w == 0 || h == 0 {
		return nil
	}
	s.overlay.size(w, h)
	s.overlay.ctx.Call("clearRect", 0, 0, w, h)
	return nil
}

// Size returns the screen's size, as last given to Resize.
func (s *Screen) Size() (w, h int) { return s.w, s.h }

// Overlay copies rows y0 to y1-1 of img, the screen's size, to the overlay.
func (s *Screen) Overlay(img *raster.Image, y0, y1 int) error {
	if s.ctx.IsUndefined() {
		return errConfig
	}
	if img.W != s.w || img.H != s.h || y0 < 0 || y1 > img.H || y0 > y1 {
		return errOverlay
	}
	if y0 == y1 {
		return nil
	}
	s.copy(s.overlay.array.Call("subarray", 4*s.w*y0, 4*s.w*y1), img, y0, y1)
	s.overlay.ctx.Call("putImageData", s.overlay.data, 0, 0, 0, y0, s.w, y1-y0)
	return nil
}

// Present draws world, of any size, smoothed if c says so, scaled to the canvas, the overlay
// over it.
func (s *Screen) Present(world *raster.Image, c render.Compose) error {
	if s.ctx.IsUndefined() {
		return errConfig
	}
	if c.Filter > render.FilterNearest || c.Antialias > render.AntialiasEdge {
		return errCompose
	}
	if s.w == 0 || s.h == 0 || world.W <= 0 || world.H <= 0 {
		return nil
	}
	pic := world
	if c.Antialias == render.AntialiasEdge {
		if err := s.smooth(world); err != nil {
			return err
		}
		pic = &s.smoothed
	}
	s.world.size(world.W, world.H)
	s.copy(s.world.array, pic, 0, pic.H)
	s.world.ctx.Call("putImageData", s.world.data, 0, 0)
	if c.Grey > 0 {
		// Black has no saturation, and gives that to what is under it, which stays as bright. The
		// next putImageData replaces it, whatever the context is set to.
		ctx := s.world.ctx
		ctx.Set("globalCompositeOperation", "saturation")
		ctx.Set("globalAlpha", float64(c.Grey)/255)
		ctx.Call("fillRect", 0, 0, world.W, world.H)
	}
	s.ctx.Set("imageSmoothingEnabled", c.Filter == render.FilterLinear)
	s.ctx.Call("drawImage", s.world.canvas, 0, 0, s.w, s.h)
	s.ctx.Call("drawImage", s.overlay.canvas, 0, 0)
	return nil
}

// smooth runs raster.Antialias on world into s.smoothed, making both the world's size.
func (s *Screen) smooth(world *raster.Image) error {
	w, h := world.W, world.H
	if s.smoothed.W != w || s.smoothed.H != h {
		buf := make([]byte, 5*w*h) // The smoothed image, then the luma.
		if err := s.aa.Reset(buf[4*w*h:], w, h, s.aaCfg); err != nil {
			return err
		}
		s.smoothed = raster.Image{Pix: buf[:4*w*h], Stride: 4 * w, W: w, H: h}
	}
	s.aa.Apply(&s.smoothed, world)
	return nil
}

// copy copies rows y0 to y1-1 of img into array, a Uint8ClampedArray of as many packed rows.
func (s *Screen) copy(array js.Value, img *raster.Image, y0, y1 int) {
	s.packed = copyRows(array, img, y0, y1, s.packed)
}

// copyRows copies rows y0 to y1-1 of img into array, of as many packed rows, through packed if
// img's rows have padding. It returns packed, grown if it had to be.
func copyRows(array js.Value, img *raster.Image, y0, y1 int, packed []byte) []byte {
	row := 4 * img.W
	if img.Stride == row {
		js.CopyBytesToJS(array, img.Pix[y0*row:y1*row])
		return packed
	}
	if n := row * (y1 - y0); cap(packed) < n {
		packed = make([]byte, n)
	}
	packed = packed[:row*(y1-y0)]
	for y := y0; y < y1; y++ {
		copy(packed[(y-y0)*row:], img.Pix[y*img.Stride:y*img.Stride+row])
	}
	js.CopyBytesToJS(array, packed)
	return packed
}
