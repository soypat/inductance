package uisoft

import (
	"cmp"
	"errors"
	"math/rand/v2"
	"runtime"
	"strconv"
	"testing"

	"github.com/soypat/inductance/internal/cycles"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
	"github.com/soypat/kui"
	"github.com/soypat/kui/kui2go"
	"github.com/soypat/kui/kui2go/kuisoft"
)

// screen is a rendersoft.Screen that keeps the rows it is sent, to check that they are all
// the rows that changed.
type screen struct {
	shown raster.Image // The overlay as the screen has it.
	rows  int          // Rows sent since the last check.
	err   error        // Returned by Overlay when set.
}

func (s *screen) Resize(w, h int) error {
	s.shown = raster.NewImage(w, h)
	return nil
}
func (s *screen) Size() (w, h int) { return s.shown.W, s.shown.H }
func (s *screen) Overlay(img *raster.Image, y0, y1 int) error {
	if s.err != nil {
		return s.err
	}
	copy(s.shown.Pix[y0*s.shown.Stride:y1*s.shown.Stride], img.Pix[y0*img.Stride:])
	s.rows += y1 - y0
	return nil
}
func (s *screen) Present(*raster.Image, render.Compose) error { return nil }

// face has glyphs of size/2 by size pixels, half covered, advancing size/2+1.
type face struct{ buf [32 * 64]byte }

func (f *face) Metrics(size uint16) (ascent, lineHeight int) { return int(size) * 3 / 4, int(size) }
func (f *face) Glyph(size uint16, r rune) (mask []byte, w, h, dx, dy, advance int, ok bool) {
	w, h = int(size)/2, int(size)
	for i := range f.buf[:w*h] {
		f.buf[i] = 128
	}
	return f.buf[:w*h], w, h, 0, -int(size) * 3 / 4, w + 1, true
}
func (f *face) Advances([]float32, uint16, string) (width, runes int) { panic("unused") }

// hud is a UI of a few commands, most kept from frame to frame, as a game's HUD.
type hud struct {
	items [12]struct {
		op    kui.DrawOp
		r     kui.Rect
		c     kui.Color
		text  string
		hide  bool
		clips bool // Drawn within a clip of its own rectangle.
	}
}

func (u *hud) randomize(rng *rand.Rand, w, h int) {
	for i := range u.items {
		u.change(rng, i, w, h)
	}
}

// change gives item i a new look.
func (u *hud) change(rng *rand.Rand, i, w, h int) {
	it := &u.items[i]
	it.op = []kui.DrawOp{kui.DrawRect, kui.DrawBorder, kui.DrawText, kui.DrawCircle, kui.DrawLine}[rng.IntN(5)]
	it.r = kui.Rect{X: rng.Float32()*float32(w) - 4, Y: rng.Float32()*float32(h) - 4, W: rng.Float32() * 30, H: rng.Float32() * 20}
	it.c = kui.RGBA(uint8(rng.Uint32()), uint8(rng.Uint32()), uint8(rng.Uint32()), uint8(64+rng.IntN(192)))
	it.text = []string{"7", "42", "100", "ammo"}[rng.IntN(4)]
	it.hide = rng.IntN(6) == 0
	it.clips = rng.IntN(4) == 0
}

func (u *hud) paint(l *kui.DrawList) {
	l.Clear()
	for _, it := range u.items {
		if it.hide {
			continue
		}
		if it.clips {
			l.PushClip(0, it.r)
		}
		switch it.op {
		case kui.DrawRect:
			l.Rect(0, it.r, it.c, kui.Radius(3))
		case kui.DrawBorder:
			l.Border(0, it.r, it.c, kui.DrawBorders{Left: 1, Right: 2, Top: 1, Bottom: 2}, kui.DrawRadii{})
		case kui.DrawText:
			l.Text(0, it.r, it.c, it.text, 0, 13, 0, 0)
		case kui.DrawCircle:
			l.Circle(0, it.r.Min(), it.r.W/3, it.c)
		case kui.DrawLine:
			l.Line(0, it.r.Min(), it.r.Max(), 2, it.c)
		}
		if it.clips {
			l.PopClip(0)
		}
	}
}

func newList(cmds int) *kui.DrawList {
	var l kui.DrawList
	l.Reset(make([]kui.DrawCmd, cmds), make([]byte, 16*cmds))
	return &l
}

