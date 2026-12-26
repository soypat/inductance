package lockstep

import (
	"math"

	"github.com/soypat/inductance"
)

// Pacer says how many ticks are due by a time, for a loop the host owns: the host's, which paces
// the game, and a loop that draws, which runs the ticks due before each frame. It never reads a
// clock, sleeps or starts a goroutine: times are nanoseconds on the caller's monotonic clock, as
// kui's are, and the loop waits until [Pacer.Next] its own way. Its memory is its own.
//
// Ticks are due at exact multiples of a second divided by the rate, so a rate that does not divide
// a second does not drift. The zero value gives no ticks: Configure it, then Start it.
type Pacer struct {
	next    int64 // When the next tick is due.
	step    int64 // A second divided by rate, in whole nanoseconds,
	rem     int64 // with the remainder carried in acc.
	acc     int64
	rate    int64
	burst   int   // The most ticks one Due gives, so that a loop that draws still draws.
	lag     int64 // More than this behind, the pacer starts again from now.
	dropped int64 // Ticks skipped by starting again.
}

// Configure sets rate ticks a second, at most burst ticks given by one Due, and lag, the most
// nanoseconds the pacer runs behind before it gives up the ticks it missed. It returns
// ErrConfig, and changes nothing, unless rate is 1 to a billion, burst at least 1, and lag at
// least one tick. No tick is due until Start.
func (p *Pacer) Configure(rate, burst int, lag int64) error {
	if rate < 1 || rate > 1e9 || burst < 1 || lag < 1e9/int64(rate) {
		return inductance.ErrConfig
	}
	*p = Pacer{next: math.MaxInt64, step: 1e9 / int64(rate), rem: 1e9 % int64(rate), rate: int64(rate), burst: burst, lag: lag}
	return nil
}

// Start makes the first tick due at now, and counts from there.
func (p *Pacer) Start(now int64) { p.next, p.acc = now, 0 }

// Due returns how many ticks are due by now, at most burst, and counts them as given. Ticks past
// burst stay due for the next call. When more than lag behind, it skips the ticks it missed,
// counts them, and starts again with a tick due at now: the machine slept, or a stall was too long
// to make up for.
func (p *Pacer) Due(now int64) int {
	if p.rate == 0 || now < p.next {
		return 0
	}
	if now-p.next > p.lag {
		p.dropped += (now - p.next) / p.step
		p.Start(now)
	}
	n := 0
	for ; n < p.burst && p.next <= now; n++ {
		p.next += p.step
		if p.acc += p.rem; p.acc >= p.rate {
			p.acc -= p.rate
			p.next++
		}
	}
	return n
}

// Next returns when the next tick is due, for the loop to wait until: with a timer, a sleep, or a
// microcontroller's wait for an interrupt. Before Configure and Start, it is the largest int64.
func (p *Pacer) Next() int64 {
	if p.rate == 0 {
		return math.MaxInt64
	}
	return p.next
}

// Dropped returns how many ticks were skipped by starting again.
func (p *Pacer) Dropped() int64 { return p.dropped }
