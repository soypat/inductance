//go:build js

// Package soundweb plays sounds with the browser's Web Audio API. The browser mixes on a thread
// of its own, so a slow frame of the page is not heard. To mix in Go instead, put an
// audio/mix.Player on sound/soundoto, which works in browsers too: both are an audio.Player.
package soundweb

import (
	"encoding/binary"
	"errors"
	"math"
	"syscall/js"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio"
)

var _ audio.Player = (*Player)(nil)

var errNoAudio = errors.New("soundweb: no AudioContext in this browser")

const (
	chunkLen   = 4096 // Frames copied to the browser at a time.
	pollChunks = 16   // Most chunks a Poll reads of each source without a view: 1.5 s at 44.1 kHz.

	shortestFade = 0.002 // Seconds. Shorter ones click.

	butterworth = -3.0103 // Q of a low-pass filter in decibels, as Web Audio takes it: 12 dB an octave, without a peak.
)

// The page's gestures that let a browser start sound.
var gestures = [...]string{"pointerup", "touchend", "keydown"}

// Config sizes a [Player].
type Config struct {
	Voices int // Sounds playing at once, at most 256. The browser holds three nodes for each, and a fourth once a room has answered it.
	Sounds int // Slots in the table of sounds, at most 65536.
}

// Player implements audio.Player. It chooses voices as audio/mix does. Its sound differs a
// little: the browser resamples and limits in its own way, and panning a stereo sound mixes one
// side into the other. Stats.Clipped stays 0, as the browser does not tell.
//
// The browser keeps a copy of every sound, as 32-bit floats: twice the size of the source. One
// without a view, such as an audio.Stream, is copied over many Polls and is heard once it is
// complete, so a stream saves no memory here. Once copied, the player lets go of the source: its
// samples may change, and are garbage if nobody else holds them. Like every syscall/js user it allocates in the
// calls it makes to JavaScript, about ten when a sound starts.
type Player struct {
	state  audio.State
	voices []voice
	sounds []sound
	gains  [audio.MaxBuses]float32
	lows   [audio.MaxBuses]float32 // Cutoffs, 0 for none.
	stats  audio.Stats

	ctx       js.Value // AudioContext, made by the first Start.
	out       js.Value // Compressor before the speakers: many sounds at once must not crackle.
	buses     [audio.MaxBuses]js.Value
	onGesture js.Func

	// A bus goes through its low-pass filter only while it has a cutoff. On the way back to
	// none the cutoff rises to half the rate, where the filter changes nothing, and the bus
	// goes straight to the compressor again once it is there.
	filters [audio.MaxBuses]js.Value // BiquadFilterNode.
	dull    uint8                    // Bit b: bus b goes through its filter.
	opens   [audio.MaxBuses]float64  // Time at which a filter on its way to none is there, or 0.

	room room

	// To copy samples: chunk views the memory of raw.
	pcm    []byte
	floats []byte
	raw    js.Value // Uint8Array.
	chunk  js.Value // Float32Array.
}

type sound struct {
	src    audio.Source // What is being copied. nil once all of it is.
	fmt    audio.Format // The zero value if the slot is empty.
	buffer js.Value     // AudioBuffer.
	loaded uint32       // Frames copied so far.
}

type voice struct {
	key      audio.Key
	sound    audio.SoundID
	bus      audio.Bus
	priority uint8
	active   bool
	loop     bool
	stopping bool // Fading out to end. It no longer has a key.
	params   audio.Params
	end      float64 // Time of the context at which it is over.

	src       js.Value // AudioBufferSourceNode of the sound being played.
	gain, pan js.Value // Kept from one sound to the next.
	room      js.Value // GainNode for what the room gets, made for the first sound that it answers,
	answered  bool     // if it does this one.
}

// Configure sets the numbers of voices and sounds and empties the table of sounds. It returns
// ErrBusy unless stopped.
func (p *Player) Configure(cfg Config) error {
	if p.state != audio.StateStopped {
		return inductance.ErrBusy
	}
	if cfg.Voices <= 0 || cfg.Voices > 256 || cfg.Sounds <= 0 || cfg.Sounds > 1<<16 {
		return inductance.ErrConfig
	}
	if len(p.voices) != cfg.Voices {
		p.voices = make([]voice, cfg.Voices)
	}
	p.sounds = make([]sound, cfg.Sounds)
	for i := range p.gains {
		p.gains[i] = 1
	}
	p.lows, p.room.want = [audio.MaxBuses]float32{}, audio.Cmd{}
	if p.pcm == nil {
		p.pcm = make([]byte, chunkLen*4)
		p.floats = make([]byte, chunkLen*4)
		p.chunk = js.Global().Get("Float32Array").New(chunkLen)
		p.raw = js.Global().Get("Uint8Array").New(p.chunk.Get("buffer"))
	}
	return nil
}

