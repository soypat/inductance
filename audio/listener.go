package audio

import "github.com/soypat/geometry/ms3"

// Listener places sounds of the world around a pair of ears. The view fills it from its camera.
type Listener struct {
	Pos   ms3.Vec
	Right ms3.Vec // Unit vector toward the right ear.
	// Rolloff is how fast sounds fade with distance d: their gain is divided by 1 + Rolloff·d².
	Rolloff float32
	Far     float32 // Nothing is heard from farther away.
}

// Hear returns how a sound of the given gain at a point sounds at the ears, at a Rate of 1. It
// returns false if it is too far to be heard: do not play it.
func (l *Listener) Hear(at ms3.Vec, gain float32) (p Params, audible bool) {
	to := ms3.Sub(at, l.Pos)
	d2 := ms3.Dot(to, to)
	if !(d2 <= l.Far*l.Far) {
		return Params{Rate: 1}, false
	}
	p = Params{Gain: gain / (1 + l.Rolloff*d2), Rate: 1}
	// Within a unit of the ears the side fades to the middle, so that a sound passing through
	// the listener does not jump from one ear to the other.
	p.Pan = ms3.Dot(to, l.Right) / max(ms3.Norm(to), 1)
	return p, true
}
