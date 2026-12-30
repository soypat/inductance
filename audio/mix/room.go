package mix

import (
	"math"
	"math/bits"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio"
)

const (
	roomBits  = 15                  // Fractional bits of what a line keeps.
	glideBits = 27                  // And of a number on its way, which is below 16.
	roomLoud  = 1 << (16 + accBits) // The loudest that goes into a room: twice full scale. A room of audio.MaxDecayMs makes less than 1<<29 of it.
	numLines  = 8                   // A power of two.
	rootLines = math.Sqrt2 * 2      // Of numLines.
	numMixers = 4
	giveBack  = 5 << (roomBits - 3) // The share that a mixer gives back to itself.
	roomQuiet = 1 << accBits        // A step of the output. Below that a room is over.
	turnLen   = 16 * blockLen       // Frames over which another onset fades in.
)

// Delays in frames at 44.1 kHz: primes, so that few echoes fall together. Those of the lines are 0.18 s, which has notes enough for a room that
// rings for 1.2 s: 0.15 of it (Schroeder). Longer ones would leave gaps in the first tenth of a second.
var (
	lineDelays  = [numLines]float64{431, 557, 701, 863, 1013, 1201, 1423, 1693}
	mixerDelays = [numMixers]float64{149, 211, 337, 569}
)

// room is what comes back of the voices, see [audio.OpRoom], in integers: a network of delays that feed each other without loss, but for what
// each takes off for the time that it holds a sound (Jot and Chaigne, Digital delay networks for designing artificial reverberators, AES
// 90, 1991; J. O. Smith, Physical Audio Signal Processing).
//
// What the voices give waits in ring until its onset. That is a block at least, so a room can be heard before the voices of the same block
// are mixed. It goes through the mixers one after the other, which make many echoes of one at the same level (allpass filters), and into every
// line, turned over in half of them: alike in all it would be a row of the matrix, and all of it would meet in one line. What comes out of
// line i goes into every line j, turned over where i&j has an odd number of bits (a Hadamard matrix), and is heard on the left if i is even.
//
// A Householder matrix instead saves a third of the sums, but the room rings like a pipe: its spectrum is uneven by 9 dB, and this one by
// 6.5, where noise that dies away has 5.6.
type room struct {
	ring   []int32 // The voices, both sides in one. nil if the mixer has no room.
	at     uint32  // Frames that went into it, modulo 1<<32. Its length is a power of two.
	mixers [numMixers]delay
	lines  [numLines]roomLine
	bus    audio.Bus
	on     bool   // It takes in what the voices give,
	rings  bool   // and something of it is still to be heard.
	quiet  uint32 // Frames since anything went in or came out.

	input, gain         glide  // What goes into each line, and the gain of its bus.
	onset, next, turned uint32 // Frames until it is heard. turned of turnLen are over since next began to take the place of onset.

	in  [blockLen]int32
	out [numLines][blockLen]int32 // Of each line, divided by √numLines.
}

// delay gives back what it takes after as many frames as buf has.
type delay struct {
	buf []int32
	at  int
}

// next returns the frames that lie one after the other from now on, at most n, and moves past them.
func (d *delay) next(n int) []int32 {
	buf := d.buf[d.at:]
	buf = buf[:min(len(buf), n)]
	if d.at += len(buf); d.at == len(d.buf) {
		d.at = 0
	}
	return buf
}

// roomLine is a delay. What comes out loses its high notes in a filter of one pole, and as much of all notes as fits its length.
type roomLine struct {
	delay
	low        int32 // What the filter holds.
	keep, open glide // What is left, and how much of a step the filter follows: 1 lets all through.
}

// glide is a number on its way to another.
type glide struct {
	now, goal, move int32 // glideBits.
	left            uint32
}

func (g *glide) set(goal float64, frames uint32) {
	g.goal = int32(goal * (1 << glideBits))
	if g.left = frames; frames == 0 {
		g.now = g.goal
		return
	}
	g.move = (g.goal - g.now) / int32(frames)
}

// step lets n frames pass and returns the number with that many fractional bits.
func (g *glide) step(n uint32, bits int) int64 {
	if g.left > n {
		g.left -= n
		g.now += g.move * int32(n)
	} else if g.left > 0 {
		g.left, g.now = 0, g.goal
	}
	return int64(g.now >> (glideBits - bits))
}

// roomSizes returns the frames of the ring, of the lines and then the mixers, and of all of them.
func roomSizes(rate uint32) (ring int, delays [numLines + numMixers]int, total int) {
	for ring = 4 * blockLen; ring < int(rate)*audio.MaxOnsetMs/1000+2*blockLen; {
		ring *= 2
	}
	total = ring
	for i := range delays {
		at := lineDelays[i%numLines]
		if i >= numLines {
			at = mixerDelays[i-numLines]
		}
		delays[i] = prime(max(int(at*float64(rate)/44100+0.5), blockLen))
		total += delays[i]
	}
	return ring, delays, total
}