// Load implements audio.Player. It copies a source that has a view before it returns, which
// takes the page's thread for that long, and Poll copies the others. It lets go of what it
// replaces at once, and is never busy.
func (p *Player) Load(id audio.SoundID, src audio.Source) error {
	if int(id) >= len(p.sounds) {
		return inductance.ErrConfig
	}
	s := &p.sounds[id]
	if src == nil {
		p.empty(id)
		return nil
	}
	f, view, err := audio.CheckSource(src)
	if err != nil {
		return err
	}
	if f.Rate < 8000 || f.Rate > 96000 { // What every browser must take.
		return inductance.ErrFormat
	}
	p.empty(id)
	*s = sound{src: src, fmt: f, buffer: js.Global().Get("AudioBuffer").New(map[string]any{
		"length": int(f.Frames), "numberOfChannels": int(f.Channels), "sampleRate": int(f.Rate),
	})}
	if view != nil {
		if err := p.fetch(s, math.MaxInt); err != nil {
			*s = sound{}
			return err
		}
	}
	return nil
}

// Loading implements audio.Player: it reports whether a source is still being copied.
func (p *Player) Loading() bool {
	for i := range p.sounds {
		if p.sounds[i].src != nil {
			return true
		}
	}
	return false
}

// empty empties slot id. The voices that play it fade out: they hold its buffer themselves.
func (p *Player) empty(id audio.SoundID) {
	for i := range p.voices {
		if v := &p.voices[i]; v.active && !v.stopping && v.sound == id {
			v.stop(p.now(), 0)
		}
	}
	p.sounds[id] = sound{}
}

// fetch copies the next chunks of s to the browser, at most as many as given, until the source
// has no more for now. It lets go of the source after the last one.
func (p *Player) fetch(s *sound, chunks int) error {
	size := s.fmt.FrameSize()
	for ; chunks > 0 && s.loaded < s.fmt.Frames; chunks-- {
		n, err := s.src.ReadPCM(p.pcm[:chunkLen*size], s.loaded)
		if err != nil {
			return err
		}
		frames := n / size
		if frames == 0 {
			return nil
		}
		for ch := range int(s.fmt.Channels) {
			for i := range frames {
				x := int16(binary.LittleEndian.Uint16(p.pcm[i*size+2*ch:]))
				binary.LittleEndian.PutUint32(p.floats[4*i:], math.Float32bits(float32(x)/32768))
			}
			js.CopyBytesToJS(p.raw, p.floats[:4*frames])
			s.buffer.Call("copyToChannel", p.chunk.Call("subarray", 0, frames), ch, int(s.loaded))
		}
		s.loaded += uint32(frames)
	}
	if s.loaded == s.fmt.Frames {
		s.src = nil
	}
	return nil
}

// Start implements audio.Player.
func (p *Player) Start() error {
	if p.state != audio.StateStopped {
		return inductance.ErrBusy
	}
	if len(p.voices) == 0 {
		return inductance.ErrConfig
	}
	if p.ctx.IsUndefined() {
		class := js.Global().Get("AudioContext")
		if !class.Truthy() {
			return errNoAudio
		}
		p.ctx = class.New()
		p.out = p.ctx.Call("createDynamicsCompressor")
		p.out.Get("threshold").Set("value", -8)
		p.out.Get("ratio").Set("value", 4)
		p.out.Get("attack").Set("value", 0.008) // Lets the crack of a shot through.
		p.out.Get("release").Set("value", 0.09)
		p.out.Call("connect", p.ctx.Get("destination"))
		for i := range p.buses {
			p.buses[i] = p.ctx.Call("createGain")
			p.buses[i].Call("connect", p.out)
			p.filters[i] = p.ctx.Call("createBiquadFilter")
			p.filters[i].Set("type", "lowpass")
			p.filters[i].Get("Q").Set("value", butterworth)
		}
	}
	now := p.now()
	for i, g := range p.gains {
		glide(p.buses[i].Get("gain"), g, now, 0)
		p.lowPass(audio.Bus(i), p.lows[i], now, 0)
	}
	p.setRoom(now, 0)
	p.reap(now)
	p.stats = audio.Stats{}
	p.state = audio.StateStarting
	p.onGesture = js.FuncOf(func(js.Value, []js.Value) any {
		if p.ctx.Get("state").String() != "running" {
			p.ctx.Call("resume")
		}
		return nil
	})
	for _, name := range gestures {
		js.Global().Get("document").Call("addEventListener", name, p.onGesture)
	}
	p.ctx.Call("resume") // Enough if the user has used the page already.
	_, err := p.Poll()
	return err
}

