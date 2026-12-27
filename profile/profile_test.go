package profile

import (
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/soypat/inductance/internal/cycles"
)

const max32 = ^uint32(0)

// TestRing runs the methods in order against a fake clock and reads the finished rows back. Rows
// are 4 probes wide: none, frame, tick (a timer) and ticks (a counter).
func TestRing(t *testing.T) {
	tests := []struct {
		name string
		rows int // 0: the zero Ring, not Reset.
		run  func(r *Ring, tick func(int64))
		want [][]uint32 // Finished rows, the last first.
	}{
		{name: "timer and counter", rows: 4, run: func(r *Ring, tick func(int64)) {
			r.Begin()
			tick(2)
			s := r.Start(ProbeTick)
			tick(5)
			r.Stop(s)
			r.Add(ProbeTicks, 1)
			r.Add(ProbeTicks, 2)
			tick(3)
			r.Begin()
		}, want: [][]uint32{{0, 10, 5, 3}}},
		{name: "span across Begin counts where it stops", rows: 4, run: func(r *Ring, tick func(int64)) {
			r.Begin()
			s := r.Start(ProbeTick)
			tick(4)
			r.Begin()
			tick(6)
			r.Stop(s)
			r.Begin()
		}, want: [][]uint32{{0, 6, 10, 0}, {0, 4, 0, 0}}},
		{name: "nothing before the first Begin", rows: 4, run: func(r *Ring, tick func(int64)) {
			r.Add(ProbeTicks, 7)
			s := r.Start(ProbeTick)
			tick(3)
			r.Stop(s)
			r.Begin()
			tick(1)
			r.Begin()
		}, want: [][]uint32{{0, 1, 0, 0}}},
		{name: "clock going back counts zero", rows: 4, run: func(r *Ring, tick func(int64)) {
			r.Begin()
			s := r.Start(ProbeTick)
			tick(-5)
			r.Stop(s)
			tick(10)
			r.Begin()
		}, want: [][]uint32{{0, 5, 0, 0}}},
		{name: "saturates", rows: 4, run: func(r *Ring, tick func(int64)) {
			r.Begin()
			r.Add(ProbeTicks, max32)
			r.Add(ProbeTicks, 1)
			s := r.Start(ProbeTick)
			tick(1 << 40)
			r.Stop(s)
			r.Begin()
		}, want: [][]uint32{{0, max32, max32, max32}}},
		{name: "wraps, keeping rows less one", rows: 3, run: func(r *Ring, tick func(int64)) {
			for i := range 5 {
				r.Begin()
				r.Add(ProbeTicks, uint32(i))
				tick(int64(i))
			}
			r.Begin()
		}, want: [][]uint32{{0, 4, 0, 4}, {0, 3, 0, 3}}},
		{name: "zero value does nothing", run: func(r *Ring, tick func(int64)) {
			r.Begin()
			r.Stop(r.Start(ProbeTick))
			r.Add(ProbeTicks, 1)
			r.Begin()
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var now int64
			var r Ring
			if tt.rows > 0 {
				if err := r.Reset(func() int64 { return now }, make([]uint32, 4*tt.rows), 4); err != nil {
					t.Fatal(err)
				}
			}
			tt.run(&r, func(d int64) { now += d })
			if r.Frames() != len(tt.want) {
				t.Fatalf("%d frames, want %d", r.Frames(), len(tt.want))
			}
			for back, want := range tt.want {
				if got := r.Row(back); !slices.Equal(got, want) {
					t.Errorf("row %d: %v, want %v", back, got, want)
				}
			}
			if r.Row(len(tt.want)) != nil || r.Row(-1) != nil {
				t.Error("rows past those finished are not nil")
			}
		})
	}
}

func TestReset(t *testing.T) {
	tests := []struct {
		name             string
		buf, probes      int
		frames           int // For Allocate.
		resetOK, allocOK bool
	}{
		{name: "two rows", buf: 8, probes: 4, frames: 2, resetOK: true, allocOK: true},
		{name: "most probes", buf: 2 * MaxProbes, probes: MaxProbes, frames: 2, resetOK: true, allocOK: true},
		{name: "a row and a part", buf: 7, probes: 4, frames: 1},
		{name: "no probes", buf: 8, probes: 0, frames: 2},
		{name: "too many probes", buf: 2 * (MaxProbes + 1), probes: MaxProbes + 1, frames: 2},
	}
	for _, tt := range tests {
		var r Ring
		if err := r.Reset(nil, make([]uint32, tt.buf), tt.probes); (err == nil) != tt.resetOK {
			t.Errorf("%s: Reset: %v", tt.name, err)
		}
		if err := r.Allocate(nil, tt.frames, tt.probes); (err == nil) != tt.allocOK {
			t.Errorf("%s: Allocate: %v", tt.name, err)
		}
	}
}

