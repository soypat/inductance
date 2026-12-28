// Package uisoft shows kui draw lists on the software backend's screen, painted on the CPU.
//
// [Overlay] is a kui.Painter onto a rendersoft.Screen's overlay: the image the size of the
// screen that is laid over the world, so the UI stays sharp whatever resolution the world is
// painted at. It repaints only what changed and sends only those rows. On a microcontroller
// without a frame buffer there is no overlay: the game paints the list into each band after the
// world, with a kui.PainterCPU's PaintAt.
package uisoft

import (
	"image/color"

	"github.com/soypat/inductance/render/raster"
	"github.com/soypat/inductance/render/rendersoft"
	"github.com/soypat/kui"
)

// maxDamage is how many regions an Overlay repaints in one Paint. Past it, kui.Diff merges
// regions: more pixels are repainted, never fewer.
const maxDamage = 16

// Overlay is a kui.Painter onto a rendersoft.Screen's overlay, painted on the CPU. Each Paint
// repaints the regions where the list draws differently from the last one painted and sends their
// rows with Screen.Overlay. Where nothing is drawn the overlay is transparent and the world shows.
//
// Memory: an RGBA8 image the screen's size, and a copy of the last list (44 bytes per command
// and its text), both the caller's (Reset) or made once (Allocate). Paint allocates nothing.
// The zero value paints nothing until Configure and Reset.
type Overlay struct {
	screen rendersoft.Screen // HAL: where rows go.
	cpu    kui.PainterCPU    // HAL: paints regions, as kuisoft.Painter does.
	img    raster.Image      // The overlay, the screen's size.
	region raster.Image      // Part of img repainted: a field, as painters hold their target.
	prev   kui.DrawList      // Copy of the list last painted, in cmds and text.
	cmds   []kui.DrawCmd     // Memory of prev's commands.
	text   []byte            // Memory of prev's text.
	damage [maxDamage]kui.Rect
	rows   [maxDamage][2]int // Rows to send, y0 and y1.
	full   bool              // Repaint everything at the next Paint.
}

var _ kui.Painter = (*Overlay)(nil)

// Configure sets the screen the overlay is shown on and what paints it, such as a
// kuisoft.Painter with the game's faces. Both are used during Paint only. The next Paint
// repaints everything.
func (o *Overlay) Configure(s rendersoft.Screen, cpu kui.PainterCPU) {
	o.screen, o.cpu = s, cpu
	o.full = true
}

// Reset makes the overlay w by h pixels, the screen's size, painted into img, which must hold
// 4*w*h bytes. It keeps the last list painted in cmds and text: a list with more commands or
// text than they hold is always repainted whole. All three are the caller's. A nil buffer keeps
// the current one, so a resize to a size that fits needs no new memory. The next Paint repaints
// everything. It returns kui.ErrShortBuffer if img is too small, and kui.ErrInvalidConfig for a
// negative size.
func (o *Overlay) Reset(img []byte, cmds []kui.DrawCmd, text []byte, w, h int) error {
	if w < 0 || h < 0 {
		return kui.ErrInvalidConfig
	}
	if img == nil {
		img = o.img.Pix[:cap(o.img.Pix)]
	}
	if len(img) < 4*w*h {
		return kui.ErrShortBuffer
	}
	if cmds != nil {
		o.cmds = cmds
	}
	if text != nil {
		o.text = text
	}
	o.img = raster.Image{Pix: img[:4*w*h], Stride: 4 * w, W: w, H: h}
	o.prev.Reset(o.cmds[:0:cap(o.cmds)], o.text[:0:cap(o.text)])
	o.full = true
	return nil
}

// Allocate is Reset with memory made here: an image for a w by h screen, and room to keep lists
// of up to cmds commands and textBytes bytes of text. It makes new memory only for what does not
// fit the memory it has, so calling it on every resize is cheap.
func (o *Overlay) Allocate(w, h, cmds, textBytes int) error {
	var img []byte
	if cap(o.img.Pix) < 4*w*h {
		img = make([]byte, 4*w*h)
	}
	var cmdBuf []kui.DrawCmd
	if cap(o.cmds) < cmds {
		cmdBuf = make([]kui.DrawCmd, cmds)
	}
	var textBuf []byte
	if cap(o.text) < textBytes {
		textBuf = make([]byte, textBytes)
	}
	return o.Reset(img, cmdBuf, textBuf, w, h)
}

// Image returns the overlay, for screenshots and tests. It aliases the overlay's memory.
func (o *Overlay) Image() *raster.Image { return &o.img }

// Paint implements kui.Painter. It finds the regions where l draws differently from the last
// list painted, clears each to transparent, paints l in it, sends the rows they cover with the
// screen's Overlay and keeps a copy of l. A list that overflowed, or one too large for the copy,
// is repainted whole, then and at the next Paint. It returns kui.ErrInvalidConfig before
// Configure, and the screen's error if sending fails, in which case everything is repainted
// next time.
func (o *Overlay) Paint(l *kui.DrawList) error {
	if o.screen == nil || o.cpu == nil {
		return kui.ErrInvalidConfig
	}
	w, h := o.img.W, o.img.H
	if w == 0 || h == 0 {
		return nil
	}
	n := 1
	if o.full || l.Err() != nil || o.prev.Err() != nil {
		o.damage[0] = kui.Rect{W: float32(w), H: float32(h)}
	} else if n = kui.Diff(o.damage[:], &o.prev, l); n == 0 {
		return nil
	}
	nrows := 0
	for _, r := range o.damage[:n] {
		x0, y0 := max(int(r.X), 0), max(int(r.Y), 0)
		x1, y1 := min(int(r.X+r.W), w), min(int(r.Y+r.H), h)
		if x1 <= x0 || y1 <= y0 {
			continue
		}
		o.region = o.img.Sub(x0, y0, x1-x0, y1-y0)
		o.region.Fill(color.NRGBA{})
		o.cpu.PaintAt(l, &o.region, x0, y0)
		nrows = addRows(&o.rows, nrows, y0, y1)
	}
	o.full = true // Until the rows are sent and the list is kept.
	for _, rows := range o.rows[:nrows] {
		if err := o.screen.Overlay(&o.img, rows[0], rows[1]); err != nil {
			return err
		}
	}
	o.prev.CopyFrom(l) // If l does not fit, prev keeps the error and the next Paint repaints all.
	o.full = false
	return nil
}

// addRows adds the rows y0 to y1 to the n row ranges of rows, joining those they overlap or
// touch, and returns how many ranges there are. rows holds as many ranges as there are regions,
// so it never fills.
func addRows(rows *[maxDamage][2]int, n, y0, y1 int) int {
	for i := 0; i < n; i++ {
		if y0 <= rows[i][1] && rows[i][0] <= y1 {
			y0, y1 = min(y0, rows[i][0]), max(y1, rows[i][1])
			rows[i] = rows[n-1]
			n--
			i = -1 // Joined ranges may now touch others: look again.
		}
	}
	rows[n] = [2]int{y0, y1}
	return n + 1
}
