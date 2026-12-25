package grid

import (
	"testing"

	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/rng"
)

// Rays stop at walls, at crates they pass below, at shut doors and planked windows, at the edge
// and at their limit, the same at every cell size, scaled.
func TestRay(t *testing.T) {
	for _, tc := range []struct {
		name      string
		rows      []string
		p         [2]int // Distances and heights in eighths of a cell.
		dir       fix.Vec2
		h         int
		slope     fix.Q
		limit     int
		setup     func(w *world)
		want, tol int
	}{
		{name: "a wall", rows: []string{"...#"}, p: [2]int{4, 4}, dir: east, limit: 64, want: 20},
		{name: "over a crate", rows: []string{"..c.#"}, p: [2]int{4, 4}, dir: east, h: 6, limit: 64, want: 28},
		{name: "under the top of a crate", rows: []string{"..c.#"}, p: [2]int{4, 4}, dir: east, h: 2, limit: 64, want: 12},
		{name: "climbing over a crate", rows: []string{"..c.#"}, p: [2]int{4, 4}, dir: east, slope: fix.One / 2, limit: 64, want: 28},
		{name: "falling into a crate", rows: []string{"..c.#"}, p: [2]int{4, 4}, dir: east, h: 8, slope: -fix.One / 4, limit: 64, want: 12},
		{name: "the edge", rows: []string{"...."}, p: [2]int{4, 4}, dir: east, limit: 64, want: 28},
		{name: "from outside, across the whole grid", rows: []string{"....", "....", "....", "...."}, p: [2]int{-1, 1}, dir: diag, limit: 64,
			want: 44, tol: 1},
		{name: "the limit", rows: []string{"...."}, p: [2]int{4, 4}, dir: east, limit: 10, want: 10},
		{name: "a negative limit", rows: []string{"...."}, p: [2]int{4, 4}, dir: east, limit: -8, want: 0},
		{name: "down a column", rows: []string{".", ".", "#"}, p: [2]int{4, 4}, dir: south, limit: 64, want: 12},
		{name: "backwards", rows: []string{"#..."}, p: [2]int{28, 4}, dir: west, limit: 64, want: 20},
		{name: "a corner between two walls", rows: []string{".#", "#."}, p: [2]int{4, 4}, dir: diag, limit: 64, want: 6, tol: 1},
		{name: "along zero", rows: []string{"...."}, p: [2]int{4, 4}, limit: 64, want: 64},
		{name: "a shut door", rows: []string{"..d.#"}, p: [2]int{4, 4}, dir: east, limit: 64, want: 12},
		{name: "an open door", rows: []string{"..d.#"}, p: [2]int{4, 4}, dir: east, limit: 64, want: 28,
			setup: func(w *world) { w.open[0] = 1 }},
		{name: "the second door reads its own gate byte", rows: []string{"d.d.#"}, p: [2]int{4, 4}, dir: east, limit: 64, want: 12,
			setup: func(w *world) { w.open[0] = 1 }},
		{name: "a kind with no rule", rows: []string{"...x"}, p: [2]int{4, 4}, dir: east, limit: 64, want: 20},
		{name: "a planked window", rows: []string{"..w.#"}, p: [2]int{4, 4}, dir: east, limit: 64, want: 12,
			setup: func(w *world) { w.planks[0] = 2 }},
		{name: "a bare window", rows: []string{"..w.#"}, p: [2]int{4, 4}, dir: east, limit: 64, want: 28},
		{name: "out of the crate it starts in", rows: []string{"c..#"}, p: [2]int{4, 4}, dir: east, limit: 64, want: 20},
	} {
		for _, shift := range []uint8{12, 16, 20} {
			w := newWorld(t, shift, tc.rows...)
			if tc.setup != nil {
				tc.setup(w)
			}
			got := w.query().Ray(at(shift, tc.p[0], tc.p[1]), tc.dir, eighths(shift, tc.h), tc.slope, eighths(shift, tc.limit))
			if d := got - eighths(shift, tc.want); max(d, -d) > eighths(shift, tc.tol) {
				t.Errorf("%s, shift %d: %v, want %v", tc.name, shift, got, eighths(shift, tc.want))
			}
		}
	}
}

