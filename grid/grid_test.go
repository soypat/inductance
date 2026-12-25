package grid

import (
	"errors"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/rng"
)

// Kinds of cell in the test maps, one character each.
const (
	floor  = iota // '.'
	wall          // '#'
	crate         // 'c': half a cell high.
	door          // 'd': stands until its gate byte opens it.
	window        // 'w': stands while it has planks.
)

// testRules returns the rules of the test maps for cells 1<<shift wide: heights scale with the
// cell, so a map answers the same at every shift, scaled.
func testRules(shift uint8) []Rule {
	return []Rule{
		floor:  {},
		wall:   {Top: Full},
		crate:  {Top: fix.Q(1) << shift / 2},
		door:   {Top: Full, Stand: WhileZero, Gate: 0},
		window: {Top: Full, Stand: WhileSet, Gate: 1},
	}
}

// world is a test map: its cells, its rules and the state its gates read.
type world struct {
	cells  Cells
	rules  Rules
	open   [8]uint8 // Gate 0: whether door i is open.
	planks [8]uint8 // Gate 1: how many planks window i has.
}

// newWorld builds a map from rows of characters, the first at y 0. Doors and windows read gate
// bytes 0, 1, 2... in the order they appear; 'x' is a kind the rules do not know.
func newWorld(t testing.TB, shift uint8, rows ...string) *world {
	t.Helper()
	w := new(world)
	if err := w.cells.Allocate(len(rows[0]), len(rows), shift, true); err != nil {
		t.Fatal(err)
	}
	var doors, windows uint8
	for y, row := range rows {
		for x, ch := range []byte(row) {
			switch ch {
			case '#':
				w.cells.Set(x, y, wall, 0)
			case 'c':
				w.cells.Set(x, y, crate, 0)
			case 'd':
				w.cells.Set(x, y, door, doors)
				doors++
			case 'w':
				w.cells.Set(x, y, window, windows)
				windows++
			case 'x':
				w.cells.Set(x, y, 200, 0) // A kind with no rule.
			}
		}
	}
	if err := w.rules.Configure(testRules(shift)); err != nil {
		t.Fatal(err)
	}
	w.rules.Attach(0, w.open[:])
	w.rules.Attach(1, w.planks[:])
	return w
}

func (w *world) query() Query { return Query{Cells: &w.cells, Rules: &w.rules} }

// randomWorld builds a wd×h map with walls and crates, each one cell in n.
func randomWorld(t testing.TB, r *rng.PCG32, shift uint8, wd, h, n int) *world {
	t.Helper()
	rows := make([]string, h)
	b := make([]byte, wd)
	for y := range rows {
		for x := range b {
			b[x] = '.'
			switch r.IntN(n) {
			case 0:
				b[x] = '#'
			case 1:
				b[x] = 'c'
			}
		}
		rows[y] = string(b)
	}
	return newWorld(t, shift, rows...)
}

// mirrored builds w's map flipped left to right.
func (w *world) mirrored(t testing.TB) *world {
	t.Helper()
	m := new(world)
	*m = *w
	wd, h, _ := w.cells.Size()
	m.cells = Cells{}
	m.cells.Allocate(wd, h, w.cells.shift, true)
	for y := range h {
		for x := range wd {
			k, g, _ := w.cells.At(x, y)
			m.cells.Set(wd-1-x, y, k, g)
		}
	}
	m.rules.Configure(testRules(w.cells.shift))
	m.rules.Attach(0, m.open[:])
	m.rules.Attach(1, m.planks[:])
	return m
}

// eighths returns n eighths of a cell 1<<shift wide.
func eighths(shift uint8, n int) fix.Q { return fix.Q(n) << shift >> 3 }

// at returns the point (x, y) in eighths of a cell.
func at(shift uint8, x, y int) fix.Vec2 {
	return fix.Vec2{X: eighths(shift, x), Y: eighths(shift, y)}
}

var (
	east  = fix.Vec2{X: fix.One}
	west  = fix.Vec2{X: -fix.One}
	south = fix.Vec2{Y: fix.One} // Toward higher rows.
	diag  = fix.Polar(fix.Deg45, fix.One)
)