// Poll implements audio.Player. The player starts, and goes back to starting, as the browser
// allows sound or takes it away.
func (p *Player) Poll() (audio.State, error) {
	if p.state == audio.StateStopped {
		return p.state, nil
	}
	if p.ctx.Get("state").String() == "running" {
		p.state = audio.StateRunning
	} else {
		p.state = audio.StateStarting
	}
	for i := range p.sounds {
		if s := &p.sounds[i]; s.src != nil {
			if err := p.fetch(s, pollChunks); err != nil {
				p.stats.Starved++
				*s = sound{} // Broken: the rest go on without it.
			}
		}
	}
	now := p.now()
	p.reap(now)
	p.makeRoom(now)
	return p.state, nil
}

// Submit implements audio.Player. It always takes all of cmds.
func (p *Player) Submit(cmds []audio.Cmd) int {
	// Buses take their gains and cutoffs from Start on, also while the browser keeps the
	// context suspended; voices only once it runs.
	running, live := p.state == audio.StateRunning, p.state != audio.StateStopped
	var now float64
	if live && len(cmds) > 0 {
		now = p.now()
		p.reap(now)
	}
	for i := range cmds {
		c := &cmds[i]
		fade := float64(c.FadeMs) / 1000
		if c.Op == audio.OpBus {
			q, ok := (audio.Params{Gain: c.Gain}).Clamp()
			if ok && c.Bus < audio.MaxBuses && q.Gain != p.gains[c.Bus] {
				p.gains[c.Bus] = q.Gain
				if live {
					glide(p.buses[c.Bus].Get("gain"), q.Gain, now, max(fade, shortestFade))
				}
			}
			continue
		}
		if c.Op == audio.OpLowPass {
			if c.Bus < audio.MaxBuses && c.Cutoff >= 0 && c.Cutoff != p.lows[c.Bus] { // Not NaN either.
				p.lows[c.Bus] = c.Cutoff
				if live {
					p.lowPass(c.Bus, c.Cutoff, now, max(fade, shortestFade))
				}
			}
			continue
		}
		if c.Op == audio.OpRoom {
			if c.Bus < audio.MaxBuses && c.Cutoff >= 0 {
				if p.room.want = *c; live {
					p.setRoom(now, max(fade, shortestFade))
				}
			}
			continue
		}
		if !running {
			continue
		}
		switch c.Op {
		case audio.OpPlay, audio.OpLoop:
			p.play(c, now, fade)
		case audio.OpSet:
			q, ok := c.Params.Clamp()
			if v := p.find(c.Key); v != nil && ok {
				v.set(q, now, max(fade, shortestFade))
				p.answer(v, q.Room, now, max(fade, shortestFade))
			}
		case audio.OpStop:
			if v := p.find(c.Key); v != nil {
				v.stop(now, fade)
			}
		case audio.OpStopAll:
			for i := range p.voices {
				if v := &p.voices[i]; v.active && !v.stopping {
					v.stop(now, fade)
				}
			}
		}
	}
	return len(cmds)
}

// Stop implements audio.Player.
func (p *Player) Stop() error {
	if p.state == audio.StateStopped {
		return nil
	}
	for i := range p.voices {
		if v := &p.voices[i]; v.active {
			v.cut()
		}
	}
	for _, name := range gestures {
		js.Global().Get("document").Call("removeEventListener", name, p.onGesture)
	}
	p.onGesture.Release()
	p.ctx.Call("suspend")
	p.state = audio.StateStopped
	return nil
}

