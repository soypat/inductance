package synth_test

import (
	"bytes"
	"math"
	"slices"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio"
	"github.com/soypat/inductance/audio/synth"
	"github.com/soypat/inductance/audio/synth/instrument"
	"github.com/soypat/inductance/rng"
)

const rate = 22050

var (
	nail  = synth.Pluck{Edge: 7000, Where: 0.27, Dull: 32, Sway: 0.13}
	thumb = synth.Pluck{Edge: 420, Where: 0.28, Dull: 150}
)

// level is the root mean square of b.
func level(b []float32) float64 {
	var sum float64
	for _, x := range b {
		sum += float64(x) * float64(x)
	}
	return math.Sqrt(sum / float64(len(b)))
}

// at returns how strong hz is in b, and the angle of its wave.
func at(b []float32, rate, hz float64) (strength, angle float64) {
	var re, im float64
	for i, x := range b {
		sin, cos := math.Sincos(2 * math.Pi * hz * float64(i) / rate)
		w := float64(x) * (1 - math.Cos(2*math.Pi*float64(i)/float64(len(b))))
		re, im = re+w*cos, im-w*sin
	}
	return 2 * math.Hypot(re, im) / float64(len(b)), math.Atan2(im, re)
}

// A string sounds the pitch it is given, whatever fraction of a sample its wave is long.
func TestStringPitch(t *testing.T) {
	for _, rate := range []uint32{16000, 22050, 48000} {
		for _, name := range []string{"B1", "E2", "A2", "D3", "F#3", "C#4", "A4", "C#5", "F#5", "G#5", "A5", "B5"} {
			pitch, _ := synth.ParsePitch(name)
			var s synth.String
			if err := s.Configure(rate, pitch, make([]float32, synth.StringSize(rate, pitch))); err != nil {
				t.Fatal(name, err)
			}
			if err := s.Pluck(pitch, 1, 0, nil, &nail); err != nil {
				t.Fatal(name, err)
			}
			b := make([]float32, rate/2)
			s.AddTo(b)
			// How far the wave turns against one of the right pitch in a tenth of a second.
			n, apart, hz := int(rate)/4, int(rate)/10, synth.Hz(pitch)
			_, a0 := at(b[2000:2000+n], float64(rate), hz)
			_, a1 := at(b[2000+apart:2000+apart+n], float64(rate), hz)
			turned := a1 - a0 - 2*math.Pi*hz*float64(apart)/float64(rate)
			off := math.Remainder(turned, 2*math.Pi) / (2 * math.Pi) * 10
			if cents := 1200 * math.Log2((hz+off)/hz); math.Abs(cents) > 4 {
				t.Errorf("%s at %d is off by %.1f hundredths of a half tone", name, rate, cents)
			}
		}
	}
}

// A string is heard for as long as its note, dies away by itself if that has no end, and never grows, however it is bent.
func TestStringEnds(t *testing.T) {
	const low, high = -29, 14
	bent := nail
	bent.Sway = 0.5
	for _, test := range []struct {
		name  string
		pitch float32
		long  uint32
		how   synth.Pluck
		most  float64 // Seconds until it is over.
	}{
		{"short", 0, rate / 10, nail, 0.15},
		{"free and high", high, 0, nail, 6},
		{"free and low", low, 0, thumb, 9},
		{"bent and high", high, 0, bent, 6},
		{"bent and low", low, 0, bent, 9},
	} {
		var s synth.String
		if err := s.Configure(rate, low, make([]float32, synth.StringSize(rate, low))); err != nil {
			t.Fatal(err)
		}
		if err := s.Pluck(test.pitch, 1, test.long, nil, &test.how); err != nil {
			t.Fatal(test.name, err)
		}
		b := make([]float32, rate/100)
		first, samples := 0.0, 0
		for more := true; more; samples += len(b) {
			clear(b)
			more = s.AddTo(b)
			l := level(b)
			if samples == 0 {
				first = l
			}
			if !(l <= 1.5*first) || first == 0 {
				t.Fatalf("%s: level %v after %d samples, began at %v", test.name, l, samples, first)
			}
			if float64(samples)/rate > test.most {
				t.Fatalf("%s: still sounds after %v s", test.name, test.most)
			}
		}
		if samples < int(test.long) {
			t.Errorf("%s: over after %d samples", test.name, samples)
		}
	}
}

