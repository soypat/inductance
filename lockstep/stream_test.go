package lockstep

import (
	"bytes"
	"errors"
	"testing"

	"github.com/soypat/inductance"
)

// streamOp is a step of a stream's life.
type streamOp struct {
	kind byte // 'p' put, 'o' open, 'c' close, 'r' read (Next and Done), 'n' Next alone, 's' Slowest.
	r    int
	seat inductance.Seat // put: to whom; open: as whom.
	id   byte            // put: the message's bytes; read: those wanted, or 0 for no message.
	size int             // put and read: its length.
	ok   bool            // put: accepted.
	held int             // Slowest: the bytes held.
	lost int             // put: Lost after it.
}

func sput(to inductance.Seat, id byte, size int, ok bool, lost int) streamOp {
	return streamOp{kind: 'p', seat: to, id: id, size: size, ok: ok, lost: lost}
}
func sopen(r int, seat inductance.Seat) streamOp { return streamOp{kind: 'o', r: r, seat: seat} }
func sclose(r int) streamOp                      { return streamOp{kind: 'c', r: r} }
func sread(r int, id byte, size int) streamOp    { return streamOp{kind: 'r', r: r, id: id, size: size} }
func snone(r int) streamOp                       { return streamOp{kind: 'r', r: r} }
func speek(r int, id byte, size int) streamOp    { return streamOp{kind: 'n', r: r, id: id, size: size} }
func sslow(r, held int) streamOp                 { return streamOp{kind: 's', r: r, held: held} }

func TestStream(t *testing.T) {
	const E = Everyone
	for _, tc := range []struct {
		name    string
		size    int // Bytes of the ring.
		readers int
		ops     []streamOp
	}{
		{"one reader, in order", 64, 1, []streamOp{
			sopen(0, E), snone(0), sput(E, 1, 5, true, 0), sput(E, 2, 8, true, 0), sread(0, 1, 5), sread(0, 2, 8), snone(0),
		}},
		{"a message for one seat", 64, 2, []streamOp{
			sopen(0, 0), sopen(1, 1), sput(1, 7, 3, true, 0), sput(E, 8, 3, true, 0),
			sread(0, 8, 3), snone(0), sread(1, 7, 3), sread(1, 8, 3), snone(1),
		}},
		{"a snapshot before the ticks after Open", 128, 2, []streamOp{
			sopen(0, 0), sput(E, 1, 4, true, 0), sopen(1, 1), sput(1, 2, 20, true, 0), sput(E, 3, 4, true, 0),
			sread(1, 2, 20), sread(1, 3, 4), snone(1), sread(0, 1, 4), sread(0, 3, 4), snone(0),
		}},
		{"Next alone does not pass", 64, 1, []streamOp{
			sopen(0, E), sput(E, 1, 5, true, 0), speek(0, 1, 5), speek(0, 1, 5), sread(0, 1, 5), snone(0),
		}},
		{"full refuses, and readers read on", 64, 2, []streamOp{
			sopen(0, E), sopen(1, E), sput(E, 1, 28, true, 0), sput(E, 2, 28, true, 0), sput(E, 3, 1, false, 1),
			sread(0, 1, 28), sread(0, 2, 28), snone(0), sslow(1, 64), sput(E, 3, 1, false, 2),
			sread(1, 1, 28), sput(E, 3, 1, true, 2), sread(1, 2, 28), sread(1, 3, 1), sread(0, 3, 1),
		}},
		{"Close frees room", 64, 2, []streamOp{
			sopen(0, E), sopen(1, E), sput(E, 1, 60, true, 0), sread(0, 1, 60), sput(E, 2, 1, false, 1),
			sclose(1), sslow(0, 0), sput(E, 2, 1, true, 1), snone(1), sread(0, 2, 1),
		}},
		{"a message that does not fit before the end starts again at 0", 64, 2, []streamOp{
			sopen(0, E), sopen(1, E), sput(E, 1, 20, true, 0), sput(E, 2, 20, true, 0), sread(0, 1, 20), sread(1, 1, 20),
			sput(E, 3, 20, true, 0), sslow(0, 24+16+24), sread(0, 2, 20), sread(0, 3, 20), sread(1, 2, 20), sread(1, 3, 20), snone(0), snone(1),
		}},
		{"with nothing held, a message as large as the ring fits", 64, 1, []streamOp{
			sopen(0, E), sput(E, 1, 4, true, 0), sread(0, 1, 4), sput(E, 2, 60, true, 0), sread(0, 2, 60), snone(0),
		}},
		{"too large or empty is refused", 64, 1, []streamOp{
			sopen(0, E), sput(E, 1, 61, false, 1), sput(E, 1, 0, false, 2), snone(0),
		}},
		{"a closed reader reads nothing, and opens on what comes next", 64, 1, []streamOp{
			sopen(0, E), sput(E, 1, 4, true, 0), sclose(0), snone(0), sslow(-1, 0), sput(E, 2, 4, true, 0), sopen(0, E), snone(0), sput(E, 3, 4, true, 0), sread(0, 3, 4),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Stream
			if err := s.Reset(make([]byte, tc.size), make([]StreamReader, tc.readers)); err != nil {
				t.Fatal(err)
			}
			for k, op := range tc.ops {
				switch op.kind {
				case 'p':
					if ok := s.Put(op.seat, bytes.Repeat([]byte{op.id}, op.size)); ok != op.ok || s.Lost() != op.lost {
						t.Fatalf("step %d: put %v, %d lost; want %v, %d", k, ok, s.Lost(), op.ok, op.lost)
					}
				case 'o':
					s.Open(op.r, op.seat)
				case 'c':
					s.Close(op.r)
				case 'r', 'n':
					got := s.Next(op.r)
					if want := bytes.Repeat([]byte{op.id}, op.size); !bytes.Equal(got, want) || (got == nil) != (op.id == 0) {
						t.Fatalf("step %d: reader %d read %v, want %v", k, op.r, got, want)
					}
					if op.kind == 'r' {
						s.Done(op.r)
					}
				case 's':
					if r, held := s.Slowest(); r != op.r || held != op.held {
						t.Fatalf("step %d: slowest %d holding %d, want %d holding %d", k, r, held, op.r, op.held)
					}
				}
			}
		})
	}
}

