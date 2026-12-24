package demo

import (
	"testing"
	"time"
)

// TestCatchUp checks that a Step runs every tick due up to the catch-up cap, drops and counts
// the rest, and then keeps time from where it stopped.
func TestCatchUp(t *testing.T) {
	const tick = time.Duration(tickNS)
	tests := []struct {
		name           string
		after          time.Duration // Since the first Step.
		ticks, dropped int
	}{
		{"no tick due", tick / 2, 0, 0},
		{"one tick due", tick, 1, 0},
		{"as many as the cap", maxCatchUp * tick, maxCatchUp, 0},
		{"a stall of ten seconds", 10 * time.Second, maxCatchUp, 10*tickRate - maxCatchUp},
	}
	for _, tt := range tests {
		var d Demo
		if err := d.Configure(Config{Width: 32, Height: 18, Workers: 2, Grid: 2}); err != nil {
			t.Fatal(err)
		}
		step := func(now time.Duration) Stats {
			if err := d.Step(int64(now)); err != nil {
				t.Fatal(err)
			}
			return d.TakeStats()
		}
		step(0)
		if s := step(tt.after); s.Ticks != tt.ticks || s.TicksDropped != tt.dropped {
			t.Errorf("%s: ran %d ticks and dropped %d, want %d and %d", tt.name, s.Ticks, s.TicksDropped, tt.ticks, tt.dropped)
		}
		if s := step(tt.after + tick); s.Ticks != 1 || s.TicksDropped != 0 {
			t.Errorf("%s, a tick later: ran %d ticks and dropped %d, want 1 and 0", tt.name, s.Ticks, s.TicksDropped)
		}
		d.Close()
	}
}
