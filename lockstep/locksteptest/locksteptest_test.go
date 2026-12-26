package locksteptest_test

import (
	"slices"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/lockstep"
	"github.com/soypat/inductance/lockstep/audit"
	"github.com/soypat/inductance/lockstep/internal/toy"
	"github.com/soypat/inductance/lockstep/locksteptest"
	"github.com/soypat/inductance/rng"
)

type state struct {
	Tick uint32
	Sum  int32
	Tags [2]uint16
}

type machine struct {
	s      state
	flipAt uint32 // At this tick Tags[1] gains one: a bug of one peer.
	hidden uint32 // Steps since made: state outside the state type, which a load misses.
	leaks  bool   // Whether hidden changes the state.
}

func (m *machine) State() *state { return &m.s }

func (m *machine) Step(in *int32) {
	m.s.Tick++
	m.s.Sum += *in
	if m.hidden++; m.leaks && m.hidden%7 == 0 {
		m.s.Tags[0]++
	}
	if m.s.Tick == m.flipAt {
		m.s.Tags[1]++
	}
}

func TestDiverge(t *testing.T) {
	for _, tc := range []struct {
		name   string
		twin   machine // What fresh makes.
		leaks  bool
		every  int
		tick   int
		change []audit.Change
	}{
		{"deterministic", machine{}, false, 0, -1, nil},
		{"deterministic, reloaded", machine{}, false, 10, -1, nil},
		{"the twin's bug at tick 100", machine{flipAt: 100}, false, 0, 100, []audit.Change{{Path: "Tags[1]", Old: 0, New: 1}}},
		{"the twin's bug, reloaded", machine{flipAt: 100}, false, 30, 100, []audit.Change{{Path: "Tags[1]", Old: 0, New: 1}}},
		{"state outside, never reloaded", machine{leaks: true}, true, 0, -1, nil},
		// At tick 14, a's hidden count reaches 14 and the twin's, loaded at tick 11, reaches 4.
		{"state outside, reloaded", machine{leaks: true}, true, 10, 14, []audit.Change{{Path: "Tags[0]", Old: 2, New: 1}}},
	} {
		a := &machine{leaks: tc.leaks}
		fresh := func() lockstep.Machine[state, int32] { m := tc.twin; return &m }
		tick, change := locksteptest.Diverge(a, fresh, 1000, tc.every, func(tick int, in *int32) { *in = int32(tick * 3) })
		if tick != tc.tick || !slices.Equal(change, tc.change) {
			t.Errorf("%s: diverged after tick %d with %v, want %d with %v", tc.name, tick, change, tc.tick, tc.change)
		}
	}
}

// The toy sim is deterministic over garbage input, and holds no state outside its World: twins
// loaded from it at any time stay with it.
func TestToyTwin(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3, 4} {
		a := toy.New(seed)
		r := rng.New(seed)
		var (
			ctl  [toy.Players]toy.Cmd
			cmds [1]inductance.Command
		)
		locksteptest.Twin(t, a, func() lockstep.Machine[toy.World, toy.Input] { return &toy.Sim{} }, 5000, 97, func(tick int, in *toy.Input) {
			for i := range ctl {
				if r.IntN(10) == 0 {
					ctl[i] = toy.Cmd{Aim: fix.Angle(r.Uint32()), Buttons: uint16(r.Uint32())}
				}
			}
			in.Controls, in.Commands = ctl[:], nil
			if r.IntN(20) == 0 { // A move, which makes sense or not.
				cmds[0] = inductance.Command{Kind: toy.Move, From: inductance.Seat(r.IntN(4)), Args: [3]int32{int32(r.IntN(10)) - 1, int32(r.IntN(10)) - 1}}
				in.Commands = cmds[:]
			}
		})
	}
}
