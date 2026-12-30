package mix

import (
	"math"
	"testing"

	"github.com/soypat/inductance/audio"
)

// roomy returns a mixer in a room that plays srcs.
func roomy(t testing.TB, decay, onset uint16, cutoff float32, srcs ...audio.Source) *Mixer {
	t.Helper()
	m := new(Mixer)
	if err := m.Configure(Config{Rate: rate, Voices: 16, Sounds: len(srcs), Room: true}); err != nil {
		t.Fatal(err)
	}
	for i, src := range srcs {
		if err := m.Load(audio.SoundID(i), src); err != nil {
			t.Fatal(err)
		}
	}
	m.Apply([]audio.Cmd{{Op: audio.OpRoom, DecayMs: decay, OnsetMs: onset, Cutoff: cutoff}})
	return m
}

// answered plays sound 0 only to the room.
func answered(b audio.Bus, room float32) audio.Cmd {
	return audio.Cmd{Op: audio.OpPlay, Bus: b, Params: audio.Params{Rate: 1, Room: room}}
}

func tone(hz float64, n int) *audio.Clip {
	s := make([]int16, n)
	for i := range s {
		s[i] = int16(8000 * math.Sin(2*math.Pi*hz*float64(i)/rate))
	}
	return clip(1, s...)
}

// energies returns the energy of each side, and that of both from each frame on.
func energies(f []audio.Frame) (l, r float64, from []float64) {
	from = make([]float64, len(f)+1)
	for i := len(f) - 1; i >= 0; i-- {
		a, b := float64(f[i].L()), float64(f[i].R())
		l, r = l+a*a, r+b*b
		from[i] = l + r
	}
	return l, r, from
}

// falls returns in how many seconds 60 dB would be gone, by how long it takes from 5 to 25 dB down.
func falls(from []float64) float64 {
	var at [2]int
	for k, share := range [2]float64{0.31623, 0.0031623} {
		for at[k] < len(from)-1 && from[at[k]] > share*from[0] {
			at[k]++
		}
	}
	return float64(at[1]-at[0]) * 3 / rate
}

// What comes back of a click has its energy, as much on either side, begins after the onset and dies in time.
func TestRoomAnswers(t *testing.T) {
	click := clip(1, 32000, 0)
	for _, tc := range []struct {
		decay, onset uint16
		first        float64 // Milliseconds.
	}{
		{400, 0, 10}, {600, 0, 10}, {1200, 0, 10}, {3000, 0, 10}, {600, 40, 50}, {600, 9999, 70},
	} {
		m := roomy(t, tc.decay, tc.onset, 0, click)
		m.Apply([]audio.Cmd{answered(0, 2)})
		got := mix(m, int(tc.decay)*rate/1000+rate/10)
		l, r, from := energies(got)
		if db := 10 * math.Log10((l+r)/64000/64000); math.Abs(db) > 0.3 {
			t.Errorf("%d ms: what comes back is %.2f dB louder than the sound", tc.decay, db)
		}
		if db := 10 * math.Log10(l/r); math.Abs(db) > 1 {
			t.Errorf("%d ms: it is %.2f dB louder on the left", tc.decay, db)
		}
		if secs := falls(from); math.Abs(secs*1000/float64(tc.decay)-1) > 0.1 {
			t.Errorf("%d ms: it takes %.3f s", tc.decay, secs)
		}
		first := 0
		for got[first] == 0 {
			first++
		}
		if ms := float64(first) * 1000 / rate; math.Abs(ms-tc.first) > 2 {
			t.Errorf("%d ms, onset %d: the first is back after %.1f ms", tc.decay, tc.onset, ms)
		}
	}
}

// At the cutoff notes die in half the time.
func TestRoomLosesHighNotes(t *testing.T) {
	const burst = rate / 4
	for _, tc := range []struct {
		hz, cutoff float32
		want       float64
	}{{200, 2000, 1}, {2000, 2000, 0.5}, {2000, 0, 1}, {2000, 19999, 1}, {5000, 5000, 0.5}} {
		m := roomy(t, 1000, 0, tc.cutoff, tone(float64(tc.hz), burst))
		m.Apply([]audio.Cmd{answered(0, 1)})
		mix(m, burst+rate/20)
		_, _, from := energies(mix(m, rate))
		if secs := falls(from); math.Abs(secs/tc.want-1) > 0.25 {
			t.Errorf("%.0f Hz with a cutoff of %.0f: over in %.2f s, want %.2f", tc.hz, tc.cutoff, secs, tc.want)
		}
	}
}