// Stats implements audio.Player.
func (p *Player) Stats() audio.Stats {
	st := p.stats
	for i := range p.voices {
		if p.voices[i].active {
			st.Voices++
		}
	}
	return st
}

func (p *Player) now() float64 { return p.ctx.Get("currentTime").Float() }

// reap frees the voices that are over, and takes the filters out that are open.
func (p *Player) reap(now float64) {
	for i := range p.voices {
		if v := &p.voices[i]; v.active && now >= v.end {
			v.cut()
		}
	}
	for b, at := range p.opens {
		if at != 0 && now >= at {
			p.buses[b].Call("disconnect")
			p.filters[b].Call("disconnect")
			p.buses[b].Call("connect", p.out)
			p.dull &^= 1 << b
			p.opens[b] = 0
		}
	}
}

// lowPass sweeps the cutoff of bus b to hz over fade seconds, in equal steps of pitch as
// audio/mix does, and puts the bus's filter in its way first if it is not.
func (p *Player) lowPass(b audio.Bus, hz float32, now, fade float64) {
	rate := p.ctx.Get("sampleRate").Float()
	freq := p.filters[b].Get("frequency")
	if hz == 0 || float64(hz) >= min(audio.MaxCutoff, 0.45*rate) {
		if p.dull>>b&1 != 0 {
			sweep(freq, rate/2, now, fade)
			p.opens[b] = now + fade
		}
		return
	}
	if p.dull>>b&1 == 0 {
		freq.Call("setValueAtTime", rate/2, now) // Where the filter changes nothing.
		p.buses[b].Call("disconnect")
		p.buses[b].Call("connect", p.filters[b])
		p.filters[b].Call("connect", p.out)
		p.dull |= 1 << b
	}
	p.opens[b] = 0
	sweep(freq, max(float64(hz), audio.MinCutoff), now, fade)
}

// find returns the voice named k, or nil.
func (p *Player) find(k audio.Key) *voice {
	if k == 0 {
		return nil
	}
	for i := range p.voices {
		if v := &p.voices[i]; v.active && v.key == k {
			return v
		}
	}
	return nil
}

func (p *Player) play(c *audio.Cmd, now, fade float64) {
	loop := c.Op == audio.OpLoop
	q, ok := c.Params.Clamp()
	if !ok || c.Bus >= audio.MaxBuses || loop && c.Key == 0 ||
		int(c.Sound) >= len(p.sounds) || p.sounds[c.Sound].fmt.Frames == 0 {
		return
	}
	s := &p.sounds[c.Sound]
	if v := p.find(c.Key); v != nil {
		if loop && v.sound == c.Sound {
			if !v.loop {
				v.loop, v.end = true, math.Inf(1)
				v.src.Set("loop", true)
			}
			if v.bus != c.Bus {
				v.connect(p.buses[c.Bus], c.Bus)
			}
			v.priority = c.Priority
			v.set(q, now, max(fade, shortestFade))
			p.answer(v, q.Room, now, max(fade, shortestFade))
			return
		}
		v.stop(now, 0)
	}
	if loop && q.Gain == 0 {
		return
	}
	if s.loaded < s.fmt.Frames {
		p.stats.Starved++
		return
	}
	v := p.take(c.Priority)
	if v == nil {
		return
	}
	if v.active {
		v.cut()
	}
	if v.gain.IsUndefined() {
		v.gain, v.pan = p.ctx.Call("createGain"), p.ctx.Call("createStereoPanner")
		v.gain.Call("connect", v.pan)
	}
	v.key, v.sound, v.priority = c.Key, c.Sound, c.Priority
	v.active, v.loop, v.stopping, v.params = true, loop, false, q
	v.connect(p.buses[c.Bus], c.Bus)

	level, side := v.gain.Get("gain"), v.pan.Get("pan")
	side.Call("cancelScheduledValues", 0)
	glide(side, q.Pan, now, 0)
	level.Call("cancelScheduledValues", 0)
	if loop || fade > 0 {
		glide(level, 0, now, 0)
		glide(level, q.Gain, now, max(fade, shortestFade))
	} else {
		glide(level, q.Gain, now, 0)
	}
	v.src = p.ctx.Call("createBufferSource")
	v.src.Set("buffer", s.buffer)
	v.src.Set("loop", loop)
	v.src.Get("playbackRate").Set("value", q.Rate)
	v.src.Call("connect", v.gain)
	v.answered = false
	p.answer(v, q.Room, now, 0)
	v.src.Call("start")
	v.end = math.Inf(1)
	if !loop {
		v.end = now + float64(s.fmt.Frames)/float64(s.fmt.Rate)/float64(q.Rate)
	}
}

