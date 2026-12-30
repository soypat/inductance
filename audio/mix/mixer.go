// Package mix is the engine's own sound mixer. A [Mixer] adds up voices on one thread, in
// integers only, so it suits processors without floating point. A [Player] puts a lock-free
// queue in front of one and implements audio.Player over any [Output].
package mix

import (
	"encoding/binary"
	"unsafe"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio"
	"github.com/soypat/inductance/fix"
)

const (
	blockLen = 64 // Frames mixed at a time, and the shortest fade: 1.3 ms at 48 kHz.

	// Gains have 14 fractional bits. The largest, 4 or 1<<16, times the lowest sample is
	// -1<<31: the product always fits. While a gain moves it has 8 more bits.
	gainBits = 14
	rampBits = 8
	maxGain  = audio.MaxGain << gainBits

	// Voices add up with 4 fractional bits. One is at most 1<<21 then, so 256 are below 1<<30.
	accBits   = 4
	maxVoices = 256

	// The limiter passes levels up to the knee as they are, and bends what is above.
	knee = 24576
	bent = 32767 - knee

	// Frames of the scratch buffer: two kept from before, and enough for a block at rate 1.
	scratchLen = blockLen + 4
	maxFrame   = 4 // Bytes of a stereo frame.
)

// Config sizes a [Mixer] or a [Player].
type Config struct {
	Rate   uint32 // Frames per second of the output.
	Voices int    // Sounds playing at once, at most 256.
	Sounds int    // Slots in the table of sounds, at most 65536.
	Queue  int    // Commands on their way to a Player's mixer: a power of two, at least 16, or 32 with a Room. A Mixer ignores it.
	Room   bool   // Voices can be heard in a room, see audio.OpRoom: 53 KB at 44.1 kHz, as it holds what is to come back.
}

// DefaultConfig returns a configuration for that many voices and sounds, with a queue for a few
// commands per voice.
func DefaultConfig(rate uint32, voices, sounds int) Config {
	queue := 32
	for queue < 4*voices && queue < 4*maxVoices {
		queue *= 2
	}
	return Config{Rate: rate, Voices: voices, Sounds: sounds, Queue: queue}
}

// Size returns the bytes that Player.Configure allocates.
func (cfg Config) Size() int {
	size := cfg.Voices*int(unsafe.Sizeof(voice{})) + cfg.Sounds*int(unsafe.Sizeof(sound{})) +
		cfg.Queue*int(unsafe.Sizeof(audio.Cmd{}))
	if cfg.Room {
		_, _, frames := roomSizes(cfg.Rate)
		size += frames * int(unsafe.Sizeof(int32(0)))
	}
	return size
}

func (cfg Config) validate() error {
	if cfg.Rate < 1000 || cfg.Rate > 768000 || cfg.Voices <= 0 || cfg.Voices > maxVoices || cfg.Sounds <= 0 || cfg.Sounds > 1<<16 {
		return inductance.ErrConfig
	}
	return nil
}

// sound is a loaded slot. src is nil if it is empty.
type sound struct {
	src  audio.Source
	view []byte // nil if src has none.
	fmt  audio.Format
	step uint32 // Source frames per output frame at rate 1, 16.16.
}

// voice is a sound being played.
//
// It reads its source strictly in order. tail holds the last two frames read; pos is how far the
// output is past the first of them, in frames, 16.16. An output frame lies between the two when
// pos is below 1. Above, more frames must be read before going on. A new voice starts at 2 past
// two silent frames, which is the first frame of the sound.
type voice struct {
	key      audio.Key
	sound    audio.SoundID
	bus      audio.Bus
	priority uint8
	active   bool
	loop     bool
	stopping bool // Fading out to end. It no longer has a key.

	pos  uint32
	step uint32
	next uint32 // Next frame to read. One past the end is the silence that follows a sound.
	tail [2 * maxFrame]byte

	// Per side, and for the room: gain before the bus, gain now, its change per frame, and where it is going.
	pan        [3]int32 // gainBits.
	gain, move [3]int32 // gainBits+rampBits.
	goal       [3]int32 // gainBits.
	ramp       uint32   // Frames until gain is goal.
}