func TestRules(t *testing.T) {
	for _, tc := range []struct {
		name         string
		kind, gate   uint8   // The cell's bytes.
		open, planks []uint8 // The views of gates 0 and 1: nil leaves one unattached.
		want         fix.Q
	}{
		{"floor lets everything through", floor, 0, nil, nil, 0},
		{"wall", wall, 0, nil, nil, Full},
		{"crate stands at its height", crate, 0, nil, nil, fix.One / 2},
		{"door shut", door, 0, []uint8{0}, nil, Full},
		{"door open", door, 0, []uint8{1}, nil, 0},
		{"door reads its own gate byte", door, 1, []uint8{1, 0}, nil, Full},
		{"window bare", window, 0, nil, []uint8{0}, 0},
		{"window planked", window, 0, nil, []uint8{3}, Full},
		{"kind past the table is wall", 200, 0, nil, nil, Full},
		{"gate byte past its view stands", door, 5, []uint8{1}, nil, Full},
		{"gate never attached stands", window, 0, nil, nil, Full},
	} {
		var r Rules
		if err := r.Configure(testRules(16)); err != nil {
			t.Fatal(err)
		}
		r.Attach(0, tc.open)
		r.Attach(1, tc.planks)
		if got := r.top(tc.kind, tc.gate); got != tc.want {
			t.Errorf("%s: top %v, want %v", tc.name, got, tc.want)
		}
	}
	for _, bad := range []Rule{{Gate: MaxGates}, {Stand: WhileSet + 1}} {
		var r Rules
		if err := r.Configure([]Rule{{}, bad}); !errors.Is(err, inductance.ErrConfig) {
			t.Errorf("Configure(%+v): %v, want ErrConfig", bad, err)
		}
	}
	var zero Rules
	if got := zero.top(floor, 0); got != Full {
		t.Errorf("zero Rules: top %v, want Full", got)
	}
}

func TestCellsReset(t *testing.T) {
	for _, tc := range []struct {
		name         string
		kinds, gates int // Lengths, gates -1 for none.
		w, h         int
		shift        uint8
		ok           bool
	}{
		{"fits", 6, -1, 3, 2, 16, true},
		{"with gates", 6, 6, 3, 2, 16, true},
		{"short kinds", 5, -1, 3, 2, 16, false},
		{"long kinds", 9, -1, 3, 2, 16, false},
		{"gates of another length", 6, 5, 3, 2, 16, false},
		{"no width", 0, -1, 0, 2, 16, false},
		{"negative size", 6, -1, -3, -2, 16, false},
		{"widest cell", 2, -1, 1, 2, maxShift, true},
		{"cell too wide", 2, -1, 1, 2, maxShift + 1, false},
		{"as large as rays reach", 16383, -1, 16383, 1, 16, true},
		{"larger than rays reach", 16384, -1, 16384, 1, 16, false},
	} {
		var gates []uint8
		if tc.gates >= 0 {
			gates = make([]uint8, tc.gates)
		}
		var c Cells
		err := c.Reset(make([]uint8, tc.kinds), gates, tc.w, tc.h, tc.shift)
		if (err == nil) != tc.ok || err != nil && !errors.Is(err, inductance.ErrConfig) {
			t.Errorf("%s: Reset: %v, want ok %v", tc.name, err, tc.ok)
		}
		if tc.kinds == tc.w*tc.h && tc.gates <= 0 {
			if err := c.Allocate(tc.w, tc.h, tc.shift, false); (err == nil) != tc.ok {
				t.Errorf("%s: Allocate: %v, want ok %v", tc.name, err, tc.ok)
			}
		}
	}

	var c Cells
	if err := c.Allocate(4, 4, 16, true); err != nil {
		t.Fatal(err)
	}
	c.Set(-1, 0, wall, 0) // Out of range: nothing.
	c.Set(4, 0, wall, 0)
	if allocs := testing.AllocsPerRun(10, func() {
		for i := range 16 {
			c.Set(i%4, i/4, wall, 7)
		}
		c.Allocate(2, 3, 16, true)
	}); allocs != 0 {
		t.Errorf("Allocate into its own memory: %v allocations", allocs)
	}
	for i := range 6 {
		if k, g, ok := c.At(i%2, i/2); k != 0 || g != 0 || !ok {
			t.Errorf("after Allocate: At(%d, %d) = %d, %d, %v, want a cleared cell", i%2, i/2, k, g, ok)
		}
	}
	if w, h, cell := c.Size(); w != 2 || h != 3 || cell != fix.One {
		t.Errorf("Size() = %d, %d, %v", w, h, cell)
	}
	if _, _, ok := c.At(2, 0); ok {
		t.Error("At outside the grid: ok")
	}
	// Memory the caller lent with Reset is never written by Allocate.
	buf := []uint8{wall, wall, wall, wall}
	c.Reset(buf, nil, 2, 2, 16)
	c.Allocate(2, 2, 16, false)
	c.Set(0, 0, crate, 0)
	if buf[0] != wall {
		t.Error("Allocate after Reset wrote into the caller's memory")
	}
}

