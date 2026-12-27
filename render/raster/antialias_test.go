package raster

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// grayImage returns a w×h opaque image whose pixel (x, y) is the grey v(x, y).
func grayImage(w, h int, v func(x, y int) uint8) Image {
	m := NewImage(w, h)
	for y := range h {
		for x := range w {
			g := v(x, y)
			p := m.Pix[y*m.Stride+4*x:]
			p[0], p[1], p[2], p[3] = g, g, g, 255
		}
	}
	return m
}

func grayAt(m *Image, x, y int) int { return int(m.Pix[y*m.Stride+4*x]) }

func TestAntialias(t *testing.T) {
	const w, h = 24, 12
	// stair rises one row every 6 columns: a near-horizontal edge, black above, white below.
	stair := func(x, y int) bool { return y >= 3+x/6 }
	for _, tc := range []struct {
		name  string
		pixel func(x, y int) uint8
		check func(src, dst *Image) error
	}{
		{"flat is unchanged", func(x, y int) uint8 { return 90 }, same},
		{"a step under the contrast is unchanged", func(x, y int) uint8 { return 100 + 10*uint8(x/12) }, same},
		{"a step under an eighth of its brighter side is unchanged", func(x, y int) uint8 { return 200 + 25*uint8(x/12) }, same},
		{"a straight edge blends only the pixels beside it, a little", func(x, y int) uint8 { return 255 * uint8(x/12) },
			func(src, dst *Image) error {
				for y := range h {
					for x := range w {
						d := abs(grayAt(dst, x, y) - grayAt(src, x, y))
						if beside := x == 11 || x == 12; !beside && d != 0 || beside && (d == 0 || d > 16) {
							return fmt.Errorf("pixel (%d, %d) changed by %d", x, y, d)
						}
					}
				}
				return nil
			}},
		{"along a stair step the blend grows toward the step's end", func(x, y int) uint8 { return 255 * b2u(stair(x, y)) },
			func(src, dst *Image) error {
				// Row 3 is white from x 0 to 5 under black; its step ends at x 5.
				last := 0
				for x := range 6 {
					d := grayAt(src, x, 3) - grayAt(dst, x, 3)
					if d <= last {
						return fmt.Errorf("x %d blends %d, after %d", x, d, last)
					}
					last = d
				}
				for x := range w {
					for y := range h {
						if near := stair(x, y-1) != stair(x, y) || stair(x, y+1) != stair(x, y); !near && grayAt(dst, x, y) != grayAt(src, x, y) {
							return fmt.Errorf("pixel (%d, %d) away from the edge changed", x, y)
						}
					}
				}
				return nil
			}},
		{"a thin line is kept", func(x, y int) uint8 { return 255 * b2u(y == 5) },
			func(src, dst *Image) error {
				for x := range w {
					if l, up, down := grayAt(dst, x, 5), grayAt(dst, x, 4), grayAt(dst, x, 6); l < 128 || l <= up || l <= down {
						return fmt.Errorf("x %d: line %d between %d and %d", x, l, up, down)
					}
				}
				return nil
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := grayImage(w, h, tc.pixel)
			dst := NewImage(w, h)
			var a Antialias
			if err := a.Allocate(w, h, AntialiasConfig{}); err != nil {
				t.Fatal(err)
			}
			a.Apply(&dst, &src)
			if err := tc.check(&src, &dst); err != nil {
				t.Error(err)
			}
		})
	}
}

func same(src, dst *Image) error {
	if !bytes.Equal(src.Pix, dst.Pix) {
		return errors.New("pixels changed")
	}
	return nil
}

