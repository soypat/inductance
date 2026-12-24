package raster

import (
	"image/color"
	"testing"
)

// TestImage writes through a 2 by 2 tile at (1, 1) of a 4 by 3 image and checks every pixel of
// the image: the written ones changed as wanted, all others untouched.
func TestImage(t *testing.T) {
	bg := color.NRGBA{10, 20, 30, 255}
	red := color.NRGBA{255, 0, 0, 255}
	type px struct {
		x, y int // In the parent image.
		c    color.NRGBA
	}
	tests := []struct {
		name  string
		write func(tile *Image)
		want  []px
	}{
		{"fill", func(m *Image) { m.Fill(red) }, []px{{1, 1, red}, {2, 1, red}, {1, 2, red}, {2, 2, red}}},
		{"span, full and no coverage", func(m *Image) { m.Span(1, 0, []uint8{255, 0}, red) }, []px{{1, 2, red}}},
		{"span, half coverage blends", func(m *Image) { m.Span(0, 1, []uint8{128}, color.NRGBA{210, 20, 30, 255}) },
			[]px{{2, 1, color.NRGBA{110, 20, 30, 255}}}},
		{"pixels", func(m *Image) { m.Pixels(1, 0, []byte{1, 2, 3, 255, 4, 5, 6, 255}) },
			[]px{{1, 2, color.NRGBA{1, 2, 3, 255}}, {2, 2, color.NRGBA{4, 5, 6, 255}}}},
		{"pixels, transparent skipped", func(m *Image) { m.Pixels(0, 0, []byte{1, 2, 3, 0, 4, 5, 6, 255}) },
			[]px{{2, 1, color.NRGBA{4, 5, 6, 255}}}},
	}
	for _, tt := range tests {
		img := NewImage(4, 3)
		img.Fill(bg)
		tile := img.Sub(1, 1, 2, 2)
		if w, h := tile.Size(); w != 2 || h != 2 {
			t.Fatalf("%s: tile size %d×%d, want 2×2", tt.name, w, h)
		}
		tt.write(&tile)
		for y := range img.H {
			for x := range img.W {
				want := bg
				for _, p := range tt.want {
					if p.x == x && p.y == y {
						want = p.c
					}
				}
				i := y*img.Stride + 4*x
				got := color.NRGBA{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}
				if got != want {
					t.Errorf("%s: pixel (%d, %d) is %v, want %v", tt.name, x, y, got, want)
				}
			}
		}
	}
}
