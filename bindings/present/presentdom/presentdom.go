//go:build js

// Package presentdom shows the software backend's frames on an HTML canvas, through the
// canvas's 2D context. [Screen] implements rendersoft.Screen, for browsers without WebGPU: it scales
// and smooths as render.Compose says. [Canvas] only puts images of the canvas's size on it,
// scaled by CSS, for example with image-rendering: pixelated.
package presentdom

import (
	"errors"
	"syscall/js"

	"github.com/soypat/inductance/render/raster"
)

// Canvas shows raster images on an HTML canvas. Like every syscall/js user it allocates in the
// calls it makes to JavaScript.
type Canvas struct {
	ctx    js.Value // The canvas's CanvasRenderingContext2D.
	array  js.Value // The Uint8ClampedArray holding data's pixels.
	data   js.Value // ImageData of the canvas's size.
	w, h   int
	packed []byte // Rows of images whose stride has padding, packed for copying.
}

var errSize = errors.New("presentdom: image size differs from the canvas's")

// Configure sizes canvas, an HTMLCanvasElement, to w by h pixels and gets its 2D context.
func (c *Canvas) Configure(canvas js.Value, w, h int) error {
	if w <= 0 || h <= 0 || canvas.IsNull() || canvas.IsUndefined() {
		return errors.New("presentdom: invalid canvas or size")
	}
	canvas.Set("width", w)
	canvas.Set("height", h)
	ctx := canvas.Call("getContext", "2d")
	if ctx.IsNull() {
		return errors.New("presentdom: canvas has no 2D context")
	}
	array := js.Global().Get("Uint8ClampedArray").New(4 * w * h)
	*c = Canvas{
		ctx:   ctx,
		array: array,
		data:  js.Global().Get("ImageData").New(array, w, h),
		w:     w,
		h:     h,
	}
	return nil
}

// Present copies img, which must be the canvas's size, onto the canvas.
func (c *Canvas) Present(img *raster.Image) error {
	if img.W != c.w || img.H != c.h {
		return errSize
	}
	c.packed = copyRows(c.array, img, 0, img.H, c.packed)
	c.ctx.Call("putImageData", c.data, 0, 0)
	return nil
}