// The walker visits the cells a line crosses, each next to the one before, at distances that
// never go back: the middle of the stretch of line it spends in a cell lies in that cell, and
// Restart places it as Start does.
func TestWalker(t *testing.T) {
	r := rng.New(1)
	for _, shift := range []uint8{4, 16, maxShift} {
		cell := int64(1) << shift
		// First the lines nearest the axes, which step along one axis only every few thousand cells.
		near := []fix.Angle{1, fix.Deg90 - 1, fix.Deg180 + 1, fix.Deg270 - 1, fix.Deg90}
		for i := range 2000 {
			// From 16 cells below 0 to 16 above: cells below 0 floor as those above do.
			p := fix.Vec2{X: fix.Q((int64(r.IntN(1<<20)) - 1<<19) * cell >> 15), Y: fix.Q((int64(r.IntN(1<<20)) - 1<<19) * cell >> 15)}
			dir := fix.Polar(fix.Angle(r.Uint32()), fix.One)
			if i < len(near) {
				dir = fix.Polar(near[i], fix.One)
			}
			var w Walker
			if !w.Start(p, dir, shift) {
				t.Fatalf("shift %d: Start(%v, %v) false", shift, p, dir)
			}
			var again Walker
			again.Start(fix.Vec2{X: p.X ^ 0x5a5, Y: p.Y + 77}, dir, shift)
			again.Next()
			again.Restart(p, shift)
			if again != w {
				t.Fatalf("shift %d: Restart gives %+v, Start %+v", shift, again, w)
			}
			// The line leaves its first cell as far along as fix.Q.Div says, where Div reaches.
			first := fix.Max
			for _, a := range [2]struct{ p, d fix.Q }{{p.X, dir.X}, {p.Y, dir.Y}} {
				c := int64(a.p) >> shift
				n := (c+1)<<shift - int64(a.p)
				if a.d < 0 {
					n = int64(a.p) - c<<shift
				}
				if a.d != 0 && n < int64(a.d.Abs())<<15 {
					first = min(first, fix.Q(n).Div(a.d.Abs()))
				}
			}
			if exit := w.Exit(); first < maxReach && exit != first {
				t.Fatalf("shift %d: line from %v along %v leaves its cell at %v, want %v", shift, p, dir, exit, first)
			}
			for k := range 64 {
				x, y, t0 := w.X, w.Y, w.T
				w.Next()
				if d := abs(w.X-x) + abs(w.Y-y); d != 1 || w.T < t0 {
					t.Fatalf("shift %d: from (%d, %d) at %v to (%d, %d) at %v", shift, x, y, t0, w.X, w.Y, w.T)
				}
				// Each step rounds by at most half a unit: test the stretches longer than that.
				if exit := w.Exit(); int64(exit-w.T) > int64(k)+64 && exit < maxReach {
					mid := int64(w.T) + int64(exit-w.T)/2
					mx := int64(p.X) + int64(dir.X)*mid>>fix.FracBits
					my := int64(p.Y) + int64(dir.Y)*mid>>fix.FracBits
					if int(mx>>shift) != w.X || int(my>>shift) != w.Y {
						t.Fatalf("shift %d: line from %v along %v is in (%d, %d) at %d, walker says (%d, %d)",
							shift, p, dir, mx>>shift, my>>shift, mid, w.X, w.Y)
					}
				}
			}
		}
	}

	type cell struct{ X, Y int }
	for _, tc := range []struct {
		name  string
		p     [2]int // In eighths of a cell.
		dir   fix.Vec2
		cells []cell
		ts    []int // In eighths, or nil not to check.
	}{
		{"east along a row", [2]int{4, 4}, east, []cell{{1, 0}, {2, 0}, {3, 0}}, []int{4, 12, 20}},
		{"west", [2]int{28, 4}, west, []cell{{2, 0}, {1, 0}, {0, 0}, {-1, 0}}, []int{4, 12, 20, 28}},
		{"south", [2]int{4, 4}, south, []cell{{0, 1}, {0, 2}}, []int{4, 12}},
		{"from a boundary going back", [2]int{8, 4}, west, []cell{{0, 0}, {-1, 0}}, []int{0, 8}},
		{"through corners, y first", [2]int{4, 4}, diag, []cell{{0, 1}, {1, 1}, {1, 2}, {2, 2}}, nil},
	} {
		for _, shift := range []uint8{12, 16, 20} {
			var w Walker
			w.Start(at(shift, tc.p[0], tc.p[1]), tc.dir, shift)
			for i, want := range tc.cells {
				w.Next()
				if w.X != want.X || w.Y != want.Y || tc.ts != nil && w.T != eighths(shift, tc.ts[i]) {
					t.Errorf("%s, shift %d: step %d to (%d, %d) at %v, want %v", tc.name, shift, i, w.X, w.Y, w.T, want)
				}
			}
		}
	}

	var w Walker
	if w.Start(at(16, 4, 4), fix.Vec2{}, 16) {
		t.Error("Start along zero: true")
	}
	w.Start(at(16, 4, 4), diag, 16)
	moved := w
	moved.Rebase(-3, 2)
	w.Next()
	moved.Next()
	if moved.X != w.X-3 || moved.Y != w.Y+2 || moved.T != w.T {
		t.Errorf("rebased walker at (%d, %d) %v, want (%d, %d) %v", moved.X, moved.Y, moved.T, w.X-3, w.Y+2, w.T)
	}
}