// TestOverlay paints changing HUDs through an Overlay and checks after every Paint that the
// overlay, and what the screen was sent of it, equal the list painted from scratch.
func TestOverlay(t *testing.T) {
	const w, h = 96, 64
	cpu := &kuisoft.Painter{Faces: kui2go.TextFaces{&face{}}}
	tests := []struct {
		name    string
		keep    int  // Commands the overlay keeps of the last list.
		room    int  // Commands the list holds; 0 for 64.
		resize  bool // Change the screen's size halfway.
		swap    bool // Show on another screen halfway.
		changes int  // Items changed per frame.
		whole   bool // Every frame must be sent whole.
	}{
		{name: "one change a frame", keep: 64, changes: 1},
		{name: "many changes a frame", keep: 64, changes: 5},
		{name: "unchanged", keep: 64},
		{name: "list larger than the copy", keep: 4, changes: 1, whole: true},
		{name: "list overflowed", keep: 64, room: 4, changes: 1, whole: true},
		{name: "resized", keep: 64, changes: 1, resize: true},
		{name: "another screen", keep: 64, changes: 1, swap: true},
	}
	for _, tt := range tests {
		rng := rand.New(rand.NewPCG(1, uint64(len(tt.name))))
		var (
			s    screen
			o    Overlay
			u    hud
			want raster.Image
		)
		ww, hh := w, h
		s.Resize(ww, hh)
		o.Configure(&s, cpu)
		if err := o.Allocate(ww, hh, tt.keep, 16*tt.keep); err != nil {
			t.Fatal(err)
		}
		u.randomize(rng, w, h)
		l := newList(cmp.Or(tt.room, 64))
		var sent int
		for frame := range 40 {
			if tt.resize && frame == 20 {
				ww, hh = w-17, h+9
				s.Resize(ww, hh)
				if err := o.Allocate(ww, hh, tt.keep, 16*tt.keep); err != nil {
					t.Fatal(err)
				}
			}
			if tt.swap && frame == 20 {
				s = screen{}
				s.Resize(ww, hh)
				o.Configure(&s, cpu)
			}
			for range tt.changes {
				u.change(rng, rng.IntN(len(u.items)), ww, hh)
			}
			u.paint(l)
			s.rows = 0
			if err := o.Paint(l); err != nil {
				t.Fatalf("%s: frame %d: %v", tt.name, frame, err)
			}
			want = raster.NewImage(ww, hh)
			cpu.PaintAt(l, &want, 0, 0)
			if string(o.Image().Pix) != string(want.Pix) {
				t.Fatalf("%s: frame %d: overlay differs from the list painted whole", tt.name, frame)
			}
			if string(s.shown.Pix) != string(want.Pix) {
				t.Fatalf("%s: frame %d: screen differs: a changed row was not sent", tt.name, frame)
			}
			if s.rows > hh {
				t.Fatalf("%s: frame %d: sent %d rows of %d: some twice", tt.name, frame, s.rows, hh)
			}
			if tt.whole && s.rows != hh {
				t.Fatalf("%s: frame %d: sent %d rows, want all %d", tt.name, frame, s.rows, hh)
			}
			if frame > 0 && !tt.resize && !tt.swap {
				sent += s.rows
			}
		}
		switch {
		case tt.changes == 0 && sent != 0:
			t.Errorf("%s: sent %d rows of an unchanged list", tt.name, sent)
		case tt.changes == 1 && !tt.whole && sent >= 39*h/2:
			t.Errorf("%s: sent %d rows in 39 frames: not repainting only what changed", tt.name, sent)
		}
	}
}

func TestOverlayErrors(t *testing.T) {
	var o Overlay
	l := newList(8)
	if err := o.Paint(l); err != kui.ErrInvalidConfig {
		t.Errorf("Paint before Configure: got %v, want %v", err, kui.ErrInvalidConfig)
	}
	if err := o.Reset(make([]byte, 4*2*2-1), nil, nil, 2, 2); err != kui.ErrShortBuffer {
		t.Errorf("Reset with a short image: got %v, want %v", err, kui.ErrShortBuffer)
	}
	if err := o.Reset(nil, nil, nil, -1, 2); err != kui.ErrInvalidConfig {
		t.Errorf("Reset with a negative size: got %v, want %v", err, kui.ErrInvalidConfig)
	}

	// A screen that fails is sent everything once it works again.
	var s screen
	s.Resize(16, 8)
	o.Configure(&s, &kuisoft.Painter{})
	if err := o.Allocate(16, 8, 8, 64); err != nil {
		t.Fatal(err)
	}
	l.Rect(0, kui.Rect{W: 4, H: 4}, kui.RGB(1, 2, 3), kui.DrawRadii{})
	o.Paint(l)
	s.err = errors.New("lost")
	l.Clear()
	l.Rect(0, kui.Rect{W: 4, H: 2}, kui.RGB(1, 2, 3), kui.DrawRadii{})
	if err := o.Paint(l); err != s.err {
		t.Errorf("Paint onto a failing screen: got %v, want %v", err, s.err)
	}
	s.err, s.rows = nil, 0
	if err := o.Paint(l); err != nil || s.rows != 8 {
		t.Errorf("Paint after a failure: sent %d rows, err %v; want all 8, nil", s.rows, err)
	}

	// Reset to a smaller size reuses the memory it has.
	if err := o.Reset(nil, nil, nil, 4, 4); err != nil {
		t.Errorf("Reset smaller with nil buffers: %v", err)
	}
}

