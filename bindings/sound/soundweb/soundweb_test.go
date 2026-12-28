//go:build js

package soundweb

import (
	"math"
	"slices"
	"syscall/js"
	"testing"

	"github.com/soypat/inductance/audio"
)

// fake stands in for a browser: a clock moved by hand, and nodes that remember the last value of
// their params. Run the tests on node: go test -exec "$(go env GOROOT)/lib/wasm/go_js_wasm_exec".
const fake = `
globalThis.document = {addEventListener(){}, removeEventListener(){}};
class Param {
	value = 0;
	setValueAtTime(x) { this.value = x; } setTargetAtTime(x) { this.value = x; } exponentialRampToValueAtTime(x) { this.value = x; }
	cancelScheduledValues() {}
}
class Node {
	constructor() { for (const p of ["gain", "pan", "playbackRate", "threshold", "ratio", "attack", "release", "frequency", "Q"]) this[p] = new Param(); }
	connect(to) { this.to = to; } disconnect() { this.to = null; } start() { fakeStarts++; } stop() {}
}
globalThis.fakeStarts = 0;
globalThis.AudioContext = class {
	constructor() { globalThis.fakeCtx = this; this.state = "suspended"; this.currentTime = 0; this.sampleRate = 48000; }
	resume() {} suspend() { this.state = "suspended"; }
	createGain() { return new Node(); } createStereoPanner() { return new Node(); }
	createBufferSource() { return new Node(); } createDynamicsCompressor() { return new Node(); }
	createBiquadFilter() { return new Node(); }
};
globalThis.AudioBuffer = class {
	constructor(o) { this.data = Array.from({length: o.numberOfChannels}, () => new Float32Array(o.length)); globalThis.fakeBuffer = this; }
	copyToChannel(src, ch, off) { this.data[ch].set(src, off); }
};`

// chunked is a source without a view that hands out a few frames at a time.
type chunked struct{ audio.Clip }

func (c *chunked) View() ([]byte, bool) { return nil, false }
func (c *chunked) ReadPCM(dst []byte, off uint32) (int, error) {
	return c.Clip.ReadPCM(dst[:min(len(dst), 100)], off)
}

