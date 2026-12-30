package audio

import (
	"bytes"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/soypat/geometry/ms3"
)

// slow is a player that takes a few commands at a time.
type slow struct {
	Player
	takes int
	got   []Cmd
}

func (p *slow) Submit(cmds []Cmd) int {
	n := min(p.takes, len(cmds))
	p.got = append(p.got, cmds[:n]...)
	return n
}

func TestListFlushKeepsTheRest(t *testing.T) {
	for _, takes := range []int{1, 2, 3, 5, 9} {
		var l List
		l.Reset(make([]Cmd, 0, 6))
		p := slow{takes: takes}
		var want []Key
		for k := Key(1); k <= 5; k++ {
			l.Stop(k, 0)
			want = append(want, k)
		}
		l.Flush(&p)
		l.Stop(6, 0) // What comes later stays behind what was not taken.
		want = append(want, 6)
		for range 6 {
			l.Flush(&p)
		}
		var got []Key
		for _, c := range p.got {
			got = append(got, c.Key)
		}
		if !slices.Equal(got, want) || len(l.Cmds()) != 0 || l.Dropped() != 0 {
			t.Errorf("taking %d: got %v, want %v; %d left, %d dropped", takes, got, want, len(l.Cmds()), l.Dropped())
		}
	}
}

func TestListFull(t *testing.T) {
	var l List
	l.Reset(make([]Cmd, 0, 2))
	allocs := testing.AllocsPerRun(10, func() {
		l.Reset(nil)
		l.Play(1, 0, 0, Params{Gain: 1, Rate: 1})
		l.Loop(1, 1, 0, 0, Params{Gain: 1, Rate: 1})
		l.StopAll(0)
	})
	if len(l.Cmds()) != 2 || l.Dropped() != 1 || allocs != 0 {
		t.Errorf("%d commands, %d dropped, %v allocations", len(l.Cmds()), l.Dropped(), allocs)
	}
}

func TestStream(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, tt := range []struct {
		frames   uint32
		channels uint8
		ring     int
	}{
		{1000, 1, 256}, {1000, 2, 256}, {7, 1, 64}, {1, 2, 4}, {100, 2, 1024}, {333, 1, 4},
	} {
		const base = 13
		f := Format{Rate: 8000, Frames: tt.frames, Channels: tt.channels}
		file := make([]byte, base+f.Size())
		for i := range file {
			file[i] = byte(rng.Uint32())
		}
		var s Stream
		if err := s.Configure(bytes.NewReader(file), base, f, make([]byte, tt.ring)); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 40*4)
		next, jumps, read := uint32(0), 0, 0
		for range 5000 {
			switch rng.IntN(8) {
			case 0, 1, 2:
				if err := s.Poll(); err != nil {
					t.Fatal(err)
				}
			case 3:
				if rng.IntN(20) == 0 {
					next = rng.Uint32N(tt.frames) // The reader jumps.
					jumps++
				}
			default:
				size := f.FrameSize()
				n, err := s.ReadPCM(buf[:rng.IntN(40)*size], next)
				if err != nil || n%size != 0 {
					t.Fatalf("read %d bytes: %v", n, err)
				}
				at := base + int(next)*size
				if !bytes.Equal(buf[:n], file[at:at+n]) {
					t.Fatalf("%+v: wrong samples at frame %d", tt, next)
				}
				read += n
				if next += uint32(n / size); next == tt.frames {
					next = 0
				}
			}
		}
		if read == 0 || jumps == 0 {
			t.Errorf("%+v: read %d bytes, jumped %d times", tt, read, jumps)
		}
	}
}

func TestStreamShortFile(t *testing.T) {
	var s Stream
	if err := s.Configure(bytes.NewReader(make([]byte, 100)), 0, Format{Rate: 1, Frames: 51, Channels: 1}, make([]byte, 256)); err != nil {
		t.Fatal(err)
	}
	if err := s.Poll(); err != io.ErrUnexpectedEOF {
		t.Error(err)
	}
}

func TestWritePCM(t *testing.T) {
	inf := float32(math.Inf(1))
	samples := []float32{0, 1, -1, 7, -7, float32(math.NaN()), inf, -inf, 0.5}
	pcm := []byte{0, 0, 0xff, 0x7f, 1, 0x80, 0xff, 0x7f, 1, 0x80, 0, 0, 0xff, 0x7f, 1, 0x80, 0xff, 0x3f}
	for _, tt := range []struct {
		name    string
		size, n int // Of dst, and the bytes written.
		samples []float32
	}{
		{"it fits", len(pcm), len(pcm), samples},
		{"room to spare", len(pcm) + 3, len(pcm), samples},
		{"half a sample short", len(pcm) - 1, len(pcm) - 2, samples},
		{"no room", 1, 0, samples},
		{"nothing to write", 4, 0, nil},
	} {
		dst := bytes.Repeat([]byte{0xee}, tt.size)
		want := append(slices.Clone(pcm[:tt.n]), dst[tt.n:]...)
		if n := WritePCM(dst, tt.samples); n != tt.n || !bytes.Equal(dst, want) {
			t.Errorf("%s: wrote %d bytes, % x, want %d, % x", tt.name, n, dst, tt.n, want)
		}
	}
}

func TestListener(t *testing.T) {
	l := Listener{Pos: ms3.Vec{X: 1}, Right: ms3.Vec{Y: -1}, Rolloff: 0.1, Far: 50}
	for _, tt := range []struct {
		name string
		at   ms3.Vec
		pan  float32
		gain float32
		ok   bool
	}{
		{"at the ears", ms3.Vec{X: 1}, 0, 1, true},
		{"ahead", ms3.Vec{X: 11}, 0, 1.0 / 11, true},
		{"right", ms3.Vec{X: 1, Y: -10}, 1, 1.0 / 11, true},
		{"left", ms3.Vec{X: 1, Y: 10}, -1, 1.0 / 11, true},
		{"close on the right", ms3.Vec{X: 1, Y: -0.5}, 0.5, 1 / 1.025, true},
		{"too far", ms3.Vec{X: 1, Z: 51}, 0, 0, false},
	} {
		p, ok := l.Hear(tt.at, 1)
		if ok != tt.ok || abs(p.Pan-tt.pan) > 1e-5 || abs(p.Gain-tt.gain) > 1e-5 || p.Rate != 1 {
			t.Errorf("%s: got %+v, %v", tt.name, p, ok)
		}
	}
}

func abs(x float32) float32 { return max(x, -x) }
