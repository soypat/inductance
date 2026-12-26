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
// Ticks are due at exact multiples of a second divided by the rate and the speed, so a rate that
// does not divide a second does not drift. The zero value gives no ticks: Configure it, then
// Start it.
type Pacer struct {
	next    int64 // When the next tick is due.
	step    int64 // A tick, 1e12/den, in whole nanoseconds,
	rem     int64 // with the remainder carried in acc.
	acc     int64
	den     int64 // rate × speed.
	rate    int64
	speed   int64 // Permille of rate; 0 is paused, or not configured.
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
	*p = Pacer{next: math.MaxInt64, rate: int64(rate), burst: burst, lag: lag}
	p.setSpeed(1000)
	return nil
}

// SetSpeed makes ticks come permille/1000 as often from now on: 1100 drains a backlog 10% faster,
// and 0 pauses. The tick due next keeps its time; after a pause it is due at now. Before Configure
// it does nothing. It panics if permille is negative, or so large that a tick would be shorter than
// a nanosecond.
func (p *Pacer) SetSpeed(now int64, permille int) {
	if permille < 0 || int64(permille) > 1e12/max(p.rate, 1) {
		panic("lockstep: Pacer speed must be 0 or more, and a tick at least a nanosecond")
	}
	if p.rate == 0 {
		return
	}
	if p.speed == 0 && permille != 0 {
		p.next = now
	}
	p.setSpeed(int64(permille))
}

func (p *Pacer) setSpeed(permille int64) {
	p.speed, p.acc = permille, 0
	if permille != 0 {
		p.den = p.rate * permille
		p.step, p.rem = 1e12/p.den, 1e12%p.den
	}
}

// Start makes the first tick due at now, and counts from there. Call it again when ticks stopped
// coming and must not be made up: a peer's playback does so when it had nothing to play.
func (p *Pacer) Start(now int64) { p.next, p.acc = now, 0 }

// Due returns how many ticks are due by now, at most burst, and counts them as given. Ticks past
// burst stay due for the next call. When more than lag behind, it skips the ticks it missed,
// counts them, and starts again with a tick due at now: the machine slept, or a stall was too long
// to make up for.
func (p *Pacer) Due(now int64) int {
	if p.speed == 0 || now < p.next {
		return 0
	}
	if now-p.next > p.lag {
		p.dropped += (now - p.next) / p.step
		p.Start(now)
	}
	n := 0
	for ; n < p.burst && p.next <= now; n++ {
		p.next += p.step
		if p.acc += p.rem; p.acc >= p.den {
			p.acc -= p.den
			p.next++
		}
	}
	return n
}

// Next returns when the next tick is due, for the loop to wait until: with a timer, a sleep, or a
// microcontroller's wait for an interrupt. Before Configure and Start, and while paused, it is the
// largest int64.
func (p *Pacer) Next() int64 {
	if p.speed == 0 {
		return math.MaxInt64
	}
	return p.next
}

// Alpha returns how far now is from the tick last given toward the next one due, from 0 to 1:
// what a view interpolates between two states by. It is 1 when a tick is due and not yet given,
// and before Start and while paused, so the newest state is drawn.
func (p *Pacer) Alpha(now int64) float32 {
	if p.speed == 0 || p.next == math.MaxInt64 {
		return 1
	}
	d := p.next - now
	switch {
	case d <= 0:
		return 1
	case d >= p.step:
		return 0
	}
	return 1 - float32(d)/float32(p.step)
}

// Dropped returns how many ticks were skipped by starting again.
func (p *Pacer) Dropped() int64 { return p.dropped }
