package lockstep

import (
	"errors"
	"math"
	"testing"

	"github.com/soypat/inductance"
)

const second = int64(1e9)

func TestPacer(t *testing.T) {
	// At 60 Hz tick k is due at k*1e9/60 ns, rounded down: 16_666_666, 33_333_333, 50_000_000.
	type call struct {
		now  int64
		want int
	}
	for _, tc := range []struct {
		name    string
		burst   int
		lag     int64
		start   int64
		calls   []call
		dropped int64
		next    int64
	}{
		{"the first tick is due at start", 100, second, 100, []call{{99, 0}, {100, 1}, {101, 0}}, 0, 100 + 16_666_666},
		{"each tick once", 100, second, 0, []call{{0, 1}, {16_666_665, 0}, {16_666_666, 1}, {33_333_333, 1}, {49_999_999, 0}, {50_000_000, 1}}, 0, 66_666_666},
		{"burst spreads a backlog over calls", 2, second, 0, []call{{5 * 16_666_667, 2}, {5 * 16_666_667, 2}, {5 * 16_666_667, 2}, {5 * 16_666_667, 0}}, 0, 100_000_000},
		{"exactly lag behind catches up", 100, second, 0, []call{{second, 61}, {second, 0}}, 0, second + 16_666_666},
		{"a stall past lag starts again from now", 100, second, 0, []call{{0, 1}, {3*second + 16_666_666, 1}, {3*second + 16_666_666, 0}}, 180, 3*second + 2*16_666_666},
		{"a clock going back gives nothing", 100, second, 0, []call{{second / 2, 31}, {second / 4, 0}, {0, 0}}, 0, 516_666_666},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p Pacer
			if err := p.Configure(60, tc.burst, tc.lag); err != nil {
				t.Fatal(err)
			}
			p.Start(tc.start)
			for k, c := range tc.calls {
				if got := p.Due(c.now); got != c.want {
					t.Fatalf("call %d, at %d: %d ticks due, want %d", k, c.now, got, c.want)
				}
			}
			if p.Dropped() != tc.dropped || p.Next() != tc.next {
				t.Errorf("dropped %d, next at %d; want %d, %d", p.Dropped(), p.Next(), tc.dropped, tc.next)
			}
		})
	}
}

// TestPacerHour paces an hour at 60 Hz, called every millisecond as a loop would: exactly 216,000
// ticks, the next due at exactly an hour, and each due when Next said.
func TestPacerHour(t *testing.T) {
	var p Pacer
	if err := p.Configure(60, 1, second); err != nil {
		t.Fatal(err)
	}
	p.Start(0)
	ticks := 0
	for now := int64(0); now < 3600*second; now += 1e6 {
		next := p.Next()
		n := p.Due(now)
		if n > 0 && now < next || n == 0 && now >= next {
			t.Fatalf("at %d: %d due, but Next said %d", now, n, next)
		}
		ticks += n
	}
	if ticks != 216_000 || p.Next() != 3600*second || p.Dropped() != 0 {
		t.Errorf("%d ticks, next at %d, %d dropped; want 216000, %d, 0", ticks, p.Next(), p.Dropped(), 3600*second)
	}
}

func TestPacerConfigure(t *testing.T) {
	var zero Pacer
	if zero.Due(5*second) != 0 || zero.Next() != math.MaxInt64 {
		t.Error("the zero value gives ticks")
	}
	for _, tc := range []struct {
		rate, burst int
		lag         int64
	}{
		{0, 1, second},
		{-1, 1, second},
		{1e9 + 1, 1, second},
		{60, 0, second},
		{60, 1, 16_666_665},
	} {
		p := Pacer{dropped: 7}
		if err := p.Configure(tc.rate, tc.burst, tc.lag); !errors.Is(err, inductance.ErrConfig) || p.dropped != 7 {
			t.Errorf("rate %d, burst %d, lag %d: %v, and the pacer changed", tc.rate, tc.burst, tc.lag, err)
		}
	}
	var p Pacer
	if err := p.Configure(60, 1, 16_666_666); err != nil {
		t.Errorf("lag of one tick: %v", err)
	}
	if p.Due(5*second) != 0 || p.Next() != math.MaxInt64 {
		t.Error("ticks due before Start")
	}
}