// TestSummarize compares summaries of random counts with sorting them directly.
func TestSummarize(t *testing.T) {
	const rows, frames = 40, 55
	var r Ring
	r.Reset(func() int64 { return 0 }, make([]uint32, 3*rows), 3)
	rng := rand.New(rand.NewPCG(1, 2))
	var counts []uint32 // Of every finished frame, the last first.
	for range frames {
		r.Begin()
		c := uint32(rng.IntN(1000))
		r.Add(ProbeTick, c)
		counts = append([]uint32{c}, counts...)
	}
	r.Begin()
	for _, n := range []int{1, 2, 7, 8, rows - 1, 100} {
		m := min(n, rows-1)
		v := slices.Clone(counts[:m])
		slices.Sort(v)
		var sum uint32
		for _, c := range v {
			sum += c
		}
		want := Summary{Frames: m, Min: v[0], Median: v[(m-1)/2], Max: v[m-1], Mean: sum / uint32(m)}
		if got := r.Summarize(ProbeTick, make([]uint32, n)); got != want {
			t.Errorf("over %d frames: %+v, want %+v", n, got, want)
		}
	}
	if got := r.Summarize(ProbeTicks, make([]uint32, 8)); got != (Summary{}) {
		t.Errorf("a probe past the width summarized as %+v", got)
	}
}

func TestPastWidthPanics(t *testing.T) {
	var r Ring
	r.Reset(func() int64 { return 0 }, make([]uint32, 8), 4)
	r.Begin()
	defer func() {
		if recover() == nil {
			t.Error("Add past the width did not panic")
		}
	}()
	r.Add(ProbeGame, 1)
}

// TestNilClock checks that a ring without a clock measures nanoseconds: a frame over which the
// system clock moves measures more than nothing and less than a second. Counted from the zero
// time instead, every reading would saturate and every frame measure 0.
func TestNilClock(t *testing.T) {
	var r Ring
	r.Reset(nil, make([]uint32, 8), 4)
	r.Begin()
	for t0 := time.Now(); time.Since(t0) <= 0; { // Bound: the system clock's resolution.
	}
	r.Begin()
	if d := r.Row(0)[ProbeFrame]; d == 0 || d >= 1e9 {
		t.Errorf("a frame of one clock step took %d ns", d)
	}
}

func TestAppendText(t *testing.T) {
	s := Summary{Frames: 3, Min: 1, Median: 9_450_000, Max: 12_000_000, Mean: 7}
	tests := []struct {
		unit int64
		want string
	}{
		{unit: 1e6, want: "paint 9.5 12.0"},
		{unit: 0, want: "paint 9450000 12000000"},
	}
	for _, tt := range tests {
		if got := string(s.AppendText(nil, "paint", tt.unit)); got != tt.want {
			t.Errorf("unit %d: %q, want %q", tt.unit, got, tt.want)
		}
	}
}

func TestAllocs(t *testing.T) {
	var now int64
	var r Ring
	r.Reset(func() int64 { now++; return now }, make([]uint32, 4*8), 4)
	scratch := make([]uint32, 8)
	buf := make([]byte, 0, 64)
	n := testing.AllocsPerRun(50, func() {
		r.Begin()
		s := r.Start(ProbeTick)
		r.Add(ProbeTicks, 1)
		r.Stop(s)
		buf = r.Summarize(ProbeTick, scratch).AppendText(buf[:0], "tick", 1e6)
	})
	if n != 0 {
		t.Errorf("%v allocations", n)
	}
}

// BenchmarkStartStop measures a timed probe with the clock a game would give, time since Reset,
// and reports cycles where the system counts them.
func BenchmarkStartStop(b *testing.B) {
	var r Ring
	r.Allocate(nil, 4, 4)
	r.Begin()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var c cycles.Counter
	counting := c.Open(false) == nil
	for b.Loop() {
		r.Stop(r.Start(ProbeTick))
	}
	if counting {
		if n, err := c.Read(); err == nil {
			b.ReportMetric(float64(n.Cycles)/float64(b.N), "cycles/op")
		}
		c.Close()
	}
}
