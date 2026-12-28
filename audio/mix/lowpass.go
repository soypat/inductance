package mix

import (
	"math"

	"github.com/soypat/inductance/audio"
)

const (
	// A cutoff is a pitch: semitones above audio.MinCutoff, 16.16. The table holds the filter's
	// tangent at each semitone up to the highest cutoff, 119.6 semitones, and one past it.
	pitchBits = 16
	maxPitch  = 121

	// The tangent has 24 fractional bits, and is at most 6.4 (0.45 of the rate). The
	// coefficients have 30 and are below 1.
	tanBits  = 24
	coefBits = 30
	damping  = 23726566 // √2 with tanBits, for 12 dB an octave without a peak (Butterworth's).
)

// Every bus has a bit of Mixer.dull.
const _ = uint8(1<<audio.MaxBuses - 1)

// lowPass dulls a bus. It is a state-variable filter in the trapezoidal form of Zavalishin and
// Simper, which stays steady while its cutoff moves. The cutoff glides in pitch, so a fall from
// 20 kHz to 700 Hz takes as long for each octave. Turned on and off, the filter fades in and out
// over a block, as the voices it starts on are already sounding.
type lowPass struct {
	on   bool // The voices of the bus go through the filter.
	fade int8 // Over the next block: 1 fades from the voices to the filter, -1 back.
	open bool // On the way to no cutoff: off once there.

	hz    float32 // Cutoff last asked for: the same one again changes nothing.
	pitch int32   // Cutoff now.
	goal  int32   // Where pitch is going,
	move  int32   // by so much a frame,
	left  uint32  // for so many frames more.

	a1, a2, a3 int64       // Coefficients at pitch.
	s          [2][2]int64 // The two integrators of each side, at the bus's level,
	e          [2][2]int64 // and what was left over below a unit of each, coefBits.
}

// lowTable fills t with the tangent of each semitone at rate, up to the highest cutoff, and
// returns that cutoff as a pitch.
func lowTable(t *[maxPitch + 1]int32, rate uint32) (top int32) {
	hz := min(audio.MaxCutoff, 0.45*float64(rate))
	semis := 12 * math.Log2(hz/audio.MinCutoff)
	for i := range int(semis) + 2 {
		f := audio.MinCutoff * math.Exp2(float64(i)/12)
		t[i] = int32(math.Tan(math.Pi*f/float64(rate)) * (1 << tanBits))
	}
	return int32(semis * (1 << pitchBits))
}

// set moves the cutoff to hz, or toward none for 0 and from the top up, over fade frames.
func (f *lowPass) set(hz float32, fade uint32, top int32, t *[maxPitch + 1]int32) {
	if hz == f.hz {
		return
	}
	f.hz = hz
	pitch := top
	if hz > 0 {
		pitch = int32(12 * math.Log2(float64(max(hz, audio.MinCutoff))/audio.MinCutoff) * (1 << pitchBits))
	}
	f.open = pitch >= top
	switch {
	case f.open && (!f.on || f.fade > 0): // Nothing has gone through it yet.
		*f = lowPass{hz: hz}
		return
	case f.open:
		pitch = top
	case !f.on:
		*f = lowPass{on: true, fade: 1, hz: hz, pitch: top}
		f.tune(t)
	}
	f.goal, f.left = pitch, fade
	f.move = (pitch - f.pitch) / int32(fade)
}

// tune works out the coefficients at the pitch now: one division.
func (f *lowPass) tune(t *[maxPitch + 1]int32) {
	i, frac := f.pitch>>pitchBits, int64(f.pitch&(1<<pitchBits-1))
	g := int64(t[i]) + (int64(t[i+1])-int64(t[i]))*frac>>pitchBits
	f.a1 = 1 << (coefBits + tanBits) / (1<<tanBits + g*(g+damping)>>tanBits)
	f.a2 = f.a1 * g >> tanBits
	f.a3 = f.a2 * g >> tanBits
}

// run filters wet, which holds the bus's voices for a block, and adds it to acc. While the cutoff
// moves, the coefficients go from where they are to where the block ends a little each frame. It
// turns the filter off once it is open.
func (f *lowPass) run(wet, acc []int32, t *[maxPitch + 1]int32) {
	n := uint32(len(wet) / 2)
	a1, a2, a3 := f.a1, f.a2, f.a3
	var d1, d2, d3 int64
	if f.left > 0 {
		if f.left <= n {
			f.pitch, f.left = f.goal, 0
			if f.open {
				f.fade = -1
			}
		} else {
			f.pitch += f.move * int32(n)
			f.left -= n
		}
		f.tune(t)
		d1, d2, d3 = (f.a1-a1)/int64(n), (f.a2-a2)/int64(n), (f.a3-a3)/int64(n)
	}
	// Each step of an integrator drops bits below a unit, which at a low cutoff may be all of
	// it: the filter would never settle. What is dropped is carried to the next step instead.
	const frac = 1<<coefBits - 1
	l0, l1, r0, r1 := f.s[0][0], f.s[0][1], f.s[1][0], f.s[1][1]
	el0, el1, er0, er1 := f.e[0][0], f.e[0][1], f.e[1][0], f.e[1][1]
	for i := 0; i+1 < len(wet); i += 2 {
		a1, a2, a3 = a1+d1, a2+d2, a3+d3
		x, y := int64(wet[i]), int64(wet[i+1])
		v := x - l1
		p, q := a1*l0+a2*v+el0, a2*l0+a3*v+el1
		el0, el1 = p&frac, q&frac
		l := l1 + q>>coefBits
		l0, l1 = 2*(p>>coefBits)-l0, 2*l-l1
		v = y - r1
		p, q = a1*r0+a2*v+er0, a2*r0+a3*v+er1
		er0, er1 = p&frac, q&frac
		r := r1 + q>>coefBits
		r0, r1 = 2*(p>>coefBits)-r0, 2*r-r1
		if f.fade != 0 { // A block in a filter's life: a branch that goes one way.
			w := int64(i/2 + 1)
			if f.fade < 0 {
				w = int64(n) - w
			}
			l, r = x+(l-x)*w/int64(n), y+(r-y)*w/int64(n)
		}
		acc[i] += int32(l)
		acc[i+1] += int32(r)
	}
	// Settled below a step of the output, it would sound on as a step: let it go.
	if quiet(l0) && quiet(l1) && quiet(r0) && quiet(r1) {
		l0, l1, r0, r1, el0, el1, er0, er1 = 0, 0, 0, 0, 0, 0, 0, 0
	}
	f.s = [2][2]int64{{l0, l1}, {r0, r1}}
	f.e = [2][2]int64{{el0, el1}, {er0, er1}}
	if f.fade < 0 {
		*f = lowPass{}
	}
	f.fade = 0
}

// quiet reports whether a level is below a step of the output.
func quiet(x int64) bool { return uint64(x+1<<accBits) < 2<<accBits }
