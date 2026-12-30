package instrument

import (
	"math"

	"github.com/soypat/inductance/audio/synth"
)

// MaxStrings is how many strings a [Guitar] can have, fingers play [Keys] and skins make a [Drum].
const MaxStrings = 8

// chunk is how many samples are made at a time.
const chunk = 64

// inaudible is how many dB are gone when a sound is over.
const inaudible = 80

// pair is what sounds one note at a time, twice: one sounds while the other falls silent. Without it a new note would cut
// off the one before, which clicks.
type pair[T any] struct {
	both [2]T
	turn uint8 // The one that was played last.
}

func (p *pair[T]) last() *T { return &p.both[p.turn] }
func (p *pair[T]) idle() *T { return &p.both[p.turn^1] }
func (p *pair[T]) swap()    { p.turn ^= 1 }

// atMost1 returns the lesser of x and 1. In Go's WebAssembly min of floats is a call, too slow for every sample.
func atMost1(x float32) float32 {
	if x > 1 {
		return 1
	}
	return x
}

// sides returns how loud each side is.
func sides(pan float32) (left, right float32) { return min(1-pan, 1), min(1+pan, 1) }

// span counts the samples of a note, from the first to the last.
type span struct{ now, end uint32 }

// stop ends it so many samples from now, or before.
func (s *span) stop(release uint32) { s.end = min(s.end, s.now+release) }

// samples returns so many seconds, as many as can be counted.
func samples(rate uint32, seconds float64) uint32 {
	return uint32(min(seconds*float64(rate), math.MaxUint32))
}

// keep returns what a sample leaves of a sound that fades by so many dB a second.
func keep(rate uint32, fade float32) float32 {
	return float32(math.Pow(10, -float64(fade)/(20*float64(rate))))
}

// turns returns the frequency as the part of a turn that a sample takes, 1<<32 being all of it.
func turns(rate uint32, hz float64) uint32 { return uint32(hz / float64(rate) * (1 << 32)) }

// sine returns the sine of an angle, of which 1<<32 is a whole turn, to a millionth.
func sine(angle uint32) float32 {
	x := float32(int32(angle)) * (1. / (1 << 30)) // In right angles, from -2 to 2.
	if x > 1 {
		x = 2 - x
	} else if x < -1 {
		x = -2 - x
	}
	y := x * x
	return x * (1.5707910 + y*(-0.6458929+y*(0.0794343-y*0.0043331)))
}

var _, _, _, _ synth.Voice = (*Guitar)(nil), (*Keys)(nil), (*Drum)(nil), (*Guiro)(nil)
