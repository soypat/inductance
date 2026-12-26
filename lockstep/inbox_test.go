package lockstep

import (
	"errors"
	"strconv"
	"testing"

	"github.com/soypat/inductance"
)

// inboxOp is a step of an inbox's life: a put of n controls numbered from seq, a pop, or a look at
// its ack.
type inboxOp struct {
	kind    byte   // 'u' put, 'o' pop, 'a' ack.
	seq     uint16 // put: the first number; ack: the number acked.
	n       int    // put: how many; ack: how many wait.
	tag     int    // put: marks the controls of this put; pop: the control wanted, or -1 for none.
	dropped int    // ack: how many were dropped.
}

// control is what a put with tag gives for number seq, so that a pop tells which put it came from.
func control(seq uint16, tag int) int { return int(seq)<<4 | tag }

func put(seq uint16, n, tag int) inboxOp { return inboxOp{kind: 'u', seq: seq, n: n, tag: tag} }
func pop(seq uint16, tag int) inboxOp    { return inboxOp{kind: 'o', tag: control(seq, tag)} }
func popNone() inboxOp                   { return inboxOp{kind: 'o', tag: -1} }
func ack(seq uint16, waiting, dropped int) inboxOp {
	return inboxOp{kind: 'a', seq: seq, n: waiting, dropped: dropped}
}

func TestInbox(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int // 0 for the zero value.
		ops  []inboxOp
	}{
		{"in order", 8, []inboxOp{
			put(1, 3, 1), ack(0, 3, 0), pop(1, 1), pop(2, 1), ack(2, 1, 0), pop(3, 1), popNone(), ack(3, 0, 0),
		}},
		{"a repeat overlapping what waits", 8, []inboxOp{
			put(1, 3, 1), put(2, 3, 2), ack(0, 4, 0), pop(1, 1), pop(2, 1), pop(3, 1), pop(4, 2), popNone(), ack(4, 0, 0),
		}},
		{"a late control fills its gap", 8, []inboxOp{
			put(1, 1, 1), put(3, 1, 2), put(2, 1, 3), pop(1, 1), pop(2, 3), pop(3, 2), ack(3, 0, 0),
		}},
		{"a gap is skipped for good", 8, []inboxOp{
			put(1, 1, 1), put(4, 1, 2), pop(1, 1), pop(4, 2), ack(4, 0, 0), put(2, 2, 3), popNone(), put(5, 1, 4), pop(5, 4), ack(5, 0, 0),
		}},
		{"older than popped is ignored", 8, []inboxOp{
			put(5, 2, 1), pop(5, 1), put(5, 1, 2), ack(5, 1, 0), pop(6, 1), popNone(), ack(6, 0, 0),
		}},
		{"a full window drops the oldest", 4, []inboxOp{
			put(1, 6, 1), ack(0, 4, 2), pop(3, 1), pop(4, 1), pop(5, 1), pop(6, 1), popNone(), ack(6, 0, 2),
		}},
		{"popping makes room", 4, []inboxOp{
			put(1, 4, 1), pop(1, 1), put(5, 1, 2), ack(1, 4, 0), pop(2, 1), pop(3, 1), pop(4, 1), pop(5, 2), ack(5, 0, 0),
		}},
		{"a jump far ahead drops what waits", 4, []inboxOp{
			put(1, 3, 1), put(1000, 1, 2), ack(0, 1, 3), pop(1000, 2), ack(1000, 0, 3),
		}},
		{"a jump past the whole window", 64, []inboxOp{
			put(1, 64, 1), put(500, 2, 2), ack(0, 2, 64), pop(500, 2), pop(501, 2), popNone(),
		}},
		{"numbers wrap", 8, []inboxOp{
			put(65534, 4, 1), pop(65534, 1), pop(65535, 1), ack(65535, 2, 0), pop(0, 1), pop(1, 1), ack(1, 0, 0),
		}},
		{"more than half the numbers ahead is old", 8, []inboxOp{
			put(10, 1, 1), put(10+32768, 1, 2), ack(9, 1, 0), pop(10, 1), popNone(),
		}},
		{"the first put starts the numbers", 8, []inboxOp{
			ack(0, 0, 0), put(500, 2, 1), ack(499, 2, 0), put(498, 1, 2), ack(499, 2, 0), pop(500, 1),
		}},
		{"a put of nothing starts nothing", 8, []inboxOp{
			put(9, 0, 1), put(3, 1, 2), ack(2, 1, 0), pop(3, 2),
		}},
		{"the zero value drops everything", 0, []inboxOp{
			put(1, 3, 1), popNone(), ack(0, 0, 3),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b Inbox[int]
			if tc.size > 0 {
				if err := b.Reset(make([]int, tc.size)); err != nil {
					t.Fatal(err)
				}
			}
			var cs [64]int
			for k, op := range tc.ops {
				switch op.kind {
				case 'u':
					for i := range op.n {
						cs[i] = control(op.seq+uint16(i), op.tag)
					}
					b.Put(op.seq, cs[:op.n])
				case 'o':
					c, ok := b.Pop()
					if want := op.tag; ok != (want >= 0) || ok && c != want {
						t.Fatalf("step %d: popped %d (%v), want %d", k, c, ok, want)
					}
				case 'a':
					seq, waiting := b.Ack()
					if seq != op.seq || waiting != op.n || b.Dropped() != op.dropped || b.Len() != waiting {
						t.Fatalf("step %d: ack %d, %d waiting (len %d), %d dropped; want %d, %d, %d", k, seq, waiting, b.Len(), b.Dropped(), op.seq, op.n, op.dropped)
					}
				}
			}
		})
	}
}

