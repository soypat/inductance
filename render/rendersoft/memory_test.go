package rendersoft

import (
	"bytes"
	"errors"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
)

// pattern returns a w×h opaque image whose pixel (x, y) is c(x, y).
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

func pixelAt(img *raster.Image, x, y int) [4]uint8 {
	return [4]uint8(img.Pix[y*img.Stride+4*x:][:4])
}

func newMemory(t *testing.T, w, h int, aa raster.AntialiasConfig) *Memory {
	t.Helper()
	var m Memory
	if err := m.Allocate(w, h, 2*w, 2*h, aa); err != nil {
		t.Fatal(err)
	}
	if err := m.Resize(w, h); err != nil {
		t.Fatal(err)
	}
	return &m
}

func TestMemoryScale(t *testing.T) {
	const w, h = 24, 12
	checker := func(pw, ph int) raster.Image {
		return pattern(pw, ph, func(x, y int) [3]uint8 { return [3]uint8{uint8(10 * x), uint8(20 * y), 255 * uint8((x+y)%2)} })
	}
	for _, tc := range []struct {
		name   string
		pw, ph int
		filter render.Filter
		check  func(pic, got *raster.Image) error
	}{
		{"nearest, same size, is the picture", w, h, render.FilterNearest, same},
		{"linear, same size, is the picture", w, h, render.FilterLinear, same},
		{"nearest, three times, repeats each pixel in a block", w / 3, h / 3, render.FilterNearest, func(pic, got *raster.Image) error {
			for y := range h {
				for x := range w {
					if pixelAt(got, x, y) != pixelAt(pic, x/3, y/3) {
						return errors.New("a block differs from its pixel")
					}
				}
			}
			return nil
		}},
		{"nearest, half, takes every other pixel", 2 * w, 2 * h, render.FilterNearest, func(pic, got *raster.Image) error {
			for y := range h {
				for x := range w {
					if pixelAt(got, x, y) != pixelAt(pic, 2*x+1, 2*y+1) {
						return errors.New("a pixel is not the one under its centre")
					}
				}
			}
			return nil
		}},
		{"linear, four times, keeps the corners and blends between", w / 4, h / 4, render.FilterLinear, func(pic, got *raster.Image) error {
			if pixelAt(got, 0, 0) != pixelAt(pic, 0, 0) || pixelAt(got, w-1, h-1) != pixelAt(pic, pic.W-1, pic.H-1) {
				return errors.New("a corner changed: the edges are not clamped")
			}
			// Pixels 1 and 2 of row 0 lie under screen x 5.5 and 9.5: between them red rises.
			for x := 6; x < 9; x++ {
				if a, b := pixelAt(got, x, 0)[0], pixelAt(got, x+1, 0)[0]; a > b || a < 10 || b > 20 {
					return errors.New("red does not rise between two pixels")
				}
			}
			return nil
		}},
	} {
		m := newMemory(t, w, h, raster.AntialiasConfig{})
		pic := checker(tc.pw, tc.ph)
		if err := m.Present(&pic, render.Compose{Filter: tc.filter}); err != nil {
			t.Fatal(err)
		}
		if err := tc.check(&pic, m.Frame()); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// TestMemoryLinearRamp checks linear weights: between the centres of a black and a white pixel,
// in 256ths, rounded to nearest.
func TestMemoryLinearRamp(t *testing.T) {
	m := newMemory(t, 8, 1, raster.AntialiasConfig{})
	pic := pattern(2, 1, func(x, y int) [3]uint8 { return [3]uint8{255 * uint8(x), 0, 0} })
	m.Present(&pic, render.Compose{Filter: render.FilterLinear})
	// Screen pixel x lies (2x+1)*32-128 256ths past the black pixel's centre, clamped.
	want := [8]uint8{0, 0, 32, 96, 159, 223, 255, 255}
	for x, w := range want {
		if r := pixelAt(m.Frame(), x, 0)[0]; r != w {
			t.Errorf("x %d: red %d, want %d", x, r, w)
		}
	}
}

func same(pic, got *raster.Image) error {
	if !bytes.Equal(pic.Pix, got.Pix) {
		return errors.New("the frame is not the picture")
	}
	return nil
}

func TestMemoryOverlay(t *testing.T) {
	const w, h = 12, 6
	world := pattern(w, h, func(x, y int) [3]uint8 { return [3]uint8{200, 100, 50} })
	over := func(r, a uint8) raster.Image {
		img := raster.NewImage(w, h)
		for i := 0; i < len(img.Pix); i += 4 {
			copy(img.Pix[i:], []uint8{r, 0, 255, a})
		}
		return img
	}
	for _, tc := range []struct {
		name string
		a    uint8
		want [4]uint8
	}{
		{"alpha 0 shows the world", 0, [4]uint8{200, 100, 50, 255}},
		{"alpha 255 hides it", 255, [4]uint8{40, 0, 255, 255}},
		{"alpha 128 blends, rounded", 128, [4]uint8{120, 50, 153, 255}},
	} {
		m := newMemory(t, w, h, raster.AntialiasConfig{})
		o := over(40, tc.a)
		m.Overlay(&o, 0, h)
		m.Present(&world, render.Compose{})
		if got := pixelAt(m.Frame(), 3, 2); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}

	// Only the rows given change.
	m := newMemory(t, w, h, raster.AntialiasConfig{})
	red, blue := over(255, 255), over(0, 255)
	m.Overlay(&red, 0, h)
	m.Overlay(&blue, 2, 4)
	m.Present(&world, render.Compose{})
	for y := range h {
		want := uint8(255)
		if y == 2 || y == 3 {
			want = 0
		}
		if r := pixelAt(m.Frame(), 5, y)[0]; r != want {
			t.Errorf("row %d: red %d, want %d", y, r, want)
		}
	}
}

func TestMemoryAntialias(t *testing.T) {
	const w, h = 32, 16
	world := pattern(w, h, func(x, y int) [3]uint8 {
		v := uint8(0)
		if y >= 4+x/6 {
			v = 255
		}
		return [3]uint8{v, v, v}
	})
	want := raster.NewImage(w, h)
	var a raster.Antialias
	a.Allocate(w, h, raster.AntialiasConfig{Reach: 3})
	a.Apply(&want, &world)
	m := newMemory(t, w, h, raster.AntialiasConfig{Reach: 3})
	if err := m.Present(&world, render.Compose{Filter: render.FilterNearest, Antialias: render.AntialiasEdge}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(m.Frame().Pix, want.Pix) {
		t.Error("the frame is not raster.Antialias's")
	}
	if m.Present(&world, render.Compose{Filter: render.FilterNearest}); !bytes.Equal(m.Frame().Pix, world.Pix) {
		t.Error("without antialias the frame is not the world")
	}
}

// TestMemoryGrey checks that the world loses its colour and not its brightness, and the overlay
// neither.
func TestMemoryGrey(t *testing.T) {
	const w, h = 2, 1 // The overlay covers the second pixel.
	over := raster.NewImage(w, h)
	copy(over.Pix[4:], []uint8{255, 0, 0, 255})
	m := newMemory(t, w, h, raster.AntialiasConfig{})
	m.Overlay(&over, 0, h)
	for _, tc := range []struct {
		name  string
		world [3]uint8
		grey  uint8
		want  [4]uint8
	}{
		{"in full colour", [3]uint8{200, 100, 40}, 0, [4]uint8{200, 100, 40, 255}},
		{"half of it", [3]uint8{200, 100, 40}, 128, [4]uint8{161, 112, 82, 255}},
		{"none", [3]uint8{200, 100, 40}, 255, [4]uint8{123, 123, 123, 255}},
		{"white stays", [3]uint8{255, 255, 255}, 255, [4]uint8{255, 255, 255, 255}},
	} {
		world := pattern(w, h, func(x, y int) [3]uint8 { return tc.world })
		if err := m.Present(&world, render.Compose{Filter: render.FilterNearest, Grey: tc.grey}); err != nil {
			t.Fatal(err)
		}
		if got := pixelAt(m.Frame(), 0, 0); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
		if got := pixelAt(m.Frame(), 1, 0); got != [4]uint8{255, 0, 0, 255} {
			t.Errorf("%s: the overlay became %v", tc.name, got)
		}
	}
}

func TestMemoryResize(t *testing.T) {
	const w, h = 8, 4
	world := pattern(w, h, func(x, y int) [3]uint8 { return [3]uint8{10, 20, 30} })
	red := pattern(w, h, func(x, y int) [3]uint8 { return [3]uint8{255, 0, 0} })
	m := newMemory(t, w, h, raster.AntialiasConfig{})
	m.Overlay(&red, 0, h)
	for _, tc := range []struct {
		name   string
		resize [][2]int
		want   [4]uint8
	}{
		{"same size keeps the overlay", [][2]int{{w, h}}, [4]uint8{255, 0, 0, 255}},
		{"zero, then the size again, clears it", [][2]int{{0, 0}, {w, h}}, [4]uint8{10, 20, 30, 255}},
	} {
		for _, r := range tc.resize {
			if err := m.Resize(r[0], r[1]); err != nil {
				t.Fatal(err)
			}
			if gw, gh := m.Size(); gw != r[0] || gh != r[1] {
				t.Fatalf("%s: size %d×%d", tc.name, gw, gh)
			}
		}
		m.Present(&world, render.Compose{})
		if got := pixelAt(m.Frame(), 1, 1); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	before := pixelAt(m.Frame(), 1, 1)
	var empty raster.Image
	if err := m.Present(&empty, render.Compose{}); err != nil || pixelAt(m.Frame(), 1, 1) != before {
		t.Errorf("an empty world: %v, and the frame changed", err)
	}
	m.Resize(0, 0)
	if err := m.Present(&world, render.Compose{}); err != nil || len(m.Frame().Pix) != 0 {
		t.Errorf("a zero screen: %v, frame of %d bytes", err, len(m.Frame().Pix))
	}
}

func TestMemoryErrors(t *testing.T) {
	var m Memory
	img := raster.NewImage(4, 4)
	for name, err := range map[string]error{
		"Present unconfigured": m.Present(&img, render.Compose{}),
		"Overlay unconfigured": m.Overlay(&img, 0, 4),
		"Resize unconfigured":  m.Resize(4, 4),
		"Allocate zero":        m.Allocate(0, 4, 4, 4, raster.AntialiasConfig{}),
		"Allocate no world":    m.Allocate(4, 4, 4, 0, raster.AntialiasConfig{}),
		"Reset short":          m.Reset(make([]byte, MemorySize(4, 4, 4, 4)-1), 4, 4, 4, 4, raster.AntialiasConfig{}),
	} {
		if !errors.Is(err, inductance.ErrConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := m.Reset(make([]byte, MemorySize(4, 4, 4, 4)), 4, 4, 4, 4, raster.AntialiasConfig{}); err != nil {
		t.Fatal(err)
	}
	m.Resize(4, 4)
	big, wide := raster.NewImage(5, 4), raster.NewImage(4, 5)
	for name, err := range map[string]error{
		"larger than the memory":    m.Resize(5, 4),
		"negative size":             m.Resize(-1, 4),
		"unknown filter":            m.Present(&img, render.Compose{Filter: render.FilterNearest + 1}),
		"unknown antialias":         m.Present(&img, render.Compose{Antialias: render.AntialiasEdge + 1}),
		"world too wide to smooth":  m.Present(&big, render.Compose{Antialias: render.AntialiasEdge}),
		"world too tall to smooth":  m.Present(&wide, render.Compose{Antialias: render.AntialiasEdge}),
		"overlay of another size":   m.Overlay(&big, 0, 4),
		"overlay rows past the end": m.Overlay(&img, 0, 5),
		"overlay rows before":       m.Overlay(&img, -1, 2),
		"overlay rows reversed":     m.Overlay(&img, 3, 2),
	} {
		if !errors.Is(err, inductance.ErrConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := m.Present(&big, render.Compose{}); err != nil {
		t.Errorf("a large world without antialias: %v", err)
	}
}

func TestMemoryAllocs(t *testing.T) {
	m := newMemory(t, 16, 8, raster.AntialiasConfig{})
	world := pattern(8, 4, func(x, y int) [3]uint8 { return [3]uint8{uint8(x * 30), 0, 0} })
	over := raster.NewImage(16, 8)
	if n := testing.AllocsPerRun(20, func() {
		m.Overlay(&over, 0, 8)
		m.Present(&world, render.Compose{Antialias: render.AntialiasEdge})
	}); n != 0 {
		t.Errorf("%v allocations a frame", n)
	}
}