// A ray at ground height passes through no cell that stands before it stops, whatever its angle.
func TestRayPassesNothing(t *testing.T) {
	const shift = 16
	const cell = 1 << shift
	r := rng.New(3)
	w := randomWorld(t, &r, shift, 40, 30, 10)
	q := w.query()
	for range 3000 {
		p := fix.Vec2{X: fix.Q(r.IntN(40 * cell)), Y: fix.Q(r.IntN(30 * cell))}
		dir := fix.Polar(fix.Angle(r.Uint32()), fix.One)
		got := q.Ray(p, dir, 0, 0, 64*cell)
		x0, y0 := q.Cells.Cell(p)
		for s := int64(0); s < int64(got)-cell/64; s += cell / 32 {
			px, py := int64(p.X)+int64(dir.X)*s>>fix.FracBits, int64(p.Y)+int64(dir.Y)*s>>fix.FracBits
			if px&(cell-1) < 4 || px&(cell-1) > cell-4 || py&(cell-1) < 4 || py&(cell-1) > cell-4 {
				continue // Too near a boundary for the rounding of this sample.
			}
			x, y := int(px>>shift), int(py>>shift)
			if x == x0 && y == y0 {
				continue
			}
			if top := q.Top(x, y); top != 0 {
				t.Fatalf("ray from %v along %v stops at %v but passes cell (%d, %d) of top %v at %d", p, dir, got, x, y, top, s)
			}
		}
	}
}

// A body that starts where it fits always ends where it fits, and moves along an axis exactly
// when it would fit there, by its move clamped under a cell.
func TestSlideStaysOut(t *testing.T) {
	const shift = 16
	const cell = 1 << shift
	r := rng.New(4)
	w := randomWorld(t, &r, shift, 24, 24, 20)
	q := w.query()
	for _, tc := range []struct {
		name string
		b    Body
	}{
		{"box", Body{Half: fix.Vec2{X: fix.Ratio(3, 10), Y: fix.Ratio(3, 10)}}},
		{"rectangle", Body{Half: fix.Vec2{X: fix.Ratio(8, 10), Y: fix.Ratio(1, 4)}}},
		{"circle", Body{Half: fix.Vec2{X: fix.Ratio(4, 10), Y: fix.Ratio(4, 10)}, Round: fix.Ratio(4, 10)}},
		{"stadium", Body{Half: fix.Vec2{X: fix.Ratio(9, 10), Y: fix.Ratio(3, 10)}, Round: fix.Ratio(3, 10)}},
		{"wider than a cell", Body{Half: fix.Vec2{X: fix.Ratio(14, 10), Y: fix.Ratio(11, 10)}, Round: fix.Ratio(2, 10)}},
		{"circle wider than a cell", Body{Half: fix.Vec2{X: fix.Ratio(16, 10), Y: fix.Ratio(16, 10)}, Round: fix.Ratio(16, 10)}},
	} {
		var p fix.Vec2
		for range 1000 {
			// On a lattice of eighths, so sides often lie on boundaries.
			p = fix.Vec2{X: fix.Q(r.IntN(24*8)) * cell / 8, Y: fix.Q(r.IntN(24*8)) * cell / 8}
			if q.Fits(p, tc.b) {
				break
			}
		}
		if !q.Fits(p, tc.b) {
			t.Fatalf("%s: no place to start", tc.name)
		}
		for range 300 {
			d := fix.Vec2{X: fix.Q(r.IntN(6*8)-3*8) * cell / 8, Y: fix.Q(r.IntN(6*8)-3*8) * cell / 8}
			if r.IntN(4) == 0 {
				d.X += fix.Q(r.IntN(cell)) // Off the lattice now and then.
			}
			got := q.Slide(p, d, tc.b)
			want := p
			if tx := (fix.Vec2{X: p.X + min(max(d.X, 1-cell), cell-1), Y: p.Y}); d.X != 0 && q.Fits(tx, tc.b) {
				want = tx
			}
			if ty := (fix.Vec2{X: want.X, Y: p.Y + min(max(d.Y, 1-cell), cell-1)}); d.Y != 0 && q.Fits(ty, tc.b) {
				want = ty
			}
			if got != want || !q.Fits(got, tc.b) {
				t.Fatalf("%s: from %v by %v to %v, want %v", tc.name, p, d, got, want)
			}
			p = got
		}
	}
}

