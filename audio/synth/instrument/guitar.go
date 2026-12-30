// Package instrument has instruments that play notes. Each has methods for what hands do to a real one, such as
// Guitar.Pluck, and is a synth.Voice, whose Play has it read a note of a score and do just that. How the instruments sound
// was measured on recordings of the real ones, or is up to who configures them.
//
// None can tell whether it is heard as it plays or stored for later: see synth.Song.
package instrument

import (
	"math"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio/synth"
)

// GuitarConfig describes a guitar and who plays it.
type GuitarConfig struct {
	Open  []float32 // The pitch of each open string, from the lowest. Lent.
	Dull  float32   // Of the strings: what they lose at 4 kHz, in dB a second. New ones are bright, thick ones dull.
	Touch Touch     // Of the hand that plucks.
	Sway  float32   // Of the hand on the frets: how far it bends notes that last, in half tones.
	Gain  float32
	Pan   float32 // From -1 for left to 1 for right: the other side gets quieter.
	// Body is what FillGuitarBody makes. It is lent and only read, so guitars may share it. Allocate makes one if it
	// is nil, and Configure leaves the strings on nothing, which sounds like a harp.
	Body []float32
}

// Touch is what plucks a string, and where.
type Touch struct {
	Edge  float32 // What lies above it, in Hz, is weak from the start: a thumb is dull, a nail bright.
	Where float32 // Distance from the bridge, in parts of the string.
}

// Nail is bright, for a tune.
func Nail() Touch { return Touch{Edge: 7000, Where: 0.27} }

// Finger is the tip of one, for chords.
func Finger() Touch { return Touch{Edge: 3500, Where: 0.23} }

// Thumb is for the bass.
func Thumb() Touch { return Touch{Edge: 420, Where: 0.28} }

// Nylon returns a guitar with nylon strings and the usual tuning, for a tune: played with the nail, while the other hand
// trembles on notes that last.
func Nylon() GuitarConfig {
	return GuitarConfig{Open: []float32{-29, -24, -19, -14, -10, -5}, Dull: 32, Touch: Nail(), Sway: 0.13, Gain: 0.4}
}

// Bass returns a guitar with four thick strings, an octave lower, played with the thumb.
func Bass() GuitarConfig {
	return GuitarConfig{Open: []float32{-41, -36, -31, -26}, Dull: 150, Touch: Thumb(), Gain: 0.36}
}

// Size returns how many samples of buffer Configure needs.
func (cfg *GuitarConfig) Size(rate uint32) (n int) {
	for _, open := range cfg.Open {
		n += 2 * synth.StringSize(rate, open)
	}
	return n
}

// Guitar is a guitar. Every string sounds one note at a time.
type Guitar struct {
	cfg     GuitarConfig
	how     synth.Pluck
	strings [MaxStrings]pair[synth.String]
	mono    [chunk]float32
}

// Allocate configures g with memory of its own.
func (g *Guitar) Allocate(rate uint32, cfg GuitarConfig) error {
	if rate > 768000 || len(cfg.Open) > MaxStrings {
		return inductance.ErrConfig
	}
	for _, open := range cfg.Open {
		if !(open >= -69) { // See synth.String.Configure.
			return inductance.ErrConfig
		}
	}
	if cfg.Body == nil {
		cfg.Body = make([]float32, GuitarBodySize(rate))
		FillGuitarBody(cfg.Body, rate)
	}
	return g.Configure(rate, cfg, make([]float32, cfg.Size(rate)))
}

// Configure sets what is played on. buf holds the strings: at least cfg.Size samples, which the caller lends.
func (g *Guitar) Configure(rate uint32, cfg GuitarConfig, buf []float32) error {
	if len(cfg.Open) == 0 || len(cfg.Open) > MaxStrings || !(cfg.Pan >= -1 && cfg.Pan <= 1) || cfg.Gain != cfg.Gain {
		return inductance.ErrConfig
	}
	*g = Guitar{cfg: cfg, how: synth.Pluck{Edge: cfg.Touch.Edge, Where: cfg.Touch.Where, Dull: cfg.Dull, Sway: cfg.Sway}}
	for i, open := range cfg.Open {
		for k := range g.strings[i].both {
			n := min(synth.StringSize(rate, open), len(buf))
			if err := g.strings[i].both[k].Configure(rate, open, buf[:n]); err != nil {
				return err
			}
			buf = buf[n:]
		}
	}
	return nil
}