func TestStringBounds(t *testing.T) {
	how := nail
	var s synth.String
	if err := s.Pluck(0, 1, 0, nil, &how); err != inductance.ErrBound {
		t.Errorf("plucked before Configure: %v", err)
	}
	size := synth.StringSize(rate, -12)
	if err := s.Configure(rate, -12, make([]float32, size-1)); err != inductance.ErrCapacity {
		t.Errorf("small buffer: %v", err)
	}
	if err := s.Configure(rate, -12, make([]float32, size)); err != nil {
		t.Fatal(err)
	}
	for _, pitch := range []float32{-14, 60, float32(math.NaN())} {
		if err := s.Pluck(pitch, 1, 0, nil, &how); err != inductance.ErrBound {
			t.Errorf("pitch %v: %v", pitch, err)
		}
	}
}

// What is struck rings at its frequencies, and a filter lets one side of its corner through.
func TestRingAndFilter(t *testing.T) {
	b := make([]float32, rate)
	synth.Ring(b, rate, []synth.Mode{{Hz: 300, Q: 60, Gain: 1}, {Hz: 3000, Q: 600, Gain: 1}, {Hz: rate, Q: 9, Gain: 1}})
	tone := func(b []float32, hz float64) float64 { s, _ := at(b, rate, hz); return s }
	if in, off := tone(b, 300), tone(b, 420); in < 20*off {
		t.Errorf("%v at 300 Hz and %v beside it", in, off)
	}
	if early, late := level(b[:rate/10]), level(b[rate*9/10:]); late > early/20 {
		t.Errorf("level %v goes to %v", early, late)
	}
	var low, high, band synth.Filter
	low.LowPass(rate, 900)
	high.HighPass(rate, 900)
	band.BandPass(rate, 3000, 2)
	for name, test := range map[string]struct {
		f          *synth.Filter
		keep, lose float64
	}{"low": {&low, 300, 3000}, "high": {&high, 3000, 300}, "band": {&band, 3000, 300}} {
		out := slices.Clone(b)
		test.f.Run(out)
		if kept, lost := tone(out, test.keep)/tone(b, test.keep), tone(out, test.lose)/tone(b, test.lose); kept < 0.9 || kept > 1.1 || lost > 0.15 {
			t.Errorf("%s pass keeps %v and lets %v through", name, kept, lost)
		}
	}
}

func TestEcho(t *testing.T) {
	var e synth.Echo
	if err := e.Allocate(rate, synth.EchoConfig{Level: 0.5, Back: 0.8, Dull: 2000}); err != nil {
		t.Fatal(err)
	}
	l, r := make([]float32, 5*rate), make([]float32, 5*rate)
	l[0], r[0] = 1, 1
	e.Run(l, r)
	if l[0] != 1 || level(l[1:rate/25]) != 0 {
		t.Error("heard before it comes back")
	}
	if early, late := level(l[rate/25:rate/2]), level(l[4*rate:]); early == 0 || late > early/1000 {
		t.Errorf("level %v goes to %v", early, late)
	}
	if slices.Equal(l, r) {
		t.Error("both sides are the same")
	}
	if err := e.Allocate(rate, synth.EchoConfig{Level: 1, Back: 1, Dull: 2000}); err != inductance.ErrConfig {
		t.Errorf("an echo without end: %v", err)
	}
}

// What one side has comes back on the other, and from there on the first.
func TestDelay(t *testing.T) {
	var d synth.Delay
	if err := d.Allocate(rate, synth.DelayConfig{Seconds: 0.01, Back: 0.5}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // After Reset it knows nothing of the first time.
		l, r := make([]float32, 1000), make([]float32, 1000)
		l[3] = 1
		d.Run(l[:100], r[:100])
		d.Run(l[100:], r[100:])
		for i := range l {
			var wantL, wantR float32
			switch i {
			case 3:
				wantL = 1
			case 3 + 220:
				wantR = 0.5
			case 3 + 440:
				wantL = 0.25
			case 3 + 660:
				wantR = 0.125
			case 3 + 880:
				wantL = 0.0625
			}
			if l[i] != wantL || r[i] != wantR {
				t.Fatalf("sample %d: %v and %v, want %v and %v", i, l[i], r[i], wantL, wantR)
			}
		}
		d.Reset()
	}
	for _, cfg := range []synth.DelayConfig{{Back: 0.5}, {Seconds: 11, Back: 0.5}, {Seconds: 1, Back: 1}, {Seconds: float32(math.NaN())}} {
		if err := d.Allocate(rate, cfg); err != inductance.ErrConfig {
			t.Errorf("%+v: %v", cfg, err)
		}
	}
	cfg := synth.DelayConfig{Seconds: 1}
	if err := d.Configure(rate, cfg, make([]float32, cfg.Size(rate)-1)); err != inductance.ErrCapacity {
		t.Errorf("small buffer: %v", err)
	}
}