func b2u(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

// TestAntialiasRows checks that Luma and Blend over any split of the rows, in any order, give
// what Apply gives: workers may share a frame.
func TestAntialiasRows(t *testing.T) {
	const w, h = 160, 90
	src := NewImage(w, h)
	var r Rasterizer
	r.Reset(&src, 0, 0, make([]uint16, w*h))
	draw(&r, benchScene(w, h, 60))
	want, got := NewImage(w, h), NewImage(w, h)
	var a Antialias
	a.Allocate(w, h, AntialiasConfig{})
	a.Apply(&want, &src)
	if bytes.Equal(want.Pix, src.Pix) {
		t.Fatal("the scene has no edge to smooth")
	}
	for _, cuts := range [][]int{{0, h}, {0, 1, h}, {0, 30, 31, 89, h}, {0, 45, h}} {
		clear(got.Pix)
		var b Antialias
		b.Allocate(w, h, AntialiasConfig{})
		for i := len(cuts) - 2; i >= 0; i-- { // Last range first.
			b.Luma(&src, cuts[i], cuts[i+1])
		}
		for i := range len(cuts) - 1 {
			b.Blend(&got, &src, cuts[i], cuts[i+1])
		}
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("rows cut at %v differ from Apply", cuts)
		}
	}
}

func TestAntialiasConfig(t *testing.T) {
	for _, tc := range []struct {
		w, h, n int
	}{{0, 4, 16}, {4, 0, 16}, {4, 4, 15}} {
		a := Antialias{w: 9}
		if err := a.Reset(make([]uint8, tc.n), tc.w, tc.h, AntialiasConfig{}); !errors.Is(err, ErrConfig) || a.w != 9 {
			t.Errorf("%d×%d with %d bytes: %v, and a changed", tc.w, tc.h, tc.n, err)
		}
	}
	var a Antialias
	if err := a.Allocate(0, 1, AntialiasConfig{}); !errors.Is(err, ErrConfig) {
		t.Errorf("Allocate 0×1: %v", err)
	}
	a.Allocate(4, 4, AntialiasConfig{})
	if a.contrast != AntialiasContrast || a.reach != AntialiasReach {
		t.Errorf("defaults %d, %d", a.contrast, a.reach)
	}
	// A higher contrast leaves a step under it alone.
	src := grayImage(8, 4, func(x, y int) uint8 { return 100 + 40*uint8(x/4) })
	dst := NewImage(8, 4)
	a.Reset(make([]uint8, 32), 8, 4, AntialiasConfig{Contrast: 41})
	a.Apply(&dst, &src)
	if same(&src, &dst) != nil {
		t.Error("a step of 40 under a contrast of 41 changed")
	}
	a.Reset(make([]uint8, 32), 8, 4, AntialiasConfig{Contrast: 40})
	a.Apply(&dst, &src)
	if same(&src, &dst) == nil {
		t.Error("a step of 40 at a contrast of 40 did not change")
	}
}

func TestAntialiasPanics(t *testing.T) {
	var a Antialias
	a.Allocate(8, 8, AntialiasConfig{})
	big, img, small := NewImage(9, 8), NewImage(8, 8), NewImage(4, 4)
	for name, f := range map[string]func(){
		"larger than the buffer": func() { a.Luma(&big, 0, 1) },
		"sizes differ":           func() { a.Blend(&small, &img, 0, 1) },
		"dst is src":             func() { a.Blend(&img, &img, 0, 1) },
		"zero value":             func() { var z Antialias; z.Apply(&img, &small) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}

func TestAntialiasAllocs(t *testing.T) {
	src := grayImage(32, 16, func(x, y int) uint8 { return 255 * b2u(y >= x/4) })
	dst := NewImage(32, 16)
	var a Antialias
	a.Allocate(32, 16, AntialiasConfig{})
	if n := testing.AllocsPerRun(50, func() { a.Apply(&dst, &src) }); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

// BenchmarkAntialias smooths a painted 768×432 screen and reports the time and cycles per pixel.
func BenchmarkAntialias(b *testing.B) {
	const w, h = 768, 432
	src, dst := NewImage(w, h), NewImage(w, h)
	var r Rasterizer
	r.Reset(&src, 0, 0, make([]uint16, w*h))
	draw(&r, benchScene(w, h, 240))
	var a Antialias
	a.Allocate(w, h, AntialiasConfig{})
	report := countCycles(b, w*h, "px")
	for b.Loop() {
		a.Apply(&dst, &src)
	}
	report()
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/(w*h), "ns/px")
}
