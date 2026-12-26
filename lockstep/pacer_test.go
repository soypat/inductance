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

func TestPacerDoesNotAllocate(t *testing.T) {
	var p Pacer
	p.Configure(60, 4, second)
	p.Start(0)
	now := int64(0)
	if n := testing.AllocsPerRun(200, func() {
		now += 7e6
		p.Due(now)
		p.Next()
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
