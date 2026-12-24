package lockstep

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	"github.com/soypat/inductance"
)

var testHeader = Header{Game: 7, Content: 0xc0ffee, Seed: 1<<40 + 3, Size: 8}

// sample logs a little of everything, draining the log at drainAt records, and returns the
// records it logged and the bytes, in one piece.
func sample(t testing.TB, drainAt int) (want []Record, logged []byte) {
	state := []uint32{0xdead, 0xbeef}
	var l Log
	if err := l.Configure(make([]byte, 0, 512), testHeader); err != nil {
		t.Fatal(err)
	}
	f := Finding{Tick: 9, Check: 2, Subject: 1, A: -5, B: 1 << 30}
	steps := []func(){
		func() {
			l.Input(1, []byte("a"))
			want = append(want, Record{Kind: KindInput, Tick: 1, Data: []byte("a")})
		},
		func() { l.Input(2, nil); want = append(want, Record{Kind: KindInput, Tick: 2, Data: []byte{}}) },
		func() {
			l.Input(9, []byte("xyz"))
			want = append(want, Record{Kind: KindInput, Tick: 9, Data: []byte("xyz")})
		},
		func() { l.Sum(9, 0xfeed); want = append(want, Record{Kind: KindSum, Tick: 9, Sum: 0xfeed}) },
		func() {
			l.Keyframe(9, state)
			want = append(want, Record{Kind: KindKeyframe, Tick: 9, Sum: Sum(state), Data: wordBytes(state)})
		},
		func() { l.Finding(f); want = append(want, Record{Kind: KindFinding, Tick: 9, Finding: f}) },
		func() {
			l.Input(1<<20, []byte("far"))
			want = append(want, Record{Kind: KindInput, Tick: 1 << 20, Data: []byte("far")})
		},
	}
	for i, step := range steps {
		if i == drainAt {
			logged = append(logged, l.Bytes()...)
			l.Drain()
		}
		step()
	}
	if l.Lost() != 0 {
		t.Fatalf("%d records lost", l.Lost())
	}
	return want, append(logged, l.Bytes()...)
}

// A log reads back as it was written, whether or not it was drained on the way.
func TestLogRoundTrip(t *testing.T) {
	for _, drainAt := range []int{-1, 0, 3, 6} {
		want, logged := sample(t, drainAt)
		var r Reader
		h, err := r.Reset(logged)
		if err != nil || h != testHeader {
			t.Fatalf("drained at %d: header %+v, %v", drainAt, h, err)
		}
		var got []Record
		for {
			rec, ok, err := r.Next()
			if err != nil {
				t.Fatalf("drained at %d: %v", drainAt, err)
			}
			if !ok {
				break
			}
			got = append(got, rec)
		}
		if !slices.EqualFunc(got, want, func(a, b Record) bool {
			return a.Kind == b.Kind && a.Tick == b.Tick && a.Sum == b.Sum && bytes.Equal(a.Data, b.Data) && a.Finding == b.Finding
		}) {
			t.Errorf("drained at %d:\n got %+v\nwant %+v", drainAt, got, want)
		}
	}
}

// Malformed logs give an error, the same one on every later call, and never a panic.
func TestReaderRefusesMalformed(t *testing.T) {
	_, good := sample(t, -1)
	head := good[:HeaderSize]
	rec := func(k Kind, delta, n uint64, payload ...byte) []byte {
		b := append(slices.Clone(head), byte(k))
		b = binary.AppendUvarint(b, delta)
		b = binary.AppendUvarint(b, n)
		return append(b, payload...)
	}
	for _, tc := range []struct {
		name string
		log  []byte
		want error
	}{
		{"short header", good[:HeaderSize-1], inductance.ErrFormat},
		{"wrong magic", append([]byte("XLS1"), good[4:]...), inductance.ErrFormat},
		{"other format", append(append(slices.Clone(good[:4]), 2), good[5:]...), inductance.ErrVersion},
		{"unknown kind", rec(9, 1, 0), inductance.ErrFormat},
		{"kind zero", rec(0, 1, 0), inductance.ErrFormat},
		{"truncated delta", append(slices.Clone(head), byte(KindInput), 0x80), inductance.ErrFormat},
		{"truncated length", append(slices.Clone(head), byte(KindInput), 1, 0x80), inductance.ErrFormat},
		{"length past the end", rec(KindInput, 1, 5, 'a', 'b'), inductance.ErrFormat},
		{"tick past 32 bits", rec(KindInput, 1<<32, 0), inductance.ErrFormat},
		{"short sum", rec(KindSum, 1, 3, 1, 2, 3), inductance.ErrFormat},
		{"short finding", rec(KindFinding, 1, 4, 1, 2, 3, 4), inductance.ErrFormat},
		{"keyframe of another size", rec(KindKeyframe, 1, 8, 1, 2, 3, 4, 5, 6, 7, 8), inductance.ErrFormat},
		{"truncated log", good[:len(good)-1], inductance.ErrFormat},
	} {
		var r Reader
		_, err := r.Reset(tc.log)
		for range 100 {
			if err != nil {
				break
			}
			_, _, err = r.Next()
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
			continue
		}
		if _, ok, again := r.Next(); ok || !errors.Is(again, tc.want) {
			t.Errorf("%s: the next call gave %v %v", tc.name, ok, again)
		}
	}
}

// A record that does not fit is dropped whole and counted; the log is left as it was.
func TestLogFull(t *testing.T) {
	var l Log
	if err := l.Configure(make([]byte, 0, HeaderSize-1), testHeader); !errors.Is(err, inductance.ErrCapacity) {
		t.Fatalf("a buffer smaller than the header: %v", err)
	}
	l.Configure(make([]byte, 0, HeaderSize+8), testHeader)
	if !l.Input(1, []byte("12345")) {
		t.Fatal("8 bytes of record did not fit in 8")
	}
	before := slices.Clone(l.Bytes())
	if l.Input(2, []byte("x")) || l.Sum(2, 1) || l.Lost() != 2 || !bytes.Equal(l.Bytes(), before) {
		t.Errorf("full log: lost %d, bytes changed %v", l.Lost(), !bytes.Equal(l.Bytes(), before))
	}
}

func FuzzReader(f *testing.F) {
	_, good := sample(f, -1)
	f.Add(good)
	f.Add(good[:HeaderSize])
	f.Add(append(slices.Clone(good[:HeaderSize]), byte(KindKeyframe), 0, 12))
	f.Fuzz(func(t *testing.T, log []byte) {
		var r Reader
		if _, err := r.Reset(log); err != nil {
			return
		}
		for range len(log) { // Every record takes at least three bytes.
			rec, ok, err := r.Next()
			if err != nil || !ok {
				return
			}
			if len(rec.Data) > len(log) {
				t.Fatalf("record of %d bytes in a log of %d", len(rec.Data), len(log))
			}
		}
		t.Fatal("the reader did not reach the end")
	})
}
