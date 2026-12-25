package grid

import (
	"math"

	"github.com/soypat/inductance"
)

// Unreachable is the distance of a closed cell, and of an open cell no goal can be reached from.
// Distances stop rising at Unreachable-1: a path longer than that leaves a plateau at
// Unreachable-1 that Downhill cannot descend.
const Unreachable = math.MaxUint16

// Cell is a cell of a grid, by column and row.
type Cell struct{ X, Y int }

// Field is the distance from every cell of a w×h grid to its nearest goal, as a Search last
// filled it: what agents read to find their way between refreshes. Dist and Downhill read only
// the distances, never the grid, so a state loaded between refreshes walks exactly as it did.
// A field read across ticks is therefore sim state; one filled and read within a tick is
// scratch. Its memory is the caller's (Reset) or its own (Allocate).
//
// The zero value is empty: every cell is Unreachable. A field over zeroed memory reads 0 at
// every cell until a Search first fills it, and Downhill finds no way.
type Field struct {
	dist  []uint16 // (w+2)×(h+2), row-major, with a border of Unreachable that every fill writes.
	w, h  int
	owned bool // Allocate made dist, so it may reuse it.
}

// planeOK reports whether a w×h grid with a border of one cell has (w+2)(h+2) cells indexable
// by a uint32 and by an int on every platform.
func planeOK(w, h int) bool {
	return w >= 1 && h >= 1 && w <= math.MaxInt32-2 && h <= math.MaxInt32-2 &&
		uint64(w+2)*uint64(h+2) <= math.MaxInt32
}

// Reset views dist, the caller's memory, as the field of a w×h grid, without copying or writing
// it: typically an array in the sim state, so a field is reset whenever the state moves. It
// returns ErrConfig unless len(dist) is (w+2)(h+2), w and h are at least 1, and that length is
// at most 2^31-1.
func (f *Field) Reset(dist []uint16, w, h int) error {
	if !planeOK(w, h) || len(dist) != (w+2)*(h+2) {
		return inductance.ErrConfig
	}
	*f = Field{dist: dist, w: w, h: h}
	return nil
}

// Allocate makes the field of a w×h grid owned by f, every cell Unreachable, reusing memory an
// earlier Allocate made when it is large enough. Its limits are Reset's.
func (f *Field) Allocate(w, h int) error {
	if !planeOK(w, h) {
		return inductance.ErrConfig
	}
	n := (w + 2) * (h + 2)
	dist := f.dist
	if !f.owned || cap(dist) < n {
		dist = make([]uint16, n)
	}
	dist = dist[:n]
	for i := range dist {
		dist[i] = Unreachable
	}
	*f = Field{dist: dist, w: w, h: h, owned: true}
	return nil
}

// Size returns the width and height of the field in cells.
func (f *Field) Size() (w, h int) { return f.w, f.h }

// Dist returns the distance from cell (x, y) to its nearest goal: Unreachable outside the field,
// on a closed cell, and on one cut off from every goal.
func (f *Field) Dist(x, y int) uint16 {
	if uint(x) >= uint(f.w) || uint(y) >= uint(f.h) {
		return Unreachable
	}
	return f.dist[(y+1)*(f.w+2)+x+1]
}

// Downhill returns the neighbour of cell (x, y) nearest a goal, the way an agent there goes
// next. It looks at the sides first (E, W, S, N), then the corners (SE, SW, NE, NW), and the
// first strictly lowest wins. It takes a corner only if both sides next to it are reached, so it
// never cuts one. ok is false, and (nx, ny) is (x, y), at a goal, at a cell not reached, outside
// the field, and on a plateau.
//
// It works on both metrics. Every reached cell but a goal has a strictly lower neighbour it may
// take, the one the search reached it from, and every open side of a reached cell is reached,
// so it stands in for open without reading the grid.
func (f *Field) Downhill(x, y int) (nx, ny int, ok bool) {
	if uint(x) >= uint(f.w) || uint(y) >= uint(f.h) {
		return x, y, false
	}
	s := f.w + 2
	i := (y+1)*s + x + 1
	d := f.dist
	best := d[i]
	if best == Unreachable {
		return x, y, false
	}
	dx, dy := 0, 0
	e, w, so, n := d[i+1], d[i-1], d[i+s], d[i-s]
	if e < best {
		best, dx, dy = e, 1, 0
	}
	if w < best {
		best, dx, dy = w, -1, 0
	}
	if so < best {
		best, dx, dy = so, 0, 1
	}
	if n < best {
		best, dx, dy = n, 0, -1
	}
	if c := d[i+s+1]; c < best && e != Unreachable && so != Unreachable {
		best, dx, dy = c, 1, 1
	}
	if c := d[i+s-1]; c < best && w != Unreachable && so != Unreachable {
		best, dx, dy = c, -1, 1
	}
	if c := d[i-s+1]; c < best && e != Unreachable && n != Unreachable {
		best, dx, dy = c, 1, -1
	}
	if c := d[i-s-1]; c < best && w != Unreachable && n != Unreachable {
		dx, dy = -1, -1
	}
	return x + dx, y + dy, dx|dy != 0
}

