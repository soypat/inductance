package rendersoft

import (
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
)

// Screen shows the software backend's frames, as kui's display.Screen shows UI. A frame is a world
// picture at its own size, smoothed and scaled once to the screen as a [render.Compose] says, and an
// overlay of the screen's own size drawn over it, for text and HUD, so that they stay sharp
// whatever size the world is painted at. Implementations live in the bindings module: on the GPU
// through WebGPU, and on a canvas where there is none. A game's client code holds a Screen and runs
// on any of them.
//
// The images stay the caller's and are only read during a call; a Screen keeps what it shows in
// its own memory or on the GPU. [Memory] is a Screen in memory, and the reference the others are
// tested against.
//
// The host owns the window or canvas and its size, as it owns input: it tells the Screen the size
// with Resize and never the other way round.
type Screen interface {
	// Resize makes the screen w by h device pixels: the window's framebuffer, or the canvas's
	// backing size, which the host has already set. When the size changes the overlay is cleared.
	// A size of zero, as of a minimized window, shows nothing until the next Resize.
	Resize(w, h int) error
	// Size returns the screen's size, as last given to Resize: the overlay's size.
	Size() (w, h int)
	// Overlay takes rows y0 to y1-1 of img, which is the screen's size: the rows that changed
	// since the last call, including those cleared. They show from the next Present on. Pixels
	// are non-premultiplied RGBA; where alpha is 0 the world shows.
	Overlay(img *raster.Image, y0, y1 int) error
	// Present shows world, of any size, smoothed and scaled to the screen as c says, with the
	// overlay over it.
	Present(world *raster.Image, c render.Compose) error
}
