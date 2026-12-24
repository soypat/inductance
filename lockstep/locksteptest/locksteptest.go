// Package locksteptest checks that a sim is deterministic, by running it twice side by side.
package locksteptest

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/soypat/inductance/lockstep"
	"github.com/soypat/inductance/lockstep/audit"
)

// Diverge steps a and a twin on the same inputs for ticks ticks. The twin is made by fresh and
// loaded with a byte copy of a's state, at the start and again every every ticks (never if every
// is 0), as a peer that joins late would be: a sim that keeps state outside its state type
// diverges from its twin after a load. input makes the input of each tick, and may read a's
// state. Diverge returns the first tick after which the states differ and the fields that
// differ, with a's values as Old, or -1 if they never did.
func Diverge[S, C any](a lockstep.Machine[S, C], fresh func() lockstep.Machine[S, C], ticks, every int, input func(tick int, in *C)) (tick int, changes []audit.Change) {
	sa := a.State()
	wa := lockstep.Words(sa)
	var b lockstep.Machine[S, C]
	for tick := 1; tick <= ticks; tick++ {
		if b == nil || every > 0 && (tick-1)%every == 0 {
			b = fresh()
			copy(lockstep.Words(b.State()), wa)
		}
		var in C
		input(tick, &in)
		inB := in
		a.Step(&in)
		b.Step(&inB)
		if sb := b.State(); lockstep.Sum(wa) != lockstep.Sum(lockstep.Words(sb)) {
			if l, err := audit.LayoutOf(reflect.TypeFor[S]()); err == nil {
				l.Diff(lockstep.Bytes(sa), lockstep.Bytes(sb), func(c audit.Change) { changes = append(changes, c) })
			}
			return tick, changes
		}
	}
	return -1, nil
}

// Twin fails t unless the state type is plain and a and its twins stay equal over ticks ticks
// of input, as Diverge runs them. It names the first tick and the fields that differ.
func Twin[S, C any](t testing.TB, a lockstep.Machine[S, C], fresh func() lockstep.Machine[S, C], ticks, every int, input func(tick int, in *C)) {
	t.Helper()
	if err := audit.Plain(reflect.TypeFor[S]()); err != nil {
		t.Fatal(err)
	}
	tick, changes := Diverge(a, fresh, ticks, every, input)
	if tick < 0 {
		return
	}
	var s strings.Builder
	for i, c := range changes {
		if i == 8 {
			s.WriteString("\n\t...")
			break
		}
		fmt.Fprintf(&s, "\n\t%s: %d and %d", c.Path, c.Old, c.New)
	}
	t.Fatalf("the twins differ after tick %d:%s", tick, s.String())
}