func TestFillWave(t *testing.T) {
	b := make([]float32, 256)
	synth.FillWave(b, 1, 0, 0.5)
	for i, got := range b {
		turn := 2 * math.Pi * float64(i) / 256
		if want := math.Sin(turn) + 0.5*math.Sin(3*turn); math.Abs(float64(got)-want) > 1e-6 {
			t.Fatalf("sample %d: %v, want %v", i, got, want)
		}
	}
}

func TestScore(t *testing.T) {
	const fault = inductance.ErrFormat
	type note = synth.Note
	for _, test := range []struct {
		text string
		from float64
		want []note
		err  error
	}{
		{"", 0, nil, nil},
		{"0 A4", 0, []note{{0, 0, 0, 1, 0}}, nil},
		{" -0.5 A4\n\t1 C4,Bb4,F#5 2.5 ", 1, []note{{50, 150, 0, 1, 0}, {200, 150, -9, 1, 0}, {200, 150, 1, 1, 1}, {200, 150, 9, 1, 2}}, nil},
		{"0 A4 0 B4", 0, []note{{0, 0, 0, 1, 0}}, fault},
		{"1 A4 0.5", 0, []note{{100, 0, 0, 1, 0}}, fault},
		{"-1 A4", 0, nil, fault},
		{"A4", 0, nil, fault},
		{"0 H4", 0, nil, fault},
		{"0 A4 1 A4,,B4", 0, []note{{0, 100, 0, 1, 0}}, fault},
		{"0 A", 0, nil, fault},
		{"0 A44", 0, nil, fault},
		{"0 .4", 0, nil, fault},
		{"NaN A4", 0, nil, fault},
		{"1e99 A4", 0, nil, fault},
	} {
		got, err := synth.AppendScore(nil, 100, test.from, test.text)
		if err != test.err || !slices.Equal(got, test.want) {
			t.Errorf("%q: %v, %v; want %v, %v", test.text, got, err, test.want, test.err)
		}
	}
}

// hiss is a voice that a game might bring along.
type hiss struct {
	r    rng.PCG32
	left int
}

func (h *hiss) Play(n synth.Note) error {
	if n.String != 0 {
		return inductance.ErrBound
	}
	h.left = int(n.Long)
	return nil
}

func (h *hiss) AddTo(l, r []float32) bool {
	for i := range min(h.left, len(l)) {
		var b [1]float32
		synth.FillNoise(b[:], &h.r)
		l[i] += 0.1 * b[0]
		r[i] -= 0.1 * b[0]
		h.left--
	}
	return h.left > 0
}

func (h *hiss) Reset() { *h = hiss{r: rng.New(1)} }

func newSong(t testing.TB) *synth.Song {
	t.Helper()
	guitar, echo, song := new(instrument.Guitar), new(synth.Echo), new(synth.Song)
	notes, err := synth.AppendScore(nil, rate, 0.1, "0 E2,B2,G3 0.3 E4,D3 0.31 F4 0.9 D2,C4 1.7")
	if err == nil {
		err = guitar.Allocate(rate, instrument.Nylon())
	}
	if err == nil {
		err = echo.Allocate(rate, synth.EchoConfig{Level: 0.1, Back: 0.7, Dull: 3000})
	}
	if err == nil {
		err = song.Configure(synth.SongConfig{Rate: rate, Frames: 2 * rate, Fade: rate / 2, Gain: 0.4, Effect: echo, Tracks: []synth.Track{
			{Voice: guitar, Notes: notes}, {Voice: new(hiss), Notes: []synth.Note{{At: 700, Long: 9000}}, Dry: true},
		}})
	}
	if err != nil {
		t.Fatal(err)
	}
	return song
}

// read returns the rest of a song from frame off on, in pieces of as many frames as size returns.
func read(t *testing.T, s *synth.Song, off uint32, size func() int) (all []byte) {
	t.Helper()
	b := make([]byte, 1<<16)
	for {
		n, err := s.ReadPCM(b[:4*size()+3], off) // Only whole frames count.
		if err != nil || n%4 != 0 {
			t.Fatalf("frame %d: %d bytes, %v", off, n, err)
		}
		if n == 0 {
			return all
		}
		all, off = append(all, b[:n]...), off+uint32(n/4)
	}
}

