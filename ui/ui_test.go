package ui

import (
	"slices"
	"testing"

	"github.com/soypat/kui"
)

// fakeUI is a UI of one panel at x and y from 0 to 10 that senses every pointer event, with or
// without the focus.
type fakeUI struct{ focus bool }

func (f *fakeUI) TakesPointer(e *kui.Event) bool { return e.X < 10 && e.Y < 10 }
func (f *fakeUI) TakesKeys() bool                { return f.focus }

// step is a batch of events split at once, after setting the router and the UI as it says.
type step struct {
	grab, locked, focus, reset bool
	events                     []kui.Event
}

func TestRouter(t *testing.T) {
	const on, off = 5, 50 // Coordinates on the panel and off it.
	var tick int64
	// ev returns an event of kind from source src at (x, x), stamped with the next time: the
	// test names events by their time.
	ev := func(kind kui.EventKind, src uint8, x float32) kui.Event {
		tick++
		return kui.Event{Kind: kind, Source: src, X: x, Y: x, Time: tick}
	}
	down, move, up := kui.EventPointerDown, kui.EventPointerMove, kui.EventPointerUp
	tests := []struct {
		name      string
		steps     func() []step
		ui, world []int64 // Times of the events each side gets, in order.
	}{
		{
			name: "press on the UI holds through a drag off it",
			steps: func() []step {
				return []step{{events: []kui.Event{ev(down, 0, on), ev(move, 0, off), ev(up, 0, off)}}}
			},
			ui: []int64{1, 2, 3},
		},
		{
			name: "press on the world holds through a drag onto the UI",
			steps: func() []step {
				return []step{{events: []kui.Event{ev(down, 0, off), ev(move, 0, on), ev(up, 0, on)}}}
			},
			world: []int64{1, 2, 3},
		},
		{
			name: "hover goes to the UI, and to the world off it",
			steps: func() []step {
				return []step{{events: []kui.Event{ev(move, 0, on), ev(move, 0, off)}}}
			},
			ui: []int64{1, 2}, world: []int64{2},
		},
		{
			name: "two fingers apart",
			steps: func() []step {
				return []step{{events: []kui.Event{
					ev(down, 1, on), ev(down, 2, off), ev(move, 1, off), ev(move, 2, on), ev(up, 1, off), ev(up, 2, on),
				}}}
			},
			ui: []int64{1, 3, 5}, world: []int64{2, 4, 6},
		},
		{
			name: "cancel releases",
			steps: func() []step {
				return []step{{events: []kui.Event{ev(down, 0, on), ev(kui.EventPointerCancel, 0, on), ev(move, 0, off)}}}
			},
			ui: []int64{1, 2, 3}, world: []int64{3},
		},
		{
			name: "release without a press goes where it points",
			steps: func() []step {
				return []step{{events: []kui.Event{ev(up, 0, on), ev(up, 0, off), ev(move, 0, off)}}}
			},
			ui: []int64{1, 3}, world: []int64{2, 3},
		},
		{
			name: "scroll goes where it points",
			steps: func() []step {
				return []step{{events: []kui.Event{ev(kui.EventScroll, 0, on), ev(kui.EventScroll, 0, off)}}}
			},
			ui: []int64{1}, world: []int64{2},
		},
		{
			name: "locked sends pointers to the world",
			steps: func() []step {
				return []step{{locked: true, events: []kui.Event{ev(down, 0, on), ev(move, 0, on), ev(kui.EventScroll, 0, on), ev(up, 0, on)}}}
			},
			world: []int64{1, 2, 3, 4},
		},
		{
			name: "locked keeps a press the UI took",
			steps: func() []step {
				return []step{
					{events: []kui.Event{ev(down, 0, on)}},
					{locked: true, events: []kui.Event{ev(move, 0, off), ev(up, 0, off), ev(move, 0, on)}},
				}
			},
			ui: []int64{1, 2, 3}, world: []int64{4},
		},
		{
			name: "grab sends everything to the UI",
			steps: func() []step {
				return []step{{grab: true, events: []kui.Event{ev(down, 0, off), ev(kui.EventKeyDown, 0, 0), ev(kui.EventScroll, 0, off), ev(move, 0, off)}}}
			},
			ui: []int64{1, 2, 3, 4},
		},
		{
			name: "grab keeps a press the world took",
			steps: func() []step {
				return []step{
					{events: []kui.Event{ev(down, 0, off)}},
					{grab: true, events: []kui.Event{ev(move, 0, on), ev(up, 0, on), ev(move, 0, off)}},
				}
			},
			ui: []int64{4}, world: []int64{1, 2, 3},
		},
		{
			name: "keys follow the focus",
			steps: func() []step {
				return []step{
					{events: []kui.Event{ev(kui.EventKeyDown, 0, 0), ev(kui.EventText, 0, 0)}},
					{focus: true, events: []kui.Event{ev(kui.EventKeyUp, 0, 0), ev(kui.EventPreedit, 0, 0), ev(kui.EventSelect, 0, 0)}},
				}
			},
			ui: []int64{3, 4, 5}, world: []int64{1, 2},
		},
		{
			name: "window and game events go to both",
			steps: func() []step {
				return []step{{events: []kui.Event{
					ev(kui.EventResize, 0, 0), ev(kui.EventInsets, 0, 0), ev(kui.EventFocus, 0, 0), ev(kui.EventBlur, 0, 0),
					ev(kui.EventLifecycle, 0, 0), ev(kui.EventWake, 0, 0), ev(kui.EventFrame, 0, 0), ev(kui.EventPointerLeave, 0, on),
					ev(kui.EventExt0, 0, 0),
				}}}
			},
			ui: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9}, world: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9},
		},
		{
			name: "sources from 8 up go to the world",
			steps: func() []step {
				return []step{{grab: true, events: []kui.Event{ev(down, 8, on), ev(move, 9, on), ev(up, 255, on)}}}
			},
			world: []int64{1, 2, 3},
		},
		{
			name: "reset forgets presses",
			steps: func() []step {
				return []step{
					{events: []kui.Event{ev(down, 0, on), ev(down, 1, off)}},
					{reset: true, events: []kui.Event{ev(move, 0, off), ev(move, 1, on)}},
				}
			},
			ui: []int64{1, 3, 4}, world: []int64{2, 3},
		},
		{
			name: "a second press moves the hold",
			steps: func() []step {
				return []step{{events: []kui.Event{ev(down, 0, on), ev(down, 0, off), ev(move, 0, on)}}}
			},
			ui: []int64{1}, world: []int64{2, 3},
		},
	}
	for _, tt := range tests {
		tick = 0
		var (
			r         Router
			f         fakeUI
			ui, world []int64
			bufUI     [16]kui.Event
			bufWorld  [16]kui.Event
		)
		for _, s := range tt.steps() {
			r.Grab, r.Locked, f.focus = s.grab, s.locked, s.focus
			if s.reset {
				r.Reset()
			}
			nui, nworld, err := r.Split(bufUI[:], bufWorld[:], s.events, &f)
			if err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
			for _, e := range bufUI[:nui] {
				ui = append(ui, e.Time)
			}
			for _, e := range bufWorld[:nworld] {
				world = append(world, e.Time)
			}
		}
		if !slices.Equal(ui, tt.ui) || !slices.Equal(world, tt.world) {
			t.Errorf("%s: UI got %v and world %v, want %v and %v", tt.name, ui, world, tt.ui, tt.world)
		}
	}
}

