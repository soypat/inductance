package instrument

import (
	"math/bits"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio/synth"
)

// MaxReeds is how many reeds can sound for each key.
const MaxReeds = 3

// Reed is one of the waves that sound for a key.
type Reed struct {
	// Wave is one turn: a power of two of samples, from 2 to 65536. It is lent and only read, so reeds may share it.
	Wave []float32
	Tune float32 // Half tones above the key.
	Loud float32
	Sway float32 // How far it trembles while the key is held, in parts of a wave.
}

// KeysConfig describes a keyboard. What its waves are makes it an organ, a bass, a music box or something that beeps.
type KeysConfig struct {
	Reeds   []Reed  // From 1 to MaxReeds, lent.
	Fade    float32 // What a key that is held loses, in dB a second. With 0 it sounds until it is let go.
	Attack  float32 // Seconds until a key is at its loudest.
	Release float32 // Seconds until one that is let go is silent.
	Gain    float32
	Pan     float32 // From -1 for left to 1 for right: the other side gets quieter.
	Spread  float32 // How far odd fingers lie to the right of Pan, and even ones to the left.
}

// Keys is a keyboard, played by as many fingers as MaxStrings, each of which holds one key.
type Keys struct {
	cfg        KeysConfig
	rate       uint32
	rise, fall float32 // For a sample.
	keep       float32
	release    uint32
	fingers    [MaxStrings]pair[key]
}

// key is a key that was pressed.
type key struct {
	span
	level       float32
	phase, step [MaxReeds]uint32
	bend        [MaxReeds]uint32 // What the step changes by as it trembles.
}

const (
	bendEvery = 32 // Samples for which a key trembles evenly.
	bendHz    = 5.5
)

// Configure sets what is played on.
func (k *Keys) Configure(rate uint32, cfg KeysConfig) error {
	if rate < 8000 || rate > 768000 || len(cfg.Reeds) == 0 || len(cfg.Reeds) > MaxReeds ||
		!(cfg.Fade >= 0 && cfg.Attack >= 0 && cfg.Attack <= 60 && cfg.Release >= 0 && cfg.Release <= 60) || cfg.Gain != cfg.Gain ||
		!(max(cfg.Pan, -cfg.Pan)+max(cfg.Spread, -cfg.Spread) <= 1) {
		return inductance.ErrConfig
	}
	for _, r := range cfg.Reeds {
		if n := len(r.Wave); n < 2 || n > 1<<16 || n&(n-1) != 0 || !(r.Sway >= -1 && r.Sway <= 1) {
			return inductance.ErrConfig
		}
	}
	*k = Keys{cfg: cfg, rate: rate, keep: keep(rate, cfg.Fade), release: samples(rate, float64(cfg.Release)),
		rise: 1 / max(cfg.Attack*float32(rate), 1), fall: 1 / max(cfg.Release*float32(rate), 1)}
	return nil
}

// Press has a finger leave the key it holds and press the one of that pitch. It lets go after long samples, or at Lift or
// once nothing is heard if long is 0. Press returns inductance.ErrBound, and changes nothing, if there is no such finger or
// key.
func (k *Keys) Press(finger uint8, pitch, loud float32, long uint32) error {
	if finger >= MaxStrings || k.rate == 0 {
		return inductance.ErrBound
	}
	pressed := key{level: loud * k.cfg.Gain}
	for i, r := range k.cfg.Reeds {
		hz := synth.Hz(pitch + r.Tune)
		if !(hz >= 1 && hz < float64(k.rate)/2) {
			return inductance.ErrBound
		}
		pressed.step[i] = turns(k.rate, hz)
	}
	pressed.end = samples(k.rate, inaudible/float64(k.cfg.Fade))
	if long != 0 {
		pressed.end = uint32(min(uint64(pressed.end), uint64(long)+uint64(k.release)))
	}
	f := &k.fingers[finger]
	f.last().stop(k.release)
	*f.idle() = pressed
	f.swap()
	return nil
}

// Lift has a finger let go of its key.
func (k *Keys) Lift(finger uint8) {
	if finger < MaxStrings {
		k.fingers[finger].last().stop(k.release)
	}
}

// Play implements synth.Voice: the finger n.String presses the key of n.Pitch.
func (k *Keys) Play(n synth.Note) error { return k.Press(n.String, n.Pitch, n.Loud, n.Long) }

// Reset implements synth.Voice.
func (k *Keys) Reset() { k.fingers = [MaxStrings]pair[key]{} }

// AddTo implements synth.Voice.
func (k *Keys) AddTo(left, right []float32) (sounds bool) {
	for i := range k.fingers {
		pan := k.cfg.Pan - k.cfg.Spread
		if i%2 == 1 {
			pan = k.cfg.Pan + k.cfg.Spread
		}
		toLeft, toRight := sides(pan)
		for j := range k.fingers[i].both {
			if k.addKey(&k.fingers[i].both[j], left, right, toLeft, toRight) {
				sounds = true
			}
		}
	}
	return sounds
}

func (k *Keys) addKey(n *key, left, right []float32, toLeft, toRight float32) (sounds bool) {
	var mono [bendEvery]float32
	for len(left) > 0 && n.now < n.end {
		if n.now%bendEvery == 0 {
			k.bend(n)
		}
		b := mono[:min(uint64(len(left)), uint64(bendEvery-n.now%bendEvery), uint64(n.end-n.now))]
		clear(b)
		for i := range k.cfg.Reeds {
			r := &k.cfg.Reeds[i]
			n.phase[i] = addWave(b, r.Wave, n.phase[i], n.step[i]+n.bend[i], r.Loud)
		}
		for i, x := range b {
			x *= n.level * atMost1(float32(n.now)*k.rise) * atMost1(float32(n.end-n.now)*k.fall)
			left[i] += toLeft * x
			right[i] += toRight * x
			n.level *= k.keep
			n.now++
		}
		left, right = left[len(b):], right[len(b):]
	}
	return n.now < n.end
}

// bend sets how much faster or slower the reeds turn until they are bent again.
func (k *Keys) bend(n *key) {
	each := turns(k.rate, bendHz)
	by := sine((n.now+bendEvery)*each) - sine(n.now*each)
	for i, r := range k.cfg.Reeds {
		n.bend[i] = uint32(int32(r.Sway * by * (1 << 32 / bendEvery)))
	}
}

// addWave adds a wave from the given phase on, and returns the phase that comes next. 1<<32 is all of the wave.
func addWave(dst, wave []float32, phase, step uint32, loud float32) uint32 {
	mask := uint32(len(wave) - 1)
	shift := bits.LeadingZeros32(mask)
	between, part := uint32(1)<<shift-1, loud/float32(uint32(1)<<shift)
	for i := range dst {
		at := phase >> shift
		x := wave[at&mask]
		dst[i] += loud*x + part*float32(phase&between)*(wave[(at+1)&mask]-x)
		phase += step
	}
	return phase
}
