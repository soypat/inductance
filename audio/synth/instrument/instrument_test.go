package instrument_test

import (
	"math"
	"slices"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio/synth"
	"github.com/soypat/inductance/audio/synth/instrument"
	"github.com/soypat/inductance/rng"
)

// strength returns how strong hz is in b.
func strength(b []float32, hz float64) float64 {
	var re, im float64
	for i, x := range b {
		sin, cos := math.Sincos(2 * math.Pi * hz * float64(i) / rate)
		w := float64(x) * (1 - math.Cos(2*math.Pi*float64(i)/float64(len(b))))
		re, im = re+w*cos, im+w*sin
	}
	return 2 * math.Hypot(re, im) / float64(len(b))
}

func level(b []float32) float64 {
	var sum float64
	for _, x := range b {
		sum += float64(x) * float64(x)
	}
	return math.Sqrt(sum / float64(len(b)))
}

func organ() instrument.KeysConfig {
	round, sharp := make([]float32, 1024), make([]float32, 256)
	synth.FillWave(round, 1)
	synth.FillWave(sharp, 1, 0.5, 0.3, 0.25)
	return instrument.KeysConfig{Reeds: []instrument.Reed{{Wave: round, Loud: 1, Sway: 0.01}, {Wave: sharp, Loud: 0.3, Tune: 12}},
		Fade: 20, Attack: 0.005, Release: 0.02, Gain: 0.5}
}

func drums() instrument.DrumConfig {
	return instrument.DrumConfig{Gain: 0.5, Skins: []instrument.Skin{
		{Tones: []instrument.Tone{{From: 170, To: 55, Drop: 0.03, Loud: 1, Fade: 150}}, Hiss: 0.5, Edge: 300, Dies: 400, Soft: 0.003},
		{Tones: []instrument.Tone{{From: 311, To: 311, Loud: 1, Fade: 170}, {From: 497, To: 497, Loud: 0.5, Fade: 240}}, Hiss: 0.4, Dies: 800},
	}}
}

func gourd() instrument.GuiroConfig {
	return instrument.GuiroConfig{Teeth: 85, Hz: 3200, Q: 1.1, Gain: 0.5}
}

// band is one of each instrument.
func band(t *testing.T) map[string]synth.Voice {
	t.Helper()
	guitar, keys, drum, guiro := new(instrument.Guitar), new(instrument.Keys), new(instrument.Drum), new(instrument.Guiro)
	for _, err := range []error{guitar.Allocate(rate, instrument.Nylon()), keys.Configure(rate, organ()), drum.Configure(rate, drums()),
		guiro.Configure(rate, gourd())} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return map[string]synth.Voice{"guitar": guitar, "keys": keys, "drum": drum, "guiro": guiro}
}

// Notes that all of them have: they overlap, on the same string and on others.
var tune = []synth.Note{
	{At: 0, Long: 3000, Pitch: 0, Loud: 1, String: 1}, {At: 700, Long: 12000, Pitch: -10, Loud: 0.7}, {At: 700, Long: 9000, Pitch: 7, Loud: 1, String: 1},
	{At: 1500, Long: 500, Pitch: 2, Loud: 0.4}, {At: 1777, Long: 20, Pitch: 3, Loud: 1, String: 1}, {At: 9000, Long: 2000, Pitch: 5, Loud: 1},
}

// perform returns what is heard of tune in blocks of the given sizes, each note being started by play.
func perform(t *testing.T, v synth.Voice, size func() int, play func(n synth.Note) error) (left, right []float32) {
	t.Helper()
	left, right = make([]float32, rate), make([]float32, rate)
	notes := tune
	for at := 0; at < rate; {
		for len(notes) > 0 && int(notes[0].At) == at {
			if err := play(notes[0]); err != nil {
				t.Fatal(err)
			}
			notes = notes[1:]
		}
		n := min(size(), rate-at)
		if len(notes) > 0 {
			n = min(n, int(notes[0].At)-at)
		}
		v.AddTo(left[at:at+n], right[at:at+n])
		at += n
	}
	return left, right
}

