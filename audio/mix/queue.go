package mix

import (
	"sync/atomic"

	"github.com/soypat/inductance/audio"
)

// queue is a lock-free ring of commands with one writer and one reader, which may run at once.
// Writing or draining a batch costs two atomic operations, however many commands it has.
type queue struct {
	buf  []audio.Cmd   // The length is a power of two.
	head atomic.Uint32 // Commands read, modulo 2^32. Written by the reader.
	tail atomic.Uint32 // Commands written. Written by the writer.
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

// drain applies what the queue holds to m.
func (q *queue) drain(m *Mixer) {
	head, tail := q.head.Load(), q.tail.Load()
	if head == tail {
		return
	}
	at, n := int(head)&(len(q.buf)-1), int(tail-head)
	c := min(n, len(q.buf)-at)
	m.Apply(q.buf[at : at+c])
	m.Apply(q.buf[:n-c])
	q.head.Store(tail)
}
