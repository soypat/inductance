package grid

import (
	"math"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/fix"
)

const (
	// maxShift is the widest cell, 1<<21 units: 32 at fix.One per unit. Past it, the distance a
	// ray covers per cell along an axis it barely moves on (1<<shift times 256) leaves fix.Q.
	maxShift = 21
	// maxReach bounds a grid's width plus height, and a ray's length, in fix.Q units: half the
	// range, so the distances a ray adds up stay in range for its last cell.
	maxReach = 1 << 30
)

// Cells views a W×H rectangle of square cells, 1<<shift units of fix.Q wide, with the corner of
// cell (0, 0) at the origin: a kind byte per cell and, optionally, a gate byte, row-major at
// y*W+x. The memory is the caller's (Reset) or its own (Allocate).
//
// It is map content, shared by every query, or sim state when the map changes in play (digging,
// building, destruction): Set changes it, and queries see the change at once. It is a whole
// fixed map, or one chunk of a streamed world. The zero value is an empty grid, all wall to a
// Query.
type Cells struct {
	kinds []uint8 // W×H, by the game's numbering: floor, wall, crate, door.
	gates []uint8 // W×H, or nil when nothing is gated: which byte of its gate a cell reads.
	w, h  int
	shift uint8
	owned bool // Allocate made kinds and gates, so it may reuse them.
}

// Reset views kinds, and gates if not nil, as a w×h grid of cells 1<<shift units wide, without
// copying: a loaded map, an array in the sim state, a chunk's slot. It is O(1), so a grid over
// state is reset whenever the state moves. It returns ErrConfig unless kinds, and gates if given,
// hold w*h bytes, w and h are at least 1, shift is at most 21, and (w+h)<<shift is at most 2^30.
func (c *Cells) Reset(kinds, gates []uint8, w, h int, shift uint8) error {
	if !sizeOK(w, h, shift) || len(kinds)/w != h || len(kinds)%w != 0 || gates != nil && len(gates) != len(kinds) {
		return inductance.ErrConfig
	}
	*c = Cells{kinds: kinds, gates: gates, w: w, h: h, shift: shift}
	return nil
}

// Allocate makes a w×h grid of kind 0 owned by c, with gate bytes of 0 if gated, for a grid the
// game generates at load with Set. It reuses memory an earlier Allocate made when it is large
// enough. Its limits are Reset's.
func (c *Cells) Allocate(w, h int, shift uint8, gated bool) error {
	if !sizeOK(w, h, shift) || h > math.MaxInt/w {
		return inductance.ErrConfig
	}
	n := w * h
	kinds, gates := c.kinds, c.gates
	if !c.owned || cap(kinds) < n {
		kinds = make([]uint8, n)
	}
	kinds = kinds[:n]
	clear(kinds)
	if !gated {
		gates = nil
	} else {
		if !c.owned || cap(gates) < n {
			gates = make([]uint8, n)
		}
		gates = gates[:n]
		clear(gates)
	}
	*c = Cells{kinds: kinds, gates: gates, w: w, h: h, shift: shift, owned: true}
	return nil
}

func sizeOK(w, h int, shift uint8) bool {
	return w >= 1 && h >= 1 && shift <= maxShift && w <= maxReach>>shift && h <= maxReach>>shift-w
}

// Set writes the kind and gate of cell (x, y): to generate content, or to change a map in play.
// Out of range does nothing, and so does the gate of a grid without gate bytes.
func (c *Cells) Set(x, y int, kind, gate uint8) {
	if uint(x) >= uint(c.w) || uint(y) >= uint(c.h) {
		return
	}
	i := y*c.w + x
	c.kinds[i] = kind
	if c.gates != nil {
		c.gates[i] = gate
	}
}

// At returns the kind and gate of cell (x, y), with ok false outside the grid. A grid without
// gate bytes gives gate 0.
func (c *Cells) At(x, y int) (kind, gate uint8, ok bool) {
	if uint(x) >= uint(c.w) || uint(y) >= uint(c.h) {
		return 0, 0, false
	}
	i := y*c.w + x
	if c.gates != nil {
		gate = c.gates[i]
	}
	return c.kinds[i], gate, true
}

// Size returns the width and height of the grid in cells, and the width of a cell.
func (c *Cells) Size() (w, h int, cell fix.Q) { return c.w, c.h, fix.Q(1) << c.shift }

