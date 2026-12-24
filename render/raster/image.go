package raster

import "image/color"

// Image is an RGBA8 framebuffer: 4 bytes per pixel in R, G, B, A order, rows Stride bytes
// apart. It implements [Target]. The caller owns Pix.
type Image struct {
	Pix    []byte
	Stride int // Bytes from one row to the next.
	W, H   int
}

// NewImage allocates a w by h image.
func NewImage(w, h int) Image {
	return Image{Pix: make([]byte, 4*w*h), Stride: 4 * w, W: w, H: h}
}

// Sub returns the w by h pixels of m whose top left corner is at (x, y), sharing m's pixels: a
// band or tile to rasterize into. The region must lie within m.
func (m *Image) Sub(x, y, w, h int) Image {
	if x < 0 || y < 0 || w < 0 || h < 0 || x+w > m.W || y+h > m.H {
		panic("raster: sub image outside image")
	}
	return Image{Pix: m.Pix[y*m.Stride+4*x:], Stride: m.Stride, W: w, H: h}
}

// Fill sets every pixel of m to c.
func (m *Image) Fill(c color.NRGBA) {
	for y := range m.H {
		row := m.Pix[y*m.Stride : y*m.Stride+4*m.W]
		for i := 0; i < len(row); i += 4 {
			row[i], row[i+1], row[i+2], row[i+3] = c.R, c.G, c.B, c.A
		}
	}
}

// Size implements [Target].
func (m *Image) Size() (w, h int) { return m.W, m.H }

// Span implements [Target].
func (m *Image) Span(y, x int, cov []uint8, c color.NRGBA) {
	px := m.Pix[y*m.Stride+4*x : y*m.Stride+4*(x+len(cov))]
	for i, cv := range cov {
		over(px[4*i:4*i+4], c.R, c.G, c.B, mul8(c.A, cv))
	}
}

// Pixels implements [Target].
func (m *Image) Pixels(y, x int, rgba []byte) {
	n := len(rgba) / 4
	px := m.Pix[y*m.Stride+4*x : y*m.Stride+4*(x+n)]
	for i := 0; i < 4*n; i += 4 {
		over(px[i:i+4], rgba[i], rgba[i+1], rgba[i+2], rgba[i+3])
	}
}

// over composites the colour r, g, b with alpha a over the pixel d. The rasterizer only draws
// opaque pixels, which are stored as they are.
func over(d []byte, r, g, b, a uint8) {
	switch a {
	case 255:
		d[0], d[1], d[2], d[3] = r, g, b, 255
	case 0:
	default:
		d[0] = mix8(d[0], r, a)
		d[1] = mix8(d[1], g, a)
		d[2] = mix8(d[2], b, a)
		d[3] = a + mul8(d[3], 255-a)
	}
}

// mul8 returns a·b/255, rounded.
func mul8(a, b uint8) uint8 { return uint8((uint32(a)*uint32(b) + 127) / 255) }

// mix8 returns d moved a fraction a/255 of the way to s, rounded.
func mix8(d, s, a uint8) uint8 {
	return uint8((uint32(s)*uint32(a) + uint32(d)*uint32(255-a) + 127) / 255)
}
