package synth

import (
	"math"

	"github.com/soypat/inductance"
)

// EchoConfig describes a place by what it does to a sound.
type EchoConfig struct {
	Level float32 // How loud the echoes are.
	Back  float32 // What is left after each turn, below 1.
	Dull  float32 // What lies above it, in Hz, is swallowed at every turn.
}

// Milliseconds of the four echoes of each side. No two have a common beat.
var echoes = [2][4]float32{{46.76, 57.1, 67.53, 78.05}, {49.57, 53.83, 70.43, 75.15}}

// Echo adds the echoes of a place: four on each side, that repeat, fade and grow dull.
type Echo struct {
	level, back, dull float32
	lines             [2][4]struct {
		line []float32
		at   int
		dull float32
	}
}

var _ Effect = (*Echo)(nil)

func echoSize(rate uint32, ms float32) int { return int(float64(ms)*float64(rate)/1000 + 0.5) }

// EchoSize returns how many samples of buffer an echo needs: half a second.
func EchoSize(rate uint32) (n int) {
	for _, side := range echoes {
		for _, ms := range side {
			n += echoSize(rate, ms)
		}
	}
	return n
}

// Allocate configures e with a buffer of its own.
func (e *Echo) Allocate(rate uint32, cfg EchoConfig) error {
	return e.Configure(rate, cfg, make([]float32, EchoSize(min(rate, 768000))))
}

// Configure sets the place. buf holds the sound under way: at least EchoSize samples, which the caller lends.
func (e *Echo) Configure(rate uint32, cfg EchoConfig, buf []float32) error {
	if rate < 8000 || rate > 768000 || !(cfg.Back >= 0 && cfg.Back < 1) || !(cfg.Dull > 0) || cfg.Level != cfg.Level {
		return inductance.ErrConfig
	}
	if len(buf) < EchoSize(rate) {
		return inductance.ErrCapacity
	}
	*e = Echo{level: cfg.Level, back: cfg.Back, dull: float32(1 - math.Exp(-2*math.Pi*float64(cfg.Dull)/float64(rate)))}
	for side := range e.lines {
		for i := range e.lines[side] {
			n := echoSize(rate, echoes[side][i])
			e.lines[side][i].line, buf = buf[:n:n], buf[n:]
		}
	}
	e.Reset()
	return nil
}

// Reset implements Effect.
func (e *Echo) Reset() {
	for side := range e.lines {
		for i := range e.lines[side] {
			l := &e.lines[side][i]
			clear(l.line)
			l.at, l.dull = 0, 0
		}
	}
}

// Run implements Effect.
func (e *Echo) Run(left, right []float32) {
	for side, b := range [2][]float32{left, right} {
		lines := &e.lines[side]
		for i, x := range b {
			var wet float32
			for k := range lines {
				l := &lines[k]
				back := l.line[l.at]
				l.dull += e.dull * (back - l.dull)
				l.line[l.at] = x + e.back*l.dull
				wet += back
				if l.at++; l.at == len(l.line) {
					l.at = 0
				}
			}
			b[i] = x + e.level*wet
		}
	}
}
