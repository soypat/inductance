package mix

import (
	"math"
	"slices"
	"testing"

	"github.com/soypat/inductance/audio"
)

// sine is a second of a tone, which loops without a seam for whole hertz.
func sine(hz float64, level int16) *audio.Clip {
	s := make([]int16, rate)
	for i := range s {
		s[i] = int16(float64(level) * math.Sin(2*math.Pi*hz*float64(i)/rate))
	}
	return clip(1, s...)
}

func dull(bus audio.Bus, hz float32) audio.Cmd {
	return audio.Cmd{Op: audio.OpLowPass, Bus: bus, FadeMs: audio.SmoothMs, Cutoff: hz}
}

func rms(x []int16) float64 {
	var sum float64
	for _, v := range x {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(x)))
}

// TestLowPassLevels measures tones through a dull bus against a filter of 12 dB an octave.
func TestLowPassLevels(t *testing.T) {
	for _, tt := range []struct {
		tone, cutoff float64
	}{
		{200, 700},   // Kept.
		{700, 700},   // Half the power.
		{5000, 700},  // The highs of a shot, for tired ears: 34 dB down.
		{2000, 4000}, // Kept.
		{100, 25},    // Near the lowest cutoff.
		{100, 5},     // Below it: as the lowest.
		{9000, 3000},
	} {
		m := newMixer(t, 1, sine(tt.tone, 10000))
		m.Apply([]audio.Cmd{dull(2, float32(tt.cutoff)), {Op: audio.OpLoop, Key: 1, Bus: 2, Params: full(-1)}})
		mix(m, rate/4) // The glide, and the filter settling.
		l, _ := sides(mix(m, rate/10))
		got := 20 * math.Log10(rms(l)/(10000/math.Sqrt2)) // dB under the tone as played.
		// As the analog filter's, at frequencies warped by the bilinear transform.
		warp := func(hz float64) float64 { return math.Tan(math.Pi * hz / rate) }
		want := -10 * math.Log10(1+math.Pow(warp(tt.tone)/warp(max(tt.cutoff, audio.MinCutoff)), 4))
		if math.Abs(got-want) > 0.1 {
			t.Errorf("%v Hz under %v Hz: %.2f dB, want %.2f", tt.tone, tt.cutoff, got, want)
		}
	}
}

// TestLowPassKeepsTheRest plays a tone on the left on bus 0 and one on the right on bus 1. Only
// a cutoff of bus 1 may change anything, and only on the right; once it ends the sound is again
// what it was without it, to the bit.
func TestLowPassKeepsTheRest(t *testing.T) {
	nan := float32(math.NaN())
	type at = []audio.Cmd
	for _, tt := range []struct {
		name  string
		cmds  []at // At the start, then each 1000 frames.
		right bool // The right side changes.
	}{
		{"none", []at{{dull(1, 0)}}, false},
		{"highest", []at{{dull(1, audio.MaxCutoff)}}, false},
		{"above it", []at{{dull(1, 1e9)}}, false},
		{"nonsense", []at{{dull(1, nan), dull(1, -700), dull(audio.MaxBuses, 700)}}, false},
		{"another bus", []at{{dull(2, 700)}}, false},
		{"on and off at once", []at{{dull(1, 700), dull(1, 0)}}, false},
		{"dull", []at{{dull(1, 700)}}, true},
		{"dull and back", []at{{dull(1, 700)}, {dull(1, 0)}}, true},
		{"dull, back and dull", []at{{dull(1, 700)}, {dull(1, 0)}, {dull(1, 2000)}}, true},
	} {
		srcs := []audio.Source{sine(6000, 8000), sine(9000, 8000)}
		start := []audio.Cmd{
			{Op: audio.OpLoop, Key: 1, Bus: 0, Params: full(-1)},
			{Op: audio.OpLoop, Key: 2, Sound: 1, Bus: 1, Params: full(1)},
		}
		m, clear := newMixer(t, 2, srcs...), newMixer(t, 2, srcs...)
		m.Apply(start)
		clear.Apply(start)
		var got, want []audio.Frame
		for i := range 8 {
			if i < len(tt.cmds) {
				m.Apply(tt.cmds[i])
			}
			got, want = append(got, mix(m, 1000)...), append(want, mix(clear, 1000)...)
		}
		gl, gr := sides(got)
		wl, wr := sides(want)
		if !slices.Equal(gl, wl) {
			t.Errorf("%s: the left side changed", tt.name)
		}
		if changed := !slices.Equal(gr, wr); changed != tt.right {
			t.Errorf("%s: right side changed %v", tt.name, changed)
		}
		end := tt.cmds[len(tt.cmds)-1]
		on := m.dull>>1&1 != 0
		if back := slices.Equal(gr[len(gr)-1000:], wr[len(wr)-1000:]); tt.right && back != !on {
			t.Errorf("%s: back as it was %v", tt.name, back)
		}
		if on != (tt.right && end[len(end)-1].Cutoff != 0) {
			t.Errorf("%s: bus 1 dull %v", tt.name, on)
		}
	}
}