// Hands do what the score says, and what is heard is the same however it is cut into blocks, and each time.
func TestInstruments(t *testing.T) {
	r := rng.New(3)
	whole := func() int { return rate }
	any := func() int { return 1 + r.IntN(300) }
	for name, v := range band(t) {
		t.Run(name, func(t *testing.T) {
			left, right := perform(t, v, whole, v.Play)
			if level(left) < 0.01 || !slices.Equal(left, right) {
				t.Errorf("level %v on the left, %v on the right", level(left), level(right))
			}
			v.Reset()
			if l, _ := perform(t, v, any, v.Play); !slices.Equal(l, left) {
				t.Error("in other blocks it is another")
			}
			v.Reset()
			by := func(n synth.Note) error {
				switch v := v.(type) {
				case *instrument.Guitar:
					return v.Pluck(n.String, n.Pitch-instrument.Nylon().Open[n.String], n.Loud, n.Long)
				case *instrument.Keys:
					return v.Press(n.String, n.Pitch, n.Loud, n.Long)
				case *instrument.Drum:
					return v.Hit(n.String, n.Loud)
				case *instrument.Guiro:
					return v.Scrape(n.Loud, n.Long)
				}
				return inductance.ErrConfig
			}
			if l, _ := perform(t, v, whole, by); !slices.Equal(l, left) {
				t.Error("by hand it is another")
			}
			if n := testing.AllocsPerRun(50, func() {
				v.Play(tune[0])
				v.AddTo(left[:500], right[:500])
			}); n != 0 {
				t.Errorf("%v allocations", n)
			}
			v.Reset()
			if clear(left); v.AddTo(left, right) || level(left) != 0 {
				t.Error("sounds after Reset")
			}
		})
	}
}

// Each stops when it should, and none clicks as it does.
func TestInstrumentsEnd(t *testing.T) {
	const held = rate / 4
	voices := band(t)
	guitar, keys := voices["guitar"].(*instrument.Guitar), voices["keys"].(*instrument.Keys)
	for _, test := range []struct {
		name    string
		v       synth.Voice
		note    synth.Note
		let     func()  // Called after the first quarter of a second.
		seconds float64 // It is over by then, and was not a tenth of a second before.
	}{
		{"guitar, length", guitar, synth.Note{Long: held, Loud: 1, String: 5}, nil, 0.29},
		{"guitar, damped", guitar, synth.Note{Loud: 1, String: 5}, func() { guitar.Damp(5) }, 0.29},
		{"guitar, another damped", guitar, synth.Note{Loud: 1, Long: rate / 2, String: 5}, func() { guitar.Damp(4) }, 0.54},
		{"keys, length", keys, synth.Note{Long: held, Loud: 1}, nil, 0.27},
		{"keys, lifted", keys, synth.Note{Loud: 1}, func() { keys.Lift(0) }, 0.27},
		{"keys, held", keys, synth.Note{Loud: 1}, nil, 4},
		{"drum", voices["drum"], synth.Note{Long: 1, Loud: 1}, nil, 0.54},
		{"guiro", voices["guiro"], synth.Note{Long: held, Loud: 1}, nil, 0.25},
	} {
		test.v.Reset()
		if err := test.v.Play(test.note); err != nil {
			t.Fatal(test.name, err)
		}
		l, r := make([]float32, 5*rate), make([]float32, 5*rate)
		test.v.AddTo(l[:held], r[:held])
		if test.let != nil {
			test.let()
		}
		test.v.AddTo(l[held:], r[held:])
		end := len(l)
		for end > 0 && l[end-1] == 0 {
			end--
		}
		if got := float64(end) / rate; got > test.seconds+0.001 || got < test.seconds-0.1 {
			t.Errorf("%s: over after %.3f s, want %.3f", test.name, got, test.seconds)
		}
		if last := l[end-1]; last > 0.01 || last < -0.01 {
			t.Errorf("%s: ends at %v", test.name, last)
		}
	}
}

