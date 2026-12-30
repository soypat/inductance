package lockstep

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/rng"
)

// ctl is a control shaped as a shooter's: buttons and an aim, 8 bytes.
type ctl struct {
	Buttons    uint32
	Yaw, Pitch int16
}

// encode returns what e writes of in, which must fit in InputSize bytes. They are dirty before.
func encode[C comparable](e *Encoder[C], in *Input[C]) []byte {
	b := bytes.Repeat([]byte{0xee}, InputSize[C](len(in.Controls), len(in.Commands)))
	n, err := e.Encode(b, in)
	if err != nil {
		panic(err)
	}
	return b[:n]
}

func commandBytes(c *inductance.Command) []byte {
	b := make([]byte, CommandSize)
	return b[:writeCommand(b, c)]
}

func randomCommand(r *rng.PCG32) inductance.Command {
	return inductance.Command{
		Kind: inductance.CommandKind(r.Uint32()), From: inductance.Seat(r.Uint32()), Options: uint8(r.Uint32()),
		Args: [3]int32{int32(r.Uint32()), int32(r.Uint32()), int32(r.Uint32())},
	}
}

// A command is written as its kind (16 bits), sender, options and arguments, little endian.
func TestCommandBytes(t *testing.T) {
	c := inductance.Command{Kind: 0x1234, From: 7, Options: 0x80, Args: [3]int32{1, -1, 0x01020304}}
	want := []byte{0x34, 0x12, 7, 0x80, 1, 0, 0, 0, 0xff, 0xff, 0xff, 0xff, 4, 3, 2, 1}
	if got := commandBytes(&c); !bytes.Equal(got, want) || readCommand(want) != c {
		t.Errorf("got % x, want % x", got, want)
	}
}

// Every input decodes to what was encoded, over runs whose controls change at random, with and
// without commands, with whole inputs forced now and then; the payload is empty exactly when
// nothing changed, nothing was given and nothing was forced; and all three forms are written.
func TestInputRoundTrip(t *testing.T) {
	var forms [8]int // By first byte.
	for _, seats := range []int{1, 7, 8, 9, 20} {
		r := rng.New(uint64(seats))
		var (
			enc  Encoder[ctl]
			dec  Decoder[ctl]
			cmds [5]inductance.Command
		)
		if enc.Reset(make([]ctl, seats)) != nil || dec.Reset(make([]ctl, seats), make([]inductance.Command, 0, len(cmds))) != nil {
			t.Fatal("reset refused")
		}
		cur, prev := make([]ctl, seats), make([]ctl, seats)
		for tick := range 3000 {
			forced := tick == 0 || r.IntN(60) == 0
			if forced {
				enc.Full()
			}
			for i := range cur {
				if r.IntN(5) == 0 {
					cur[i] = ctl{Buttons: r.Uint32() & 3, Yaw: int16(r.Uint32() & 7)}
				}
			}
			n := 0
			if r.IntN(4) == 0 {
				n = 1 + r.IntN(len(cmds))
			}
			for k := range n {
				cmds[k] = randomCommand(&r)
			}
			in := Input[ctl]{Controls: cur, Commands: cmds[:n]}
			b := encode(&enc, &in)
			if quiet := !forced && slices.Equal(cur, prev) && n == 0; quiet != (len(b) == 0) {
				t.Fatalf("%d seats, tick %d: %d bytes, nothing new %v", seats, tick, len(b), quiet)
			}
			if len(b) > 0 {
				forms[b[0]]++
			}
			var got Input[ctl]
			if err := dec.Decode(b, &got); err != nil {
				t.Fatalf("%d seats, tick %d: % x: %v", seats, tick, b, err)
			}
			if !slices.Equal(got.Controls, cur) || !slices.Equal(got.Commands, cmds[:n]) {
				t.Fatalf("%d seats, tick %d: decoded %v %v, want %v %v", seats, tick, got.Controls, got.Commands, cur, cmds[:n])
			}
			copy(prev, cur)
		}
	}
	for _, f := range []byte{inputWhole, inputSome, inputCommands, inputWhole | inputCommands, inputSome | inputCommands} {
		if forms[f] == 0 {
			t.Errorf("no payload of form %#x was written", f)
		}
	}
}

