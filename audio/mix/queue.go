package mix

import (
	"sync/atomic"

	"github.com/soypat/inductance/audio"
)

// maxLoads is how many loads may wait for the output's next read. A power of two.
const maxLoads = 4

// load is a sound on its way to the mixer. It belongs to the writer until lastLoad passes it, and
// to the reader until nextLoad does.
type load struct {
	at    uint32 // The commands before this position come first.
	id    audio.SoundID
	sound sound
}

// queue is a lock-free ring of commands with one writer and one reader, which may run at once.
// A few atomic operations write or drain a batch, however many commands it has. Loads go beside
// the commands, in a ring of their own, and take effect in order with them.
type queue struct {
	buf  []audio.Cmd   // The length is a power of two.
	head atomic.Uint32 // Commands read, modulo 2^32. Written by the reader.
	tail atomic.Uint32 // Commands written. Written by the writer.

	loads    [maxLoads]load
	nextLoad atomic.Uint32 // Loads carried out. Written by the reader.
	lastLoad atomic.Uint32 // Loads left. Written by the writer.
}

// write appends as many of cmds as fit and returns how many.
func (q *queue) write(cmds []audio.Cmd) int {
	tail := q.tail.Load()
	n := min(len(cmds), len(q.buf)-int(tail-q.head.Load()))
	at := int(tail) & (len(q.buf) - 1)
	c := copy(q.buf[at:], cmds[:n])
	copy(q.buf, cmds[c:n])
	q.tail.Store(tail + uint32(n))
	return n
}

// load leaves s for slot id, to be swapped in after the commands written so far. It returns false
// if too many wait.
func (q *queue) load(id audio.SoundID, s sound) bool {
	last := q.lastLoad.Load()
	if last-q.nextLoad.Load() == maxLoads {
		return false
	}
	q.loads[last%maxLoads] = load{at: q.tail.Load(), id: id, sound: s}
	q.lastLoad.Store(last + 1)
	return true
}

// loading reports whether a load waits.
func (q *queue) loading() bool { return q.lastLoad.Load() != q.nextLoad.Load() }

// drain applies what the queue holds to m, in order.
func (q *queue) drain(m *Mixer) {
	// A load is published before the commands written after it. Reading the commands' tail first
	// therefore never shows a command without the loads before it.
	head, tail := q.head.Load(), q.tail.Load()
	next, last := q.nextLoad.Load(), q.lastLoad.Load()
	for ; next != last; next++ {
		l := &q.loads[next%maxLoads]
		if l.at-head > tail-head {
			break // It comes after commands written since tail was read.
		}
		q.apply(m, head, l.at)
		head = l.at
		m.swap(l.id, l.sound)
		*l = load{} // Keeps no source from the garbage collector.
	}
	q.apply(m, head, tail)
	q.nextLoad.Store(next)
	q.head.Store(tail)
}

// apply applies the commands from head to tail to m.
func (q *queue) apply(m *Mixer, head, tail uint32) {
	if head == tail {
		return
	}
	at, n := int(head)&(len(q.buf)-1), int(tail-head)
	c := min(n, len(q.buf)-at)
	m.Apply(q.buf[at : at+c])
	m.Apply(q.buf[:n-c])
}

// finish carries out the loads that wait and drops the commands. Nobody may be draining.
func (q *queue) finish(m *Mixer) {
	next, last := q.nextLoad.Load(), q.lastLoad.Load()
	for ; next != last; next++ {
		l := &q.loads[next%maxLoads]
		m.swap(l.id, l.sound)
		*l = load{}
	}
	q.nextLoad.Store(next)
	q.head.Store(q.tail.Load())
}