// Mixer mixes voices into stereo frames. It is the bottom tier: one goroutine at a time, no
// locks, and nothing allocated after Configure.
type Mixer struct {
	cfg     Config
	voices  []voice
	sounds  []sound
	bus     [audio.MaxBuses]int32 // gainBits.
	stats   audio.Stats
	acc     [2 * blockLen]int32
	scratch [scratchLen * maxFrame]byte

	// Low-pass filters of the buses: 1.9 KB, unused while no bus is dull.
	low  [audio.MaxBuses]lowPass
	dull uint8 // Bit b: bus b goes through its filter.
	top  int32 // Highest cutoff, as a pitch.
	tans [maxPitch + 1]int32
	wet  [2 * blockLen]int32 // The voices of one dull bus.

	room room
	send [blockLen]int32 // What the voices give to it.
}

// Configure allocates the voices and the table of sounds, or reuses them if their sizes stay, and
// empties both. It lets go of every source.
func (m *Mixer) Configure(cfg Config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	m.cfg = cfg
	if len(m.voices) != cfg.Voices {
		m.voices = make([]voice, cfg.Voices)
	}
	if len(m.sounds) != cfg.Sounds {
		m.sounds = make([]sound, cfg.Sounds)
	}
	clear(m.sounds)
	for i := range m.bus {
		m.bus[i] = 1 << gainBits
	}
	m.low, m.dull = [audio.MaxBuses]lowPass{}, 0
	m.top = lowTable(&m.tans, cfg.Rate)
	m.room.configure(cfg.Rate, cfg.Room)
	m.Reset()
	return nil
}

// Reset ends all voices at once and zeroes the counters. Sounds, and the gains and cutoffs of
// the buses, stay.
func (m *Mixer) Reset() {
	clear(m.voices)
	m.stats = audio.Stats{}
	for i := range m.low {
		m.low[i].s, m.low[i].e = [2][2]int64{}, [2][2]int64{}
	}
	if m.room.rings {
		m.room.reset()
	}
}

// Load puts src in slot id, ending the voices that play what was there. The mixer keeps src, and
// its view if it has one, until the slot is loaded again or Configure: the caller must not change
// the samples until then. A nil src empties the slot.
func (m *Mixer) Load(id audio.SoundID, src audio.Source) error {
	s, err := m.check(id, src)
	if err != nil {
		return err
	}
	m.swap(id, s)
	return nil
}

// check returns what to swap into slot id to load src. It only reads what Configure set, so it
// may run while another goroutine mixes.
func (m *Mixer) check(id audio.SoundID, src audio.Source) (sound, error) {
	if int(id) >= len(m.sounds) {
		return sound{}, inductance.ErrConfig
	}
	if src == nil {
		return sound{}, nil
	}
	f, view, err := audio.CheckSource(src)
	if err != nil {
		return sound{}, err
	}
	step := uint64(f.Rate) << fix.FracBits / uint64(m.cfg.Rate)
	if step == 0 || step > 256<<fix.FracBits {
		return sound{}, inductance.ErrFormat
	}
	return sound{src: src, view: view, fmt: f, step: uint32(step)}, nil
}

// swap puts s in slot id and ends the voices that play what was there.
func (m *Mixer) swap(id audio.SoundID, s sound) {
	for i := range m.voices {
		if v := &m.voices[i]; v.active && v.sound == id {
			v.active = false
		}
	}
	m.sounds[id] = s
}

// Stats returns the counters since Configure or Reset.
func (m *Mixer) Stats() audio.Stats {
	st := m.stats
	for i := range m.voices {
		if m.voices[i].active {
			st.Voices++
		}
	}
	return st
}