func TestPacerAlpha(t *testing.T) {
	// At 60 Hz a tick is 16_666_666 ns; at 2000‰, 8_333_333.
	for _, tc := range []struct {
		name     string
		permille int   // The speed, set before Start.
		start    bool  // Start(0), then Due(due).
		due      int64 // When Due is called.
		after    int   // If not 0, the speed set at due after Due; -1 pauses.
		now      int64
		want     float32
	}{
		{"before Start", 1000, false, 0, 0, 5, 1},
		{"just after a tick", 1000, true, 0, 0, 0, 0},
		{"halfway", 1000, true, 0, 0, 8_333_333, 0.5},
		{"a quarter on", 1000, true, 16_666_666, 0, 16_666_666 + 4_166_666, 0.25},
		{"a tick due", 1000, true, 0, 0, 16_666_666, 1},
		{"long past due", 1000, true, 0, 0, second, 1},
		{"paused", 1000, true, 0, -1, 4_000_000, 1},
		{"twice as fast", 2000, true, 0, 0, 4_166_666, 0.5},
		{"faster mid-tick, the next tick further than a step", 1000, true, 0, 2000, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p Pacer
			p.Configure(60, 100, 10*second)
			p.SetSpeed(0, tc.permille)
			if tc.start {
				p.Start(0)
				p.Due(tc.due)
			}
			if tc.after != 0 {
				p.SetSpeed(tc.due, max(tc.after, 0))
			}
			if got := p.Alpha(tc.now); math.Abs(float64(got-tc.want)) > 1e-6 {
				t.Errorf("alpha %v, want %v", got, tc.want)
			}
		})
	}
	var zero Pacer
	if zero.Alpha(0) != 1 {
		t.Error("the zero value's alpha is not 1")
	}
}

func TestPacerDoesNotAllocate(t *testing.T) {
	var p Pacer
	p.Configure(60, 4, second)
	p.Start(0)
	now := int64(0)
	if n := testing.AllocsPerRun(200, func() {
		now += 7e6
		p.Due(now)
		p.Next()
		p.Alpha(now)
	}); n != 0 {
		t.Errorf("%v allocations a call", n)
	}
}

func BenchmarkPacer(b *testing.B) {
	var p Pacer
	p.Configure(60, 4, second)
	p.Start(0)
	now := int64(0)
	for b.Loop() {
		now += 16_666_667
		p.Due(now)
	}
}

func TestPacerSpeed(t *testing.T) {
	type op struct {
		speed    bool // SetSpeed, else Due.
		now      int64
		permille int // SetSpeed: the speed.
		want     int // Due: ticks due.
	}
	due := func(now int64, want int) op { return op{now: now, want: want} }
	speed := func(now int64, permille int) op { return op{speed: true, now: now, permille: permille} }
	for _, tc := range []struct {
		name string
		ops  []op
		next int64
	}{
		{"a change keeps the next tick's time", []op{due(0, 1), speed(5, 2000), due(16_666_665, 0), due(16_666_666, 1)}, 16_666_666 + 8_333_333},
		{"paused gives nothing", []op{due(0, 1), speed(5, 0), due(16_666_666, 0), due(10*second, 0)}, math.MaxInt64},
		{"after a pause the next tick is due at now", []op{due(0, 1), speed(5, 0), due(second/4, 0), speed(second/2, 1000), due(second/2, 1)}, second/2 + 16_666_666},
		{"a speed changed while paused stays paused", []op{speed(0, 0), speed(5, 0), due(second, 0)}, math.MaxInt64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p Pacer
			p.Configure(60, 100, second)
			p.Start(0)
			for k, o := range tc.ops {
				if o.speed {
					p.SetSpeed(o.now, o.permille)
				} else if got := p.Due(o.now); got != o.want {
					t.Fatalf("op %d, at %d: %d due, want %d", k, o.now, got, o.want)
				}
			}
			if p.Next() != tc.next {
				t.Errorf("next at %d, want %d", p.Next(), tc.next)
			}
		})
	}
}

// TestPacerSpeedMinute paces a minute at 1.1 times 60 Hz: exactly 3,960 ticks, the next due at
// exactly a minute.
func TestPacerSpeedMinute(t *testing.T) {
	var p Pacer
	p.Configure(60, 1, second)
	p.SetSpeed(0, 1100)
	p.Start(0)
	ticks := 0
	for now := int64(0); now < 60*second; now += 1e6 {
		ticks += p.Due(now)
	}
	if ticks != 3960 || p.Next() != 60*second {
		t.Errorf("%d ticks, next at %d; want 3960, %d", ticks, p.Next(), 60*second)
	}
}

func TestPacerSpeedPanics(t *testing.T) {
	// At a million ticks a second, 1000‰ is a tick of 1000 ns; 1,000,001‰ would be under 1 ns.
	for _, tc := range []struct{ rate, permille int }{{60, -1}, {1_000_000, 1_000_001}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("rate %d at %d‰ did not panic", tc.rate, tc.permille)
				}
			}()
			var p Pacer
			p.Configure(tc.rate, 1, second)
			p.SetSpeed(0, tc.permille)
		}()
	}
	var fast Pacer
	fast.Configure(1_000_000, 1, second)
	fast.SetSpeed(0, 1_000_000) // A tick of 1 ns.
	var zero Pacer
	zero.SetSpeed(0, 2000)
	if zero.Due(second) != 0 || zero.Next() != math.MaxInt64 {
		t.Error("SetSpeed before Configure made ticks due")
	}
}