// TestLowPassNoClicks moves the cutoff of a low tone, which it keeps, in every way and looks for
// jumps: the steps from sample to sample stay those of the tone.
func TestLowPassNoClicks(t *testing.T) {
	const level = 16000
	tone := sine(300, level)
	steepest := 2 * math.Pi * 300 / rate * level // The steepest step of the tone.
	for _, tt := range []struct {
		name string
		cmds []audio.Cmd // At the start, then each 1000 frames.
	}{
		{"on", []audio.Cmd{dull(0, 700)}},
		{"on and off", []audio.Cmd{dull(0, 700), dull(0, 0)}},
		{"down and up", []audio.Cmd{dull(0, 700), dull(0, 5000), dull(0, 500)}},
		{"off halfway down", []audio.Cmd{dull(0, 400), {Op: audio.OpLowPass, Cutoff: 0, FadeMs: 5}}},
		{"at once", []audio.Cmd{{Op: audio.OpLowPass, Cutoff: 400}, {Op: audio.OpLowPass, Cutoff: 0}}},
		{"on and off before a block", []audio.Cmd{dull(0, 700)}},
	} {
		m := newMixer(t, 1, tone)
		m.Apply([]audio.Cmd{{Op: audio.OpLoop, Key: 1, Params: full(-1)}})
		l, _ := sides(mix(m, 500))
		for i := range 6 {
			if i < len(tt.cmds) {
				m.Apply(tt.cmds[i : i+1])
				if tt.name == "on and off before a block" {
					m.Apply([]audio.Cmd{dull(0, 0)})
				}
			}
			x, _ := sides(mix(m, 1000))
			l = append(l, x...)
		}
		for i := 1; i < len(l); i++ {
			// A change takes a block at least, as a voice's gain does (TestNoClicks).
			if d := math.Abs(float64(l[i]) - float64(l[i-1])); d > steepest+level/blockLen+2 {
				t.Errorf("%s: jumps by %v at %d", tt.name, d, i)
				break
			}
		}
	}
}

// TestLowPassSilence lets a sound end on a dull bus: within half a second what follows is
// silence, to the bit.
func TestLowPassSilence(t *testing.T) {
	for _, cutoff := range []float32{audio.MinCutoff, 300, 5000} {
		for _, level := range []int16{9000, -9000, 32767, -32768} {
			m := newMixer(t, 1, flat(level, 3000))
			m.Apply([]audio.Cmd{dull(0, cutoff), play(0, full(-0.5))})
			mix(m, 3000+rate/2)
			if l, r := sides(mix(m, 2000)); slices.ContainsFunc(l, func(x int16) bool { return x != 0 }) ||
				slices.ContainsFunc(r, func(x int16) bool { return x != 0 }) {
				t.Errorf("%v Hz, %d: not silent", cutoff, level)
			}
		}
	}
}

// TestLowPassLoud dulls a bus at the loudest: it bends, and never wraps around.
func TestLowPassLoud(t *testing.T) {
	for _, level := range []int16{32767, -32768} {
		m := newMixer(t, maxVoices, flat(level, 1000))
		m.Apply([]audio.Cmd{{Op: audio.OpBus, Params: audio.Params{Gain: 4}}, dull(0, 50)})
		for range maxVoices {
			m.Apply([]audio.Cmd{play(0, audio.Params{Gain: 4, Pan: -1, Rate: 1})})
		}
		for i, x := range mix(m, 900) {
			if l := x.L(); i > 100 && ((l > 32000) != (level > 0) || (l < -32000) != (level < 0)) {
				t.Fatalf("%d: frame %d at %d", level, i, l)
			}
		}
	}
}