func TestSplitShortBuffer(t *testing.T) {
	var r Router
	f := fakeUI{}
	events := []kui.Event{{Kind: kui.EventPointerDown, X: 5, Y: 5}, {Kind: kui.EventResize}}
	var ui, world [2]kui.Event
	for _, tt := range []struct {
		name      string
		ui, world []kui.Event
	}{
		{"short UI", ui[:1], world[:]},
		{"short world", ui[:], world[:1]},
	} {
		nui, nworld, err := r.Split(tt.ui, tt.world, events, &f)
		if err != kui.ErrShortBuffer || nui != 0 || nworld != 0 {
			t.Errorf("%s: got %d, %d, %v; want 0, 0, %v", tt.name, nui, nworld, err, kui.ErrShortBuffer)
		}
	}
	// Nothing was routed, so the press is not held: a move off the panel reaches the world.
	nui, nworld, err := r.Split(ui[:], world[:], []kui.Event{{Kind: kui.EventPointerMove, X: 50, Y: 50}}, &f)
	if err != nil || nui != 1 || nworld != 1 {
		t.Errorf("after short buffers: got %d, %d, %v; want 1, 1, nil", nui, nworld, err)
	}
	if allocs := testing.AllocsPerRun(10, func() { r.Split(ui[:], world[:], events, &f) }); allocs != 0 {
		t.Errorf("Split allocates %v times", allocs)
	}
}