func TestStreamReset(t *testing.T) {
	for _, tc := range []struct {
		size, readers int
	}{{64, 0}, {64, 256}, {63, 1}} {
		s := Stream{lost: 7}
		if err := s.Reset(make([]byte, tc.size), make([]StreamReader, tc.readers)); !errors.Is(err, inductance.ErrConfig) || s.lost != 7 {
			t.Errorf("%d bytes, %d readers: %v, and the stream changed", tc.size, tc.readers, err)
		}
	}
	var zero Stream
	if zero.Put(Everyone, []byte{1}) || zero.Lost() != 1 {
		t.Error("the zero value took a message")
	}
	zero.Done(0)
	if zero.Next(0) != nil {
		t.Error("the zero value gave a message")
	}
	if r, held := zero.Slowest(); r != -1 || held != 0 {
		t.Errorf("the zero value's slowest is %d holding %d", r, held)
	}
	var s Stream
	readers := []StreamReader{{open: true}}
	s.Reset(make([]byte, 64), readers)
	if s.Next(0) != nil || readers[0].open {
		t.Error("Reset left a reader open")
	}
}

// FuzzStream checks a stream against a model on any sequence of puts, reads, opens and closes: each
// reader reads, in order and byte for byte, the messages for it put since it opened; and with
// nothing held, any message that fits the ring is taken.
func FuzzStream(f *testing.F) {
	f.Add(uint8(0), []byte{3, 0, 255, 3, 1, 1, 0, 255, 10, 0, 1, 50, 1, 0, 2, 1})
	f.Add(uint8(3), []byte{3, 0, 0, 3, 2, 255, 0, 2, 60, 0, 255, 60, 0, 0, 30, 1, 0, 1, 2, 4, 1, 0, 255, 5})
	f.Fuzz(func(t *testing.T, size uint8, script []byte) {
		const readers = 3
		type msg struct {
			to   inductance.Seat
			data []byte
		}
		type reader struct {
			open bool
			seat inductance.Seat
			at   int // Index in msgs.
		}
		var (
			s     Stream
			msgs  []msg
			model [readers]reader
			count byte
		)
		n := 64 + 4*int(size%64)
		s.Reset(make([]byte, n), make([]StreamReader, readers))
		// next is the model's Next: it moves r past others' messages.
		next := func(r *reader) []byte {
			for r.open && r.at < len(msgs) {
				if m := msgs[r.at]; m.to == Everyone || m.to == r.seat {
					return m.data
				}
				r.at++
			}
			return nil
		}
		for len(script) >= 3 {
			op, a, b := script[0], script[1], script[2]
			script = script[3:]
			r := int(a) % readers
			switch op % 5 {
			case 0:
				to := inductance.Seat(a)
				if a >= readers && a != 255 {
					to = Everyone
				}
				data := make([]byte, int(b)%(n+8))
				for i := range data {
					data[i] = count + byte(i)
				}
				count++
				empty := true
				for i := range model {
					empty = empty && (!model[i].open || model[i].at == len(msgs))
				}
				ok := s.Put(to, data)
				if !ok && empty && len(data) > 0 && streamHead+(len(data)+3)&^3 <= n {
					t.Fatalf("with nothing held, a message of %d bytes in a ring of %d refused", len(data), n)
				}
				if ok {
					msgs = append(msgs, msg{to, data})
				}
			case 1, 2:
				got, want := s.Next(r), next(&model[r])
				if !bytes.Equal(got, want) || (got == nil) != (want == nil) {
					t.Fatalf("reader %d read %v, the model %v", r, got, want)
				}
				if op%5 == 1 && want != nil {
					s.Done(r)
					model[r].at++
				}
			case 3:
				s.Open(r, inductance.Seat(b%readers))
				model[r] = reader{open: true, seat: inductance.Seat(b % readers), at: len(msgs)}
			case 4:
				s.Close(r)
				model[r].open = false
			}
		}
	})
}

func TestStreamDoesNotAllocate(t *testing.T) {
	const readers = 8
	var s Stream
	s.Reset(make([]byte, 4096), make([]StreamReader, readers))
	for r := range readers {
		s.Open(r, inductance.Seat(r))
	}
	tick := make([]byte, 50)
	if n := testing.AllocsPerRun(200, func() {
		s.Put(Everyone, tick)
		s.Put(3, tick[:7])
		for r := range readers {
			for s.Next(r) != nil {
				s.Done(r)
			}
		}
	}); n != 0 {
		t.Errorf("%v allocations a tick", n)
	}
}

// BenchmarkStream puts a 50-byte tick for 8 readers and has each read it.
func BenchmarkStream(b *testing.B) {
	const readers = 8
	var s Stream
	s.Reset(make([]byte, 1<<16), make([]StreamReader, readers))
	for r := range readers {
		s.Open(r, inductance.Seat(r))
	}
	tick := make([]byte, 50)
	for b.Loop() {
		s.Put(Everyone, tick)
		for r := range readers {
			s.Next(r)
			s.Done(r)
		}
	}
}