// Pluck presses a string at a fret and plucks it. Each fret is a half tone, and 0 is the open string. What the string
// sounded ends. It is damped after long samples, or goes on until it dies away or Damp if long is 0. Pluck returns
// inductance.ErrBound, and changes nothing, if there is no such string or fret.
func (g *Guitar) Pluck(str uint8, fret, loud float32, long uint32) error {
	if int(str) >= len(g.cfg.Open) || !(fret >= 0) {
		return inductance.ErrBound
	}
	s := &g.strings[str]
	if err := s.idle().Pluck(g.cfg.Open[str]+fret, loud*g.cfg.Gain, long, g.cfg.Body, &g.how); err != nil {
		return err
	}
	s.last().Stop()
	s.swap()
	return nil
}

// Damp lays a finger on a string, which silences it within 40 ms.
func (g *Guitar) Damp(str uint8) {
	if int(str) < len(g.cfg.Open) {
		g.strings[str].last().Stop()
	}
}

// Play implements synth.Voice: it plucks n.String at the fret where n.Pitch is.
func (g *Guitar) Play(n synth.Note) error {
	if int(n.String) >= len(g.cfg.Open) {
		return inductance.ErrBound
	}
	return g.Pluck(n.String, n.Pitch-g.cfg.Open[n.String], n.Loud, n.Long)
}

// Reset implements synth.Voice.
func (g *Guitar) Reset() {
	for i := range g.strings {
		s := &g.strings[i]
		s.both[0].Reset()
		s.both[1].Reset()
		s.turn = 0 // Or they add up in another order, and round another way.
	}
}

// AddTo implements synth.Voice.
func (g *Guitar) AddTo(left, right []float32) (sounds bool) {
	toLeft, toRight := sides(g.cfg.Pan)
	for len(left) > 0 {
		b := g.mono[:min(len(left), len(g.mono))]
		clear(b)
		sounds = false
		for i := range g.cfg.Open {
			for k := range g.strings[i].both {
				if g.strings[i].both[k].AddTo(b) {
					sounds = true
				}
			}
		}
		for i, x := range b {
			left[i] += toLeft * x
			right[i] += toRight * x
		}
		left, right = left[len(b):], right[len(b):]
	}
	return sounds
}

// Strum has the hand run across the strings from the lowest, instead of plucking all at once: each note is delayed by so many
// seconds for every string below its own. The notes are the caller's and changed in place, as synth.AppendScore returns
// them.
func Strum(notes []synth.Note, rate uint32, each float64) {
	for i := range notes {
		notes[i].At += uint32(each * float64(notes[i].String) * float64(rate))
	}
}

// The air and the wood of a guitar.
var guitarModes = [...]synth.Mode{
	{Hz: 98, Q: 14, Gain: 1.6}, {Hz: 196, Q: 22, Gain: 1.8}, {Hz: 238, Q: 25, Gain: -0.9}, {Hz: 292, Q: 25, Gain: 0.9},
	{Hz: 388, Q: 28, Gain: -1.3}, {Hz: 466, Q: 30, Gain: 0.8}, {Hz: 548, Q: 30, Gain: 1.1}, {Hz: 671, Q: 30, Gain: -0.9},
	{Hz: 783, Q: 32, Gain: 0.8}, {Hz: 921, Q: 32, Gain: -1}, {Hz: 1090, Q: 34, Gain: 0.8}, {Hz: 1310, Q: 34, Gain: 0.9},
	{Hz: 1570, Q: 34, Gain: -0.9}, {Hz: 1880, Q: 34, Gain: 0.8}, {Hz: 2260, Q: 34, Gain: -0.9}, {Hz: 2710, Q: 32, Gain: 0.8},
	{Hz: 3240, Q: 30, Gain: 0.8}, {Hz: 3890, Q: 28, Gain: -0.7}, {Hz: 4700, Q: 26, Gain: 0.6}, {Hz: 5900, Q: 24, Gain: -0.6},
}

// GuitarBodySize returns how many samples the box of a guitar rings for: an eighth of a second.
func GuitarBodySize(rate uint32) int { return int(rate / 8) }

// FillGuitarBody fills dst with what the box of a guitar makes of a knock on its bridge, as synth.String.Pluck takes it. The
// caller owns dst, of GuitarBodySize samples: with less, the box falls silent sooner.
func FillGuitarBody(dst []float32, rate uint32) {
	clear(dst)
	synth.Ring(dst, rate, guitarModes[:])
	// The knock itself goes through too, and a box moves more air below 650 Hz.
	warm := 2 * math.Pi * 650 / float64(rate)
	low, fall := 1.6*warm, math.Exp(-warm)
	sum := 1.0
	for i, x := range dst {
		sum += float64(x) + low
		low *= fall
		dst[i] = float32(sum)
	}
}
