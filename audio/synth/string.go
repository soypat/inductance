package synth

import (
	"math"

	"github.com/soypat/inductance"
)

// Pluck is how a string is plucked.
type Pluck struct {
	Edge  float32 // What lies above it, in Hz, is weak from the start: a thumb is dull, a nail bright.
	Where float32 // Distance from the bridge, in parts of the string.
	Dull  float32 // What is lost at 4 kHz, in dB a second, besides what is lost at any pitch.
	Sway  float32 // How far the finger bends notes that last, in half tones.
}

const (
	swayEvery = 32  // Samples for which a bent string keeps its length.
	swayHz    = 5.3 // Turns of the finger a second.
	restMin   = 0.7 // Least delay of the allpass, in samples.
	bentMin   = 0.3 // The same while the string is bent.
)

// A string swings across the top of the instrument, loud and soon over as the top takes its force, and along it. The two
// are not quite in tune.
var planes = [2]struct {
	part  float32
	lasts float64 // Seconds until a 1000th is left, for a string of 110 Hz.
	off   float32 // Half tones.
}{{0.6, 2.4, 0.012}, {0.4, 6, -0.008}}

// plane is a string that swings in one direction: a delay as long as its wave, in which what the finger did goes round.
type plane struct {
	line  []float32 // As much of the string's buffer as the longest wave takes.
	whole int       // Samples of line in use.
	at    int
	rest  float32 // The fraction of a sample that is left, for an allpass.
	wave  float32 // Samples of a wave.
	keep  float32 // What is left after a turn.

	tune, last, in, out float32
}

// String is a plucked string. It is silent until the first Pluck.
type String struct {
	rate   uint32
	planes [2]plane

	body   []float32 // Lent by Pluck.
	pulled int       // Samples the pluck pushes the bridge for.
	follow float32   // How fast the push follows, from the edge.
	soft   float32
	blunt  float32 // Share of its neighbour that a sample takes every turn.
	sway   float32 // Half tones. 0 for a note that is over before the finger moves.
	gain   float32

	now, end int // Samples since the pluck, and when it is over.
}

// StringSize returns how many samples of buffer a string needs whose lowest pitch is given.
func StringSize(rate uint32, lowest float32) int { return 2 * lineSize(rate, lowest) }

func lineSize(rate uint32, lowest float32) int { return int(float64(rate)/Hz(lowest-0.05)) + 1 }

// Configure sets the lowest pitch. buf holds the string: at least StringSize samples, which the caller lends.
func (s *String) Configure(rate uint32, lowest float32, buf []float32) error {
	if rate < 8000 || rate > 768000 || !(lowest >= -69 && lowest <= 48) {
		return inductance.ErrConfig
	}
	n := lineSize(rate, lowest)
	if len(buf) < 2*n {
		return inductance.ErrCapacity
	}
	*s = String{rate: rate}
	s.planes[0].line, s.planes[1].line = buf[:n:n], buf[n:2*n:2*n]
	return nil
}

// Pluck plucks the string and silences what it had. The note stops after long samples, or dies away if long is 0.
// It returns inductance.ErrBound, and changes nothing, if the string cannot sound that pitch.
//
// body is what the thing it is strung on makes of a knock, summed up from the beginning: see Ring. nil is a string on
// nothing. It is lent until the next Pluck, and only read. A string and a body do the same to a sound in either order, so
// the body goes first, where it costs a few additions and not a filter for every mode.
func (s *String) Pluck(pitch, gain float32, long uint32, body []float32, how *Pluck) error {
	if !(pitch > -120 && pitch < 120) || s.rate == 0 {
		return inductance.ErrBound
	}
	rate, hz := float64(s.rate), Hz(pitch)
	period := rate / hz
	// Every turn averages neighbours a little, so that high partials die first.
	loss := (1 - math.Pow(10, -float64(how.Dull)/hz/10)) / (2 * (1 - math.Cos(2*math.Pi*4000/rate)))
	blunt := (1 - math.Sqrt(1-4*min(max(loss, 0), 0.2))) / 2
	// It is over when 80 dB are gone.
	end := int(rate * planes[1].lasts * math.Pow(110/hz, 0.25) * 80 / 60)
	if long != 0 {
		end = min(end, int(long)+s.release())
	}
	sway, least := how.Sway, restMin
	if end <= int(s.rate)/2 {
		sway = 0
	} else {
		least = max(least, bentMin+period*float64(sway)/halfTone)
	}

	var wave [2]float64
	var whole [2]int
	for i := range planes {
		wave[i] = period * math.Exp2(-float64(planes[i].off)/12)
		whole[i] = int(wave[i] - blunt - least)
		if whole[i] < 2 || whole[i] > len(s.planes[i].line) {
			return inductance.ErrBound
		}
	}
	for i := range s.planes {
		p := &s.planes[i]
		clear(p.line[:whole[i]])
		lasts := planes[i].lasts * math.Pow(110/hz, 0.25)
		rest := wave[i] - blunt - float64(whole[i]) // The averaging makes up for blunt.
		*p = plane{line: p.line, whole: whole[i], rest: float32(rest), wave: float32(wave[i]), tune: float32((1 - rest) / (1 + rest)),
			keep: float32(math.Pow(10, -3*wave[i]/(rate*lasts)))}
	}
	if len(body) == 0 {
		body = bare[:]
	}
	s.body, s.pulled, s.soft = body, max(int(float64(how.Where)*period), 1), 0
	s.follow = float32(1 - math.Exp(-2*math.Pi*float64(how.Edge)/rate))
	s.blunt, s.gain, s.sway = float32(blunt), gain, sway
	s.now, s.end = 0, end
	return nil
}

