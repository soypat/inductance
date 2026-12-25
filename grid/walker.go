package grid

import "github.com/soypat/inductance/fix"

// Walker steps cell by cell along a line, in the order the line enters the cells, knowing nothing
// of what is in them. Games use it for their own loops over the cells of a line, such as how far
// a blast reaches or which cells a lamp lights, written inline with no callback:
//
//	var w grid.Walker
//	if w.Start(p, dir, shift) {
//		for w.T < reach {
//			// Look at cell (w.X, w.Y), entered at distance w.T.
//			w.Next()
//		}
//	}
//
// It is a value of 48 bytes on the caller's stack. Distances are exact while they stay below
// 2^30 units of fix.Q, as a Query's rays do: an axis the line barely moves along counts its
// boundaries as that far away, and so steps along it only if it reaches them.
type Walker struct {
	X, Y   int   // The cell entered last.
	T      fix.Q // The distance along the line at which it was entered.
	sx, sy int8  // Steps per axis: -1, 0 or +1.
	nx, ny fix.Q // The distance at which the line crosses the next boundary on each axis.
	px, py fix.Q // The distance per cell on each axis.
	dx, dy fix.Q // The direction, for Restart.
}

// Start places w in p's cell at T 0, on the line from p along the unit vector dir, through
// cells 1<<shift units wide. It reports false for a dir of zero, along which no step makes
// progress.
func (w *Walker) Start(p, dir fix.Vec2, shift uint8) bool {
	cell := int64(1) << shift
	*w = Walker{
		X: int(p.X >> shift), Y: int(p.Y >> shift),
		sx: sign(dir.X), sy: sign(dir.Y),
		nx: edge(p.X, dir.X, shift), ny: edge(p.Y, dir.Y, shift),
		px: far(cell, dir.X), py: far(cell, dir.Y),
		dx: dir.X, dy: dir.Y,
	}
	return dir.X != 0 || dir.Y != 0
}

// Restart places w at p on a line parallel to the one it walks, through cells as wide: the rays
// of a broad body, or a beam. It keeps the distances per cell, which saves two of Start's four
// divisions, and reports what Start reported.
func (w *Walker) Restart(p fix.Vec2, shift uint8) bool {
	w.X, w.Y, w.T = int(p.X>>shift), int(p.Y>>shift), 0
	w.nx, w.ny = edge(p.X, w.dx, shift), edge(p.Y, w.dy, shift)
	return w.dx != 0 || w.dy != 0
}

// sign returns the step along an axis the line moves d per unit along.
func sign(d fix.Q) int8 {
	if d < 0 {
		return -1
	}
	return int8(min(d, 1))
}

// edge returns the distance along the line from p to the next boundary of its cell on an axis
// the line moves d per unit along: fix.Max if it does not move along it, so it is never stepped.
// p's place in its cell is p masked, which floors as the cell's index does, below 0 too.
func edge(p, d fix.Q, shift uint8) fix.Q {
	n := int64(p) & (1<<shift - 1)
	switch {
	case d > 0:
		n = 1<<shift - n
	case d == 0:
		return fix.Max
	}
	return far(n, d)
}

// far returns the distance along a line that moves |d| per unit for it to move n, rounded to
// nearest as fix.Q.Div rounds and held at maxReach: no ray reaches further, and two such
// distances add up within fix.Q. A d of 0 gives a distance never used: that axis never steps.
func far(n int64, d fix.Q) fix.Q {
	m := max(int64(d), -int64(d), 1)
	return fix.Q(min((n<<fix.FracBits+m/2)/m, maxReach))
}

// Next enters the next cell the line crosses: it moves X or Y by one and returns the new T. An
// axis the line does not move along has its next boundary at fix.Max and is never stepped, so
// every call after a Start that reported true makes progress. At a corner it steps Y first.
func (w *Walker) Next() fix.Q {
	if w.nx < w.ny {
		w.T, w.X, w.nx = w.nx, w.X+int(w.sx), w.nx+w.px
	} else {
		w.T, w.Y, w.ny = w.ny, w.Y+int(w.sy), w.ny+w.py
	}
	return w.T
}

// Exit returns the distance at which the line leaves the cell w is in.
func (w *Walker) Exit() fix.Q { return min(w.nx, w.ny) }

// Rebase moves w's cell by (dx, dy) cells and leaves the line as it is: to go on in the
// coordinates of a neighbouring chunk.
func (w *Walker) Rebase(dx, dy int) { w.X, w.Y = w.X+dx, w.Y+dy }
