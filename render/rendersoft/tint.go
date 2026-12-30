package rendersoft

import (
	"image/color"

	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
)

// Tint is what a light leaves of each value of red, green and blue: the material of the software
// backend. One mesh serves every light that its instances stand in, without copies of its colours.
// 768 bytes. The zero value is black.
type Tint [3][256]uint8

// Set makes t multiply each channel by r, g and b, up to full. Below zero they count as zero.
func (t *Tint) Set(r, g, b float32) {
	for i, k := range [3]float32{r, g, b} {
		for v := range t[i] {
			t[i][v] = uint8(min(max(k*float32(v)+0.5, 0), 255))
		}
	}
}

// Of returns c under t. Alpha stays.
func (t *Tint) Of(c color.NRGBA) color.NRGBA {
	return color.NRGBA{R: t[0][c.R], G: t[1][c.G], B: t[2][c.B], A: c.A}
}

// apply tints the colours of a triangle.
func (t *Tint) apply(tri *raster.Triangle) {
	if !tri.Smooth {
		tri.Color = t.Of(tri.Color)
		return
	}
	for i := range tri.V {
		tri.V[i].Color = t.Of(tri.V[i].Color)
	}
}

// SetTints gives s its materials: Submit draws an item of material n under tints[n-1], and one of
// material 0 as its mesh is. The slice stays the caller's, who may change its tints between calls of
// Submit. A material beyond them panics. With nil, as after Configure, materials are ignored.
func (s *Stage) SetTints(tints []Tint) { s.tints = tints }

// SetTints is [Stage.SetTints] for every worker.
func (s *Stages) SetTints(tints []Tint) {
	for i := range s.stages {
		s.stages[i].SetTints(tints)
	}
}

// tintOf returns the tint of a material, or nil for none.
func (s *Stage) tintOf(m render.MaterialID) *Tint {
	if m == 0 || s.tints == nil {
		return nil
	}
	return &s.tints[m-1]
}
