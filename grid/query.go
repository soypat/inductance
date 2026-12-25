package grid

import "github.com/soypat/inductance/fix"

// Query asks a fixed world, one Cells, for one class of Rules, with the edge of the grid as a
// wall. It is a value of two pointers made where it is used; it holds no state and allocates
// nothing.
type Query struct {
	Cells *Cells
	Rules *Rules
}

// Top returns how high cell (x, y) stands: Full outside the grid.
func (q Query) Top(x, y int) fix.Q {
	t, _ := q.Cells.top(q.Rules, x, y)
	return t
}

// Fits reports whether body b at p overlaps no cell that stands, and lies within the grid.
func (q Query) Fits(p fix.Vec2, b Body) bool {
	return !q.Cells.overlaps(q.Rules, p, b.shape(), true)
}

// Slide moves body b from p by d, along X and then along Y, and returns where it ends. A move
// along an axis that would take b into a cell that stands is not made, so b stays a little short
// of a wall rather than flush with it, and slides along it on the other axis. Only cells b did
// not touch before, or ahead of its leading side, stop it: a body caught in a wall, as by a map
// changed under it, moves out. d is clamped to less than a cell on each axis, so no move passes
// over a cell: call it once per tick with the tick's movement.
func (q Query) Slide(p, d fix.Vec2, b Body) fix.Vec2 {
	c, r, s := q.Cells, q.Rules, b.shape()
	lim := fix.Q(1)<<c.shift - 1
	if d.X != 0 {
		to := fix.Vec2{X: p.X + min(max(d.X, -lim), lim), Y: p.Y}
		if !c.enters(r, p, to, s, true) {
			p = to
		}
	}
	if d.Y != 0 {
		to := fix.Vec2{X: p.X, Y: p.Y + min(max(d.Y, -lim), lim)}
		if !c.enters(r, p, to, s, true) {
			p = to
		}
	}
	return p
}

// Ray returns how far a ray from p along the unit vector dir goes before a cell stops it, at most
// limit, itself clamped to [0, 2^30]. The ray starts at height h and climbs slope per unit of
// distance: a cell of Full stops it where it enters, and a lower cell that stands stops it if it
// passes below the cell's top on the way in or on the way out. The cell holding p does not stop
// it, so a ray from inside a crate leaves it; the edge of the grid does. A dir of zero gives
// limit.
func (q Query) Ray(p, dir fix.Vec2, h, slope, limit fix.Q) fix.Q {
	return q.ray(p, dir, h, slope, min(max(limit, 0), maxReach))
}

func (q Query) ray(p, dir fix.Vec2, h, slope, limit fix.Q) fix.Q {
	var w Walker
	if !w.Start(p, dir, q.Cells.shift) {
		return limit
	}
	t, _ := q.Cells.march(q.Rules, &w, h, slope, limit, false)
	return t
}

// Sight reports whether a level ray at height h from a reaches b: whether nothing between them
// stands at h or higher. Points closer than a sixteenth of a cell always see each other.
func (q Query) Sight(a, b fix.Vec2, h fix.Q) bool {
	d := b.Sub(a)
	l := d.Len()
	if l < q.near(4) {
		return true
	}
	dir := fix.Vec2{X: d.X.Div(l), Y: d.Y.Div(l)}
	return q.ray(a, dir, h, 0, min(l, maxReach)) >= l
}

// near returns the distance below which two points count as one: a cell's width shifted down by
// k, and at least 1 so it can divide.
func (q Query) near(k uint8) fix.Q { return max(fix.Q(1)<<q.Cells.shift>>k, 1) }

// Walk reports whether body b at p can walk in a straight line to to: whether it fits at to and
// level rays at ground height, across its width and less than a cell apart, all reach as far as
// to. The outer rays run a unit inside its sides, as a body is open, and as with Ray the cell a
// ray starts in does not stop it. It is the cheap test a monster
// makes before leaving its path to go straight at its prey, not an exact sweep: it can be wrong
// about a corner no wider than the gap between rays, which Slide then handles. Points closer than
// a quarter of a cell need only that b fits at to.
//
// It casts 1 ray for a body of no width, and 2·w/cell+2 for a body w wide across the path: 2 for
// a body narrower than half a cell, as a zombie's two flanks.
func (q Query) Walk(p, to fix.Vec2, b Body) bool {
	c, r := q.Cells, q.Rules
	s := b.shape()
	if c.overlaps(r, to, s, true) {
		return false
	}
	d := to.Sub(p)
	l := d.Len()
	if l < q.near(2) {
		return true
	}
	l = min(l, maxReach)
	dir := fix.Vec2{X: d.X.Div(l), Y: d.Y.Div(l)}
	// The half width of b across the path: its inner box's extent along the normal, and its radius.
	half := max(int64(s.in.X.Mul(dir.Y.Abs()))+int64(s.in.Y.Mul(dir.X.Abs()))+int64(s.r)-1, 0)
	n := int64(1)
	if half > 0 {
		n = 2*half>>c.shift + 2
	}
	normal := fix.Vec2{X: -dir.Y, Y: dir.X}
	var w Walker
	// Counted: n rays, each a counted march.
	for i := range n {
		off := -half
		if n > 1 {
			off += 2 * half * i / (n - 1)
		}
		from := p.Add(normal.Scale(fix.Q(off)))
		if i == 0 {
			w.Start(from, dir, c.shift) // A unit dir always steps.
		} else {
			w.Restart(from, c.shift)
		}
		if _, e := c.march(r, &w, 0, 0, l, false); e != reached {
			return false
		}
	}
	return true
}
