package lockstep

import (
	"errors"
	"testing"

	"github.com/soypat/inductance"
)

func TestPending(t *testing.T) {
	type op struct {
		kind byte   // 'p' push, 'a' ack, 'c' clear, 'k' check.
		v    int    // push: the control.
		seq  uint16 // push: the number wanted; ack: the number acked; check: Seq(0).
		held []int  // check: the controls held, oldest first.
		lost int    // check: Lost.
	}
	push := func(v int, seq uint16) op { return op{kind: 'p', v: v, seq: seq} }
	ack := func(seq uint16) op { return op{kind: 'a', seq: seq} }
	check := func(seq uint16, lost int, held ...int) op { return op{kind: 'k', seq: seq, held: held, lost: lost} }
	for _, tc := range []struct {
		name  string
		size  int
		skips int // Controls pushed and acked first.
		ops   []op
	}{
		{"numbered from 1", 8, 0, []op{check(1, 0), push(10, 1), push(11, 2), push(12, 3), check(1, 0, 10, 11, 12)}},
		{"an ack forgets up to its number", 8, 0, []op{push(10, 1), push(11, 2), push(12, 3), ack(2), check(3, 0, 12), ack(3), check(4, 0)}},
		{"an older ack forgets nothing", 8, 0, []op{push(10, 1), push(11, 2), ack(2), ack(1), ack(0), check(3, 0)}},
		{"an ack past the newest forgets all, and numbering goes on", 8, 0, []op{push(10, 1), push(11, 2), ack(40), check(3, 0), push(12, 3)}},
		{"full forgets the oldest", 2, 0, []op{push(10, 1), push(11, 2), push(12, 3), check(2, 1, 11, 12), ack(2), check(3, 1, 12)}},
		{"Clear keeps the numbering", 8, 0, []op{push(10, 1), push(11, 2), {kind: 'c'}, check(3, 0), push(12, 3), check(3, 0, 12)}},
		{"numbers wrap", 4, 65533, []op{
			push(10, 65534), push(11, 65535), push(12, 0), push(13, 1), check(65534, 0, 10, 11, 12, 13),
			ack(65535), check(0, 0, 12, 13), ack(0), check(1, 0, 13), ack(65530), check(1, 0, 13), ack(1), check(2, 0),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p Pending[int]
			if err := p.Reset(make([]int, tc.size)); err != nil {
				t.Fatal(err)
			}
			for range tc.skips {
				p.Ack(p.Push(0))
			}
			for k, o := range tc.ops {
				switch o.kind {
				case 'p':
					if seq := p.Push(o.v); seq != o.seq {
						t.Fatalf("step %d: pushed as %d, want %d", k, seq, o.seq)
					}
				case 'a':
					p.Ack(o.seq)
				case 'c':
					p.Clear()
				case 'k':
					if p.Len() != len(o.held) || p.Seq(0) != o.seq || p.Lost() != o.lost {
						t.Fatalf("step %d: %d held from %d, %d lost; want %d from %d, %d", k, p.Len(), p.Seq(0), p.Lost(), len(o.held), o.seq, o.lost)
					}
					for i, v := range o.held {
						if p.At(i) != v || p.Seq(i) != o.seq+uint16(i) {
							t.Fatalf("step %d: control %d is %d numbered %d, want %d numbered %d", k, i, p.At(i), p.Seq(i), v, o.seq+uint16(i))
						}
					}
				}
			}
		})
	}
}

func TestPendingReset(t *testing.T) {
	for _, n := range []int{0, MaxInbox + 1} {
		p := Pending[int]{lost: 7}
		if err := p.Reset(make([]int, n)); !errors.Is(err, inductance.ErrConfig) || p.lost != 7 {
			t.Errorf("%d controls: %v, and Pending changed", n, err)
		}
	}
	var zero Pending[int]
	if a, b := zero.Push(1), zero.Push(2); a != 0 || b != 1 || zero.Len() != 0 || zero.Lost() != 2 {
		t.Errorf("the zero value: numbers %d, %d, %d held, %d lost", a, b, zero.Len(), zero.Lost())
	}
	zero.Ack(1)
	defer func() {
		if recover() == nil {
			t.Error("At past Len did not panic")
		}
	}()
	zero.At(0)
}

func TestPendingDoesNotAllocate(t *testing.T) {
	var p Pending[ctl]
	p.Reset(make([]ctl, 64))
	if n := testing.AllocsPerRun(200, func() {
		a := p.Push(ctl{})
		p.Push(ctl{})
		p.Ack(a)
		p.At(0)
	}); n != 0 {
		t.Errorf("%v allocations a frame", n)
	}
}

// BenchmarkPending pushes a control and acks one, with 7 waiting: a peer's frame at 100 ms.
func BenchmarkPending(b *testing.B) {
	var p Pending[ctl]
	p.Reset(make([]ctl, 64))
	for range 7 {
		p.Push(ctl{})
	}
	for b.Loop() {
		p.Ack(p.Seq(0))
		p.Push(ctl{})
	}
}
