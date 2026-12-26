package inductance_test

import (
	"reflect"
	"slices"
	"testing"
	"unsafe"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/lockstep/audit"
)

// A command is 16 plain bytes, so it sits in state, logs and messages as is.
func TestCommandIsPlain(t *testing.T) {
	if err := audit.Plain(reflect.TypeFor[inductance.Command]()); err != nil {
		t.Error(err)
	}
	if n := unsafe.Sizeof(inductance.Command{}); n != 16 {
		t.Errorf("a command is %d bytes, want 16", n)
	}
}

// Push takes the sender from the host, never from the command; refuses the engine's kinds from
// any seat but the host's, and anything once full; keeps the order; and counts what it refused.
func TestCommandsPush(t *testing.T) {
	type push struct {
		from inductance.Seat
		kind inductance.CommandKind
		ok   bool
	}
	game := inductance.CommandGame
	for _, tc := range []struct {
		name          string
		cap           int
		pushes        []push
		want          []inductance.Seat // Senders kept, in order.
		lost, refused int
	}{
		{"a seat's game command", 2, []push{{3, game, true}}, []inductance.Seat{3}, 0, 0},
		{"order kept", 3, []push{{2, game, true}, {0, game + 1, true}, {1, game, true}}, []inductance.Seat{2, 0, 1}, 0, 0},
		{"a seat may not join", 2, []push{{3, inductance.CommandJoin, false}, {3, inductance.CommandBack, false}, {3, inductance.CommandNone, false}, {3, game - 1, false}}, nil, 0, 4},
		{"the host may", 3, []push{{inductance.Host, inductance.CommandJoin, true}, {inductance.Host, inductance.CommandLeave, true}, {inductance.Host, game, true}}, []inductance.Seat{inductance.Host, inductance.Host, inductance.Host}, 0, 0},
		{"full", 1, []push{{0, game, true}, {1, game, false}, {1, inductance.CommandJoin, false}}, []inductance.Seat{0}, 1, 1},
		{"no buffer", 0, []push{{0, game, false}}, nil, 1, 0},
	} {
		var c inductance.Commands
		c.Reset(make([]inductance.Command, 0, tc.cap))
		for _, p := range tc.pushes {
			// The sender claims to be seat 9 and the host: Push must not believe it.
			if ok := c.Push(p.from, inductance.Command{Kind: p.kind, From: 9}); ok != p.ok {
				t.Errorf("%s: push of %v from %d gave %v", tc.name, p.kind, p.from, ok)
			}
		}
		var got []inductance.Seat
		for _, x := range c.All() {
			got = append(got, x.From)
		}
		if !slices.Equal(got, tc.want) || c.Lost() != tc.lost || c.Refused() != tc.refused {
			t.Errorf("%s: kept %v, lost %d, refused %d; want %v, %d, %d", tc.name, got, c.Lost(), c.Refused(), tc.want, tc.lost, tc.refused)
		}
		c.Clear()
		if len(c.All()) != 0 || c.Lost() != tc.lost || c.Refused() != tc.refused {
			t.Errorf("%s: after Clear, %d held, lost %d, refused %d", tc.name, len(c.All()), c.Lost(), c.Refused())
		}
		c.Reset(make([]inductance.Command, 0, 1))
		if c.Lost() != 0 || c.Refused() != 0 {
			t.Errorf("%s: Reset kept the counters", tc.name)
		}
	}
}

// Pushing allocates nothing.
func TestPushDoesNotAllocate(t *testing.T) {
	var c inductance.Commands
	c.Reset(make([]inductance.Command, 0, 4))
	if n := testing.AllocsPerRun(100, func() {
		c.Clear()
		c.Push(1, inductance.Command{Kind: inductance.CommandGame})
		c.Push(inductance.Host, inductance.Command{Kind: inductance.CommandJoin})
	}); n != 0 {
		t.Errorf("%v allocations per push", n)
	}
}