// A game without controls, such as an RTS, writes commands alone, and a whole input as one byte;
// a seat named as changed is refused, as a control without bytes never changes.
func TestInputWithoutControls(t *testing.T) {
	const seats = 4
	var (
		enc  Encoder[struct{}]
		dec  Decoder[struct{}]
		in   Input[struct{}]
		none [seats]struct{}
		cmd  = inductance.Command{Kind: inductance.CommandGame, From: 1, Args: [3]int32{5}}
	)
	enc.Reset(make([]struct{}, seats))
	dec.Reset(make([]struct{}, seats), make([]inductance.Command, 0, 1))
	for _, tc := range []struct {
		name string
		in   Input[struct{}]
		want []byte
	}{
		{"whole, at first", Input[struct{}]{Controls: none[:]}, []byte{inputWhole}},
		{"nothing new", Input[struct{}]{Controls: none[:]}, nil},
		{"a command", Input[struct{}]{Controls: none[:], Commands: []inductance.Command{cmd}}, append([]byte{inputCommands, 1}, commandBytes(&cmd)...)},
	} {
		b := encode(&enc, &tc.in)
		if !bytes.Equal(b, tc.want) {
			t.Errorf("%s: wrote % x, want % x", tc.name, b, tc.want)
		}
		if err := dec.Decode(b, &in); err != nil || len(in.Controls) != seats || !slices.Equal(in.Commands, tc.in.Commands) {
			t.Errorf("%s: decoded %v, %v", tc.name, in, err)
		}
	}
	if err := dec.Decode([]byte{inputSome, 1}, &in); !errors.Is(err, inductance.ErrFormat) {
		t.Errorf("a seat named as changed: got %v, want %v", err, inductance.ErrFormat)
	}
}

// Encode writes into dst alone. One byte too few and it writes nothing and forgets nothing: the next
// payload is the one that did not fit. InputSize holds the longest payload, also where controls are
// so tiny that all but one with their set take more than all.
func TestEncodeCapacity(t *testing.T) {
	testEncodeCapacity(t, 9, ctl{Yaw: 1})
	testEncodeCapacity(t, 1, ctl{Yaw: 1})
	testEncodeCapacity(t, 20, uint8(1))
	testEncodeCapacity(t, MaxSeats, true)
}

func testEncodeCapacity[C comparable](t *testing.T, seats int, moved C) {
	const guard = 0xee
	all, one, most := make([]C, seats), make([]C, seats), make([]C, seats)
	for i := range all {
		all[i] = moved
		if i > 0 {
			most[i] = moved
		}
	}
	one[seats-1] = moved
	over := math.MinInt // Bytes that the longest payload takes beyond InputSize.
	for _, tc := range []struct {
		name     string
		full     bool
		controls []C
		commands int
	}{
		{"whole", true, all, 0},
		{"one control", false, one, 0},
		{"all but one", false, most, 0},
		{"commands alone", false, make([]C, seats), 3},
		{"all but one and commands", false, most, 200}, // Their number takes two bytes.
		{"whole and commands", true, all, 200},
	} {
		var enc Encoder[C]
		last := make([]C, seats)
		enc.Reset(last)
		if encode(&enc, &Input[C]{Controls: make([]C, seats)}); tc.full {
			enc.Full()
		}
		in := Input[C]{Controls: tc.controls, Commands: make([]inductance.Command, tc.commands)}
		other := enc
		want := encode(&other, &in)
		clear(last) // The memory of both: enc has yet to write in.
		over = max(over, len(want)-InputSize[C](seats, tc.commands))
		if len(want) == 0 {
			continue // All but one of one seat.
		}

		b := bytes.Repeat([]byte{guard}, len(want)+1)
		for _, short := range []int{0, len(want) - 1} {
			n, err := enc.Encode(b[:short], &in)
			if n != 0 || !errors.Is(err, inductance.ErrCapacity) || bytes.Count(b, []byte{guard}) != len(b) {
				t.Errorf("%T, %d seats, %s: in %d bytes of %d: wrote %d, %v", moved, seats, tc.name, short, len(want), n, err)
			}
		}
		n, err := enc.Encode(b[:len(want)], &in)
		if err != nil || !bytes.Equal(b[:n], want) || b[len(want)] != guard {
			t.Errorf("%T, %d seats, %s: % x, %v, want % x", moved, seats, tc.name, b[:n], err, want)
		}
	}
	if over != 0 {
		t.Errorf("%T, %d seats: the longest payload takes %d bytes more than InputSize", moved, seats, over)
	}
}

// payload builds a payload by hand: a first byte, a seat set, controls, commands and anything after.
func payload(flags byte, set []byte, ctls []ctl, cmds []inductance.Command, extra ...byte) []byte {
	b := append([]byte{flags}, set...)
	for i := range ctls {
		b = append(b, Bytes(&ctls[i])...)
	}
	if len(cmds) > 0 {
		b = append(b, byte(len(cmds)))
		for i := range cmds {
			b = append(b, commandBytes(&cmds[i])...)
		}
	}
	return append(b, extra...)
}