// Search fills fields: a plane of the open cells resolved from a grid, and a queue. It is
// scratch: nothing in it outlives a refresh, and a loaded state needs none of it. One Resolve
// serves any number of fills after it, for example a field per team. Its memory is the caller's
// (Reset) or its own (Allocate).
//
// Searches on different goroutines may share a Query, which they only read: each needs its own
// Search, and writes only the Field it is given. What a fill writes depends only on the plane
// and the goals, so fields filled in parallel are the same as fields filled one after another.
type Search struct {
	open  []uint8  // (w+2)×(h+2): 1 open; 0 closed and on the border.
	queue []uint32 // Indices into the plane: w·h for SpreadSides, 4·w·h for SpreadOctile.
	w, h  int
	owned bool // Allocate made open and queue, so it may reuse them.
}

// Reset views open and queue, the caller's scratch memory, as the search of a w×h grid, and
// closes every cell until a Resolve. Searches that run one after another may share the memory.
// It returns ErrConfig unless len(open) is (w+2)(h+2), len(queue) is at least w*h, and Field's
// limits on w and h hold. SpreadOctile needs a queue of 4*w*h.
func (s *Search) Reset(open []uint8, queue []uint32, w, h int) error {
	if !planeOK(w, h) || len(open) != (w+2)*(h+2) || len(queue) < w*h {
		return inductance.ErrConfig
	}
	clear(open)
	*s = Search{open: open, queue: queue, w: w, h: h}
	return nil
}

// Allocate makes the scratch of a w×h grid owned by s, every cell closed, with a queue for
// SpreadOctile as well as SpreadSides if octile. It reuses memory an earlier Allocate made when
// it is large enough. Its limits are Reset's.
func (s *Search) Allocate(w, h int, octile bool) error {
	if !planeOK(w, h) || octile && uint64(w)*uint64(h) > math.MaxInt/4 {
		return inductance.ErrConfig
	}
	n, m := (w+2)*(h+2), w*h
	if octile {
		m *= 4
	}
	open, queue := s.open, s.queue
	if !s.owned || cap(open) < n {
		open = make([]uint8, n)
	}
	if !s.owned || cap(queue) < m {
		queue = make([]uint32, m)
	}
	open = open[:n]
	clear(open)
	*s = Search{open: open, queue: queue[:m], w: w, h: h, owned: true}
	return nil
}

// Resolve marks open the cells whose top is 0 under q.Rules and closes the rest, reading gates
// as they are now: a door that opens later counts from the next Resolve. It returns ErrConfig
// if q.Cells is not w×h or either pointer is nil.
// Counted: (w+2)(h+2) cells.
func (s *Search) Resolve(q Query) error {
	c, r := q.Cells, q.Rules
	if c == nil || r == nil || s.w == 0 || c.w != s.w || c.h != s.h {
		return inductance.ErrConfig
	}
	sw := s.w + 2
	open, kinds, rule := s.open, c.kinds, r.rule
	clear(open[:sw])
	clear(open[(s.h+1)*sw:])
	for y := range s.h {
		row := open[(y+1)*sw : (y+2)*sw]
		row[0], row[sw-1] = 0, 0
		cells, base := row[1:sw-1], y*s.w
		for x, k := range kinds[base : base+s.w] {
			top := Full
			if int(k) < len(rule) {
				ru := &rule[k]
				top = ru.Top
				if ru.Stand != Always {
					top = r.stand(ru, c.gate(base+x))
				}
			}
			var o uint8
			if top == 0 {
				o = 1
			}
			cells[x] = o
		}
	}
	return nil
}

