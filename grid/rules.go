// Package grid answers the questions a game asks of a tile map: whether a body fits, where it
// slides along the walls, how far a ray goes before something stops it, whether one point sees
// another, whether a body can walk straight between two, and which way leads around the walls
// to a goal. It works in fixed point and allocates nothing at run time, and its answers depend
// only on the bytes it is given, so every peer of a lockstep game gets the same answers.
//
// It is built in tiers, each knowing nothing of those above it:
//
//   - Tier 0, [Rules]: what blocks whom. A height per kind of cell for one class of query
//     (players, monsters, sight), optionally opened and closed by gate bytes in the sim state.
//   - Tier 1, [Cells] and [Walker]: one rectangle of cell bytes, and a cursor that steps along a
//     line cell by cell. Their loops treat what lies outside the rectangle as someone else's.
//   - Tier 2, [Query]: a fixed world of one rectangle, whose edge is a wall.
//   - Tier 3, [Field] and [Search]: the walking distance from every cell to the nearest goal,
//     and the way downhill. The distances are state agents read between refreshes; the search
//     that fills them, over a plane resolved from a Query, is scratch.
//
// A streamed world of chunks is a later tier 2 over the same tiers 0 and 1: each chunk is a
// Cells, and a query crosses from one to the next between runs of the same loops.
//
// The grid knows no doors, crates or windows. Cells are bytes of the game's numbering, rules are
// heights, and gates are bytes of the game's state, read in place. Blocking is data rather than a
// callback because a query visits a cell every few nanoseconds: the compiler does not inline a
// generic or interface call inside a loop that is not itself inlined.
package grid

import (
	"github.com/soypat/inductance"
	"github.com/soypat/inductance/fix"
)

//go:generate stringer -type=Stand -linecomment -output=stand_string.go

// Full is a height no ray passes over and no body stands on: a wall.
const Full = fix.Max

// MaxGates is how many gates a Rules reads.
const MaxGates = 4

// Stand says when a cell of a kind stands.
type Stand uint8

const (
	Always    Stand = iota // always
	WhileZero              // while zero
	WhileSet               // while set
)

// Rule is how high a kind of cell stands for one class of query. A Top of 0 lets everything
// through, Full stops every body and every ray, and a height between them stops every body and
// the rays that pass below it, as a crate stops a walker but not a shot over it.
//
// A gated rule stands only while its gate byte for the cell says so: WhileZero for a door until
// it is bought (the byte says whether it is open), WhileSet for a window while it has planks (the
// byte counts them). The game builds a table of rules at load, indexed by kind.
type Rule struct {
	Top   fix.Q
	Stand Stand
	Gate  uint8 // Which of the Rules' gates it reads, unless Stand is Always.
	_     [2]uint8
}

// Rules is one class of query, such as players, monsters or sight: a rule per kind of cell, and
// the gates the rules read. The rule table is the game's, viewed by Configure. A gate is a view of
// bytes in the sim state, such as which doors are open: attach it where the state lives, and
// again whenever the state moves, which is O(1).
//
// Bytes from a loaded state are not trusted: a kind with no rule is Full, and a gate byte past
// its view, or a gate never attached, stands at its rule's Top. A corrupt load blocks; it never
// panics. The zero value has no rules, so everything is Full.
type Rules struct {
	rule  []Rule
	gates [MaxGates][]uint8
}

// Configure views rule, the game's table indexed by kind, and detaches every gate. It returns
// ErrConfig for a rule whose Gate is MaxGates or more or whose Stand is unknown.
func (r *Rules) Configure(rule []Rule) error {
	for i := range rule {
		if rule[i].Gate >= MaxGates || rule[i].Stand > WhileSet {
			return inductance.ErrConfig
		}
	}
	*r = Rules{rule: rule}
	return nil
}

// Attach views gate i over b, bytes of the state indexed by the gate byte of each cell. It
// panics for i outside [0, MaxGates), which the programmer controls.
func (r *Rules) Attach(i int, b []uint8) {
	r.gates[i] = b
}

// top returns how high a cell of kind k with gate byte g stands.
func (r *Rules) top(k, g uint8) fix.Q {
	if int(k) >= len(r.rule) {
		return Full
	}
	ru := &r.rule[k]
	if ru.Stand == Always {
		return ru.Top
	}
	return r.stand(ru, g)
}

// stand returns how high a cell of gated rule ru with gate byte g stands. The table may have
// changed since Configure, as the game owns it, so the gate number is masked rather than trusted.
func (r *Rules) stand(ru *Rule, g uint8) fix.Q {
	view := r.gates[ru.Gate&(MaxGates-1)]
	if int(g) >= len(view) || (view[g] == 0) == (ru.Stand == WhileZero) {
		return ru.Top
	}
	return 0
}