// A Decoder refuses every payload an Encoder does not write, and payloads it cannot hold, and is
// left as it was: a later payload decodes as if the refused one never came.
func TestDecodeRefuses(t *testing.T) {
	const seats = 9 // A set of two bytes, the second with one seat.
	held := make([]ctl, seats)
	for i := range held {
		held[i] = ctl{Buttons: uint32(i)}
	}
	moved, other := ctl{Buttons: 100}, ctl{Buttons: 200}
	cmd := inductance.Command{Kind: inductance.CommandGame, From: 3, Args: [3]int32{1, 2, 3}}
	three := []inductance.Command{cmd, cmd, cmd}
	whole := payload(inputWhole, nil, held, nil)
	prime := func(ready bool) *Decoder[ctl] {
		var d Decoder[ctl]
		d.Reset(make([]ctl, seats), make([]inductance.Command, 0, 2))
		if ready {
			var in Input[ctl]
			if err := d.Decode(whole, &in); err != nil {
				t.Fatal(err)
			}
		}
		return &d
	}
	for _, tc := range []struct {
		name  string
		ready bool // A whole input came before.
		b     []byte
		want  error
	}{
		{"whole", false, whole, nil},
		{"some", true, payload(inputSome, []byte{0, 1}, []ctl{moved}, nil), nil},
		{"commands alone", true, payload(inputCommands, nil, nil, three[:2]), nil},
		{"nothing new", true, nil, nil},
		{"nothing new before a whole input", false, nil, inductance.ErrFormat},
		{"some before a whole input", false, payload(inputSome, []byte{0, 1}, []ctl{moved}, nil), inductance.ErrFormat},
		{"commands before a whole input", false, payload(inputCommands, nil, nil, three[:1]), inductance.ErrFormat},
		{"an unknown flag", true, payload(inputWhole|8, nil, held, nil), inductance.ErrFormat},
		{"a first byte of zero", true, payload(0, nil, nil, nil), inductance.ErrFormat},
		{"whole and some", true, payload(inputWhole|inputSome, nil, slices.Repeat([]ctl{moved}, seats), nil), inductance.ErrFormat},
		{"a set cut short", true, payload(inputSome, []byte{1}, nil, nil), inductance.ErrFormat},
		{"a seat past the last", true, payload(inputSome, []byte{0, 2}, []ctl{moved}, nil), inductance.ErrFormat},
		{"every seat named", true, payload(inputSome, []byte{0xff, 1}, slices.Repeat([]ctl{moved}, seats), nil), inductance.ErrFormat},
		{"no seat named", true, payload(inputSome|inputCommands, []byte{0, 0}, nil, three[:1]), inductance.ErrFormat},
		{"a seat named that did not change", true, payload(inputSome, []byte{1, 1}, []ctl{held[0], other}, nil), inductance.ErrFormat},
		{"controls cut short", true, payload(inputSome, []byte{0, 1}, []ctl{moved}, nil)[:3+7], inductance.ErrFormat},
		{"fewer controls than seats named", true, payload(inputSome, []byte{1, 1}, []ctl{moved}, nil), inductance.ErrFormat},
		{"a byte after the controls", true, payload(inputWhole, nil, held, nil, 0), inductance.ErrFormat},
		{"no command counted", true, payload(inputCommands, nil, nil, nil, 0), inductance.ErrFormat},
		{"a count in two bytes", true, append([]byte{inputCommands, 0x81, 0}, commandBytes(&cmd)...), inductance.ErrFormat},
		{"a command cut short", true, payload(inputCommands, nil, nil, three[:1])[:1+1+15], inductance.ErrFormat},
		{"a byte after the commands", true, payload(inputCommands, nil, nil, three[:1], 0), inductance.ErrFormat},
		{"more commands than it holds", true, payload(inputSome|inputCommands, []byte{0, 1}, []ctl{moved}, three), inductance.ErrCapacity},
		{"a control, then a command cut short", true, payload(inputSome|inputCommands, []byte{0, 1}, []ctl{moved}, three[:1])[:3+8+1+15], inductance.ErrFormat},
	} {
		d := prime(tc.ready)
		before := *d
		sentinel := Input[ctl]{Controls: make([]ctl, 1), Commands: make([]inductance.Command, 1)}
		in := sentinel
		err := d.Decode(tc.b, &in)
		if !errors.Is(err, tc.want) && !(tc.want == nil && err == nil) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
			continue
		}
		if err == nil {
			continue
		}
		if d.ready != before.ready || !slices.Equal(d.held, prime(tc.ready).held) || &in.Controls[0] != &sentinel.Controls[0] || &in.Commands[0] != &sentinel.Commands[0] {
			t.Errorf("%s: refused, but changed the decoder or the input", tc.name)
		}
	}
	var never Decoder[ctl]
	var in Input[ctl]
	if err := never.Decode(whole, &in); !errors.Is(err, inductance.ErrConfig) {
		t.Errorf("a decoder never reset: got %v, want %v", err, inductance.ErrConfig)
	}
	for _, n := range []int{0, MaxSeats + 1} {
		var enc Encoder[ctl]
		var dec Decoder[ctl]
		if enc.Reset(make([]ctl, n)) == nil || dec.Reset(make([]ctl, n), nil) == nil {
			t.Errorf("%d seats accepted", n)
		}
	}
}