// A body caught in a wall, as by a map changed under it, moves out of it but no deeper, one flush
// with a wall slides along it on either side, and a round body wider than a cell stops where its
// side, not its leading edge, comes to a wall.
func TestSlide(t *testing.T) {
	const shift = 16
	sixteenths := func(n int) fix.Q { return fix.Q(n) << shift >> 4 }
	box := func(n int) Body { return Body{Half: fix.Vec2{X: sixteenths(n), Y: sixteenths(n)}} }
	circle := func(n int) Body { b := box(n); b.Round = b.Half.X; return b }
	for _, tc := range []struct {
		name       string
		rows       []string
		b          Body
		p, d, want [2]int // In sixteenths of a cell.
	}{
		{"caught in a wall moves out", []string{"#.."}, box(6), [2]int{20, 8}, [2]int{4, 0}, [2]int{24, 8}},
		{"caught in a wall goes no deeper", []string{"#.."}, box(6), [2]int{20, 8}, [2]int{-2, 0}, [2]int{20, 8}},
		{"caught in a wall edges out", []string{"#..", "#..", "#.."}, box(8), [2]int{20, 24}, [2]int{2, 0}, [2]int{22, 24}},
		{"caught in a wall cannot slide into more of it", []string{"#..", "#..", "#..", "#.."}, box(8), [2]int{20, 24}, [2]int{0, 8}, [2]int{20, 24}},
		{"flush on its left", []string{"#..", "#..", "#.."}, box(8), [2]int{24, 12}, [2]int{0, 8}, [2]int{24, 20}},
		{"flush on its right", []string{"..#", "..#", "..#"}, box(8), [2]int{24, 12}, [2]int{0, 8}, [2]int{24, 20}},
		{"into a corner", []string{"###", "#..", "#.."}, box(4), [2]int{22, 22}, [2]int{-4, -4}, [2]int{22, 22}},
		{"along a wall", []string{"###", "#..", "#.."}, box(4), [2]int{24, 22}, [2]int{4, -4}, [2]int{28, 22}},
		// Its side comes within 13/16 of the wall cell's corner, behind its leading edge.
		{"a big circle's side", []string{"....#...", "........", "........", "........", "........"}, circle(26),
			[2]int{56, 41}, [2]int{2, 0}, [2]int{56, 41}},
		{"a big circle short of it", []string{"....#...", "........", "........", "........", "........"}, circle(26),
			[2]int{56, 42}, [2]int{2, 0}, [2]int{58, 42}},
	} {
		w := newWorld(t, shift, tc.rows...)
		pos := func(v [2]int) fix.Vec2 { return fix.Vec2{X: sixteenths(v[0]), Y: sixteenths(v[1])} }
		if got, want := w.query().Slide(pos(tc.p), pos(tc.d), tc.b), pos(tc.want); got != want {
			t.Errorf("%s: at %v, want %v", tc.name, got, want)
		}
	}
}