func abs(a int) int { return max(a, -a) }

// A ray marched through two grids side by side, crossing from one into the other, ends where it
// ends in one grid holding both; a body overlaps a cell of either, or enters one, exactly when it
// does in the whole. A streamed world of chunks rests on this.
func TestComposes(t *testing.T) {
	const shift = 16
	r := rng.New(2)
	var whole, left, right Cells
	whole.Allocate(64, 32, shift, false)
	left.Allocate(32, 32, shift, false)
	right.Allocate(32, 32, shift, false)
	for y := range 32 {
		for x := range 64 {
			k := uint8(floor)
			switch r.IntN(8) {
			case 0:
				k = wall
			case 1:
				k = crate
			}
			whole.Set(x, y, k, 0)
			left.Set(x, y, k, 0)
			right.Set(x-32, y, k, 0)
		}
	}
	var rules Rules
	rules.Configure(testRules(shift))
	split := fix.Vec2{X: 32 << shift}
	for range 5000 {
		p := fix.Vec2{X: fix.Q(r.IntN(32 << shift)), Y: fix.Q(r.IntN(32 << shift))}
		dir := fix.Polar(fix.Angle(r.Uint32()), fix.One)
		h := fix.Q(r.IntN(1 << 16))
		slope := fix.Q(r.IntN(1<<16)) - fix.One/2
		limit := fix.Q(r.IntN(96 << shift))
		var a, b Walker
		a.Start(p, dir, shift)
		b = a
		wantT, wantE := whole.march(&rules, &a, h, slope, limit, false)
		gotT, gotE := left.march(&rules, &b, h, slope, limit, false)
		if gotE == out && b.X == 32 {
			b.Rebase(-32, 0)
			gotT, gotE = right.march(&rules, &b, h, slope, limit, true)
			b.Rebase(32, 0)
		}
		if gotT != wantT || gotE != wantE || b.X != a.X || b.Y != a.Y {
			t.Fatalf("ray from %v along %v: composed %v %v at (%d, %d), whole %v %v at (%d, %d)",
				p, dir, gotT, gotE, b.X, b.Y, wantT, wantE, a.X, a.Y)
		}

		s := Body{Half: fix.Vec2{X: fix.Q(r.IntN(3<<shift)) &^ 0xfff, Y: fix.Q(r.IntN(3<<shift)) &^ 0xfff}, Round: fix.Q(r.IntN(2<<shift)) &^ 0xfff}.shape()
		q := fix.Vec2{X: fix.Q(r.IntN(64<<shift)) &^ 0xfff, Y: fix.Q(r.IntN(32<<shift)) &^ 0xfff}
		want := whole.overlaps(&rules, q, s, false)
		got := left.overlaps(&rules, q, s, false) || right.overlaps(&rules, q.Sub(split), s, false)
		if got != want {
			t.Fatalf("body %+v at %v: composed overlaps %v, whole %v", s, q, got, want)
		}
		to := q
		if r.IntN(2) == 0 {
			to.X += fix.Q(r.IntN(1<<16)) - fix.One/2
		} else {
			to.Y += fix.Q(r.IntN(1<<16)) - fix.One/2
		}
		want = whole.enters(&rules, q, to, s, false)
		got = left.enters(&rules, q, to, s, false) || right.enters(&rules, q.Sub(split), to.Sub(split), s, false)
		if got != want {
			t.Fatalf("body %+v from %v to %v: composed enters %v, whole %v", s, q, to, got, want)
		}
	}
}