// Bytes never make a Decoder panic, and every payload it accepts is the one an Encoder writes for
// the input it decoded to: one input, one payload.
func FuzzDecode(f *testing.F) {
	const seats = 9
	start := make([]ctl, seats)
	for i := range start {
		start[i] = ctl{Buttons: uint32(i)}
	}
	moved := slices.Clone(start)
	moved[8].Yaw = 5
	c := inductance.Command{Kind: inductance.CommandGame, From: 2, Args: [3]int32{-1, 2, 3}}
	var seed Encoder[ctl]
	seed.Reset(slices.Clone(start))
	f.Add(encode(&seed, &Input[ctl]{Controls: start}))
	f.Add(encode(&seed, &Input[ctl]{Controls: moved, Commands: []inductance.Command{c, c}}))
	f.Add(encode(&seed, &Input[ctl]{Controls: moved, Commands: []inductance.Command{c}}))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		var (
			dec Decoder[ctl]
			enc Encoder[ctl]
			in  Input[ctl]
		)
		dec.Reset(make([]ctl, seats), make([]inductance.Command, 0, 3))
		enc.Reset(make([]ctl, seats))
		first := &Input[ctl]{Controls: start}
		if dec.Decode(encode(&enc, first), &in) != nil {
			t.Fatal("a whole input refused")
		}
		if dec.Decode(b, &in) != nil {
			return
		}
		if len(b) > 0 && b[0]&inputWhole != 0 {
			enc.Full()
		}
		if again := encode(&enc, &in); !bytes.Equal(again, b) {
			t.Errorf("accepted % x, which encodes as % x", b, again)
		}
	})
}

// Encoding and decoding allocate nothing.
func TestInputDoesNotAllocate(t *testing.T) {
	const seats = 8
	var (
		enc  Encoder[ctl]
		dec  Decoder[ctl]
		in   Input[ctl]
		out  Input[ctl]
		cur  [seats]ctl
		cmds [4]inductance.Command
		buf  = make([]byte, InputSize[ctl](seats, 4))
	)
	enc.Reset(make([]ctl, seats))
	dec.Reset(make([]ctl, seats), make([]inductance.Command, 0, len(cmds)))
	in = Input[ctl]{Controls: cur[:], Commands: cmds[:]}
	tick := 0
	if n := testing.AllocsPerRun(200, func() {
		tick++
		cur[tick%seats].Yaw++
		if tick%7 == 0 {
			enc.Full()
		}
		in.Commands = cmds[:tick%len(cmds)]
		n, err := enc.Encode(buf, &in)
		if err != nil {
			panic(err)
		}
		if err := dec.Decode(buf[:n], &out); err != nil {
			panic(err)
		}
	}); n != 0 {
		t.Errorf("%v allocations per tick", n)
	}
}

// BenchmarkInput encodes and decodes the input of a shooter's tick: 8 seats with 8-byte controls,
// of which 2 changed, and 0 or 4 commands.
func BenchmarkInput(b *testing.B) {
	const seats = 8
	for _, n := range []int{0, 4} {
		var (
			enc  Encoder[ctl]
			dec  Decoder[ctl]
			cur  [seats]ctl
			cmds [4]inductance.Command
			out  Input[ctl]
			buf  = make([]byte, InputSize[ctl](seats, len(cmds)))
		)
		enc.Reset(make([]ctl, seats))
		dec.Reset(make([]ctl, seats), make([]inductance.Command, 0, len(cmds)))
		in := Input[ctl]{Controls: cur[:], Commands: cmds[:n]}
		dec.Decode(encode(&enc, &in), &out)
		tick := 0
		next := func() {
			tick++
			cur[tick%seats].Yaw++
			cur[(tick+3)%seats].Pitch++
		}
		b.Run("encode/"+string(rune('0'+n)), func(b *testing.B) {
			for b.Loop() {
				next()
				if _, err := enc.Encode(buf, &in); err != nil {
					b.Fatal(err)
				}
			}
		})
		next()
		enc.Full()
		payloads := make([][]byte, 64) // Decoded in a ring, the first whole.
		for i := range payloads {
			payloads[i] = encode(&enc, &in)
			next()
		}
		b.Run("decode/"+string(rune('0'+n)), func(b *testing.B) {
			var d Decoder[ctl]
			d.Reset(make([]ctl, seats), make([]inductance.Command, 0, len(cmds)))
			i := 0
			for b.Loop() {
				if err := d.Decode(payloads[i%len(payloads)], &out); err != nil {
					b.Fatal(err)
				}
				i++
			}
		})
	}
}