// Bodies fit by their shape: a circle clears a corner a box catches, a rectangle fits a corridor
// one way round, and a body as wide as a corridor fits it flush.
func TestFits(t *testing.T) {
	const shift = 16
	q := func(num, den int32) fix.Q { return fix.Ratio(num, den) }
	corner := []string{"...", ".#.", "..."}
	corridor := []string{"#.#", "#.#", "#.#"}
	for _, tc := range []struct {
		name  string
		rows  []string
		p     fix.Vec2
		b     Body
		setup func(w *world)
		want  bool
	}{
		{"a box catches a corner", corner, fix.Vec2{X: q(3, 4), Y: q(3, 4)}, Body{Half: fix.Vec2{X: q(3, 10), Y: q(3, 10)}}, nil, false},
		{"a circle clears it", corner, fix.Vec2{X: q(3, 4), Y: q(3, 4)}, Body{Half: fix.Vec2{X: q(3, 10), Y: q(3, 10)}, Round: q(3, 10)}, nil, true},
		{"a stadium clears it with its round end", corner, fix.Vec2{X: q(3, 4), Y: q(1, 2)}, Body{Half: fix.Vec2{X: q(3, 10), Y: q(1, 2)}, Round: q(3, 10)}, nil, true},
		{"along a corridor", corridor, fix.Vec2{X: q(3, 2), Y: q(3, 2)}, Body{Half: fix.Vec2{X: q(4, 10), Y: q(12, 10)}}, nil, true},
		{"across it", corridor, fix.Vec2{X: q(3, 2), Y: q(3, 2)}, Body{Half: fix.Vec2{X: q(12, 10), Y: q(4, 10)}}, nil, false},
		{"as wide as it, flush", corridor, fix.Vec2{X: q(3, 2), Y: q(3, 2)}, Body{Half: fix.Vec2{X: q(1, 2), Y: q(1, 2)}}, nil, true},
		{"a unit wider", corridor, fix.Vec2{X: q(3, 2), Y: q(3, 2)}, Body{Half: fix.Vec2{X: q(1, 2) + 1, Y: q(1, 2)}}, nil, false},
		{"past the edge", []string{"..."}, fix.Vec2{X: q(1, 5), Y: q(1, 2)}, Body{Half: fix.Vec2{X: q(1, 4), Y: q(1, 4)}}, nil, false},
		{"a crate", []string{"c"}, fix.Vec2{X: q(1, 2), Y: q(1, 2)}, Body{Half: fix.Vec2{X: q(1, 4), Y: q(1, 4)}}, nil, false},
		{"a shut door", []string{"d"}, fix.Vec2{X: q(1, 2), Y: q(1, 2)}, Body{Half: fix.Vec2{X: q(1, 4), Y: q(1, 4)}}, nil, false},
		{"an open door", []string{"d"}, fix.Vec2{X: q(1, 2), Y: q(1, 2)}, Body{Half: fix.Vec2{X: q(1, 4), Y: q(1, 4)}},
			func(w *world) { w.open[0] = 1 }, true},
		{"a circle touching a corner at one point", []string{"....", "....", "..#.", "...."}, fix.Vec2{X: q(13, 8), Y: q(12, 8)},
			Body{Half: fix.Vec2{X: q(5, 8), Y: q(5, 8)}, Round: q(5, 8)}, nil, true},
		{"a Round past its halves is theirs", []string{".#"}, fix.Vec2{X: q(141, 200), Y: q(1, 2)},
			Body{Half: fix.Vec2{X: q(3, 10), Y: q(3, 10)}, Round: q(9, 10)}, nil, false},
		{"a point before a wall", []string{".#"}, fix.Vec2{X: fix.One - 1, Y: q(1, 2)}, Body{}, nil, true},
		{"a point on a wall's boundary", []string{".#"}, fix.Vec2{X: fix.One, Y: q(1, 2)}, Body{}, nil, false},
	} {
		w := newWorld(t, shift, tc.rows...)
		if tc.setup != nil {
			tc.setup(w)
		}
		if got := w.query().Fits(tc.p, tc.b); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Fits agrees with the body's outline: no point inside a body that fits lies in a cell that
// stands or outside the grid, and a body that, grown by a sixteenth of a cell, has no such point
// on or inside its outline, fits.
func TestFitsExact(t *testing.T) {
	const shift = 16
	const cell = 1 << shift
	r := rng.New(5)
	w := randomWorld(t, &r, shift, 12, 12, 8)
	q := w.query()
	// standing reports whether a point of body s at p, inside it or on its outline too if
	// closed, lies in a cell that stands or outside, sampled on a lattice of 1/32 of a cell.
	standing := func(p fix.Vec2, s shape, closed bool) bool {
		const step = cell / 32
		hx, hy := int64(s.in.X+s.r), int64(s.in.Y+s.r)
		for y := int64(p.Y) - hy; y <= int64(p.Y)+hy; y += step {
			for x := int64(p.X) - hx; x <= int64(p.X)+hx; x += step {
				gx := max(abs64(x-int64(p.X))-int64(s.in.X), 0)
				gy := max(abs64(y-int64(p.Y))-int64(s.in.Y), 0)
				d, r2 := gx*gx+gy*gy, int64(s.r)*int64(s.r)
				inside := d < r2 && abs64(x-int64(p.X)) < hx && abs64(y-int64(p.Y)) < hy
				if s.r == 0 {
					inside = gx == 0 && gy == 0 && abs64(x-int64(p.X)) < hx && abs64(y-int64(p.Y)) < hy
				}
				if !inside && !(closed && d <= r2) {
					continue
				}
				if x < 0 || y < 0 || q.Top(int(x>>shift), int(y>>shift)) != 0 {
					return true
				}
			}
		}
		return false
	}
	for range 1500 {
		hx, hy := fix.Q(r.IntN(3*cell/2)+1), fix.Q(r.IntN(3*cell/2)+1)
		b := Body{Half: fix.Vec2{X: hx, Y: hy}, Round: fix.Q(r.IntN(int(min(hx, hy)) + 1))}
		if r.IntN(3) == 0 {
			b.Round = 0
		}
		p := fix.Vec2{X: fix.Q(r.IntN(12 * cell)), Y: fix.Q(r.IntN(12 * cell))}
		const grow = cell / 16
		if q.Fits(p, b) {
			if standing(p, b.shape(), false) {
				t.Fatalf("body %+v at %v fits, but a point inside it stands", b, p)
			}
		} else if !standing(p, Body{Half: fix.Vec2{X: hx + grow, Y: hy + grow}, Round: b.Round + grow}.shape(), true) {
			t.Fatalf("body %+v at %v does not fit, but grown it has no point that stands", b, p)
		}
	}
}

func abs64(a int64) int64 { return max(a, -a) }

// A map flipped left to right gives flipped answers: whether a body fits, where it slides, how
// far a ray goes. Sides on cell boundaries count the same on either side.
func TestMirror(t *testing.T) {
	const shift = 16
	const cell = 1 << shift
	r := rng.New(6)
	w := randomWorld(t, &r, shift, 16, 12, 8)
	m := w.mirrored(t)
	q, mq := w.query(), m.query()
	flip := func(p fix.Vec2) fix.Vec2 { return fix.Vec2{X: 16*cell - p.X, Y: p.Y} }
	for range 5000 {
		hx, hy := fix.Q(r.IntN(12)+1)*cell/8, fix.Q(r.IntN(12)+1)*cell/8
		b := Body{Half: fix.Vec2{X: hx, Y: hy}, Round: fix.Q(r.IntN(int(min(hx, hy))+1)) &^ (cell/8 - 1)}
		p := fix.Vec2{X: fix.Q(r.IntN(16*8)) * cell / 8, Y: fix.Q(r.IntN(12*8)) * cell / 8}
		if got, want := mq.Fits(flip(p), b), q.Fits(p, b); got != want {
			t.Fatalf("body %+v at %v: fits %v, flipped %v", b, p, want, got)
		}
		d := fix.Vec2{X: fix.Q(r.IntN(16)-8) * cell / 8, Y: fix.Q(r.IntN(16)-8) * cell / 8}
		if got, want := mq.Slide(flip(p), fix.Vec2{X: -d.X, Y: d.Y}, b), flip(q.Slide(p, d, b)); got != want {
			t.Fatalf("body %+v from %v by %v: slides to %v flipped, flipped slides to %v", b, p, d, want, got)
		}
		// Off the lattice: a ray from a boundary starts in the cell on its far side.
		p = fix.Vec2{X: fix.Q(r.IntN(16 * cell)), Y: fix.Q(r.IntN(12 * cell))}
		dir := fix.Polar(fix.Angle(r.Uint32()), fix.One)
		h, slope := fix.Q(r.IntN(cell)), fix.Q(r.IntN(cell))-cell/2
		if got, want := mq.Ray(flip(p), fix.Vec2{X: -dir.X, Y: dir.Y}, h, slope, 40*cell), q.Ray(p, dir, h, slope, 40*cell); got != want {
			t.Fatalf("ray from %v along %v: %v, flipped %v", p, dir, want, got)
		}
	}
}

// Sight is blocked by what stands at eye height between the two points, and by nothing else.
func TestSight(t *testing.T) {
	const shift = 16
	for _, tc := range []struct {
		name  string
		rows  []string
		a, b  [2]int // In eighths of a cell.
		h     int
		setup func(w *world)
		want  bool
	}{
		{"across a floor", []string{"....."}, [2]int{4, 4}, [2]int{36, 4}, 4, nil, true},
		{"through a wall", []string{"..#.."}, [2]int{4, 4}, [2]int{36, 4}, 4, nil, false},
		{"over a crate", []string{"..c.."}, [2]int{4, 4}, [2]int{36, 4}, 6, nil, true},
		{"into a crate", []string{"..c.."}, [2]int{4, 4}, [2]int{36, 4}, 2, nil, false},
		{"back the other way", []string{"..#.."}, [2]int{36, 4}, [2]int{4, 4}, 4, nil, false},
		{"diagonally past a corner", []string{"..", "#."}, [2]int{4, 4}, [2]int{12, 12}, 4, nil, false},
		{"through a shut door", []string{"..d.."}, [2]int{4, 4}, [2]int{36, 4}, 4, nil, false},
		{"through an open door", []string{"..d.."}, [2]int{4, 4}, [2]int{36, 4}, 4, func(w *world) { w.open[0] = 1 }, true},
		{"a point in a wall sees itself", []string{"#"}, [2]int{4, 4}, [2]int{4, 4}, 4, nil, true},
	} {
		w := newWorld(t, shift, tc.rows...)
		if tc.setup != nil {
			tc.setup(w)
		}
		if got := w.query().Sight(at(shift, tc.a[0], tc.a[1]), at(shift, tc.b[0], tc.b[1]), eighths(shift, tc.h)); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	// Nearer than a sixteenth of a cell, two points see each other without looking, across a wall's
	// boundary too.
	w := newWorld(t, shift, ".#")
	a, b := fix.Vec2{X: fix.One - fix.One/64, Y: fix.One / 2}, fix.Vec2{X: fix.One + fix.One/64, Y: fix.One / 2}
	if !w.query().Sight(a, b, 0) {
		t.Errorf("points a 32nd of a cell apart across a wall's boundary: not seen")
	}
}

// A body walks straight only where all of its width passes and it fits at the end.
func TestWalk(t *testing.T) {
	const shift = 16
	half := func(n int) Body { return Body{Half: fix.Vec2{X: eighths(shift, n), Y: eighths(shift, n)}} }
	circle := func(n int) Body { b := half(n); b.Round = b.Half.X; return b }
	open := []string{"......", "......", "......", "......"}
	flank := []string{"......", "......", "...#..", "......"}
	pillar := []string{"........", "........", "........", "...#....", "........", "........", "........"}
	for _, tc := range []struct {
		name     string
		rows     []string
		b        Body
		from, to [2]int // In eighths of a cell.
		want     bool
	}{
		{"across a floor", open, circle(3), [2]int{12, 12}, [2]int{36, 20}, true},
		{"a wall at one flank", flank, circle(5), [2]int{8, 12}, [2]int{40, 12}, false},
		{"clear of that wall", flank, circle(3), [2]int{8, 12}, [2]int{40, 12}, true},
		{"flush along the wall", []string{"......", "......", "######"}, half(4), [2]int{4, 12}, [2]int{44, 12}, true},
		{"a pillar between the flanks", pillar, half(11), [2]int{12, 28}, [2]int{52, 28}, false},
		{"the end does not fit", []string{"....#"}, circle(3), [2]int{4, 4}, [2]int{30, 4}, false},
		{"a point to the face of a wall", []string{"#..."}, Body{}, [2]int{28, 4}, [2]int{8, 4}, true},
		{"a step too short to look", []string{".#"}, circle(2), [2]int{4, 4}, [2]int{5, 4}, true},
		// The outer ray starts past the box's corner, in the wall, and moves away from it as the box does.
		{"away from a wall past a corner", []string{"......", "......", "......", "......", ".#....", "......"},
			Body{Half: fix.Vec2{X: eighths(shift, 4), Y: eighths(shift, 1)}}, [2]int{12, 31}, [2]int{28, 15}, true},
	} {
		w := newWorld(t, shift, tc.rows...)
		if got := w.query().Walk(at(shift, tc.from[0], tc.from[1]), at(shift, tc.to[0], tc.to[1]), tc.b); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A cave generated at load and a grid viewed over a copy of its bytes in the sim state answer
// alike, and a cell dug in the state's bytes opens at once.
func TestProcedural(t *testing.T) {
	const shift, n = 16, 48
	const cell = 1 << shift
	r := rng.New(7)
	var cave Cells
	cave.Allocate(n, n, shift, false)
	for y := range n {
		for x := range n {
			cave.Set(x, y, wall, 0)
		}
	}
	x, y := n/2, n/2
	for range 3000 {
		cave.Set(x, y, floor, 0)
		switch r.IntN(4) {
		case 0:
			x = min(x+1, n-2)
		case 1:
			x = max(x-1, 1)
		case 2:
			y = min(y+1, n-2)
		default:
			y = max(y-1, 1)
		}
	}
	state := make([]uint8, n*n)
	for y := range n {
		for x := range n {
			state[y*n+x], _, _ = cave.At(x, y)
		}
	}
	var view Cells
	if err := view.Reset(state, nil, n, n, shift); err != nil {
		t.Fatal(err)
	}
	var rules Rules
	rules.Configure(testRules(shift))
	a, b := Query{Cells: &cave, Rules: &rules}, Query{Cells: &view, Rules: &rules}
	body := Body{Half: fix.Vec2{X: cell / 3, Y: cell / 3}, Round: cell / 3}
	for range 2000 {
		p := fix.Vec2{X: fix.Q(r.IntN(n * cell)), Y: fix.Q(r.IntN(n * cell))}
		dir := fix.Polar(fix.Angle(r.Uint32()), fix.One)
		d := fix.Vec2{X: fix.Q(r.IntN(cell)) - cell/2, Y: fix.Q(r.IntN(cell)) - cell/2}
		if a.Fits(p, body) != b.Fits(p, body) || a.Ray(p, dir, 0, 0, 64*cell) != b.Ray(p, dir, 0, 0, 64*cell) ||
			a.Slide(p, d, body) != b.Slide(p, d, body) {
			t.Fatalf("at %v the cave and its view in the state differ", p)
		}
	}
	// Dig through the wall east of the middle, in the state's bytes.
	p := cave.Center(n/2, n/2)
	before := b.Ray(p, east, 0, 0, 64*cell)
	wx, wy := cave.Cell(fix.Vec2{X: p.X + before, Y: p.Y})
	if wx >= n {
		t.Fatal("no wall east of the middle")
	}
	state[wy*n+wx] = floor
	if after := b.Ray(p, east, 0, 0, 64*cell); after <= before {
		t.Errorf("dug cell (%d, %d): ray still stops at %v", wx, wy, after)
	}
	if got := a.Ray(p, east, 0, 0, 64*cell); got != before {
		t.Errorf("the cave changed with the state: %v, was %v", got, before)
	}
}

func TestNoAllocs(t *testing.T) {
	const shift = 16
	const cell = 1 << shift
	r := rng.New(9)
	w := randomWorld(t, &r, shift, 20, 20, 8)
	q := w.query()
	p, to := fix.Vec2{X: 3 * cell, Y: 3 * cell}, fix.Vec2{X: 15 * cell, Y: 11 * cell}
	b := Body{Half: fix.Vec2{X: cell / 3, Y: cell / 3}, Round: cell / 3}
	var s Search
	var f Field
	s.Allocate(20, 20, true)
	f.Allocate(20, 20)
	goals := []Cell{{3, 3}, {9, 9}}
	for _, tc := range []struct {
		name string
		f    func()
	}{
		{"Walker", func() {
			var wk Walker
			wk.Start(p, diag, shift)
			for range 16 {
				wk.Next()
			}
		}},
		{"Ray", func() { q.Ray(p, diag, cell/2, 0, 30*cell) }},
		{"Fits", func() { q.Fits(p, b) }},
		{"Slide", func() { q.Slide(p, fix.Vec2{X: cell / 4, Y: -cell / 4}, b) }},
		{"Sight", func() { q.Sight(p, to, cell/2) }},
		{"Walk", func() { q.Walk(p, to, b) }},
		{"Resolve", func() { s.Resolve(q) }},
		{"SpreadSides", func() { s.SpreadSides(&f, goals) }},
		{"SpreadOctile", func() { s.SpreadOctile(&f, goals) }},
		{"Downhill", func() { f.Downhill(15, 11) }},
	} {
		if allocs := testing.AllocsPerRun(100, tc.f); allocs != 0 {
			t.Errorf("%s: %v allocations", tc.name, allocs)
		}
	}
}