// prime returns the first prime from n on, which is above 2.
func prime(n int) int {
	for n |= 1; ; n += 2 {
		p := 3
		for p*p <= n && n%p != 0 {
			p += 2
		}
		if p*p > n {
			return n
		}
	}
}

// configure allocates a room, or empties it if its size stays. Nothing is heard of it until set.
func (r *room) configure(rate uint32, wanted bool) {
	if !wanted {
		*r = room{}
		return
	}
	ring, delays, total := roomSizes(rate)
	if len(r.ring) != ring || len(r.lines[0].buf) != delays[0] {
		all := make([]int32, total)
		r.ring, all = all[:ring:ring], all[ring:]
		for i, n := range delays {
			d := &r.mixers[i%numMixers]
			if i < numLines {
				d = &r.lines[i].delay
			}
			d.buf, all = all[:n:n], all[n:]
		}
	}
	r.reset()
	r.on, r.gain = false, glide{}
	r.onset, r.next, r.turned = blockLen, blockLen, turnLen
}

// reset silences it.
func (r *room) reset() {
	clear(r.ring)
	for i := range r.lines {
		clear(r.lines[i].buf)
		r.lines[i].at, r.lines[i].low = 0, 0
	}
	for i := range r.mixers {
		clear(r.mixers[i].buf)
	}
	r.rings = false
}

// set changes the room over fade frames, or at once if nobody hears it.
func (r *room) set(c *audio.Cmd, fade, rate uint32) {
	if r.ring == nil || c.Bus >= audio.MaxBuses || !(c.Cutoff >= 0) {
		return
	}
	if !r.rings {
		fade = 0
	}
	r.bus, r.on = c.Bus, c.DecayMs != 0
	if !r.on {
		return
	}
	decay, kept := float64(min(max(c.DecayMs, audio.MinDecayMs), audio.MaxDecayMs))/1000, 0.0
	for i := range r.lines {
		left := math.Pow(10, -3*lineDelays[i]/44100/decay)
		r.lines[i].keep.set(left/rootLines, fade)
		r.lines[i].open.set(opening(left, float64(c.Cutoff)/float64(rate)), fade)
		kept += left * left
	}
	// All that comes back is to have as much energy as what went in. In the long run every line takes in as much. It gives out the square of
	// what is left, and the rest is lost: as much as went into all of them.
	r.input.set(math.Sqrt((numLines-kept)/(numLines*kept)), fade)
	onset := max(min(uint32(c.OnsetMs), audio.MaxOnsetMs)*rate/1000, blockLen)
	switch {
	case !r.rings:
		r.onset, r.next, r.turned = onset, onset, turnLen
	case r.turned == turnLen && onset != r.onset:
		r.next, r.turned = onset, 0
	}
}

// opening returns how much of a step a filter of one pole follows that lets as much of a cutoff through as given, against the lowest notes.
// The cutoff is a share of the rate.
func opening(left, cutoff float64) float64 {
	if cutoff <= 0 || cutoff >= 0.45 {
		return 1
	}
	// Its gain squared is o²/(o²+2(1-o)(1-cos w)), which is left² at w: a quadratic in o.
	q := (1/(left*left) - 1) / (2 * (1 - math.Cos(2*math.Pi*cutoff)))
	return (math.Sqrt(1+4*q) - 1) / (2 * q)
}

// run adds to acc what comes back in a block. bus is the gain of its bus, gainBits, which it reaches over fade frames.
func (r *room) run(acc []int32, bus int32, fade uint32) {
	n := uint32(len(acc) / 2)
	if gain := float64(bus) * (rootLines / (1 << gainBits)); int32(gain*(1<<glideBits)) != r.gain.goal {
		r.gain.set(gain, fade)
	}
	in := r.in[:n]
	r.wait(in)
	for i := range r.mixers {
		r.mixers[i].mix(in)
	}
	for i, input := 0, r.input.step(n, roomBits); i < len(in); i++ {
		in[i] = int32(input * int64(in[i]) >> roomBits)
	}
	loudest := int32(0)
	for i := range r.lines {
		loudest = max(loudest, r.lines[i].read(r.out[i][:n]))
	}
	gain := r.gain.step(n, roomBits)
	for i := range in {
		o := &r.out
		acc[2*i] += int32(gain * int64(o[0][i]-o[2][i]+o[4][i]-o[6][i]) >> roomBits)
		acc[2*i+1] += int32(gain * int64(o[1][i]-o[3][i]+o[5][i]-o[7][i]) >> roomBits)
	}
	for half := 1; half < len(r.out); half *= 2 { // The Hadamard matrix, in three rounds of sums and differences.
		for i := range r.out {
			if i&half == 0 {
				cross(r.out[i][:n], r.out[i+half][:n])
			}
		}
	}
	for i := range r.lines {
		r.lines[i].write(r.out[i][:n], in, bits.OnesCount(uint(i)) > 1)
	}
	if r.quiet += n; loudest > roomQuiet {
		r.quiet = 0
	}
	if r.quiet > uint32(len(r.ring)) { // It has gone through every line since, and through the ring.
		r.reset()
	}
}

