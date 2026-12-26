package lockstep

import "github.com/soypat/inductance"

// Pending is the controls a peer has sent that the host has not taken yet, oldest first, numbered
// from 1 as the host's [Inbox] numbers them: the peer's prediction replays them on each state the
// host confirms, and a lossy transport sends them again until acked. It knows nothing about what
// a control is. Its ring is the caller's. The zero value keeps nothing: it numbers each control
// from 0 and counts it lost.
type Pending[C any] struct {
	buf   []C    // The ring, the caller's: 1 to MaxInbox controls.
	head  int    // Index in buf of the oldest.
	n     int    // Controls held.
	first uint16 // Number of the oldest held, or of the next pushed when none is.
	lost  int    // Pushed out by newer ones when full.
}

// Reset empties p into buf, which the caller owns, and numbers the next control 1. It returns
// ErrConfig, and changes nothing, unless buf holds 1 to MaxInbox controls: the host holds no more
// than that waiting.
func (p *Pending[C]) Reset(buf []C) error {
	if len(buf) == 0 || len(buf) > MaxInbox {
		return inductance.ErrConfig
	}
	*p = Pending[C]{buf: buf, first: 1}
	return nil
}

// Clear forgets every control, and the numbering goes on: for a new snapshot, after which the
// host takes only what is sent next.
func (p *Pending[C]) Clear() {
	p.first += uint16(p.n)
	p.head, p.n = 0, 0
}

// Push keeps c and returns its number. When full, the oldest is forgotten and counted: the host
// would have dropped it too.
func (p *Pending[C]) Push(c C) uint16 {
	if len(p.buf) == 0 {
		p.lost++
		p.first++
		return p.first - 1
	}
	if p.n == len(p.buf) {
		p.head = (p.head + 1) % len(p.buf)
		p.first++
		p.n--
		p.lost++
	}
	p.buf[(p.head+p.n)%len(p.buf)] = c
	p.n++
	return p.first + uint16(p.n-1)
}

// Ack forgets the controls numbered seq and before, compared serially: seq is the number the
// host's Inbox.Ack gave. An older number forgets nothing; one past the newest forgets them all.
func (p *Pending[C]) Ack(seq uint16) {
	k := min(int(int16(seq-p.first))+1, p.n)
	if k <= 0 {
		return
	}
	p.head = (p.head + k) % len(p.buf)
	p.first += uint16(k)
	p.n -= k
}

// Len returns how many controls are held.
func (p *Pending[C]) Len() int { return p.n }

// At returns the i-th oldest control held: to replay on a confirmed state, and to send. It panics
// unless 0 ≤ i < Len.
func (p *Pending[C]) At(i int) C {
	if uint(i) >= uint(p.n) {
		panic("lockstep: Pending.At out of range")
	}
	return p.buf[(p.head+i)%len(p.buf)]
}

// Seq returns the number of the i-th oldest control: Seq(0) is where a message of controls starts.
func (p *Pending[C]) Seq(i int) uint16 { return p.first + uint16(i) }

// Lost returns how many controls were forgotten before the host acked them.
func (p *Pending[C]) Lost() int { return p.lost }
