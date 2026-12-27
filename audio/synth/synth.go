// Package synth makes sound out of nothing but numbers: the parts that vibrate in physical things, and what plays
// notes on them. Package instrument builds instruments from these parts, and games may build others.
//
// The parts are strings ([String]), what rings when struck ([Ring]), waves ([FillWave]), noise ([FillNoise]), filters
// ([Filter]) and what a place does to a sound ([Effect]). A [Voice] plays notes on them, and a [Song] plays what is written
// for several voices.
//
// A song is the same sound whether it is played or stored, and neither its voices nor its notes can tell. It is an
// audio.Source, so a player asks it for samples as it goes: it takes no time to load and is never in memory. Who wants it
// there reads it into a buffer beforehand: see [Song.Read].
//
// Everything works in blocks of float32 samples, and sounds the same however a sound is cut into blocks. Pitches are in half
// tones above the A of 440 Hz.
//
// # Memory
//
// Nothing here allocates but the methods called Allocate, which call Configure with a buffer of their own. The caller owns
// every buffer given to a Configure and lends it until the next one. Blocks are lent for the call.
//
// # Concurrency
//
// None: one goroutine at a time. Once a song is loaded in a player, the song, its voices and its effect are the player's.
package synth

import (
	"math"

	"github.com/soypat/inductance/rng"
)

// Hz returns the frequency of a pitch.
func Hz(pitch float32) float64 { return 440 * math.Exp2(float64(pitch)/12) }

// Note is one note for a [Voice]: 20 bytes without pointers.
type Note struct {
	At    uint32  // When it starts, in samples from the beginning.
	Long  uint32  // Samples until it is stopped. 0 lets it ring until it dies away.
	Pitch float32 // Half tones above the A of 440 Hz.
	Loud  float32 // 1 is usual.
	// String is which part of the instrument sounds: a string, the finger on a key, a skin. A part has one note at a time.
	String uint8
}

// Voice plays notes. It holds what is sounding and knows nothing of the notes to come.
type Voice interface {
	// Play starts n with the next sample, whatever its At. What sounds on the same string stops. It returns
	// inductance.ErrBound, and changes nothing, if the instrument has no such string or not that pitch on it.
	Play(n Note) error
	// AddTo adds the next samples to both sides, which are equally long. It returns false if there is nothing more to
	// hear until the next Play.
	AddTo(left, right []float32) bool
	// Reset silences it at once and has it sound from here on as it did after it was configured.
	Reset()
}

// Effect changes a sound as it goes by, and has a memory of it.
type Effect interface {
	// Run changes the next samples of both sides, equally long, in place.
	Run(left, right []float32)
	// Reset forgets the sound under way.
	Reset()
}

// FillWave fills dst with one turn of a wave: the sum of sines of that loudness, the first of which turns once, the second
// twice and so on.
func FillWave(dst []float32, partials ...float32) {
	for i := range dst {
		var sum float64
		for k, loud := range partials {
			sum += float64(loud) * math.Sin(2*math.Pi*float64((k+1)*i%len(dst))/float64(len(dst)))
		}
		dst[i] = float32(sum)
	}
}

// FillNoise fills dst with white noise between -1 and 1.
func FillNoise(dst []float32, r *rng.PCG32) {
	for i := range dst {
		dst[i] = float32(int32(r.Uint32())) / (1 << 31)
	}
}

// Mode is one way in which a thing rings.
type Mode struct {
	Hz   float32
	Q    float32 // How long, in turns: after Q of them a 23rd of it is left.
	Gain float32 // How much louder this frequency comes out than it went in.
}

// Ring adds to dst what is heard of a thing with those modes when it is struck once, from the moment of the blow on.
// Modes too high for the rate are left out.
func Ring(dst []float32, rate uint32, modes []Mode) {
	for _, m := range modes {
		if 2*m.Hz >= float32(rate) {
			continue
		}
		// Every sample turns the wave by the same angle and makes it a little smaller, which saves computing sines.
		fall := math.Pi * float64(m.Hz) / (float64(m.Q) * float64(rate))
		turnSin, turnCos := math.Sincos(2 * math.Pi * float64(m.Hz) / float64(rate))
		keep := math.Exp(-fall)
		turnSin, turnCos = turnSin*keep, turnCos*keep
		sin, cos := 0.0, 2*fall*float64(m.Gain)
		for i := range dst {
			dst[i] += float32(sin)
			sin, cos = sin*turnCos+cos*turnSin, cos*turnCos-sin*turnSin
		}
	}
}

// Filter lets part of the frequencies through. The zero value lets nothing through.
type Filter struct{ b0, b1, b2, a1, a2, x1, x2, y1, y2 float32 }

// LowPass makes f cut what lies above hz, by 12 dB an octave, and forget what it heard.
func (f *Filter) LowPass(rate uint32, hz float32) {
	cos, alpha := corner(rate, hz)
	f.set((1-cos)/2, 1-cos, (1-cos)/2, cos, alpha)
}

// HighPass makes f cut what lies below hz, by 12 dB an octave, and forget what it heard.
func (f *Filter) HighPass(rate uint32, hz float32) {
	cos, alpha := corner(rate, hz)
	f.set((1+cos)/2, -1-cos, (1+cos)/2, cos, alpha)
}

// BandPass makes f let through what lies around hz, the less of its surroundings the greater q, and forget what it heard.
func (f *Filter) BandPass(rate uint32, hz, q float32) {
	cos, alpha := corner(rate, hz)
	alpha /= math.Sqrt2 * float64(q)
	f.set(alpha, 0, -alpha, cos, alpha)
}

func corner(rate uint32, hz float32) (cos, alpha float64) {
	sin, cos := math.Sincos(2 * math.Pi * min(float64(hz)/float64(rate), 0.49))
	return cos, sin / math.Sqrt2
}

func (f *Filter) set(b0, b1, b2, cos, alpha float64) {
	a0 := 1 + alpha
	*f = Filter{b0: float32(b0 / a0), b1: float32(b1 / a0), b2: float32(b2 / a0), a1: float32(-2 * cos / a0), a2: float32((1 - alpha) / a0)}
}

// Run filters the next samples in place.
func (f *Filter) Run(b []float32) {
	x1, x2, y1, y2 := f.x1, f.x2, f.y1, f.y2
	for i, x := range b {
		y := f.b0*x + f.b1*x1 + f.b2*x2 - f.a1*y1 - f.a2*y2
		x2, x1, y2, y1 = x1, x, y1, y
		b[i] = y
	}
	f.x1, f.x2, f.y1, f.y2 = x1, x2, y1, y2
}