// The room is on a bus of its own, and what a voice gives to it does not hang on that of the voice.
func TestRoomIsOnItsBus(t *testing.T) {
	bus := func(b audio.Bus, gain float32) audio.Cmd {
		return audio.Cmd{Op: audio.OpBus, Bus: b, Params: audio.Params{Gain: gain}}
	}
	loud := func(cmds ...audio.Cmd) float64 {
		m := roomy(t, 500, 0, 0, clip(1, noise(rate/10)...))
		m.Apply([]audio.Cmd{{Op: audio.OpRoom, Bus: 2, DecayMs: 500}})
		m.Apply(cmds)
		m.Apply([]audio.Cmd{answered(1, 0.5)})
		l, r, _ := energies(mix(m, rate/2))
		return l + r
	}
	plain := loud()
	for _, tc := range []struct {
		name string
		cmd  audio.Cmd
		want float64 // Of plain.
		off  float64
	}{
		{"its bus at half", bus(2, 0.5), 0.25, 0.01},
		{"its bus mute", bus(2, 0), 0, 0},
		{"the voice's bus mute", bus(1, 0), 1, 0.001},
		{"its bus dull", audio.Cmd{Op: audio.OpLowPass, Bus: 2, Cutoff: 500}, 0.04, 0.04},
		{"the voice's bus dull", audio.Cmd{Op: audio.OpLowPass, Bus: 1, Cutoff: 500}, 1, 0.001},
		{"no room", audio.Cmd{Op: audio.OpRoom, Bus: 2}, 0, 0},
	} {
		if got := loud(tc.cmd) / plain; math.Abs(got-tc.want) > tc.off {
			t.Errorf("%s: %.4f of the energy, want %.2f", tc.name, got, tc.want)
		}
	}
}

// Once there is no room, nothing more goes into it. What sounds goes on, and then takes no more work.
func TestRoomEnds(t *testing.T) {
	m := roomy(t, 400, 0, 3000, clip(1, noise(rate/10)...))
	m.Apply([]audio.Cmd{answered(0, 1)})
	mix(m, rate/10)
	m.Apply([]audio.Cmd{{Op: audio.OpRoom}, answered(0, 1)})
	if l, r, from := energies(mix(m, rate/4)); l == 0 || r == 0 || from[rate/8] > from[0]/4 {
		t.Error("it does not die away")
	}
	mix(m, rate)
	if m.room.rings {
		t.Error("it still works after a second")
	}
	if l, r, _ := energies(mix(m, rate/4)); l+r != 0 {
		t.Error("it is heard after a second")
	}
}

// However loud, nothing in it comes near what 32 bits hold.
func TestRoomNeverWraps(t *testing.T) {
	square := make([]int16, rate)
	for i := range square {
		if square[i] = 32767; i/16&1 != 0 {
			square[i] = -32768
		}
	}
	for _, src := range []*audio.Clip{clip(1, square...), flat(-32768, rate), clip(1, noise(rate)...)} {
		m := roomy(t, 60000, 0, 0, src)
		for range 16 {
			m.Apply([]audio.Cmd{answered(0, audio.MaxGain)})
		}
		most := int32(0)
		for range 20 {
			mix(m, rate/20)
			for i := range m.room.lines {
				for _, x := range m.room.lines[i].buf {
					most = max(most, x, -x)
				}
			}
		}
		if most > 1<<29 {
			t.Errorf("a line holds %d", most)
		}
	}
}

// A room changes without a click under a steady note.
func TestRoomChangesSmoothly(t *testing.T) {
	const hz = 100
	m := roomy(t, 300, 0, 0, tone(hz, 3*rate))
	m.Apply([]audio.Cmd{answered(0, 0.5)})
	jump := func() (most float64) { // What a frame is off the line through the two before it.
		f := mix(m, rate/2)
		for i := 2; i < len(f); i++ {
			most = max(most, math.Abs(float64(f[i].L())-2*float64(f[i-1].L())+float64(f[i-2].L())))
		}
		return most
	}
	mix(m, rate/2)
	jump()
	for _, c := range []audio.Cmd{
		{Op: audio.OpRoom, FadeMs: 250, DecayMs: 1200, OnsetMs: 40, Cutoff: 3000},
		{Op: audio.OpRoom, FadeMs: 250, DecayMs: 200, Cutoff: 9000},
	} {
		m.Apply([]audio.Cmd{c})
		if got := jump(); got > 40 { // A hundredth of the note.
			t.Errorf("to %d ms: jumps by %.0f", c.DecayMs, got)
		}
	}
}

// Who convolves with an Echo hears what a mixer makes of its voices.
func TestEcho(t *testing.T) {
	c := audio.Cmd{Op: audio.OpRoom, DecayMs: 500, Cutoff: 4000, OnsetMs: 30, Bus: 3}
	var e Echo
	if err := e.Configure(rate, audio.Cmd{}); err == nil {
		t.Error("an echo of no room")
	}
	for range 2 { // It can be used again.
		if err := e.Configure(rate, c); err != nil {
			t.Fatal(err)
		}
		var left, right [rate / 2]float32
		for at := 0; at < len(left); { // In pieces of any length.
			n := min(at%700+1, len(left)-at)
			e.Read(left[at:at+n], right[at:at+n])
			at += n
		}
		m := roomy(t, c.DecayMs, 0, c.Cutoff, clip(1, 32000, 0))
		m.Apply([]audio.Cmd{answered(0, 2)})
		got := mix(m, len(left))
		off := 0
		for left[off] == 0 {
			off++
		}
		at := 0
		for got[at].L() == 0 {
			at++
		}
		for i := range 5000 {
			if d := math.Abs(float64(left[off+i])*64000 - float64(got[at+i].L())); d > 3 {
				t.Fatalf("frame %d is %.1f off", i, d)
			}
		}
	}
}