// cross leaves the sum of a and b in a, and their difference in b.
func cross(a, b []int32) {
	b = b[:len(a)]
	for i, x := range a {
		a[i], b[i] = x+b[i], x-b[i]
	}
}

// mix makes many echoes of what is in x, at the same level.
func (d *delay) mix(x []int32) {
	for len(x) > 0 {
		buf := d.next(len(x))
		now := x[:len(buf)]
		for i, out := range buf {
			v := now[i] + int32(giveBack*int64(out)>>roomBits)
			buf[i], now[i] = v, out-int32(giveBack*int64(v)>>roomBits)
		}
		x = x[len(buf):]
	}
}

// read fills out with what comes out of a line and returns the loudest. What went in with it stays where it was until write, as no line is
// shorter than a block.
func (l *roomLine) read(out []int32) (loudest int32) {
	n := uint32(len(out))
	keep, open, low := l.keep.step(n, roomBits), l.open.step(n, roomBits), int64(l.low)
	from := l.delay
	for len(out) > 0 {
		buf := from.next(len(out))
		now := out[:len(buf)]
		for i, x := range buf {
			low += (int64(x) - low) * open >> roomBits
			y := int32(low * keep >> roomBits)
			now[i] = y
			loudest = max(loudest, y)
		}
		out = out[len(buf):]
	}
	l.low = int32(low)
	return loudest
}

// write has a line take a and b, or a less b, for the block that was read.
func (l *roomLine) write(a, b []int32, less bool) {
	sign := int32(0)
	if less {
		sign = -1
	}
	for len(a) > 0 {
		buf := l.next(len(a))
		x, y := a[:len(buf)], b[:len(buf)]
		for i := range buf {
			buf[i] = x[i] + (y[i] ^ sign) - sign
		}
		a, b = a[len(buf):], b[len(buf):]
	}
}

// wait fills in with what the voices gave an onset ago.
func (r *room) wait(in []int32) {
	mask, ring := uint32(len(r.ring)-1), r.ring
	from := r.at - r.onset
	if r.turned == turnLen {
		for i := range in {
			in[i] = ring[(from+uint32(i))&mask]
		}
		return
	}
	to := r.at - r.next
	for i := range in {
		a, b := int64(ring[(from+uint32(i))&mask]), int64(ring[(to+uint32(i))&mask])
		in[i] = int32(a + (b-a)*int64(min(r.turned+uint32(i), turnLen))/turnLen)
	}
	if r.turned = min(r.turned+uint32(len(in)), turnLen); r.turned == turnLen {
		r.onset = r.next
	}
}

// fill has the ring take what the voices gave in a block.
func (r *room) fill(voices []int32) {
	mask, ring := uint32(len(r.ring)-1), r.ring
	for i, x := range voices {
		x = min(max(x, -roomLoud), roomLoud)
		ring[(r.at+uint32(i))&mask] = x
		if x > roomQuiet || x < -roomQuiet {
			r.quiet, r.rings = 0, true
		}
	}
	r.at += uint32(len(voices))
}

// Echo is a room by itself, for players that do not mix but can convolve: it gives what a room makes of the shortest sound there is. A [Mixer]
// with a Room sounds as if it convolved its voices with that.
type Echo struct {
	room room
	at   int
}

// Configure readies the room that an [audio.OpRoom] asks for, without its onset. It allocates 53 KB at 44.1 kHz, or reuses them.
func (e *Echo) Configure(rate uint32, c audio.Cmd) error {
	if rate < 1000 || rate > 768000 || !(c.Cutoff >= 0) || c.DecayMs == 0 {
		return inductance.ErrConfig
	}
	c.OnsetMs, c.Bus = 0, 0
	e.room.configure(rate, true)
	e.room.set(&c, 0, rate)
	e.at = 0
	return nil
}

// Read fills both sides with the next frames.
func (e *Echo) Read(left, right []float32) {
	const loud = roomLoud
	for len(left) > 0 {
		n := min(len(left), len(right), blockLen)
		var acc [2 * blockLen]int32
		var in [blockLen]int32
		if e.at == 0 {
			in[0] = loud
		} else {
			e.room.run(acc[:2*n], 1<<gainBits, 0)
		}
		e.room.fill(in[:n])
		for i := range left[:n] {
			left[i], right[i] = float32(acc[2*i])/loud, float32(acc[2*i+1])/loud
		}
		left, right, e.at = left[n:], right[n:], e.at+n
	}
}
