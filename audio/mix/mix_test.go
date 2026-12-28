package mix

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio"
)

const rate = 48000

func pcm(samples ...int16) (b []byte) {
	for _, s := range samples {
		b = binary.LittleEndian.AppendUint16(b, uint16(s))
	}
	return b
}

func clip(channels uint8, samples ...int16) *audio.Clip {
	return &audio.Clip{
		Fmt: audio.Format{Rate: rate, Frames: uint32(len(samples) / int(channels)), Channels: channels},
		PCM: pcm(samples...),
	}
}

// flat is a sound of n equal mono samples.
func flat(level int16, n int) *audio.Clip { return clip(1, slices.Repeat([]int16{level}, n)...) }

func noise(n int) []int16 {
	rng := rand.New(rand.NewPCG(3, 4))
	s := make([]int16, n)
	for i := range s {
		s[i] = int16(rng.IntN(20000) - 10000) // Within the limiter's knee.
	}
	return s
}

func newMixer(t testing.TB, voices int, srcs ...audio.Source) *Mixer {
	t.Helper()
	m := new(Mixer)
	if err := m.Configure(DefaultConfig(rate, voices, len(srcs)+1)); err != nil {
		t.Fatal(err)
	}
	for i, s := range srcs { // The last slot stays empty.
		if err := m.Load(audio.SoundID(i), s); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func mix(m *Mixer, n int) []audio.Frame {
	dst := make([]audio.Frame, n)
	m.Mix(dst)
	return dst
}

func sides(f []audio.Frame) (l, r []int16) {
	for _, x := range f {
		l, r = append(l, x.L()), append(r, x.R())
	}
	return l, r
}

func full(pan float32) audio.Params { return audio.Params{Gain: 1, Pan: pan, Rate: 1} }

func play(s audio.SoundID, p audio.Params) audio.Cmd {
	return audio.Cmd{Op: audio.OpPlay, Sound: s, Params: p}
}

func TestPlaysAsRecorded(t *testing.T) {
	for _, n := range []int{1, 2, 3, 63, 64, 65, 1000} {
		s := noise(n)
		silence := make([]int16, n+9)
		want := append(slices.Clone(s), silence[n:]...)

		m := newMixer(t, 2, clip(1, s...))
		m.Apply([]audio.Cmd{play(0, full(-1))})
		if l, r := sides(mix(m, n+9)); !slices.Equal(l, want) || !slices.Equal(r, silence) {
			t.Errorf("mono of %d differs from its samples", n)
		}
		if v := m.Stats().Voices; v != 0 {
			t.Errorf("mono of %d: %d voices left", n, v)
		}

		var both []int16
		for i, x := range s {
			both = append(both, x, s[n-1-i])
		}
		m = newMixer(t, 2, clip(2, both...))
		m.Apply([]audio.Cmd{play(0, full(0))})
		l, r := sides(mix(m, n+9))
		slices.Reverse(r[:n])
		if !slices.Equal(l, want) || !slices.Equal(r, want) {
			t.Errorf("stereo of %d differs from its samples", n)
		}
	}
}

func TestRate(t *testing.T) {
	const n = 1000
	ramp := make([]int16, n) // Between two samples of a ramp lies what is halfway.
	for i := range ramp {
		ramp[i] = int16(16 * i)
	}
	for _, tt := range []struct {
		rate   float32
		source uint32 // Rate of the sound.
		step   float64
	}{
		{1, rate, 1}, {2, rate, 2}, {0.5, rate, 0.5}, {1, rate / 2, 0.5}, {1.5, rate, 1.5}, {16, rate, 16}, {3, 2 * rate, 6},
	} {
		c := clip(1, ramp...)
		c.Fmt.Rate = tt.source
		m := newMixer(t, 1, c)
		m.Apply([]audio.Cmd{play(0, audio.Params{Gain: 1, Pan: -1, Rate: tt.rate})})
		l, _ := sides(mix(m, 2*n+100))
		end := int(math.Ceil((n - 1) / tt.step))
		for i, x := range l {
			want := 16 * tt.step * float64(i)
			if i > end+int(1/tt.step) {
				want = 0
			} else if i > end { // On its way to silence.
				continue
			}
			if i < end && math.Abs(float64(x)-want) > 1 || i > end && x != 0 {
				t.Fatalf("rate %v of %d Hz: frame %d is %d, want %v", tt.rate, tt.source, i, x, want)
			}
		}
	}
}

func TestPanKeepsPower(t *testing.T) {
	for pan := float32(-1); pan <= 1; pan += 0.125 {
		m := newMixer(t, 1, flat(10000, 200))
		m.Apply([]audio.Cmd{play(0, full(pan))})
		f := mix(m, 100)[50]
		l, r := float64(f.L()), float64(f.R())
		if p := math.Hypot(l, r); math.Abs(p-10000) > 5 {
			t.Errorf("pan %v: level %v", pan, p)
		}
		if (l > r) != (pan < 0) && pan != 0 {
			t.Errorf("pan %v: left %v, right %v", pan, l, r)
		}
	}
}

// TestNoClicks changes a flat sound in every way and looks for jumps.
func TestNoClicks(t *testing.T) {
	const level = 16000
	p := audio.Params{Gain: 1, Pan: -1, Rate: 1}
	quiet := audio.Params{Gain: 0.1, Pan: -1, Rate: 1}
	loop := func(p audio.Params, fade uint16) audio.Cmd {
		return audio.Cmd{Op: audio.OpLoop, Key: 7, FadeMs: fade, Params: p}
	}
	for _, tt := range []struct {
		name  string
		cmd   audio.Cmd
		end   int16
		steps int // Frames the change takes.
	}{
		{"loop again", loop(p, 0), level, 64},
		{"quieter", audio.Cmd{Op: audio.OpSet, Key: 7, Params: quiet}, level / 10, 64},
		{"quieter in 10 ms", audio.Cmd{Op: audio.OpSet, Key: 7, FadeMs: 10, Params: quiet}, level / 10, 480},
		{"to the right", audio.Cmd{Op: audio.OpSet, Key: 7, Params: full(1)}, 0, 64},
		{"bus", audio.Cmd{Op: audio.OpBus, Params: audio.Params{Gain: 0.5}}, level / 2, 64},
		{"stop", audio.Cmd{Op: audio.OpStop, Key: 7}, 0, 64},
		{"stop in 5 ms", audio.Cmd{Op: audio.OpStop, Key: 7, FadeMs: 5}, 0, 240},
		{"stop all", audio.Cmd{Op: audio.OpStopAll}, 0, 64},
		{"replaced under its key", audio.Cmd{Op: audio.OpPlay, Key: 7, FadeMs: 1, Params: audio.Params{Pan: -1, Rate: 1}}, 0, 64},
	} {
		m := newMixer(t, 4, flat(level, 50))
		m.Apply([]audio.Cmd{loop(p, 0)})
		l, _ := sides(mix(m, 100))
		m.Apply([]audio.Cmd{tt.cmd})
		after, _ := sides(mix(m, 1000))
		l = append(l, after...)
		prev, most := int16(0), int16(0)
		for _, x := range l {
			most = max(most, x-prev, prev-x)
			prev = x
		}
		if most > level/64+2 {
			t.Errorf("%s: jumps by %d", tt.name, most)
		}
		if d := l[len(l)-1] - tt.end; d < -2 || d > 2 {
			t.Errorf("%s: ends at %d, want %d", tt.name, l[len(l)-1], tt.end)
		}
		if x := after[tt.steps/2]; tt.end != level && (x > level-level/8 && tt.end < level/2 || x <= tt.end) {
			t.Errorf("%s: %d halfway", tt.name, x)
		}
	}
}

func TestLoopHasNoSeam(t *testing.T) {
	for _, n := range []int{1, 2, 5, 64, 65, 300} {
		s := noise(n)
		m := newMixer(t, 1, clip(1, s...))
		m.Apply([]audio.Cmd{{Op: audio.OpLoop, Key: 1, Params: full(-1)}})
		mix(m, 64*n) // Past the fade, at the start of the sound again.
		l, _ := sides(mix(m, 1000))
		for i, x := range l {
			if x != s[i%n] {
				t.Errorf("loop of %d: frame %d is %d, want %d", n, i, x, s[i%n])
				break
			}
		}
	}
}

func TestVoicesRunOut(t *testing.T) {
	const a, b, c = 1, 2, 3 // Keys.
	start := func(k audio.Key, priority uint8, gain float32) audio.Cmd {
		return audio.Cmd{Op: audio.OpPlay, Key: k, Priority: priority, Params: audio.Params{Gain: gain, Rate: 1}}
	}
	for _, tt := range []struct {
		name            string
		cmds            []audio.Cmd
		left            []audio.Key
		stolen, refused uint32
	}{
		{"room", []audio.Cmd{start(a, 0, 1), start(b, 0, 1)}, []audio.Key{a, b}, 0, 0},
		{"lowest priority", []audio.Cmd{start(a, 5, 0.1), start(b, 4, 1), start(c, 5, 1)}, []audio.Key{a, c}, 1, 0},
		{"then quietest", []audio.Cmd{start(a, 5, 1), start(b, 5, 0.5), start(c, 5, 0.1)}, []audio.Key{a, c}, 1, 0},
		{"then first", []audio.Cmd{start(a, 5, 1), start(b, 5, 1), start(c, 5, 1)}, []audio.Key{b, c}, 1, 0},
		{"refused", []audio.Cmd{start(a, 5, 1), start(b, 5, 1), start(c, 4, 1)}, []audio.Key{a, b}, 0, 1},
		{"same key", []audio.Cmd{start(a, 5, 1), start(a, 5, 1)}, []audio.Key{a}, 0, 0},
	} {
		m := newMixer(t, 2, flat(100, 1000))
		m.Apply(tt.cmds)
		var left []audio.Key
		for k := audio.Key(a); k <= c; k++ {
			if m.find(k) != nil {
				left = append(left, k)
			}
		}
		if st := m.Stats(); !slices.Equal(left, tt.left) || st.Stolen != tt.stolen || st.Refused != tt.refused {
			t.Errorf("%s: %v left, %+v", tt.name, left, st)
		}
	}
	// A voice that is fading out makes room before any other, and is not counted.
	m := newMixer(t, 2, flat(100, 1000))
	m.Apply([]audio.Cmd{start(a, 9, 1), start(b, 0, 1), {Op: audio.OpStop, Key: a, FadeMs: 100}, start(c, 0, 1)})
	if st := m.Stats(); m.find(b) == nil || m.find(c) == nil || st.Stolen != 0 {
		t.Errorf("fading voice did not make room: %+v", st)
	}
}

func TestBadCommandsAreSilent(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	for _, c := range []audio.Cmd{
		{}, {Op: 200, Params: full(0)},
		play(0, audio.Params{Gain: nan, Rate: 1}), play(0, audio.Params{Gain: 1, Pan: nan, Rate: 1}),
		play(0, audio.Params{Gain: 1, Rate: nan}), play(0, audio.Params{Gain: -inf, Rate: 1}),
		play(1, full(0)), play(9, full(0)), play(65535, full(0)),
		{Op: audio.OpPlay, Bus: audio.MaxBuses, Params: full(0)},
		{Op: audio.OpLoop, Params: full(0)}, {Op: audio.OpSet, Key: 3, Params: full(0)}, {Op: audio.OpSet, Params: full(0)},
		{Op: audio.OpStop}, {Op: audio.OpBus, Bus: 255, Params: full(0)}, {Op: audio.OpBus, Params: audio.Params{Gain: nan}},
	} {
		m := newMixer(t, 2, flat(1000, 100))
		m.Apply([]audio.Cmd{c})
		for _, f := range mix(m, 200) {
			if f != 0 {
				t.Errorf("%+v is heard", c)
				break
			}
		}
	}
	// Extreme but valid numbers are clamped.
	m := newMixer(t, 2, flat(32767, 100))
	m.Apply([]audio.Cmd{play(0, audio.Params{Gain: inf, Pan: -inf, Rate: inf})})
	if f := mix(m, 1)[0]; f.L() < knee || f.R() != 0 {
		t.Errorf("got %d, %d", f.L(), f.R())
	}
}

func TestLoudNeverWraps(t *testing.T) {
	for _, level := range []int16{32767, -32768} {
		m := newMixer(t, maxVoices, flat(level, 100))
		m.Apply([]audio.Cmd{{Op: audio.OpBus, Params: audio.Params{Gain: 4}}})
		last := int16(0)
		for i := range maxVoices {
			m.Apply([]audio.Cmd{play(0, audio.Params{Gain: float32(1+i) / 64, Pan: -1, Rate: 1})})
			x := mix(m, 1)[0].L()
			if i >= 100 {
				break // The first sounds are over.
			}
			if level > 0 && x < last || level < 0 && x > last {
				t.Fatalf("%d voices at %d: %d after %d", i+1, level, x, last)
			}
			last = x
		}
		for range maxVoices {
			m.Apply([]audio.Cmd{play(0, audio.Params{Gain: 4, Pan: -1, Rate: 1})})
		}
		if x := mix(m, 1)[0].L(); (x > 32000) != (level > 0) || (x < -32000) != (level < 0) {
			t.Errorf("all voices at %d: %d", level, x)
		}
		if m.Stats().Clipped == 0 {
			t.Error("no frame counted as clipped")
		}
	}
}

// trickle is a source without a view that hands out a few frames at a time.
type trickle struct {
	audio.Clip
	most int
}

func (s *trickle) View() ([]byte, bool) { return nil, false }
func (s *trickle) ReadPCM(dst []byte, off uint32) (int, error) {
	return s.Clip.ReadPCM(dst[:min(len(dst), s.most*s.Fmt.FrameSize())], off)
}

// TestSourcesSoundAlike plays the same samples from memory, from a source that copies and from a
// file, in pieces of random length.
func TestSourcesSoundAlike(t *testing.T) {
	for _, tt := range []struct {
		n        int
		channels uint8
		rate     float32
		op       audio.Op
	}{
		{3000, 1, 1, audio.OpPlay}, {3000, 2, 1.37, audio.OpPlay}, {3000, 1, 9.7, audio.OpPlay}, {3000, 1, 0.3, audio.OpPlay},
		{500, 1, 1.1, audio.OpLoop}, {500, 2, 7.3, audio.OpLoop}, {3, 1, 16, audio.OpLoop}, {1, 1, 0.4, audio.OpLoop},
	} {
		mem := clip(tt.channels, noise(tt.n*int(tt.channels))...)
		var file audio.Stream
		if err := file.Configure(bytes.NewReader(mem.PCM), 0, mem.Fmt, make([]byte, 8192)); err != nil {
			t.Fatal(err)
		}
		cmd := audio.Cmd{Op: tt.op, Key: 1, FadeMs: 3, Params: audio.Params{Gain: 0.7, Pan: 0.2, Rate: tt.rate}}
		var want []audio.Frame
		for name, src := range map[string]audio.Source{"clip": mem, "copy": &trickle{*mem, 1000}, "trickle": &trickle{*mem, 5}, "stream": &file} {
			m := newMixer(t, 2, src)
			rng := rand.New(rand.NewPCG(5, 6))
			m.Apply([]audio.Cmd{cmd})
			var got []audio.Frame
			for len(got) < 4000 {
				if err := file.Poll(); err != nil {
					t.Fatal(err)
				}
				got = append(got, mix(m, min(1+rng.IntN(150), 4000-len(got)))...)
			}
			if want == nil {
				want = got
			}
			if i := slices.IndexFunc(got, func(f audio.Frame) bool { return f != 0 }); i < 0 {
				t.Errorf("%+v: %s is silent", tt, name)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%+v: %s sounds different", tt, name)
			}
			if st := m.Stats(); st.Starved != 0 {
				t.Errorf("%+v: %s starved %d times", tt, name, st.Starved)
			}
		}
	}
}

func TestStarvedGoesOnWhereItWas(t *testing.T) {
	s := noise(1000)
	c := clip(1, s...)
	var file audio.Stream
	if err := file.Configure(bytes.NewReader(c.PCM), 0, c.Fmt, make([]byte, 256)); err != nil {
		t.Fatal(err)
	}
	m := newMixer(t, 1, &file)
	m.Apply([]audio.Cmd{play(0, full(-1))})
	var got []int16
	for i := range 200 {
		if i%5 == 0 {
			if err := file.Poll(); err != nil {
				t.Fatal(err)
			}
		}
		l, _ := sides(mix(m, 64))
		got = append(got, l...)
	}
	got = slices.DeleteFunc(got, func(x int16) bool { return x == 0 })
	want := slices.DeleteFunc(s, func(x int16) bool { return x == 0 })
	if !slices.Equal(got, want) || m.Stats().Starved == 0 {
		t.Errorf("heard %d samples of %d; %+v", len(got), len(want), m.Stats())
	}
}

func TestLoadRefuses(t *testing.T) {
	good := audio.Format{Rate: rate, Frames: 2, Channels: 1}
	for _, tt := range []struct {
		id   audio.SoundID
		f    audio.Format
		want error
	}{
		{0, good, nil},
		{9, good, inductance.ErrConfig},
		{0, audio.Format{}, inductance.ErrFormat},
		{0, audio.Format{Rate: rate, Frames: 2, Channels: 3}, inductance.ErrFormat},
		{0, audio.Format{Rate: rate, Frames: 3, Channels: 1}, inductance.ErrFormat}, // More than there is.
		{0, audio.Format{Rate: math.MaxUint32, Frames: 2, Channels: 1}, inductance.ErrFormat},
	} {
		m := newMixer(t, 1)
		if err := m.Load(tt.id, &audio.Clip{Fmt: tt.f, PCM: pcm(1, 2)}); err != tt.want {
			t.Errorf("%+v: %v, want %v", tt.f, err, tt.want)
		}
	}
}

// device is an output that runs when told to.
type device struct {
	state audio.State
	src   FrameReader
}

func (d *device) Start(_ uint32, src FrameReader) error {
	d.state, d.src = audio.StateStarting, src
	return nil
}
func (d *device) Poll() (audio.State, error) { return d.state, nil }
func (d *device) Stop() error                { d.src = nil; return nil }

func TestPlayerLifecycle(t *testing.T) {
	var d device
	var p Player
	check := func(got, want error) {
		t.Helper()
		if got != want {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	level := func() int16 {
		var f [200]audio.Frame
		d.src.ReadFrames(f[:])
		return f[199].L()
	}
	check(p.Start(), inductance.ErrConfig)
	check(p.Configure(&d, Config{Rate: rate, Voices: 4, Sounds: 1, Queue: 8}), inductance.ErrConfig)
	check(p.Configure(&d, Config{Rate: rate, Voices: 4, Sounds: 1, Queue: 16}), nil)
	check(p.Load(0, flat(8000, 100000)), nil)
	shot := play(0, full(-1))
	bus := audio.Cmd{Op: audio.OpBus, Params: audio.Params{Gain: 0.5}}
	dull := audio.Cmd{Op: audio.OpLowPass, Bus: 3, Cutoff: 700}
	for range 2 { // It can be started again.
		check(p.Start(), nil)
		check(p.Start(), inductance.ErrBusy)
		// While starting, everything is taken, and only the gain and cutoff of buses remain.
		cmds := append(slices.Repeat([]audio.Cmd{shot}, 20), bus, dull)
		if n := p.Submit(cmds); n != len(cmds) {
			t.Fatalf("took %d", n)
		}
		if x := level(); x != 0 {
			t.Fatalf("heard %d before running", x)
		}
		d.state = audio.StateRunning
		if s, err := p.Poll(); s != audio.StateRunning || err != nil {
			t.Fatal(s, err)
		}
		if n := p.Submit([]audio.Cmd{shot}); n != 0 { // Full of buses until the device reads.
			t.Fatalf("took %d", n)
		}
		level()
		if p.mixer.dull != 1<<3 {
			t.Fatalf("dull buses %b", p.mixer.dull)
		}
		if n := p.Submit(slices.Repeat([]audio.Cmd{shot}, 17)); n != 16 {
			t.Fatalf("took %d of a full queue", n)
		}
		level()
		if x, st := level(), p.Stats(); x != 4*4000 || st.Voices != 4 || st.Stolen != 12 {
			t.Fatalf("level %d, %+v", x, st)
		}
		check(p.Stop(), nil)
		check(p.Stop(), nil)
	}
}

// TestLoadWhilePlaying replaces a sound between plays of it: each play has the sound of its time.
func TestLoadWhilePlaying(t *testing.T) {
	var d device
	var p Player
	if err := p.Configure(&d, Config{Rate: rate, Voices: 8, Sounds: 2, Queue: 16}); err != nil {
		t.Fatal(err)
	}
	load := func(id audio.SoundID, level int16, want error) {
		t.Helper()
		if err := p.Load(id, flat(level, 1<<16)); err != want {
			t.Fatalf("load: %v, want %v", err, want)
		}
	}
	level := func() int16 {
		var f [300]audio.Frame
		d.src.ReadFrames(f[:])
		return f[299].L()
	}
	loop := func(k audio.Key, s audio.SoundID) audio.Cmd {
		return audio.Cmd{Op: audio.OpLoop, Key: k, Sound: s, Params: full(-1)}
	}
	expect := func(want int16) {
		t.Helper()
		if x := level(); x != want {
			t.Fatalf("level %d, want %d", x, want)
		}
	}
	load(0, 100, nil)
	load(1, 1000, nil)
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	d.state = audio.StateRunning
	p.Poll()
	level()
	p.Submit([]audio.Cmd{loop(1, 0), loop(2, 1)})
	expect(1100)

	// Only the voice of the replaced sound ends, and the loop is back when it is asked for.
	load(0, 200, nil)
	if !p.Loading() {
		t.Error("not loading before the output reads")
	}
	expect(1000)
	if p.Loading() {
		t.Error("still loading after the output read")
	}
	p.Submit([]audio.Cmd{loop(1, 0)})
	expect(1200)

	// A command between two loads plays the first, and the second cuts it.
	load(0, 300, nil)
	p.Submit([]audio.Cmd{loop(1, 0)})
	expect(1300)
	load(0, 400, nil)
	p.Submit([]audio.Cmd{loop(1, 0)})
	p.Submit([]audio.Cmd{loop(3, 1)})
	load(0, 500, nil)
	expect(2000)

	// A load that is refused changes nothing.
	if err := p.Load(1, &audio.Clip{}); err != inductance.ErrFormat || p.Loading() {
		t.Errorf("bad source: %v", err)
	}
	for i := range int16(maxLoads) {
		load(0, 600+i, nil)
	}
	load(0, 9999, inductance.ErrBusy)
	p.Submit([]audio.Cmd{loop(1, 0)})
	expect(2603)

	// What waits when the player stops is loaded, and what was submitted is not played.
	load(0, 700, nil)
	p.Submit([]audio.Cmd{loop(1, 0)})
	src := d.src
	if err := p.Stop(); err != nil || p.Loading() {
		t.Fatal(err, p.Loading())
	}
	if err := p.Start(); err != nil || d.src != src {
		t.Fatal(err)
	}
	d.state = audio.StateRunning
	p.Poll()
	expect(0)
	p.Submit([]audio.Cmd{loop(1, 0)})
	expect(700)
}

// TestLoadAheadOfItsCommands drains as a reader does that saw the commands before the latest were
// written, and then sees a load that comes after them.
func TestLoadAheadOfItsCommands(t *testing.T) {
	m := newMixer(t, 2, flat(100, 1000))
	q := queue{buf: make([]audio.Cmd, 8)}
	s, err := m.check(0, flat(200, 1000))
	if err != nil {
		t.Fatal(err)
	}
	q.write([]audio.Cmd{{Op: audio.OpLoop, Key: 1, Params: full(-1)}})
	q.load(0, s)
	seen := q.tail.Load()
	q.tail.Store(0)
	q.drain(m)
	if !q.loading() || m.sounds[0].view[0] != 100 {
		t.Error("the load overtook a command")
	}
	q.tail.Store(seen)
	q.drain(m)
	if q.loading() || m.sounds[0].view[0] != 200 || m.find(1) != nil {
		t.Error("the load did not follow its command")
	}
}

// TestReplacedSourceIsFree writes over samples as soon as the player says it may, for the race
// detector, while a device reads.
func TestReplacedSourceIsFree(t *testing.T) {
	var p Player
	if err := p.Configure(nil, DefaultConfig(rate, 4, 1)); err != nil {
		t.Fatal(err)
	}
	clips := [2]*audio.Clip{flat(0, 256), flat(0, 256)}
	if err := p.Load(0, clips[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	quit, done := make(chan struct{}), make(chan struct{})
	mixed := false // Whether two generations of samples were heard at once.
	go func() {
		defer close(done)
		var f [100]audio.Frame
		for {
			select {
			case <-quit:
				return
			default:
			}
			p.ReadFrames(f[:])
			for _, x := range f {
				mixed = mixed || x.L()%7 != 0
			}
			runtime.Gosched()
		}
	}()
	var l audio.List
	l.Reset(make([]audio.Cmd, 0, 64))
	for i := range 500 {
		c := clips[(i+1)%2]
		for j := range 256 {
			binary.LittleEndian.PutUint16(c.PCM[2*j:], uint16(7*(i+1)))
		}
		if err := p.Load(0, c); err != nil {
			t.Fatal(err)
		}
		l.Play(0, 0, 0, full(-1))
		l.Flush(&p)
		for n := 0; p.Loading(); n++ {
			if n > 1<<22 {
				t.Fatal("the load does not finish")
			}
			runtime.Gosched()
		}
	}
	close(quit)
	<-done
	if mixed {
		t.Error("heard samples of two generations")
	}
}

func TestQueueKeepsOrder(t *testing.T) {
	var p Player
	if err := p.Configure(nil, Config{Rate: rate, Voices: 1, Sounds: 1, Queue: 16}); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	p.ReadFrames(nil)
	for i := range 50 { // Batches of 5 in a ring of 16 wrap in every way.
		var cmds [5]audio.Cmd
		for b := range cmds {
			cmds[b] = audio.Cmd{Op: audio.OpBus, Bus: audio.Bus(b), Params: audio.Params{Gain: float32(i+b) / 64}}
		}
		if n := p.Submit(cmds[:]); n != len(cmds) {
			t.Fatalf("took %d", n)
		}
		p.ReadFrames(nil)
		for b, g := range p.mixer.bus[:len(cmds)] {
			if g != int32(i+b)<<gainBits/64 {
				t.Fatalf("batch %d: bus %d has gain %d", i, b, g)
			}
		}
	}
}

// TestPlayerConcurrent runs a game and a device at once, for the race detector.
func TestPlayerConcurrent(t *testing.T) {
	var p Player
	if err := p.Configure(nil, Config{Rate: rate, Voices: 8, Sounds: 2, Queue: 16}); err != nil {
		t.Fatal(err)
	}
	c := clip(1, noise(500)...)
	var file audio.Stream
	if err := file.Configure(bytes.NewReader(c.PCM), 0, c.Fmt, make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	for id, s := range []audio.Source{c, &file} {
		if err := p.Load(audio.SoundID(id), s); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	const batches = 3000
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var f [100]audio.Frame
		for {
			select {
			case <-quit:
				p.ReadFrames(f[:]) // What was submitted last.
				return
			default:
				p.ReadFrames(f[:])
				runtime.Gosched()
			}
		}
	}()
	var l audio.List
	l.Reset(make([]audio.Cmd, 0, 64))
	for i := range batches {
		l.Play(audio.SoundID(i%2), 0, uint8(i), full(0))
		l.Loop(5, 0, 1, 200, full(0))
		if i == batches-1 {
			l.Loop(6, 0, 0, 255, full(0))
		}
		for range 1 << 20 {
			if l.Flush(&p); len(l.Cmds()) == 0 {
				break
			}
			runtime.Gosched()
		}
		if err := file.Poll(); err != nil {
			t.Fatal(err)
		}
		p.Stats()
	}
	close(quit)
	<-done
	if l.Dropped() != 0 || p.mixer.find(6) == nil {
		t.Errorf("the last command did not arrive; %d dropped", l.Dropped())
	}
}

func TestNoAllocations(t *testing.T) {
	c := clip(1, noise(500)...)
	var file audio.Stream
	if err := file.Configure(bytes.NewReader(c.PCM), 0, c.Fmt, make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	var p Player
	if err := p.Configure(nil, DefaultConfig(rate, 8, 2)); err != nil {
		t.Fatal(err)
	}
	p.Load(0, c)
	p.Load(1, &file)
	p.Start()
	var l audio.List
	l.Reset(make([]audio.Cmd, 0, 16))
	f := make([]audio.Frame, 512)
	cutoffs, frame := [...]float32{700, 2000, 0}, 0
	if n := testing.AllocsPerRun(100, func() {
		l.Play(0, 0, 0, full(0.3))
		l.Loop(1, 1, 1, 1, full(-0.3))
		l.SetBus(1, 0.5)
		l.SetLowPass(1, cutoffs[frame%len(cutoffs)]) // On, moving, and off again.
		frame++
		l.Flush(&p)
		file.Poll()
		p.Poll()
		p.Load(0, c)
		p.ReadFrames(f)
		p.Stats()
	}); n != 0 {
		t.Errorf("%v allocations per frame", n)
	}
}

func BenchmarkMix(b *testing.B) {
	const voices, frames = 48, 512
	for _, tt := range []struct {
		name     string
		channels uint8
		view     bool
		dull     bool // All voices on a bus with a cutoff.
	}{{"mono", 1, true, false}, {"stereo", 2, true, false}, {"mono copied", 1, false, false}, {"mono dull", 1, true, true}} {
		b.Run(tt.name, func(b *testing.B) {
			c := clip(tt.channels, noise(48000)...)
			var srcs []audio.Source
			for range voices {
				if tt.view {
					srcs = append(srcs, c)
				} else {
					srcs = append(srcs, &trickle{*c, 1000})
				}
			}
			m := newMixer(b, voices, srcs...)
			if tt.dull {
				m.Apply([]audio.Cmd{dull(0, 700)})
			}
			for i := range voices {
				m.Apply([]audio.Cmd{{Op: audio.OpLoop, Key: audio.Key(i + 1), Sound: audio.SoundID(i), Params: audio.Params{Gain: 0.1, Rate: 0.46}}})
			}
			dst := make([]audio.Frame, frames)
			for b.Loop() {
				m.Mix(dst)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/voices/frames, "ns/voice-frame")
		})
	}
}