// halfTone is how many half tones a string changes by, about, if its length changes by all of it.
const halfTone = 12 / math.Ln2

// bare is a knock on nothing, summed up.
var bare = [1]float32{1}

// release returns the samples in which a finger silences the string.
func (s *String) release() int { return int(s.rate) / 25 }

// Stop has a finger silence the string within 40 ms.
func (s *String) Stop() { s.end = min(s.end, s.now+s.release()) }

// Reset silences it at once.
func (s *String) Reset() { s.now, s.end = 0, 0 }

// AddTo adds the next samples to dst. It returns false if there is nothing more to hear until the next Pluck.
func (s *String) AddTo(dst []float32) bool {
	release := s.release()
	var push, sum [swayEvery]float32
	for len(dst) > 0 && s.now < s.end {
		left := s.end - s.now
		n := min(len(dst), swayEvery-s.now%swayEvery, left)
		if left > release {
			n = min(n, left-release) // It begins with a block, or rounding would tell where blocks begin.
		}
		if s.sway != 0 && s.now%swayEvery == 0 && s.now > int(s.rate)/4 {
			t := float64(s.now)/float64(s.rate) - 0.25
			bend := s.sway / halfTone * float32(min(2*t, 1)*math.Sin(2*math.Pi*swayHz*t))
			for i := range s.planes {
				p := &s.planes[i]
				d := p.rest + p.wave*bend
				p.tune = (1 - d) / (1 + d)
			}
		}
		s.push(push[:n])
		clear(sum[:n])
		for i := range s.planes {
			s.planes[i].run(sum[:n], push[:n], planes[i].part, s.blunt)
		}
		if left > release {
			for i, x := range sum[:n] {
				dst[i] += s.gain * x
			}
		} else {
			each := s.gain / float32(release)
			for i, x := range sum[:n] {
				dst[i] += x * each * float32(left-i)
			}
		}
		dst = dst[n:]
		s.now += n
	}
	return s.now < s.end
}

// push fills dst with the force on the string: that of the body, moved by a push that lasts from the finger's place to
// the bridge.
func (s *String) push(dst []float32) {
	over := len(s.body) + s.pulled - s.now // Samples until nothing pushes.
	if over <= 0 && s.soft == 0 {
		clear(dst)
		return
	}
	for i := range dst {
		var x float32
		if i < over {
			at := s.now + i
			x = s.body[min(at, len(s.body)-1)]
			if at >= s.pulled {
				x -= s.body[at-s.pulled]
			}
		} else if s.soft < 1e-9 && s.soft > -1e-9 {
			s.soft = 0
		}
		s.soft += s.follow * (x - s.soft)
		dst[i] = s.soft
	}
}

// run adds the next samples of the plane to dst, pushed by the given part of push.
func (p *plane) run(dst, push []float32, part, blunt float32) {
	line, at, keep, tune := p.line[:p.whole], p.at, p.keep, p.tune
	last, in, out := p.last, p.in, p.out
	push = push[:len(dst)]
	for i := range dst {
		x := line[at] + part*push[i]
		dst[i] += x
		y := keep * (x + blunt*(last-x))
		last = x
		out = tune*(y-out) + in
		in = y
		line[at] = out
		if at++; at == len(line) {
			at = 0
		}
	}
	p.at, p.last, p.in, p.out = at, last, in, out
}
