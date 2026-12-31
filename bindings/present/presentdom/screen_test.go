//go:build js

package presentdom

import (
	"errors"
	"math/rand/v2"
	"syscall/js"
	"testing"

	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
	"github.com/soypat/inductance/render/rendersoft"
)

// The tests need a browser: in node, without a document, they are skipped. They draw on canvases
// not in the page and read them back.

const sw, sh = 64, 48

func newScreen(t *testing.T, aa raster.AntialiasConfig) (*Screen, js.Value) {
	t.Helper()
	doc := js.Global().Get("document")
	if doc.IsUndefined() {
		t.Skip("no document: not in a browser")
	}
	canvas := doc.Call("createElement", "canvas")
	canvas.Set("width", sw) // The host owns the canvas's size.
	canvas.Set("height", sh)
	s := new(Screen)
	if err := s.Configure(ScreenConfig{Canvas: canvas, Antialias: aa}); err != nil {
		t.Fatal(err)
	}
	if err := s.Resize(sw, sh); err != nil {
		t.Fatal(err)
	}
	return s, canvas
}

// read returns the canvas's pixels.
func read(canvas js.Value) raster.Image {
	data := canvas.Call("getContext", "2d").Call("getImageData", 0, 0, sw, sh).Get("data")
	img := raster.NewImage(sw, sh)
	js.CopyBytesToGo(img.Pix, data)
	return img
}

func pattern(w, h int, c func(x, y int) [3]uint8) raster.Image {
	img := raster.NewImage(w, h)
	for y := range h {
		for x := range w {
			v := c(x, y)
			copy(img.Pix[y*img.Stride+4*x:], []uint8{v[0], v[1], v[2], 255})
		}
	}
	return img
}

func gray(v uint8) [3]uint8 { return [3]uint8{v, v, v} }

