package instrument

import (
	"math"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio/synth"
	"github.com/soypat/inductance/rng"
)

// MaxTones is how many tones a [Skin] can have.
const MaxTones = 6

// Tone is one pitch of a thing that is hit. It may fall, as that of a loose skin does.
type Tone struct {
	From, To float32 // Hz at the blow, and what it comes down to.
	Drop     float32 // Seconds in which it does most of that. 0 is at once.
	Loud     float32
	Fade     float32 // dB a second.
}

// Skin is one thing to hit: of hide, of wood or of metal.
type Skin struct {
	Tones []Tone  // At most MaxTones, lent.
	Hiss  float32 // How loud the noise of the blow is.
	Edge  float32 // Above it, in Hz, the noise is weak. 0 leaves it as it is.
	Dies  float32 // What the noise loses, in dB a second.
	Soft  float32 // Seconds the blow takes: a stick is hard, a mallet soft.
}

// DrumConfig describes a set of drums.
type DrumConfig struct {
	Skins []Skin // From 1 to MaxStrings, lent.
	Gain  float32
	Pan   float32 // From -1 for left to 1 for right: the other side gets quieter.
}

// Drum is a set of things to hit.
type Drum struct {
	cfg   DrumConfig
	rate  uint32
	skins [MaxStrings]pair[hit]
}

// hit is a blow that rings.
type hit struct {
	span
	noise rng.PCG32 // Each has its own, or how blocks are cut would tell which draws first.
	quiet uint32    // When the noise is over.
	hiss  float32   // How loud it still is.
	low   float32
	tones [MaxTones]struct {
		quiet     uint32
		phase     uint32
		far, fall float32 // How far its step is above the last one, and what a sample leaves of that.
		step      float32
		loud      float32
		keep      float32
	}
	keep, follow, rise float32
}

// silence is how many samples a hand takes to silence a skin that is hit again.
func (d *Drum) silence() uint32 { return d.rate / 100 }

// Configure sets what is hit.
func (d *Drum) Configure(rate uint32, cfg DrumConfig) error {
	if rate < 8000 || rate > 768000 || len(cfg.Skins) == 0 || len(cfg.Skins) > MaxStrings || !(cfg.Pan >= -1 && cfg.Pan <= 1) || cfg.Gain != cfg.Gain {
		return inductance.ErrConfig
	}
	for _, s := range cfg.Skins {
		if len(s.Tones) > MaxTones || !(s.Edge >= 0 && s.Soft >= 0) || s.Hiss != 0 && !(s.Dies > 0) {
			return inductance.ErrConfig
		}
		for _, t := range s.Tones {
			if top := float32(rate) / 2; !(t.From >= 0 && t.From < top && t.To >= 0 && t.To < top && t.Drop >= 0 && t.Fade > 0) {
				return inductance.ErrConfig
			}
		}
	}
	*d = Drum{cfg: cfg, rate: rate}
	d.Reset()
	return nil
}

// Hit strikes a skin. It rings until it dies away or is hit again. Hit returns inductance.ErrBound, and changes nothing, if
// there is no such skin.
func (d *Drum) Hit(skin uint8, loud float32) error {
	if int(skin) >= len(d.cfg.Skins) {
		return inductance.ErrBound
	}
	s, p, rate := &d.cfg.Skins[skin], &d.skins[skin], float64(d.rate)
	p.last().stop(d.silence())
	p.swap()
	h := p.last()
	loud *= d.cfg.Gain
	*h = hit{noise: h.noise, hiss: loud * s.Hiss, keep: keep(d.rate, s.Dies), follow: 1, rise: 1 / max(s.Soft*float32(rate), 1)}
	if s.Edge > 0 {
		h.follow = float32(1 - math.Exp(-2*math.Pi*float64(s.Edge)/rate))
	}
	if s.Hiss != 0 {
		h.quiet = samples(d.rate, inaudible/float64(s.Dies))
	}
	h.end = h.quiet
	for i, t := range s.Tones {
		tone := &h.tones[i]
		tone.loud, tone.keep, tone.quiet = loud*t.Loud, keep(d.rate, t.Fade), samples(d.rate, inaudible/float64(t.Fade))
		tone.step = t.To / float32(rate) * (1 << 32)
		if t.Drop > 0 {
			tone.far, tone.fall = (t.From-t.To)/float32(rate)*(1<<32), float32(math.Exp(-1/(float64(t.Drop)*rate)))
		}
		h.end = max(h.end, tone.quiet)
	}
	return nil
}

// Play implements synth.Voice: it hits the skin n.String. A drum has no say in pitch, nor in how long it rings.
func (d *Drum) Play(n synth.Note) error { return d.Hit(n.String, n.Loud) }

// Reset implements synth.Voice.
func (d *Drum) Reset() {
	for i := range d.skins {
		d.skins[i] = pair[hit]{}
		for k := range d.skins[i].both {
			d.skins[i].both[k].noise = rng.New(uint64(2*i + k))
		}
	}
}

// AddTo implements synth.Voice.
func (d *Drum) AddTo(left, right []float32) (sounds bool) {
	toLeft, toRight := sides(d.cfg.Pan)
	for i := range d.cfg.Skins {
		for k := range d.skins[i].both {
			if d.addHit(&d.skins[i].both[k], len(d.cfg.Skins[i].Tones), left, right, toLeft, toRight) {
				sounds = true
			}
		}
	}
	return sounds
}

func (d *Drum) addHit(h *hit, tones int, left, right []float32, toLeft, toRight float32) (sounds bool) {
	var mono [chunk]float32
	fall := 1 / float32(d.silence())
	for len(left) > 0 && h.now < h.end {
		b := mono[:min(uint64(len(left)), chunk, uint64(h.end-h.now))]
		clear(b)
		hiss := b[:h.until(h.quiet, len(b))]
		synth.FillNoise(hiss, &h.noise)
		for i, x := range hiss {
			h.low += h.follow * (x - h.low)
			hiss[i] = h.hiss * h.low
			h.hiss *= h.keep
		}
		for k := range h.tones[:tones] {
			t := &h.tones[k]
			for i := range b[:h.until(t.quiet, len(b))] {
				b[i] += t.loud * sine(t.phase)
				t.phase += uint32(int64(t.step + t.far))
				t.far *= t.fall
				t.loud *= t.keep
			}
		}
		for i, x := range b {
			x *= atMost1(float32(h.now)*h.rise) * atMost1(float32(h.end-h.now)*fall)
			left[i] += toLeft * x
			right[i] += toRight * x
			h.now++
		}
		left, right = left[len(b):], right[len(b):]
	}
	return h.now < h.end
}

// until returns how many of the next n samples come before the given one.
func (h *hit) until(quiet uint32, n int) int {
	return int(min(uint64(max(quiet, h.now)-h.now), uint64(n)))
}