// Cell returns the cell that holds p, which may lie outside the grid.
func (c *Cells) Cell(p fix.Vec2) (x, y int) { return int(p.X >> c.shift), int(p.Y >> c.shift) }

// Center returns the middle of cell (x, y).
func (c *Cells) Center(x, y int) fix.Vec2 {
	half := fix.Q(1) << c.shift >> 1
	return fix.Vec2{X: fix.Q(x)<<c.shift + half, Y: fix.Q(y)<<c.shift + half}
}

// top returns how high cell (x, y) stands under r, with ok false outside c: what lies there is
// for tier 2 to say, a wall to a Query and the next chunk to a streamed world.
func (c *Cells) top(r *Rules, x, y int) (t fix.Q, ok bool) {
	if uint(x) >= uint(c.w) || uint(y) >= uint(c.h) {
		return Full, false
	}
	i := y*c.w + x
	return r.top(c.kinds[i], c.gate(i)), true
}

// gate returns the gate byte of cell i, 0 in a grid without them.
func (c *Cells) gate(i int) uint8 {
	if c.gates == nil {
		return 0
	}
	return c.gates[i]
}

// ending says why march stopped.
type ending uint8

const (
	out     ending = iota // The walker is in the first cell outside c, not yet tested.
	stopped               // A cell stopped the ray.
	reached               // The ray reached its limit.
)

// march walks w through c under r until a cell stops a ray at height h climbing slope per unit
// of distance, until the ray reaches limit, or until w leaves c, and returns the distance. A cell
// of Full stops the ray as it enters; a lower one stops it if the ray passes below its top on the
// way in or out. With test false the cell w is in is not tested, as the cell a ray starts in;
// with test true it is, as the cell a ray crosses into from a neighbouring rectangle.
//
// It reads the cells itself rather than through top, which is too large to inline: a call per
// cell would save and restore every register the loop holds, as all are the caller's in Go.
// Gated rules, rare, take the longer way.
func (c *Cells) march(r *Rules, w *Walker, h, slope, limit fix.Q, test bool) (fix.Q, ending) {
	if w.sx == 0 && w.sy == 0 {
		return limit, reached
	}
	k := *w
	kinds, cw, ch, rule := c.kinds, c.w, c.h, r.rule
	e := out
	// Counted: every step moves X or Y one cell along its axis, in a fixed direction, so a walker
	// in c, or one step short of it, is in the first cell outside within w+h steps; one more pass
	// tests that cell.
	for range cw + ch + 1 {
		if test {
			if k.T >= limit {
				k.T, e = limit, reached
				break
			}
			if uint(k.X) >= uint(cw) || uint(k.Y) >= uint(ch) {
				break // Out.
			}
			i := k.Y*cw + k.X
			top := Full
			if kd := kinds[i]; int(kd) < len(rule) {
				ru := &rule[kd]
				top = ru.Top
				if ru.Stand != Always {
					top = r.stand(ru, c.gate(i))
				}
			}
			if top > 0 && (top == Full || below(h, slope, k.T, min(k.nx, k.ny, limit), top)) {
				e = stopped
				break
			}
		}
		test = true
		k.Next()
	}
	*w = k
	return k.T, e
}

// below reports whether a ray at height h climbing slope passes below top between distances t0
// and t1, t0 <= t1: at t0 if it climbs, at t1 if it falls. It works in 32 fractional bits, so a
// steep ray over a long distance cannot wrap.
func below(h, slope, t0, t1, top fix.Q) bool {
	if slope < 0 {
		t0 = t1
	}
	return h.Wide()+slope.MulWide(t0) < top.Wide()
}

// Body is a footprint against the grid: an axis-aligned box of half extents Half, its corners
// rounded by Round. Round 0 is a box; Round equal to both halves is a circle; between them a
// stadium or a rounded rectangle. A body that turns by quarter turns swaps the halves; one that
// turns freely is a circle, as Recoil's units move as unrotated footprints whatever their heading.
// A Round larger than either half is taken as that half, and a negative value as 0.
type Body struct {
	Half  fix.Vec2
	Round fix.Q
}

// shape is a Body made sound and ready for tier 1: its inner box, Half less Round, and its
// radius. Tier 2 makes it once per call, or once per batch.
type shape struct {
	in fix.Vec2
	r  fix.Q
}

