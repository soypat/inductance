package synth

import "github.com/soypat/inductance"

// DelayConfig describes a [Delay].
type DelayConfig struct {
	Seconds float32 // Between a sound and what comes back of it, at most 10.
	Back    float32 // What is left after each turn, below 1.
}

// Delay repeats what one side has on the other, over and over and weaker each time.
type Delay struct {
	back  float32
	lines [2][]float32 // What each side sounded like.
	at    int
}

var _ Effect = (*Delay)(nil)

func (cfg *DelayConfig) frames(rate uint32) int { return int(float64(cfg.Seconds) * float64(rate)) }

// Size returns how many samples of buffer Configure needs.
func (cfg *DelayConfig) Size(rate uint32) int { return 2 * cfg.frames(rate) }

func (cfg *DelayConfig) valid(rate uint32) bool {
	return rate >= 8000 && rate <= 768000 && cfg.Seconds >= 0 && cfg.Seconds <= 10 && cfg.frames(rate) > 0 && cfg.Back >= 0 && cfg.Back < 1
}

// Allocate configures d with a buffer of its own.
func (d *Delay) Allocate(rate uint32, cfg DelayConfig) error {
	if !cfg.valid(rate) {
		return inductance.ErrConfig
	}
	return d.Configure(rate, cfg, make([]float32, cfg.Size(rate)))
}

// Configure sets the delay. buf holds the sound under way: at least cfg.Size samples, which the caller lends.
func (d *Delay) Configure(rate uint32, cfg DelayConfig, buf []float32) error {
	if !cfg.valid(rate) {
		return inductance.ErrConfig
	}
	n := cfg.frames(rate)
	if len(buf) < 2*n {
		return inductance.ErrCapacity
	}
	*d = Delay{back: cfg.Back, lines: [2][]float32{buf[:n:n], buf[n : 2*n : 2*n]}}
	d.Reset()
	return nil
}

// Reset implements Effect.
func (d *Delay) Reset() {
	clear(d.lines[0])
	clear(d.lines[1])
	d.at = 0
}

// Run implements Effect.
func (d *Delay) Run(left, right []float32) {
	fromLeft, fromRight, at := d.lines[0], d.lines[1], d.at
	right, fromRight = right[:len(left)], fromRight[:len(fromLeft)]
	for i := range left {
		l, r := left[i]+d.back*fromRight[at], right[i]+d.back*fromLeft[at]
		left[i], right[i] = l, r
		fromLeft[at], fromRight[at] = l, r
		if at++; at == len(fromLeft) {
			at = 0
		}
	}
	d.at = at
}
