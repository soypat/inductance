package lockstep

import (
	"math/bits"

	"github.com/soypat/inductance"
)

// MaxInbox is the most controls an [Inbox] holds: one bit each of a uint64.
const MaxInbox = 64

// Inbox is one seat's controls at the host, waiting for the ticks that take them. Each control
// carries the number its seat gave it, and sits at that number's place in a ring the caller owns:
// so a repeat is ignored, a late control fills its gap, and a lost one is skipped. Numbers compare
// serially, as uint16 differences: one more than 32767 ahead of the oldest place counts as old.
//
// Inbox knows nothing about what a control is: what to do with a backlog or a silence, such as
// folding the oldest together or letting go of buttons, is the game's. It is not safe for
// concurrent use: the host calls Put from its receiving code and Pop from its tick, under one lock
// if those run on different goroutines. The zero value holds nothing and drops every control it
// is given.
type Inbox[C any] struct {
	buf     []C    // The ring, the caller's: 1 to MaxInbox controls.
	head    int    // Index in buf of the place numbered floor.
	mask    uint64 // Bit i: the control numbered floor+i is waiting.
	floor   uint16 // Number of the oldest place in the window.
	taken   uint16 // Number of the newest control popped: the ack.
	started bool   // A control came since Reset, so the numbers mean something.
	dropped int    // Controls that never reached a tick: pushed out by newer ones, or given without a ring.
}

// Reset empties the inbox into buf, which the caller owns and which holds the most controls that
// wait, and forgets the numbers: call it for a new peer in the seat. It returns ErrConfig, and
// changes nothing, unless buf holds 1 to MaxInbox controls.
func (b *Inbox[C]) Reset(buf []C) error {
	if len(buf) == 0 || len(buf) > MaxInbox {
		return inductance.ErrConfig
	}
	*b = Inbox[C]{buf: buf}
	return nil
}

// Put adds the controls cs, numbered seq, seq+1 and on. The first number after Reset starts the
// window. A control older than the window, or one already waiting, is ignored. A control past the
// window moves it on, and the oldest that waited are dropped and counted.
func (b *Inbox[C]) Put(seq uint16, cs []C) {
	n := len(b.buf)
	if n == 0 {
		b.dropped += len(cs)
		return
	}
	if !b.started && len(cs) > 0 {
		b.started = true
		b.floor, b.taken = seq, seq-1
	}
	for i := range cs {
		d := int(int16(seq + uint16(i) - b.floor))
		if d < 0 {
			continue // Taken, skipped or dropped already.
		}
		if d >= n {
			k := d - n + 1
			b.dropped += bits.OnesCount64(b.mask & (uint64(1)<<k - 1)) // A shift of 64 or more gives 0, and all ones.
			b.mask >>= k
			b.floor += uint16(k)
			b.head = (b.head + k) % n
			d = n - 1
		}
		if bit := uint64(1) << d; b.mask&bit == 0 {
			b.buf[(b.head+d)%n] = cs[i]
			b.mask |= bit
		}
	}
}

// Pop returns the oldest control waiting, for the tick at hand, or ok false if none waits.
// Numbers that never came before it are skipped for good.
func (b *Inbox[C]) Pop() (c C, ok bool) {
	if b.mask == 0 {
		return c, false
	}
	i := bits.TrailingZeros64(b.mask)
	c = b.buf[(b.head+i)%len(b.buf)]
	b.mask >>= i + 1
	b.floor += uint16(i + 1)
	b.head = (b.head + i + 1) % len(b.buf)
	b.taken = b.floor - 1
	return c, true
}

// Len returns how many controls wait.
func (b *Inbox[C]) Len() int { return bits.OnesCount64(b.mask) }

// Ack returns the number of the newest control popped, and how many wait: what the host tells the
// seat with each tick, so that it reconciles its prediction against seq and paces its sending by
// waiting. Before any pop, seq is one before the first number put, and 0 before any put.
func (b *Inbox[C]) Ack() (seq uint16, waiting int) { return b.taken, b.Len() }

// Dropped returns how many controls never reached a tick: pushed out of a full window by newer
// ones, or given to an inbox without a ring. A peer that floods drops its own.
func (b *Inbox[C]) Dropped() int { return b.dropped }