// take returns a voice to play on, by the rules of audio/mix: a free one, else one fading out,
// else the one of lowest priority, then the quietest. It returns nil if all outrank priority.
func (p *Player) take(priority uint8) *voice {
	var best *voice
	for i := range p.voices {
		v := &p.voices[i]
		if !v.active {
			return v
		}
		if best == nil || p.less(v, best) {
			best = v
		}
	}
	if !best.stopping {
		if best.priority > priority {
			p.stats.Refused++
			return nil
		}
		p.stats.Stolen++
	}
	return best
}

func (p *Player) less(v, w *voice) bool {
	if v.stopping != w.stopping {
		return v.stopping
	}
	if v.priority != w.priority {
		return v.priority < w.priority
	}
	return v.params.Gain*p.gains[v.bus] < w.params.Gain*p.gains[w.bus]
}

// connect sends v to a bus.
func (v *voice) connect(node js.Value, bus audio.Bus) {
	v.pan.Call("disconnect")
	v.pan.Call("connect", node)
	v.bus = bus
}

// answer has the room get so much of v.
func (p *Player) answer(v *voice, gain float32, now, fade float64) {
	if !v.answered {
		if gain == 0 || p.room.in.IsUndefined() {
			return
		}
		if v.room.IsUndefined() {
			v.room = p.ctx.Call("createGain")
			v.room.Call("connect", p.room.in)
		}
		v.room.Get("gain").Call("cancelScheduledValues", 0)
		glide(v.room.Get("gain"), 0, now, 0)
		v.src.Call("connect", v.room)
		v.answered = true
	} else if !differs(gain, v.params.Room, 0.004) {
		return
	}
	v.params.Room = gain
	glide(v.room.Get("gain"), gain, now, fade)
}

// set moves v to q. Each call crosses into the browser, so only changes that can be heard do.
func (v *voice) set(q audio.Params, now, fade float64) {
	if differs(q.Gain, v.params.Gain, 0.004) || q.Gain == 0 && v.params.Gain != 0 {
		v.params.Gain = q.Gain
		glide(v.gain.Get("gain"), q.Gain, now, fade)
	}
	if differs(q.Pan, v.params.Pan, 0.01) {
		v.params.Pan = q.Pan
		glide(v.pan.Get("pan"), q.Pan, now, fade)
	}
	if differs(q.Rate, v.params.Rate, 0.001) {
		if !v.loop {
			v.end = now + max(v.end-now, 0)*float64(v.params.Rate)/float64(q.Rate)
		}
		v.params.Rate = q.Rate
		v.src.Get("playbackRate").Set("value", q.Rate)
	}
}

func differs(a, b, by float32) bool { return a-b > by || b-a > by }

// stop fades v out. Its key is free at once.
func (v *voice) stop(now, fade float64) {
	fade = max(fade, shortestFade)
	v.key, v.stopping = 0, true
	glide(v.gain.Get("gain"), 0, now, fade)
	if v.answered {
		glide(v.room.Get("gain"), 0, now, fade)
	}
	v.end = min(v.end, now+2*fade) // By then a glide is at 0.2%.
	v.src.Call("stop", v.end)
}

// cut ends v at once.
func (v *voice) cut() {
	v.src.Call("stop")
	v.src.Call("disconnect")
	v.src = js.Value{}
	v.key, v.active = 0, false
}

// glide moves an AudioParam to x: most of the way within fade seconds, or at once if fade is 0.
// sweep moves a param to x, which must be above 0, over fade seconds, in equal ratios.
func sweep(param js.Value, x, now, fade float64) {
	param.Call("cancelScheduledValues", now)
	if fade == 0 {
		param.Call("setValueAtTime", x, now)
		return
	}
	param.Call("setValueAtTime", param.Get("value"), now)
	param.Call("exponentialRampToValueAtTime", x, now+fade)
}

func glide(param js.Value, x float32, now, fade float64) {
	if fade == 0 {
		param.Call("setValueAtTime", x, now)
		return
	}
	param.Call("setTargetAtTime", x, now, fade/3)
}