func TestOverlayAllocs(t *testing.T) {
	var (
		s screen
		o Overlay
		u hud
	)
	s.Resize(96, 64)
	o.Configure(&s, &kuisoft.Painter{Faces: kui2go.TextFaces{&face{}}})
	o.Allocate(96, 64, 64, 1024)
	rng := rand.New(rand.NewPCG(2, 3))
	u.randomize(rng, 96, 64)
	l := newList(64)
	if allocs := testing.AllocsPerRun(20, func() {
		u.change(rng, rng.IntN(len(u.items)), 96, 64)
		u.paint(l)
		o.Paint(l)
	}); allocs != 0 {
		t.Errorf("Paint allocates %v times", allocs)
	}
}

// BenchmarkOverlay paints a HUD shaped as zombies' at 1920x1080: 40 lines of 24 letters 26
// pixels high, 6 bars and a crosshair, in which one number changes every frame. It compares
// repainting what changed with repainting everything, as a HUD drawn by hand each frame does.
func BenchmarkOverlay(b *testing.B) {
	const w, h = 1920, 1080
	cpu := &kuisoft.Painter{Faces: kui2go.TextFaces{&face{}}}
	white := kui.RGB(230, 230, 230)
	var ammo [8]byte
	build := func(l *kui.DrawList, n int) {
		l.Clear()
		for i := range 40 {
			l.Text(0, kui.Rect{X: 40, Y: float32(40 + 26*i), W: 24 * 14, H: 26}, white, "LA PUNA ESTA TRANQUILA..", 0, 26, 0, 0)
		}
		for i := range 6 {
			l.Rect(0, kui.Rect{X: 1500, Y: float32(900 + 24*i), W: 300, H: 16}, kui.RGBA(200, 40, 40, 200), kui.Radius(4))
		}
		l.Line(0, kui.Point{X: 950, Y: 540}, kui.Point{X: 970, Y: 540}, 2, white)
		l.Line(0, kui.Point{X: 960, Y: 530}, kui.Point{X: 960, Y: 550}, 2, white)
		l.Text(0, kui.Rect{X: 1700, Y: 1040, W: 100, H: 26}, white, string(strconv.AppendInt(ammo[:0], int64(n%30), 10)), 0, 26, 0, 0)
	}
	for _, tt := range []struct {
		name  string
		whole bool
	}{{"one number changes", false}, {"everything repainted", true}} {
		b.Run(tt.name, func(b *testing.B) {
			var (
				s screen
				o Overlay
			)
			s.Resize(w, h)
			o.Configure(&s, cpu)
			o.Allocate(w, h, 64, 2048)
			l := newList(64)
			build(l, 0)
			o.Paint(l)
			n := 0
			report := countCycles(b)
			for b.Loop() {
				n++
				build(l, n)
				if tt.whole {
					o.Configure(&s, cpu)
				}
				o.Paint(l)
			}
			report()
			b.ReportMetric(float64(s.rows)/float64(b.N), "rows/op")
		})
	}
}

// countCycles counts the user-space cycles and instructions of a benchmark's loop where the
// system offers counters (internal/cycles) and reports them per op.
func countCycles(b *testing.B) (report func()) {
	runtime.LockOSThread()
	var c cycles.Counter
	if c.Open(false) != nil {
		runtime.UnlockOSThread()
		return func() {}
	}
	return func() {
		n, err := c.Read()
		c.Close()
		runtime.UnlockOSThread()
		if err == nil {
			b.ReportMetric(float64(n.Cycles)/float64(b.N), "cycles/op")
			b.ReportMetric(float64(n.Instructions)/float64(b.N), "instr/op")
		}
	}
}
