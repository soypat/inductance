// Package ui joins kui, the vocabulary of user interfaces, to the engine. It imports only kui's
// root package: the event queue, the widgets and the painters are a game's choice of kui2go,
// kuiscene and kuisoft, or its own code, handed in through kui's interfaces and the ones here.
//
// A frame drains the platform's input, splits it with a [Router] between the UI and the world,
// steps the UI with its share and turns the world's share into commands. The UI then paints a
// kui.DrawList, which a kui.Painter shows: [github.com/soypat/inductance/ui/uisoft.Overlay] on
// the CPU, or a GPU painter.
package ui

import "github.com/soypat/kui"

// Taker is what a [Router] asks of the game's UI. A kuiscene.Scene answers it in two methods:
//
//	func (s scene) TakesPointer(e *kui.Event) bool {
//		sense := gesture.SensePress | gesture.SenseDrag | gesture.SenseHover
//		if e.Kind == kui.EventScroll {
//			sense = gesture.SenseScroll
//		}
//		return s.HitTest(kui.Point{X: e.X, Y: e.Y}, sense) != 0
//	}
//	func (s scene) TakesKeys() bool { return s.Focus() != 0 }
type Taker interface {
	// TakesPointer reports whether a node of the UI at e's position senses pointer event e.
	TakesPointer(e *kui.Event) bool
	// TakesKeys reports whether keys and text are the UI's: one of its nodes has the focus.
	TakesKeys() bool
}

// maxSources is how many pointer sources a Router follows: the mouse and seven fingers, as
// kui's gestures do.
const maxSources = 8

// Router splits input between the UI and the world. The UI sees input first and the world gets
// what the UI does not take, as in Recoil, whose UI receivers see a press before the camera and
// selection do. A pointer stays with whoever took its press until it is released, so a drag that
// starts on a button never moves the camera. Each finger is a pointer of its own: a thumb on an
// on-screen stick and a finger aiming at the world are routed apart.
//
// | Event | Goes to |
// |---|---|
// | press | the UI if TakesPointer, else the world; it holds the pointer |
// | move | the holder; with none, the UI (for hover), and the world too unless TakesPointer |
// | release, cancel | the holder, which lets go; with none, as a press |
// | scroll | the UI if TakesPointer, else the world |
// | key, text, preedit, select | the UI if TakesKeys, else the world |
// | resize, insets, focus, blur, lifecycle, wake, frame, leave, game kinds | both |
//
// Pointer sources from 8 up, which kui's gestures do not follow, always go to the world.
//
// A Router is used from one goroutine. It takes 4 bytes; the zero value routes by the Taker alone.
type Router struct {
	// Grab sends every event to the UI, as when a modal menu is open. A pointer the world holds
	// still goes to the world until it is released.
	Grab bool
	// Locked sends pointer events to the world, as when the pointer is locked to aim in first
	// person. A pointer the UI holds still goes to the UI until it is released.
	Locked bool
	ui     uint8 // Bit s: pointer source s pressed on the UI and not yet released.
	world  uint8 // Bit s: pressed on the world.
}

// Split writes the events of events that the UI takes to ui and the others to world, in order,
// and returns how many it wrote to each; some, such as a resize, go to both. ui and world are
// the caller's and must each hold len(events): otherwise Split routes nothing and returns
// kui.ErrShortBuffer. Text stays in the caller's queue, where either side reads it with
// DrainTextEvent.
func (r *Router) Split(ui, world, events []kui.Event, t Taker) (nui, nworld int, err error) {
	if len(ui) < len(events) || len(world) < len(events) {
		return 0, 0, kui.ErrShortBuffer
	}
	for i := range events {
		e := &events[i]
		toUI, toWorld := r.route(e, t)
		if toUI {
			ui[nui] = *e
			nui++
		}
		if toWorld {
			world[nworld] = *e
			nworld++
		}
	}
	return nui, nworld, nil
}

// Reset forgets which pointers are held: after the window loses focus, or the UI is rebuilt.
func (r *Router) Reset() { r.ui, r.world = 0, 0 }

// route returns where e goes and keeps track of held pointers.
func (r *Router) route(e *kui.Event, t Taker) (toUI, toWorld bool) {
	switch e.Kind {
	case kui.EventPointerDown, kui.EventPointerMove, kui.EventPointerUp, kui.EventPointerCancel, kui.EventScroll:
		return r.pointer(e, t)
	case kui.EventKeyDown, kui.EventKeyUp, kui.EventText, kui.EventPreedit, kui.EventSelect:
		toUI = r.Grab || t.TakesKeys()
		return toUI, !toUI
	}
	return true, true
}

// pointer routes pointer event e.
func (r *Router) pointer(e *kui.Event, t Taker) (toUI, toWorld bool) {
	if e.Source >= maxSources {
		return false, true
	}
	bit := uint8(1) << e.Source
	held := r.ui&bit != 0 || r.world&bit != 0
	switch e.Kind {
	case kui.EventPointerMove:
		switch {
		case held:
			return r.ui&bit != 0, r.world&bit != 0
		case r.Grab:
			return true, false
		case r.Locked:
			return false, true
		}
		return true, !t.TakesPointer(e) // The UI follows hover even off its nodes.
	case kui.EventPointerUp, kui.EventPointerCancel:
		if held {
			toUI, toWorld = r.ui&bit != 0, r.world&bit != 0
			r.ui &^= bit
			r.world &^= bit
			return toUI, toWorld
		}
	}
	switch {
	case r.Grab:
		toUI = true
	case r.Locked:
		toUI = false
	default:
		toUI = t.TakesPointer(e)
	}
	if e.Kind == kui.EventPointerDown {
		r.ui &^= bit
		r.world &^= bit
		if toUI {
			r.ui |= bit
		} else {
			r.world |= bit
		}
	}
	return toUI, !toUI
}