// Apply carries out cmds before the next Mix. Commands that make no sense, such as those naming
// an empty slot, are ignored.
func (m *Mixer) Apply(cmds []audio.Cmd) {
	for i := range cmds {
		c := &cmds[i]
		fade := max(uint32(uint64(c.FadeMs)*uint64(m.cfg.Rate)/1000), blockLen)
		switch c.Op {
		case audio.OpPlay, audio.OpLoop:
			m.play(c, fade)
		case audio.OpSet:
			p, ok := c.Params.Clamp()
			if v := m.find(c.Key); v != nil && ok {
				m.set(v, p, fade)
			}
		case audio.OpStop:
			if v := m.find(c.Key); v != nil {
				v.stop(fade)
			}
		case audio.OpStopAll:
			for i := range m.voices {
				if v := &m.voices[i]; v.active && !v.stopping {
					v.stop(fade)
				}
			}
		case audio.OpBus:
			if p, ok := (audio.Params{Gain: c.Gain}).Clamp(); ok && c.Bus < audio.MaxBuses {
				m.bus[c.Bus] = int32(p.Gain * (1 << gainBits))
				for i := range m.voices {
					if v := &m.voices[i]; v.active && !v.stopping && v.bus == c.Bus {
						v.head(m.goal(v), fade)
					}
				}
			}
		case audio.OpLowPass:
			if c.Bus < audio.MaxBuses && c.Cutoff >= 0 { // Not NaN either.
				m.low[c.Bus].set(c.Cutoff, fade, m.top, &m.tans)
				m.mark(c.Bus)
			}
		case audio.OpRoom:
			m.room.set(c, fade, m.cfg.Rate)
		}
	}
}

// mark keeps the bit of bus b in dull.
func (m *Mixer) mark(b audio.Bus) {
	m.dull &^= 1 << b
	if m.low[b].on {
		m.dull |= 1 << b
	}
}

// find returns the voice named k, or nil.
func (m *Mixer) find(k audio.Key) *voice {
	if k == 0 {
		return nil
	}
	for i := range m.voices {
		if v := &m.voices[i]; v.active && v.key == k {
			return v
		}
	}
	return nil
}

func (m *Mixer) play(c *audio.Cmd, fade uint32) {
	loop := c.Op == audio.OpLoop
	p, ok := c.Params.Clamp()
	if !ok || c.Bus >= audio.MaxBuses || loop && c.Key == 0 ||
		int(c.Sound) >= len(m.sounds) || m.sounds[c.Sound].src == nil {
		return
	}
	if v := m.find(c.Key); v != nil {
		if loop && v.sound == c.Sound {
			v.loop, v.bus, v.priority = true, c.Bus, c.Priority
			m.set(v, p, fade)
			return
		}
		v.stop(blockLen)
	}
	if loop && p.Gain == 0 {
		return
	}
	if m.sounds[c.Sound].view == nil { // Its only reader changes.
		for i := range m.voices {
			if v := &m.voices[i]; v.active && v.sound == c.Sound {
				v.active = false
			}
		}
	}
	v := m.take(c.Priority)
	if v == nil {
		return
	}
	*v = voice{
		key: c.Key, sound: c.Sound, bus: c.Bus, priority: c.Priority,
		active: true, loop: loop, pos: 2 << fix.FracBits,
	}
	m.set(v, p, fade)
	if !loop && c.FadeMs == 0 {
		v.arrive()
	}
}

// take returns a voice to play on: a free one, else the one that is missed the least. It returns
// nil if all outrank the priority.
func (m *Mixer) take(priority uint8) *voice {
	var best *voice
	for i := range m.voices {
		v := &m.voices[i]
		if !v.active {
			return v
		}
		if best == nil || v.less(best) {
			best = v
		}
	}
	if !best.stopping {
		if best.priority > priority {
			m.stats.Refused++
			return nil
		}
		m.stats.Stolen++
	}
	return best
}