func b2u(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

// differ returns the first pixel of got further than tol from want in a channel.
func differ(got, want *raster.Image, tol int) (x, y int, g, w []uint8, ok bool) {
	for y := range want.H {
		for x := range want.W {
			g, w := got.Pix[y*got.Stride+4*x:][:4], want.Pix[y*want.Stride+4*x:][:4]
			for c := range 4 {
				if d := int(g[c]) - int(w[c]); d > tol || -d > tol {
					return x, y, g, w, true
				}
			}
		}
	}
	return 0, 0, nil, nil, false
}

func TestScreenAntialias(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, tc := range []struct {
		name  string
		world raster.Image
		aa    raster.AntialiasConfig
	}{
		{"stairs", pattern(sw, sh, func(x, y int) [3]uint8 { return gray(255 * b2u(y >= 10+x/7)) }), raster.AntialiasConfig{}},
		{"noise, short reach", pattern(sw, sh, func(x, y int) [3]uint8 { return gray(uint8(rng.IntN(256))) }), raster.AntialiasConfig{Reach: 2}},
	} {
		s, canvas := newScreen(t, tc.aa)
		if err := s.Present(&tc.world, render.Compose{Filter: render.FilterNearest, Antialias: render.AntialiasEdge}); err != nil {
			t.Fatal(err)
		}
		got, want := read(canvas), raster.NewImage(sw, sh)
		var a raster.Antialias
		a.Allocate(sw, sh, tc.aa)
		a.Apply(&want, &tc.world)
		if x, y, g, w, ok := differ(&got, &want, 0); ok {
			t.Errorf("%s: pixel (%d, %d) is %v, raster.Antialias gives %v", tc.name, x, y, g, w)
		}
	}
}

// newReference returns a rendersoft.Memory of the screen's size: the engine's reference, which tests
// drive with the same calls as the Screen and compare frames with.
func newReference(t *testing.T) *rendersoft.Memory {
	t.Helper()
	m := new(rendersoft.Memory)
	if err := m.Allocate(sw, sh, 2*sw, 2*sh, raster.AntialiasConfig{}); err != nil {
		t.Fatal(err)
	}
	if err := m.Resize(sw, sh); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestScreenScale(t *testing.T) {
	s, canvas := newScreen(t, raster.AntialiasConfig{})
	ref := newReference(t)
	for _, tc := range []struct {
		name   string
		w, h   int
		filter render.Filter
		tol    int // Browsers blend in their own precision.
	}{
		{"nearest, same size", sw, sh, render.FilterNearest, 0},
		{"nearest, twice", sw / 2, sh / 2, render.FilterNearest, 0},
		{"nearest, four times", sw / 4, sh / 4, render.FilterNearest, 0},
		{"linear, same size", sw, sh, render.FilterLinear, 0},
		{"linear, four times", sw / 4, sh / 4, render.FilterLinear, 2},
	} {
		world := pattern(tc.w, tc.h, func(x, y int) [3]uint8 {
			return [3]uint8{uint8(x * 255 / tc.w), uint8(y * 255 / tc.h), 255 * b2u((x+y)%2 == 0)}
		})
		c := render.Compose{Filter: tc.filter}
		if err := s.Present(&world, c); err != nil {
			t.Fatal(err)
		}
		ref.Present(&world, c)
		got := read(canvas)
		if x, y, g, w, ok := differ(&got, ref.Frame(), tc.tol); ok {
			t.Errorf("%s: pixel (%d, %d) is %v, rendersoft.Memory gives %v", tc.name, x, y, g, w)
		}
	}
}

func TestScreenOverlay(t *testing.T) {
	world := pattern(sw, sh, func(x, y int) [3]uint8 { return [3]uint8{200, 100, 50} })
	over := func(r uint8) raster.Image {
		img := raster.NewImage(sw, sh)
		for y := range sh {
			for x := range sw {
				alpha := [3]uint8{0, 128, 255}[x*3/sw]
				copy(img.Pix[y*img.Stride+4*x:], []uint8{r, 0, 255, alpha})
			}
		}
		return img
	}
	s, canvas := newScreen(t, raster.AntialiasConfig{})
	ref := newReference(t)
	compose := render.Compose{Filter: render.FilterNearest}
	first, second := over(0), over(255)
	for _, tc := range []struct {
		name   string
		img    *raster.Image
		y0, y1 int
	}{
		{"alpha 0, 128 and 255", &first, 0, sh},
		{"only rows 10 to 19 change", &second, 10, 20},
	} {
		if err := s.Overlay(tc.img, tc.y0, tc.y1); err != nil {
			t.Fatal(err)
		}
		ref.Overlay(tc.img, tc.y0, tc.y1)
		s.Present(&world, compose)
		ref.Present(&world, compose)
		got := read(canvas)
		// The canvas keeps premultiplied pixels: half-transparent ones come back a little off.
		if x, y, g, w, ok := differ(&got, ref.Frame(), 2); ok {
			t.Errorf("%s: pixel (%d, %d) is %v, rendersoft.Memory gives %v", tc.name, x, y, g, w)
		}
	}
}

// TestScreenGrey takes colour away and gives it back, of worlds as large as the screen and smaller.
func TestScreenGrey(t *testing.T) {
	over := raster.NewImage(sw, sh)
	for x := range sw {
		copy(over.Pix[4*x:], []uint8{255, 0, 0, uint8(255 * (x & 1))})
	}
	s, canvas := newScreen(t, raster.AntialiasConfig{})
	ref := newReference(t)
	if err := s.Overlay(&over, 0, sh); err != nil {
		t.Fatal(err)
	}
	ref.Overlay(&over, 0, sh)
	for _, tc := range []struct {
		scale  int
		filter render.Filter
		tol    int // Browsers weigh the colours a little differently, and blend in their own precision.
	}{{1, render.FilterNearest, 2}, {2, render.FilterNearest, 2}, {4, render.FilterLinear, 3}} {
		world := pattern(sw/tc.scale, sh/tc.scale, func(x, y int) [3]uint8 {
			x, y = x*tc.scale, y*tc.scale
			return [3]uint8{uint8(x * 255 / sw), uint8(y * 255 / sh), uint8(255 - x*255/sw)}
		})
		for _, grey := range []uint8{0, 255, 100, 0} {
			c := render.Compose{Filter: tc.filter, Grey: grey}
			if err := s.Present(&world, c); err != nil {
				t.Fatal(err)
			}
			ref.Present(&world, c)
			got := read(canvas)
			if x, y, g, w, ok := differ(&got, ref.Frame(), tc.tol); ok {
				t.Errorf("a world of 1/%d, %v, grey %d: pixel (%d, %d) is %v, rendersoft.Memory gives %v", tc.scale, tc.filter, grey, x, y, g, w)
			}
		}
	}
}

func TestScreenResize(t *testing.T) {
	world := pattern(sw, sh, func(x, y int) [3]uint8 { return [3]uint8{10, 20, 30} })
	red := pattern(sw, sh, func(x, y int) [3]uint8 { return [3]uint8{255, 0, 0} })
	s, canvas := newScreen(t, raster.AntialiasConfig{})
	s.Overlay(&red, 0, sh)
	for _, tc := range []struct {
		name   string
		resize [][2]int
		want   *raster.Image
	}{
		{"same size keeps the overlay", [][2]int{{sw, sh}}, &red},
		{"zero shows nothing, then a new size clears it", [][2]int{{0, 0}, {sw, sh}}, &world},
	} {
		for _, r := range tc.resize {
			if err := s.Resize(r[0], r[1]); err != nil {
				t.Fatal(err)
			}
			if w, h := s.Size(); w != r[0] || h != r[1] {
				t.Fatalf("%s: size %d×%d after Resize(%d, %d)", tc.name, w, h, r[0], r[1])
			}
		}
		s.Present(&world, render.Compose{Filter: render.FilterNearest})
		got := read(canvas)
		if x, y, g, w, ok := differ(&got, tc.want, 0); ok {
			t.Errorf("%s: pixel (%d, %d) is %v, want %v", tc.name, x, y, g, w)
		}
	}
}

func TestScreenErrors(t *testing.T) {
	var s Screen
	img := raster.NewImage(4, 4)
	if err := s.Configure(ScreenConfig{}); !errors.Is(err, errConfig) {
		t.Errorf("Configure without canvas: %v", err)
	}
	if err := s.Present(&img, render.Compose{}); !errors.Is(err, errConfig) {
		t.Errorf("Present unconfigured: %v", err)
	}
	if err := s.Overlay(&img, 0, 4); !errors.Is(err, errConfig) {
		t.Errorf("Overlay unconfigured: %v", err)
	}
	if err := s.Resize(4, 4); !errors.Is(err, errConfig) {
		t.Errorf("Resize unconfigured: %v", err)
	}
	c, _ := newScreen(t, raster.AntialiasConfig{})
	full := raster.NewImage(sw, sh)
	for name, err := range map[string]error{
		"unknown filter":        c.Present(&img, render.Compose{Filter: render.FilterNearest + 1}),
		"unknown antialias":     c.Present(&img, render.Compose{Antialias: render.AntialiasEdge + 1}),
		"overlay size":          c.Overlay(&img, 0, 4),
		"overlay rows after":    c.Overlay(&full, 0, sh+1),
		"overlay rows before":   c.Overlay(&full, -1, 2),
		"overlay rows reversed": c.Overlay(&full, 5, 4),
		"negative size":         c.Resize(-1, 4),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