func TestInboxReset(t *testing.T) {
	for _, n := range []int{0, MaxInbox + 1} {
		b := Inbox[int]{dropped: 7}
		if err := b.Reset(make([]int, n)); !errors.Is(err, inductance.ErrConfig) || b.dropped != 7 {
			t.Errorf("%d controls: %v, and the inbox changed", n, err)
		}
	}
	var b Inbox[int]
	b.Reset(make([]int, 2))
	b.Put(1, []int{1, 2, 3})
	b.Reset(make([]int, 2))
	if seq, waiting := b.Ack(); seq != 0 || waiting != 0 || b.Dropped() != 0 {
		t.Errorf("after Reset: ack %d, %d waiting, %d dropped", seq, waiting, b.Dropped())
	}
}

// inboxModel is the reference an Inbox is checked against: the same rules, kept in a sorted slice.
type inboxModel struct {
	size    int
	waiting []int // Numbers waiting, oldest first; a control is its number.
	floor   uint16
	taken   uint16
	started bool
	dropped int
}

func (m *inboxModel) at(seq uint16) int { return int(int16(seq - m.floor)) }

func (m *inboxModel) put(seq uint16, n int) {
	if !m.started && n > 0 {
		m.started, m.floor, m.taken = true, seq, seq-1
	}
	for i := range n {
		s := seq + uint16(i)
		d := m.at(s)
		if d < 0 {
			continue
		}
		if d >= m.size {
			m.floor += uint16(d - m.size + 1)
			for len(m.waiting) > 0 && m.at(uint16(m.waiting[0])) < 0 {
				m.waiting, m.dropped = m.waiting[1:], m.dropped+1
			}
		}
		k := 0
		for k < len(m.waiting) && m.at(uint16(m.waiting[k])) < m.at(s) {
			k++
		}
		if k == len(m.waiting) || uint16(m.waiting[k]) != s {
			m.waiting = append(m.waiting[:k], append([]int{int(s)}, m.waiting[k:]...)...)
		}
	}
}

func (m *inboxModel) pop() (int, bool) {
	if len(m.waiting) == 0 {
		return 0, false
	}
	s := m.waiting[0]
	m.waiting = m.waiting[1:]
	m.taken = uint16(s)
	m.floor = m.taken + 1
	return s, true
}

// FuzzInbox checks an inbox against the model on any sequence of puts, repeats, jumps and pops.
func FuzzInbox(f *testing.F) {
	f.Add(uint8(8), []byte{0, 1, 3, 1, 1, 0, 200, 2, 1, 1, 1})
	f.Add(uint8(4), []byte{0, 255, 255, 5, 1, 0, 2, 9, 1, 1, 1, 1, 1})
	f.Add(uint8(64), []byte{0, 10, 0, 64, 0, 128, 0, 3, 1})
	f.Fuzz(func(t *testing.T, size uint8, script []byte) {
		n := int(size)%MaxInbox + 1
		var b Inbox[int]
		b.Reset(make([]int, n))
		m := inboxModel{size: n}
		var cs [16]int
		base := uint16(0)
		for len(script) > 0 {
			op := script[0]
			script = script[1:]
			if op&1 == 1 {
				c, ok := b.Pop()
				mc, mok := m.pop()
				if ok != mok || c != mc {
					t.Fatalf("popped %d (%v), the model %d (%v)", c, ok, mc, mok)
				}
			} else if len(script) >= 2 {
				// A put near the last base, back or ahead, or a jump of the base itself.
				count := int(op>>1) % len(cs)
				off := uint16(int8(script[0]))
				if script[1]&0x80 != 0 {
					base += uint16(script[1]) << 8
				}
				script = script[2:]
				seq := base + off
				for i := range count {
					cs[i] = int(seq + uint16(i))
				}
				b.Put(seq, cs[:count])
				m.put(seq, count)
				base = seq
			}
			seq, waiting := b.Ack()
			if seq != m.taken || waiting != len(m.waiting) || b.Dropped() != m.dropped {
				t.Fatalf("ack %d, %d waiting, %d dropped; the model %d, %d, %d", seq, waiting, b.Dropped(), m.taken, len(m.waiting), m.dropped)
			}
		}
	})
}

func TestInboxDoesNotAllocate(t *testing.T) {
	var b Inbox[ctl]
	b.Reset(make([]ctl, 32))
	cs := make([]ctl, 3)
	seq := uint16(0)
	if n := testing.AllocsPerRun(200, func() {
		b.Put(seq, cs)
		seq += 2 // One of three repeats.
		b.Pop()
		b.Pop()
		b.Ack()
	}); n != 0 {
		t.Errorf("%v allocations a tick", n)
	}
}

// BenchmarkInbox puts and pops one control a tick, with depth controls waiting.
func BenchmarkInbox(b *testing.B) {
	for _, depth := range []int{1, 5, 32} {
		b.Run(strconv.Itoa(depth), func(b *testing.B) {
			var in Inbox[ctl]
			in.Reset(make([]ctl, 32))
			cs := make([]ctl, 1)
			seq := uint16(0)
			for range depth - 1 {
				in.Put(seq, cs)
				seq++
			}
			for b.Loop() {
				in.Put(seq, cs)
				seq++
				in.Pop()
			}
		})
	}
}