// less reports whether v is missed less than w: if it is ending anyway, then by priority, then
// by loudness.
func (v *voice) less(w *voice) bool {
	if v.stopping != w.stopping {
		return v.stopping
	}
	if v.priority != w.priority {
		return v.priority < w.priority
	}
	return v.goal[0]+v.goal[1] < w.goal[0]+w.goal[1]
}

// set gives v the params p, reached in fade frames.
func (m *Mixer) set(v *voice, p audio.Params, fade uint32) {
	s := &m.sounds[v.sound]
	v.step = max(uint32(uint64(s.step)*uint64(p.Rate*(1<<fix.FracBits))>>fix.FracBits), 1)
	g := int64(p.Gain * (1 << gainBits))
	// From 0 on the left to a quarter turn on the right.
	left, right := fix.One, fix.One
	turn := fix.Angle((p.Pan + 1) / 2 * float32(fix.Deg90))
	if s.fmt.Channels == 1 {
		left, right = turn.Cos(), turn.Sin()
	} else if p.Pan > 0 {
		left = fix.Angle(p.Pan * float32(fix.Deg90)).Cos()
	} else {
		right = fix.Angle((p.Pan + 1) * float32(fix.Deg90)).Sin()
	}
	v.pan = [3]int32{int32(g * int64(left) >> fix.FracBits), int32(g * int64(right) >> fix.FracBits), int32(p.Room * (1 << gainBits))}
	v.head(m.goal(v), fade)
}

// goal returns the gains v should have on its bus. What it gives to the room is not on it.
func (m *Mixer) goal(v *voice) [3]int32 {
	g := v.pan
	for i := range g[:2] {
		g[i] = int32(min(int64(g[i])*int64(m.bus[v.bus])>>gainBits, maxGain))
	}
	return g
}

// head starts moving the gains of v toward goal, to arrive in fade frames. If they are already
// on their way there, it changes nothing.
func (v *voice) head(goal [3]int32, fade uint32) {
	if goal == v.goal {
		return
	}
	v.goal, v.ramp = goal, fade
	for i := range goal {
		v.move[i] = (goal[i]<<rampBits - v.gain[i]) / int32(fade)
	}
}

// arrive ends the ramp of v.
func (v *voice) arrive() {
	v.ramp, v.move = 0, [3]int32{}
	v.gain = [3]int32{v.goal[0] << rampBits, v.goal[1] << rampBits, v.goal[2] << rampBits}
}

// stop fades v out. Its key is free at once.
func (v *voice) stop(fade uint32) {
	v.key, v.stopping = 0, true
	if v.gain == [3]int32{} {
		v.active = false
		return
	}
	v.goal = [3]int32{1, 1, 1} // Not where it is going, so that head acts.
	v.head([3]int32{}, fade)
}

// Mix fills dst with the next frames.
func (m *Mixer) Mix(dst []audio.Frame) {
	for len(dst) > 0 {
		n := min(len(dst), blockLen)
		acc := m.acc[:2*n]
		clear(acc)
		if m.room.on || m.room.rings {
			clear(m.send[:n])
		}
		if m.room.rings && m.dull>>m.room.bus&1 == 0 {
			m.room.run(acc, m.bus[m.room.bus], blockLen)
		}
		if m.dull == 0 {
			for i := range m.voices {
				if v := &m.voices[i]; v.active {
					m.voice(v, acc)
				}
			}
		} else {
			m.dulled(acc)
		}
		if m.room.on || m.room.rings {
			m.room.fill(m.send[:n])
		}
		for i := range dst[:n] {
			l, r := acc[2*i]>>accBits, acc[2*i+1]>>accBits
			if uint32(l+knee) > 2*knee || uint32(r+knee) > 2*knee {
				l, r = limit(l), limit(r)
				m.stats.Clipped++
			}
			dst[i] = audio.NewFrame(int16(l), int16(r))
		}
		dst = dst[n:]
	}
}