func TestInstrumentsRefuse(t *testing.T) {
	voices := band(t)
	voices["no guitar"], voices["no keys"], voices["no drum"], voices["no guiro"] = new(instrument.Guitar), new(instrument.Keys), new(instrument.Drum), new(instrument.Guiro)
	for _, test := range []struct {
		name string
		note synth.Note
	}{
		{"keys", synth.Note{String: instrument.MaxStrings}},
		{"keys", synth.Note{Pitch: 60}},
		{"keys", synth.Note{Pitch: float32(math.NaN())}},
		{"drum", synth.Note{String: 2}},
		{"guiro", synth.Note{}},
		{"no guitar", synth.Note{Long: 1}},
		{"no keys", synth.Note{Long: 1}},
		{"no drum", synth.Note{Long: 1}},
		{"no guiro", synth.Note{Long: 1}},
	} {
		if err := voices[test.name].Play(test.note); err != inductance.ErrBound {
			t.Errorf("%s: %+v: %v", test.name, test.note, err)
		}
		if voices[test.name].AddTo(make([]float32, 9), make([]float32, 9)) {
			t.Errorf("%s: %+v sounds", test.name, test.note)
		}
	}
}

func TestInstrumentsConfig(t *testing.T) {
	keys := func(edit func(*instrument.KeysConfig)) error {
		cfg := organ()
		edit(&cfg)
		return new(instrument.Keys).Configure(rate, cfg)
	}
	drum := func(edit func(*instrument.DrumConfig)) error {
		cfg := drums()
		edit(&cfg)
		return new(instrument.Drum).Configure(rate, cfg)
	}
	guiro := func(edit func(*instrument.GuiroConfig)) error {
		cfg := gourd()
		edit(&cfg)
		return new(instrument.Guiro).Configure(rate, cfg)
	}
	for name, err := range map[string]error{
		"no reeds":       keys(func(c *instrument.KeysConfig) { c.Reeds = nil }),
		"many reeds":     keys(func(c *instrument.KeysConfig) { c.Reeds = make([]instrument.Reed, instrument.MaxReeds+1) }),
		"odd wave":       keys(func(c *instrument.KeysConfig) { c.Reeds[0].Wave = make([]float32, 100) }),
		"no wave":        keys(func(c *instrument.KeysConfig) { c.Reeds[0].Wave = nil }),
		"growing keys":   keys(func(c *instrument.KeysConfig) { c.Fade = -1 }),
		"beyond a side":  keys(func(c *instrument.KeysConfig) { c.Pan, c.Spread = 0.6, -0.6 }),
		"no skins":       drum(func(c *instrument.DrumConfig) { c.Skins = nil }),
		"many skins":     drum(func(c *instrument.DrumConfig) { c.Skins = make([]instrument.Skin, instrument.MaxStrings+1) }),
		"many tones":     drum(func(c *instrument.DrumConfig) { c.Skins[0].Tones = make([]instrument.Tone, instrument.MaxTones+1) }),
		"endless tone":   drum(func(c *instrument.DrumConfig) { c.Skins[0].Tones[0].Fade = 0 }),
		"endless hiss":   drum(func(c *instrument.DrumConfig) { c.Skins[0].Dies = 0 }),
		"tone too high":  drum(func(c *instrument.DrumConfig) { c.Skins[0].Tones[0].From = rate }),
		"no gourd":       guiro(func(c *instrument.GuiroConfig) { c.Q = 0 }),
		"too many teeth": guiro(func(c *instrument.GuiroConfig) { c.Teeth = rate }),
	} {
		if err != inductance.ErrConfig {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A key sounds all its reeds, each in tune, and fingers lie to both sides.
func TestKeys(t *testing.T) {
	cfg := organ()
	cfg.Pan, cfg.Spread = -0.5, 0.5
	var k instrument.Keys
	if err := k.Configure(rate, cfg); err != nil {
		t.Fatal(err)
	}
	for finger, sides := range [][2]float64{{1, 0}, {1, 1}} {
		k.Reset()
		if err := k.Press(uint8(finger), 3, 1, 0); err != nil {
			t.Fatal(err)
		}
		l, r := make([]float32, rate/2), make([]float32, rate/2)
		k.AddTo(l, r)
		if a, b := level(l), level(r); a == 0 || math.Abs(b/a-sides[1]/sides[0]) > 1e-6 {
			t.Errorf("finger %d: %v on the left, %v on the right", finger, a, b)
		}
		hz := synth.Hz(3)
		first, second, beside := strength(l, hz), strength(l, 2*hz), strength(l, hz*1.06)
		if ratio := second / first; ratio < 0.28 || ratio > 0.34 || beside > first/50 {
			t.Errorf("finger %d: %v at its pitch, %v an octave above, %v beside", finger, first, second, beside)
		}
	}
}

// A skin that is hit starts high and comes down.
func TestDrumFalls(t *testing.T) {
	var d instrument.Drum
	if err := d.Configure(rate, instrument.DrumConfig{Gain: 1, Skins: []instrument.Skin{
		{Tones: []instrument.Tone{{From: 800, To: 200, Drop: 0.05, Loud: 1, Fade: 20}}}}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Hit(0, 1); err != nil {
		t.Fatal(err)
	}
	l, r := make([]float32, rate), make([]float32, rate)
	d.AddTo(l, r)
	crossings := func(b []float32) (n int) { // Of zero, as the pitch does not stay.
		for i := 1; i < len(b); i++ {
			if b[i-1] < 0 != (b[i] < 0) {
				n++
			}
		}
		return n
	}
	// 200 Hz, and what is left of 600 more, in the first 20 ms: 2*(200*0.02 + 600*0.05*(1-exp(-0.4))) = 27.8.
	if early, late := crossings(l[:rate/50]), crossings(l[rate/2:rate]); early < 27 || early > 28 || late < 199 || late > 201 {
		t.Errorf("%d crossings in the first 20 ms, %d in the last 500 ms", early, late)
	}
}

// What was in dst before does not sound, and a shorter dst holds the start of a longer one.
func TestFillGuitarBody(t *testing.T) {
	want := make([]float32, instrument.GuitarBodySize(rate))
	instrument.FillGuitarBody(want, rate)
	if low, high := slices.Min(want), slices.Max(want); !(low < high) {
		t.Fatalf("a box that does not move: from %v to %v", low, high)
	}
	for _, n := range []int{0, 1, len(want) / 3, len(want)} {
		got := slices.Repeat([]float32{7}, n)
		instrument.FillGuitarBody(got, rate)
		if !slices.Equal(got, want[:n]) {
			t.Errorf("%d samples are not the first of %d", n, len(want))
		}
	}
}

func TestStrum(t *testing.T) {
	notes := []synth.Note{{At: 10, Long: 5}, {At: 10, Long: 6, String: 1}, {At: 10, String: 3}, {At: 90}}
	instrument.Strum(notes, 1000, 0.02)
	if want := []synth.Note{{At: 10, Long: 5}, {At: 30, Long: 6, String: 1}, {At: 70, String: 3}, {At: 90}}; !slices.Equal(notes, want) {
		t.Errorf("%v, want %v", notes, want)
	}
}

func BenchmarkInstruments(b *testing.B) {
	dst := make([]float32, 1024)
	keys, drum, guiro := new(instrument.Keys), new(instrument.Drum), new(instrument.Guiro)
	keys.Configure(rate, organ())
	drum.Configure(rate, drums())
	guiro.Configure(rate, gourd())
	for _, test := range []struct {
		name string
		v    synth.Voice
	}{{"keys", keys}, {"drum", drum}, {"guiro", guiro}} {
		b.Run(test.name, func(b *testing.B) { // One note at a time. MB/s are samples a microsecond.
			b.SetBytes(int64(len(dst)))
			for b.Loop() {
				if !test.v.AddTo(dst, dst) {
					test.v.Play(synth.Note{Long: rate, Loud: 1})
				}
			}
		})
	}
}
