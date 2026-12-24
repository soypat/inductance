// Package arena holds what a sim's systems keep about the things in its arenas: dense lists
// of handles to sweep, and the graveyard that defers deletion to the next tick (DESIGN §9).
// Each is a view over a Header and an array of handles that live in sim state, next to the
// arena's own, so they are copied, checksummed and saved with it. Attach a view again after
// the state moves, as at the start of every tick.
package arena

import (
	"github.com/soypat/inductance"
	"github.com/soypat/intrusive"
)

// Header is the bookkeeping of a List or a Graveyard, in sim state next to its array.
type Header struct {
	Len  uint32 // Handles held, at the front of the array. The rest of the array is zero.
	Full uint32 // Adds refused because the array was full.
}

// List is a dense list of handles, over which a system sweeps the things it cares about rather
// than the whole arena. Add appends; Remove moves the last handle into the hole, so a thing
// that must be found fast keeps its position in the list, a back-index, in its own value, and
// the system fixes the moved thing's. Handles go stale when their thing is deleted: a sweep
// removes those it meets.
type List struct {
	h     *Header
	items []intrusive.Handle
}

// Attach makes l a view of h and items. It returns ErrConfig if either is missing, and
// ErrFormat if h holds more handles than items.
func (l *List) Attach(h *Header, items []intrusive.Handle) error {
	if h == nil || len(items) == 0 {
		return inductance.ErrConfig
	}
	if uint64(h.Len) > uint64(len(items)) {
		return inductance.ErrFormat
	}
	*l = List{h: h, items: items}
	return nil
}

// n returns the length, within the array however corrupt the header.
func (l *List) n() int { return min(int(l.h.Len), len(l.items)) }

// Len returns how many handles l holds.
func (l *List) Len() int { return l.n() }

// Cap returns how many handles l can hold.
func (l *List) Cap() int { return len(l.items) }

// Full returns how many adds l refused because it was full.
func (l *List) Full() int { return int(l.h.Full) }

// All returns the handles l holds, in list order. It aliases the list.
func (l *List) All() []intrusive.Handle { return l.items[:l.n()] }

// Add appends x and returns its position. If l is full it returns false and counts it.
func (l *List) Add(x intrusive.Handle) (pos int, ok bool) {
	n := l.n()
	if n == len(l.items) {
		l.h.Full++
		return -1, false
	}
	l.items[n] = x
	l.h.Len = uint32(n + 1)
	return n, true
}

// Remove takes out the handle at pos, moving the last handle into its place, and returns the
// moved handle, whose position is now pos; or the zero Handle if pos held the last one. A pos
// outside the list panics.
func (l *List) Remove(pos int) (moved intrusive.Handle) {
	last := l.n() - 1
	if uint(pos) > uint(last) {
		panic("arena: remove outside the list")
	}
	if pos != last {
		moved = l.items[last]
		l.items[pos] = moved
	}
	l.items[last] = intrusive.Handle{}
	l.h.Len = uint32(last)
	return moved
}

// Index returns the position of x in l, or -1. It is a linear search.
func (l *List) Index(x intrusive.Handle) int {
	for i, h := range l.All() {
		if h == x {
			return i
		}
	}
	return -1
}

// Graveyard defers deletion. A thing killed during a tick stays readable, and so does its
// subtree, until Flush frees them at the start of the next. Its handles live in sim state
// like a List's. Sized at the arena's capacity it never fills, as a thing is killed once.
//
// Kill and Dying search the graveyard: a tick that kills k things in trees of depth d costs
// O(k²·d) compares.
type Graveyard[T any, K comparable] struct {
	list List
	laot intrusive.LAOT[T, K] // A copy of the view, sharing its memory.
}

// Attach makes g a view of h and items, for the things of laot. It keeps a copy of the view
// laot, which shares laot's memory: attach g again after laot is reset or attached elsewhere.
// It returns ErrConfig unless items can hold every thing of laot.
func (g *Graveyard[T, K]) Attach(laot *intrusive.LAOT[T, K], h *Header, items []intrusive.Handle) error {
	if laot == nil || len(items) < laot.Cap() {
		return inductance.ErrConfig
	}
	if err := g.list.Attach(h, items); err != nil {
		return err
	}
	g.laot = *laot
	return nil
}

// Kill marks the thing h names to be freed, with its subtree, at the next Flush. It returns
// false, and marks nothing, if h is stale or the thing or one of its ancestors is dying.
func (g *Graveyard[T, K]) Kill(h intrusive.Handle) bool {
	if !g.laot.Resolve(h).IsValid() || g.Dying(h) {
		return false
	}
	_, ok := g.list.Add(h)
	return ok
}

// Dying reports whether the thing h names, or one of its ancestors, was killed since the last
// Flush.
func (g *Graveyard[T, K]) Dying(h intrusive.Handle) bool {
	dead := g.list.All()
	if len(dead) == 0 {
		return false
	}
	ref := g.laot.Resolve(h)
	for range g.laot.Cap() { // Proven: an ancestor chain visits each thing once, then ends.
		h := ref.Handle()
		if h == (intrusive.Handle{}) {
			return false
		}
		for _, d := range dead {
			if d == h {
				return true
			}
		}
		ref = ref.Parent()
	}
	return false
}

// Len returns how many things were killed since the last Flush, not counting their subtrees.
func (g *Graveyard[T, K]) Len() int { return g.list.Len() }

// Flush frees every thing killed since the last Flush, with its subtree, in the order they
// were killed. Call it at the start of a tick.
func (g *Graveyard[T, K]) Flush() {
	dead := g.list.All()
	for _, h := range dead {
		g.laot.Resolve(h).Delete() // Stale if an ancestor went first: Delete does nothing.
	}
	clear(dead)
	g.list.h.Len = 0
}