// dulled mixes a block into acc when some buses go through their low-pass filters: the voices
// of the others straight into acc, and those of each dull bus into wet, then through its filter.
func (m *Mixer) dulled(acc []int32) {
	for i := range m.voices {
		if v := &m.voices[i]; v.active && m.dull>>v.bus&1 == 0 {
			m.voice(v, acc)
		}
	}
	for b := range m.low {
		if m.dull>>b&1 == 0 {
			continue
		}
		wet := m.wet[:len(acc)]
		clear(wet)
		for i := range m.voices {
			if v := &m.voices[i]; v.active && v.bus == audio.Bus(b) {
				m.voice(v, wet)
			}
		}
		if m.room.rings && m.room.bus == audio.Bus(b) {
			m.room.run(wet, m.bus[b], blockLen)
		}
		m.low[b].run(wet, acc, &m.tans)
		m.mark(audio.Bus(b))
	}
}

// limit bends levels above the knee so that they approach full scale and never pass it.
func limit(x int32) int32 {
	switch {
	case x > knee:
		return knee + bent - bent*bent/(x-knee+bent)
	case x < -knee:
		return -knee - bent + bent*bent/(-x-knee+bent)
	}
	return x
}

// voice adds v to acc, which holds both sides of each frame in turn.
func (m *Mixer) voice(v *voice, acc []int32) {
	s := &m.sounds[v.sound]
	size, frames := uint32(s.fmt.FrameSize()), len(acc)/2
	// Every turn mixes a frame, or reads one because pos is 1 or more, or returns. pos is at most
	// a step past the tail, so the frames read are at most those of the block's steps and 2.
	for len(acc) > 0 {
		n := uint32(len(acc) / 2)
		if v.ramp > 0 {
			n = min(n, v.ramp)
		}
		// Frames to read so that the last of n lies between two that we have.
		need := uint32((uint64(v.pos) + uint64(n-1)*uint64(v.step)) >> fix.FracBits)

		// w is the tail and what is read after it.
		var w []byte
		var got uint32
		left := s.fmt.Frames - min(v.next, s.fmt.Frames)
		switch {
		case need == 0:
			w = v.tail[:]
		case left == 0: // One silent frame ends a sound.
			if v.next > s.fmt.Frames {
				if v.pos >= 1<<fix.FracBits {
					v.active = false
					return
				}
				w = v.tail[:]
				break
			}
			copy(m.scratch[:], v.tail[:2*size])
			clear(m.scratch[2*size : 3*size])
			w, got = m.scratch[:], 1
			v.next++
		case s.view != nil && v.next >= 2 && need <= left && need < 1<<15:
			// The tail lies in the view, right before next. The bound
			// keeps positions in w within 16.16.
			w, got = s.view[(v.next-2)*size:], need
			v.next += need
		default:
			copy(m.scratch[:], v.tail[:2*size])
			want := min(need, left, scratchLen-2)
			buf := m.scratch[2*size : (2+want)*size]
			if s.view != nil {
				copy(buf, s.view[v.next*size:])
				got = want
			} else {
				k, err := s.src.ReadPCM(buf, v.next)
				if err != nil {
					m.stats.Starved++
					v.active = false
					return
				}
				got = min(uint32(max(k, 0))/size, want)
				if got == 0 {
					m.stats.Starved++
					return
				}
			}
			w = m.scratch[:]
			v.next += got
		}
		if v.loop && v.next == s.fmt.Frames {
			v.next = 0
		}

		// Output frames that lie within w.
		if got < need {
			n = 0
			if end := (got + 1) << fix.FracBits; v.pos < end {
				n = (end-1-v.pos)/v.step + 1
			}
		}
		if n > 0 {
			if v.gain != [3]int32{} || v.ramp > 0 {
				var send []int32
				if m.room.on && v.gain[2]|v.move[2] != 0 {
					send = m.send[frames-len(acc)/2:][:n]
				}
				switch {
				case size != 2:
					mixStereo(acc[:2*n], send, w, v.pos, v.step, v.gain, v.move)
				case send != nil:
					mixRoom(acc[:2*n], send, w, v.pos, v.step, v.gain, v.move)
				default:
					mixMono(acc[:2*n], w, v.pos, v.step, v.gain, v.move)
				}
			}
			acc = acc[2*n:]
			if v.ramp > 0 {
				if v.ramp -= n; v.ramp == 0 {
					v.arrive()
					if v.stopping {
						v.active = false
						return
					}
				} else {
					for i := range v.gain {
						v.gain[i] += v.move[i] * int32(n)
					}
				}
			}
		}
		if got > 0 {
			copy(v.tail[:2*size], w[got*size:])
		}
		v.pos = uint32(uint64(v.pos) + uint64(n)*uint64(v.step) - uint64(got)<<fix.FracBits)
	}
}