// goals writes every distance of f Unreachable, then the open goals 0, and queues them in q.
// Goals on closed cells, outside the grid or given twice are skipped, so each open cell is
// queued once. It returns how many it queued.
func (s *Search) goals(f *Field, q []uint32, goals []Cell) int {
	dist, open, sw := f.dist, s.open, s.w+2
	for i := range dist {
		dist[i] = Unreachable
	}
	n := 0
	for _, g := range goals {
		if uint(g.X) >= uint(s.w) || uint(g.Y) >= uint(s.h) {
			continue
		}
		i := (g.Y+1)*sw + g.X + 1
		if open[i] != 0 && dist[i] != 0 {
			dist[i] = 0
			q[n] = uint32(i)
			n++
		}
	}
	return n
}

// SpreadSides fills f with the steps between side neighbours from every cell to the nearest of
// goals, over the open cells: a breadth-first search, sides in the order E, W, S, N. Goals on
// closed cells or outside the grid are ignored. It returns ErrConfig if f is not w×h.
// Counted: each open cell is queued once, when its distance is set, so w·h times at most.
func (s *Search) SpreadSides(f *Field, goals []Cell) error {
	if f.w != s.w || f.h != s.h {
		return inductance.ErrConfig
	}
	dist, open, queue, sw := f.dist, s.open, s.queue, s.w+2
	sides := [4]int{1, -1, sw, -sw}
	tail := s.goals(f, queue, goals)
	for head := 0; head < tail; head++ {
		i := int(queue[head])
		d := min(dist[i]+1, Unreachable-1)
		for _, o := range sides {
			if j := i + o; open[j] != 0 && dist[j] == Unreachable {
				dist[j] = d
				queue[tail] = uint32(j)
				tail++
			}
		}
	}
	return nil
}

// SpreadOctile fills f with octile distances from every cell to the nearest of goals, over the
// open cells: 2 for a step to a side, and 3 for a step to a corner, taken only when both sides
// next to it are open. It uses Dial's buckets, a ring of 4 queues of w·h each, one per distance
// modulo 4. Goals on closed cells or outside the grid are ignored. It returns ErrConfig if f is
// not w×h, and ErrCapacity, before writing anything, if the queue holds less than 4·w·h.
// Counted: a cell is queued only when its distance strictly drops: at most twice, first by a
// corner and then by a side one less, so into a bucket at most once, w·h entries.
func (s *Search) SpreadOctile(f *Field, goals []Cell) error {
	if f.w != s.w || f.h != s.h {
		return inductance.ErrConfig
	}
	n := s.w * s.h
	if len(s.queue)/4 < n {
		return inductance.ErrCapacity
	}
	dist, open, sw := f.dist, s.open, s.w+2
	ring := [4][]uint32{s.queue[:n], s.queue[n : 2*n], s.queue[2*n : 3*n], s.queue[3*n : 4*n]}
	sides := [4]int{1, -1, sw, -sw}
	corners := [4][3]int{{1 + sw, 1, sw}, {-1 + sw, -1, sw}, {1 - sw, 1, -sw}, {-1 - sw, -1, -sw}}
	var head, tail [4]int
	tail[0] = s.goals(f, ring[0], goals)
	pending := tail[0]
	for cur := 0; pending > 0 && cur < Unreachable; cur++ {
		b := cur & 3
		// Once per distance rather than per cell: 2.5% faster. Saturating costs about 5%.
		side, corner := uint16(min(cur+2, Unreachable-1)), uint16(min(cur+3, Unreachable-1))
		qs, qc := int(side)&3, int(corner)&3
		for head[b] < tail[b] {
			i := int(ring[b][head[b]])
			head[b]++
			pending--
			if int(dist[i]) != cur {
				continue // Queued again since, at a lower distance.
			}
			for _, o := range sides {
				if j := i + o; open[j] != 0 && dist[j] > side {
					dist[j] = side
					ring[qs][tail[qs]] = uint32(j)
					tail[qs]++
					pending++
				}
			}
			for _, c := range corners {
				if j := i + c[0]; open[j] != 0 && open[i+c[1]] != 0 && open[i+c[2]] != 0 && dist[j] > corner {
					dist[j] = corner
					ring[qc][tail[qc]] = uint32(j)
					tail[qc]++
					pending++
				}
			}
		}
		// Drained: starting it over keeps the queue's working set small.
		head[b], tail[b] = 0, 0
	}
	return nil
}
