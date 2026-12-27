package instrument

import (
	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio/synth"
	"github.com/soypat/inductance/rng"
)

// GuiroConfig describes a [Guiro].
type GuiroConfig struct {
	Teeth float32 // Notches that the stick passes in a second.
	Hz, Q float32 // What the gourd lets through, and how little else: see synth.Filter.BandPass.
	Gain  float32
	Pan   float32 // From -1 for left to 1 for right: the other side gets quieter.
}

// Guiro is a gourd with notches, along which a stick is drawn.
type Guiro struct {
	cfg   GuiroConfig
	rate  uint32
	teeth uint32 // Turns of a sample.
	noise rng.PCG32
	gourd synth.Filter
	span
	loud float32
}

// Configure sets what is played on.
func (g *Guiro) Configure(rate uint32, cfg GuiroConfig) error {
	if rate < 8000 || rate > 768000 || !(cfg.Teeth >= 0 && cfg.Teeth < float32(rate)/2 && cfg.Hz > 0 && cfg.Q > 0) ||
		!(cfg.Pan >= -1 && cfg.Pan <= 1) || cfg.Gain != cfg.Gain {
		return inductance.ErrConfig
	}
	*g = Guiro{cfg: cfg, rate: rate, teeth: turns(rate, float64(cfg.Teeth))}
	g.Reset()
	return nil
}

// Scrape draws the stick along the notches for long samples: it grows until the middle and dies off. There is one stick, so
// a stroke ends where the next begins. Scrape returns inductance.ErrBound, and changes nothing, if long is 0.
func (g *Guiro) Scrape(loud float32, long uint32) error {
	if long == 0 || g.rate == 0 {
		return inductance.ErrBound
	}
	g.span, g.loud = span{end: long}, loud*g.cfg.Gain
	return nil
}

// Play implements synth.Voice: a stroke that lasts n.Long. A gourd has no pitches, and no strings.
func (g *Guiro) Play(n synth.Note) error { return g.Scrape(n.Loud, n.Long) }

// Reset implements synth.Voice.
func (g *Guiro) Reset() {
	g.span, g.noise = span{}, rng.New(1)
	g.gourd.BandPass(g.rate, g.cfg.Hz, g.cfg.Q)
}

// AddTo implements synth.Voice.
func (g *Guiro) AddTo(left, right []float32) (sounds bool) {
	var mono [chunk]float32
	toLeft, toRight := sides(g.cfg.Pan)
	for len(left) > 0 && g.now < g.end {
		b := mono[:min(uint64(len(left)), chunk, uint64(g.end-g.now))]
		synth.FillNoise(b, &g.noise)
		for i := range b {
			if (g.now+uint32(i))*g.teeth >= 1<<31 { // Between two notches.
				b[i] = 0
			}
		}
		g.gourd.Run(b)
		half := (1 << 31) / float32(g.end)
		for i, x := range b {
			x *= g.loud * sine(uint32(float32(g.now)*half))
			left[i] += toLeft * x
			right[i] += toRight * x
			g.now++
		}
		left, right = left[len(b):], right[len(b):]
	}
	return g.now < g.end
}