func newPlayer(t *testing.T, voices int) *Player {
	t.Helper()
	js.Global().Call("eval", fake)
	p := new(Player)
	if err := p.Configure(Config{Voices: voices, Sounds: 3}); err != nil {
		t.Fatal(err)
	}
	// Sound 0 lasts a second, and 1 too but it arrives in pieces. 2 is empty.
	ramp := make([]byte, 2*8000)
	for i := range 8000 {
		ramp[2*i], ramp[2*i+1] = byte(i), byte(i>>8)
	}
	clip := audio.Clip{Fmt: audio.Format{Rate: 8000, Frames: 8000, Channels: 1}, PCM: ramp}
	for id, src := range []audio.Source{&clip, &chunked{clip}} {
		if err := p.Load(audio.SoundID(id), src); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func run(t *testing.T, p *Player) {
	t.Helper()
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	js.Global().Get("fakeCtx").Set("state", "running")
	if s, err := p.Poll(); s != audio.StateRunning || err != nil {
		t.Fatal(s, err)
	}
}

func at(seconds float64) { js.Global().Get("fakeCtx").Set("currentTime", seconds) }

func cmd(op audio.Op, k audio.Key, priority uint8, gain, rate float32) audio.Cmd {
	return audio.Cmd{Op: op, Key: k, Priority: priority, Params: audio.Params{Gain: gain, Rate: rate}}
}

func (p *Player) keys() (ks []audio.Key) {
	for k := audio.Key(1); k <= 5; k++ {
		if p.find(k) != nil {
			ks = append(ks, k)
		}
	}
	return ks
}

func TestVoices(t *testing.T) {
	nan := float32(math.NaN())
	const play, loop, set, stop = audio.OpPlay, audio.OpLoop, audio.OpSet, audio.OpStop
	for _, tt := range []struct {
		name            string
		cmds            []audio.Cmd
		later           float64 // Seconds until looking.
		left            []audio.Key
		voices          int
		stolen, refused uint32
	}{
		{"once", []audio.Cmd{cmd(play, 1, 0, 1, 1)}, 0.9, []audio.Key{1}, 1, 0, 0},
		{"over", []audio.Cmd{cmd(play, 1, 0, 1, 1)}, 1.1, nil, 0, 0, 0},
		{"slow", []audio.Cmd{cmd(play, 1, 0, 1, 0.5)}, 1.9, []audio.Key{1}, 1, 0, 0},
		{"slowed", []audio.Cmd{cmd(play, 1, 0, 1, 1), cmd(set, 1, 0, 1, 0.5)}, 1.9, []audio.Key{1}, 1, 0, 0},
		{"loop", []audio.Cmd{cmd(loop, 1, 0, 1, 1), cmd(loop, 1, 0, 0.5, 1)}, 100, []audio.Key{1}, 1, 0, 0},
		{"stopped", []audio.Cmd{cmd(loop, 1, 0, 1, 1), cmd(stop, 1, 0, 0, 0)}, 0.1, nil, 0, 0, 0},
		{"fading", []audio.Cmd{cmd(loop, 1, 0, 1, 1), {Op: stop, Key: 1, FadeMs: 200}}, 0.1, nil, 1, 0, 0},
		{"lowest priority", []audio.Cmd{cmd(play, 1, 5, 0.1, 1), cmd(play, 2, 4, 1, 1), cmd(play, 3, 5, 1, 1)}, 0, []audio.Key{1, 3}, 2, 1, 0},
		{"quietest", []audio.Cmd{cmd(play, 1, 5, 1, 1), cmd(play, 2, 5, 0.5, 1), cmd(play, 3, 5, 1, 1)}, 0, []audio.Key{1, 3}, 2, 1, 0},
		{"refused", []audio.Cmd{cmd(play, 1, 5, 1, 1), cmd(play, 2, 5, 1, 1), cmd(play, 3, 4, 1, 1)}, 0, []audio.Key{1, 2}, 2, 0, 1},
		{"nonsense", []audio.Cmd{{}, cmd(play, 1, 0, nan, 1), {Op: play, Key: 1, Sound: 2, Params: audio.Params{Gain: 1}}, {Op: play, Key: 1, Sound: 99}, cmd(loop, 0, 0, 1, 1), cmd(loop, 1, 0, 0, 1), {Op: play, Key: 1, Bus: 99}}, 0, nil, 0, 0, 0},
	} {
		p := newPlayer(t, 2)
		run(t, p)
		if n := p.Submit(tt.cmds); n != len(tt.cmds) {
			t.Errorf("%s: took %d", tt.name, n)
		}
		at(tt.later)
		if _, err := p.Poll(); err != nil {
			t.Error(err)
		}
		if st := p.Stats(); !slices.Equal(p.keys(), tt.left) || st.Voices != tt.voices || st.Stolen != tt.stolen || st.Refused != tt.refused {
			t.Errorf("%s: %v left, %+v", tt.name, p.keys(), st)
		}
	}
}

func TestLifecycle(t *testing.T) {
	p := newPlayer(t, 2)
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	bus := audio.Cmd{Op: audio.OpBus, Bus: 1, Params: audio.Params{Gain: 0.25}}
	p.Submit([]audio.Cmd{cmd(audio.OpPlay, 1, 0, 1, 1), bus})
	if n := js.Global().Get("fakeStarts").Int(); n != 0 {
		t.Errorf("%d sounds started before the user allowed any", n)
	}
	if g := p.buses[1].Get("gain").Get("value").Float(); g != 0.25 {
		t.Errorf("bus gain %v while the browser waits for the user", g)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	run(t, p)
	if g := p.buses[1].Get("gain").Get("value").Float(); g != 0.25 {
		t.Errorf("bus gain %v was not kept", g)
	}
	p.Submit([]audio.Cmd{cmd(audio.OpPlay, 1, 0, 1, 1)})
	if n := js.Global().Get("fakeStarts").Int(); n != 1 {
		t.Errorf("%d sounds started", n)
	}
	if err := p.Stop(); err != nil || p.Stats().Voices != 0 {
		t.Error(err, p.Stats())
	}
}

// TestLowPass dulls bus 1 in steps, each one second after the last, and looks at where the bus
// goes and at its filter's cutoff.
func TestLowPass(t *testing.T) {
	nan := float32(math.NaN())
	low := func(b audio.Bus, hz float32) audio.Cmd {
		return audio.Cmd{Op: audio.OpLowPass, Bus: b, FadeMs: 40, Cutoff: hz}
	}
	for _, tt := range []struct {
		name    string
		cmds    []audio.Cmd // While starting, then while running.
		running []audio.Cmd
		cutoff  float64 // 0: the bus goes straight to the compressor.
	}{
		{"none", nil, nil, 0},
		{"dull", nil, []audio.Cmd{low(1, 700)}, 700},
		{"lower", nil, []audio.Cmd{low(1, 700), low(1, 300)}, 300},
		{"below the lowest", nil, []audio.Cmd{low(1, 5)}, audio.MinCutoff},
		{"and back", nil, []audio.Cmd{low(1, 700), low(1, 0)}, 0},
		{"above the highest", nil, []audio.Cmd{low(1, 700), low(1, 30000)}, 0},
		{"back and dull again", nil, []audio.Cmd{low(1, 700), low(1, 0), low(1, 2000)}, 2000},
		{"before running", []audio.Cmd{low(1, 900)}, nil, 900},
		{"nonsense", nil, []audio.Cmd{low(1, nan), low(1, -700), low(audio.MaxBuses, 700), low(0, 700)}, 0},
	} {
		p := newPlayer(t, 2)
		if err := p.Start(); err != nil {
			t.Fatal(err)
		}
		at(0)
		p.Submit(tt.cmds)
		js.Global().Get("fakeCtx").Set("state", "running")
		if s, err := p.Poll(); s != audio.StateRunning || err != nil {
			t.Fatal(s, err)
		}
		for i := range tt.running {
			at(float64(i))
			p.Submit(tt.running[i : i+1])
		}
		at(float64(len(tt.running)) + 1)
		p.Poll()
		bus, filter := p.buses[1].Get("to"), p.filters[1]
		switch {
		case tt.cutoff == 0 && !bus.Equal(p.out):
			t.Errorf("%s: bus 1 does not go straight to the compressor", tt.name)
		case tt.cutoff != 0 && (!bus.Equal(filter) || !filter.Get("to").Equal(p.out)):
			t.Errorf("%s: bus 1 does not go through its filter", tt.name)
		case tt.cutoff != 0 && filter.Get("frequency").Get("value").Float() != tt.cutoff:
			t.Errorf("%s: cutoff %v, want %v", tt.name, filter.Get("frequency").Get("value"), tt.cutoff)
		}
		if tt.name == "nonsense" && !p.buses[0].Get("to").Equal(p.filters[0]) {
			t.Errorf("%s: bus 0 is not dull", tt.name)
		}
	}
}

func TestLoadWhilePlaying(t *testing.T) {
	p := newPlayer(t, 4)
	run(t, p)
	hum := cmd(audio.OpLoop, 1, 0, 1, 1)
	p.Submit([]audio.Cmd{hum})
	short := &audio.Clip{Fmt: audio.Format{Rate: 8000, Frames: 80, Channels: 1}, PCM: make([]byte, 160)}
	if err := p.Load(0, &audio.Clip{}); err == nil || p.find(1) == nil {
		t.Error("a bad source was taken, or stopped the sound it was to replace")
	}
	if err := p.Load(0, short); err != nil {
		t.Fatal(err)
	}
	if st := p.Stats(); p.find(1) != nil || st.Voices != 1 {
		t.Errorf("the old sound is not fading out: %+v", st)
	}
	p.Submit([]audio.Cmd{hum, cmd(audio.OpPlay, 2, 0, 1, 1)})
	at(0.1)
	if p.Poll(); !slices.Equal(p.keys(), []audio.Key{1}) || p.Stats().Voices != 1 {
		t.Errorf("%v left, %+v", p.keys(), p.Stats()) // The new sound is over in 10 ms, but for the loop.
	}
}

func TestSourceWithoutView(t *testing.T) {
	p := newPlayer(t, 2)
	if p.sounds[0].src != nil || p.sounds[1].src == nil {
		t.Error("the source with a view was kept, or the other was not")
	}
	run(t, p)
	if !p.Loading() {
		t.Error("not loading")
	}
	c := audio.Cmd{Op: audio.OpLoop, Key: 1, Sound: 1, Params: audio.Params{Gain: 1, Rate: 1}}
	polls := 0
	for ; p.find(1) == nil && polls < 100; polls++ {
		p.Submit([]audio.Cmd{c})
		if _, err := p.Poll(); err != nil {
			t.Fatal(err)
		}
	}
	if polls < 2 || p.find(1) == nil || p.Stats().Starved == 0 {
		t.Errorf("after %d polls: %+v", polls, p.Stats())
	}
	if p.sounds[1].src != nil || p.Loading() {
		t.Error("the source was kept after its last sample")
	}
	data := js.Global().Get("fakeBuffer").Get("data").Index(0)
	for i := 0; i < 8000; i += 7 {
		if x := data.Index(i).Float(); x != float64(i)/32768 {
			t.Fatalf("frame %d is %v", i, x)
		}
	}
}