// mixMono adds a mono sound to acc. pos is where in w the first frame lies.
func mixMono(acc []int32, w []byte, pos, step uint32, gain, move [3]int32) {
	gl, gr := gain[0], gain[1]
	for i := 0; i+1 < len(acc); i += 2 {
		pair := binary.LittleEndian.Uint32(w[pos>>fix.FracBits*2:])
		a, b := int32(int16(pair)), int32(pair)>>16
		x := a + (b-a)*int32(pos&(1<<fix.FracBits-1)>>1)>>15
		acc[i] += x * (gl >> rampBits) >> (gainBits - accBits)
		acc[i+1] += x * (gr >> rampBits) >> (gainBits - accBits)
		gl += move[0]
		gr += move[1]
		pos += step
	}
}

// mixRoom is mixMono for a sound that the room answers: it adds it to send too.
func mixRoom(acc, send []int32, w []byte, pos, step uint32, gain, move [3]int32) {
	gl, gr, gs := gain[0], gain[1], gain[2]
	for i := range send {
		if 2*i+1 >= len(acc) {
			return // Never: it saves two checks of bounds.
		}
		pair := binary.LittleEndian.Uint32(w[pos>>fix.FracBits*2:])
		a, b := int32(int16(pair)), int32(pair)>>16
		x := a + (b-a)*int32(pos&(1<<fix.FracBits-1)>>1)>>15
		acc[2*i] += x * (gl >> rampBits) >> (gainBits - accBits)
		acc[2*i+1] += x * (gr >> rampBits) >> (gainBits - accBits)
		send[i] += x * (gs >> rampBits) >> (gainBits - accBits)
		gl += move[0]
		gr += move[1]
		gs += move[2]
		pos += step
	}
}

// mixStereo adds a stereo sound to acc, and half of each side to send if there is one. pos is where in w the first frame lies.
func mixStereo(acc, send []int32, w []byte, pos, step uint32, gain, move [3]int32) {
	gl, gr, gs := gain[0], gain[1], gain[2]
	for i := 0; i+1 < len(acc); i += 2 {
		at := w[pos>>fix.FracBits*4:]
		p, q := binary.LittleEndian.Uint32(at), binary.LittleEndian.Uint32(at[4:])
		f := int32(pos & (1<<fix.FracBits - 1) >> 1)
		a, b := int32(int16(p)), int32(int16(q))
		c, d := int32(p)>>16, int32(q)>>16
		a, c = a+(b-a)*f>>15, c+(d-c)*f>>15
		acc[i] += a * (gl >> rampBits) >> (gainBits - accBits)
		acc[i+1] += c * (gr >> rampBits) >> (gainBits - accBits)
		if i/2 < len(send) {
			send[i/2] += (a + c) >> 1 * (gs >> rampBits) >> (gainBits - accBits)
		}
		gl += move[0]
		gr += move[1]
		gs += move[2]
		pos += step
	}
}