func (b Body) shape() shape {
	hx, hy := max(b.Half.X, 0), max(b.Half.Y, 0)
	r := min(max(b.Round, 0), hx, hy)
	return shape{in: fix.Vec2{X: hx - r, Y: hy - r}, r: r}
}

// span returns the cells that body s at p reaches into. A body is open: a side that lies on a
// cell's boundary does not reach into it, so a body may stand flush against a wall, one cell wide
// fits a corridor one cell wide, and a mirrored map gives mirrored answers. Its far sides step
// back one unit for that; a body of no width has the cell of its point.
func (c *Cells) span(p fix.Vec2, s shape) (x0, y0, x1, y1 int) {
	px, py, hx, hy := int64(p.X), int64(p.Y), int64(s.in.X+s.r), int64(s.in.Y+s.r)
	ex, ey := min(hx, 1), min(hy, 1)
	return int((px - hx) >> c.shift), int((py - hy) >> c.shift), int((px + hx - ex) >> c.shift), int((py + hy - ey) >> c.shift)
}

// touches reports whether body s at p, of radius above 0, reaches into cell (x, y) of its span:
// whether its inner box comes nearer than the radius to the cell. A cell of the span is within
// the radius of the inner box on each axis, so the squares cannot overflow.
func (c *Cells) touches(p fix.Vec2, s shape, x, y int) bool {
	lx, ly := int64(x)<<c.shift, int64(y)<<c.shift
	n := int64(1) << c.shift
	px, py, ix, iy := int64(p.X), int64(p.Y), int64(s.in.X), int64(s.in.Y)
	gx := max(lx-(px+ix), (px-ix)-(lx+n), 0)
	gy := max(ly-(py+iy), (py-iy)-(ly+n), 0)
	return gx*gx+gy*gy < int64(s.r)*int64(s.r)
}

// clip narrows a span to c unless the cells outside c are walls: for a chunk, whose neighbours
// answer for their own cells.
func (c *Cells) clip(x0, y0, x1, y1 int, wall bool) (int, int, int, int) {
	if wall {
		return x0, y0, x1, y1
	}
	return max(x0, 0), max(y0, 0), min(x1, c.w-1), min(y1, c.h-1)
}

// overlaps reports whether body s at p, in c's coordinates, overlaps a cell of c that stands
// under r. The cells outside c are walls if wall is set, as at the edge of a fixed world, and
// are left out if not, as a chunk's neighbours answer for their own. Counted: the cells of s's
// span.
func (c *Cells) overlaps(r *Rules, p fix.Vec2, s shape, wall bool) bool {
	x0, y0, x1, y1 := c.span(p, s)
	x0, y0, x1, y1 = c.clip(x0, y0, x1, y1, wall)
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			if t, _ := c.top(r, x, y); t > 0 && (s.r == 0 || c.touches(p, s, x, y)) {
				return true
			}
		}
	}
	return false
}

// enters reports whether body s, moved along one axis from was to p, overlaps a cell that stands
// under r and that it did not overlap at was, or one at or beyond the cell its leading side was
// in: deeper into what it already touched. The cells it leaves behind do not count, so a body
// caught in a wall, as by a map changed under it, can still move out. The cells outside c are as
// in overlaps. Counted: the cells of s's span at p.
func (c *Cells) enters(r *Rules, was, p fix.Vec2, s shape, wall bool) bool {
	alongY := p.X == was.X
	x0, y0, x1, y1 := c.span(was, s)
	lead, sign := x0, -1
	switch {
	case !alongY && p.X > was.X:
		lead, sign = x1, 1
	case alongY && p.Y > was.Y:
		lead, sign = y1, 1
	case alongY:
		lead = y0
	}
	x0, y0, x1, y1 = c.span(p, s)
	x0, y0, x1, y1 = c.clip(x0, y0, x1, y1, wall)
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			if t, _ := c.top(r, x, y); t == 0 || s.r != 0 && !c.touches(p, s, x, y) {
				continue
			}
			k := x
			if alongY {
				k = y
			}
			if sign*(k-lead) >= 0 {
				return true // Ahead of where its leading side was: new, or deeper.
			}
			// Behind it, a box overlapped the cell at was already; a rounded body over a cell in
			// radius may not have, and comes nearer to it beside its inner box.
			if s.r != 0 && !c.touches(was, s, x, y) {
				return true
			}
		}
	}
	return false
}