// A song is the same however it is read, and each time.
func TestSong(t *testing.T) {
	s := newSong(t)
	want := read(t, s, 0, func() int { return 16000 })
	if f := s.Format(); int64(len(want)) != f.Size() {
		t.Fatalf("%d bytes of %d", len(want), f.Size())
	}
	if s.Refused() != 1 { // The D2 is below the lowest string.
		t.Errorf("refused %d", s.Refused())
	}
	r := rng.New(7)
	for name, size := range map[string]func() int{
		"one by one": func() int { return 1 }, "blocks": func() int { return 128 }, "any": func() int { return 1 + r.IntN(700) },
	} {
		if !bytes.Equal(read(t, s, 0, size), want) {
			t.Errorf("read %s it is another", name)
		}
	}
	if _, err := s.ReadPCM(make([]byte, 400), 0); err != nil { // Begun, and given up.
		t.Fatal(err)
	}
	if _, err := s.ReadPCM(make([]byte, 400), 500); err != inductance.ErrBound {
		t.Errorf("frames left out: %v", err)
	}
	if !bytes.Equal(read(t, s, 0, func() int { return 333 }), want) {
		t.Error("begun again it is another")
	}
}

// It is the same song in memory as out of a player.
func TestSongRead(t *testing.T) {
	s := newSong(t)
	live := read(t, s, 0, func() int { return 500 })
	r := rng.New(7)
	for name, size := range map[string]func() int{
		"at once": func() int { return 3 * rate }, "one by one": func() int { return 1 }, "any": func() int { return 1 + r.IntN(700) },
	} {
		s.Rewind()
		var both []float32
		left, right := make([]float32, 3*rate), make([]float32, 3*rate)
		for {
			k := size()
			n := s.Read(left[:k], right[:k])
			for i := range n {
				both = append(both, left[i], right[i])
			}
			if n < k {
				break
			}
		}
		pcm := make([]byte, 2*len(both))
		audio.WritePCM(pcm, both)
		if !bytes.Equal(pcm, live) {
			t.Errorf("read %s it is another", name)
		}
		if n := s.Read(left, right); n != 0 {
			t.Errorf("%d frames after the end", n)
		}
	}
}

func TestSongConfig(t *testing.T) {
	good := synth.SongConfig{Rate: rate, Frames: 100, Gain: 1}
	for _, test := range []struct {
		name string
		edit func(*synth.SongConfig)
		want error
	}{
		{"good", func(*synth.SongConfig) {}, nil},
		{"no rate", func(c *synth.SongConfig) { c.Rate = 0 }, inductance.ErrConfig},
		{"empty", func(c *synth.SongConfig) { c.Frames = 0 }, inductance.ErrConfig},
		{"long fade", func(c *synth.SongConfig) { c.Fade = 101 }, inductance.ErrConfig},
		{"no voice", func(c *synth.SongConfig) { c.Tracks = make([]synth.Track, 1) }, inductance.ErrConfig},
		{"out of order", func(c *synth.SongConfig) {
			c.Tracks = []synth.Track{{Voice: new(hiss), Notes: []synth.Note{{At: 5}, {At: 4}}}}
		}, inductance.ErrFormat},
	} {
		cfg := good
		test.edit(&cfg)
		if err := new(synth.Song).Configure(cfg); err != test.want {
			t.Errorf("%s: %v, want %v", test.name, err, test.want)
		}
	}
}

func TestSongAllocatesNothing(t *testing.T) {
	s := newSong(t)
	b := make([]byte, 4096)
	off := uint32(0)
	if n := testing.AllocsPerRun(200, func() {
		n, _ := s.ReadPCM(b, off)
		if off += uint32(n / 4); n == 0 {
			off = 0
		}
	}); n != 0 {
		t.Errorf("%v allocations per read", n)
	}
}

func BenchmarkString(b *testing.B) {
	var s synth.String
	how, body := nail, make([]float32, instrument.GuitarBodySize(rate))
	instrument.FillGuitarBody(body, rate)
	if err := s.Configure(rate, -12, make([]float32, synth.StringSize(rate, -12))); err != nil {
		b.Fatal(err)
	}
	dst := make([]float32, 1024)
	b.SetBytes(int64(len(dst))) // MB/s are samples a microsecond.
	for b.Loop() {
		if !s.AddTo(dst) {
			s.Pluck(0, 1, 0, body, &how)
		}
	}
}
