package lockstep

import (
	"encoding/binary"
	"math/bits"
	"unsafe"

	"github.com/soypat/inductance"
)

// Input is what a tick takes: the control each seat holds, by seat, and the commands given before
// the tick, in the order the host gave them. C is the game's control, a plain struct of action
// bits and aim, which stays as it was until its seat changes it. A game without controls, such as
// an RTS, uses struct{}.
//
// The input that a Decoder fills aliases the Decoder's memory until its next Decode.
type Input[C comparable] struct {
	Controls []C
	Commands []inductance.Command
}

// CommandSize is the bytes of a command in the payload of an input: its kind (16 bits), its
// sender, its options and its three arguments, little endian.
const CommandSize = 16

// InputSize returns the bytes that hold any payload of an input of that many seats and at most that
// many commands: what [Encoder.Encode] needs.
func InputSize[C comparable](seats, commands int) int {
	var zero C
	control := int(unsafe.Sizeof(zero))
	// Every control, or a set and all controls but one, which is longer if they are tiny.
	size := 1 + max(seats*control, (seats+7)/8+(seats-1)*control)
	if commands > 0 {
		size += uvarintLen(uint64(commands)) + commands*CommandSize
	}
	return size
}

// The first byte of a payload.
const (
	inputWhole    = 1 << iota // Every seat's control follows.
	inputCommands             // Commands follow the controls.
	inputSome                 // A bit set of the seats whose control follows, then those controls.
)

// MaxSeats is the most seats an input has: every Seat but the Host.
const MaxSeats = int(inductance.Host)

// Encoder writes inputs as the payloads of log records and messages, carrying only what changed
// since the input before. Its memory is the caller's.
//
// A payload is empty when no control changed and no command was given, so a log skips the tick
// and an idle tick costs nothing. Otherwise its first byte says what follows:
//   - bit 0, whole: every seat's control;
//   - bit 2, some: a bit set of ⌈seats/8⌉ bytes naming the seats whose control changed, then
//     those controls. It names at least one seat and not all of them, which would be whole;
//   - bit 1, commands: after the controls, their number as a uvarint and the commands.
//
// A control is written as its bytes in memory; peers are little endian.
type Encoder[C comparable] struct {
	last []C  // Controls as last written, one per seat.
	full bool // The next Encode writes every control.
}

// Reset makes e write inputs of len(last) seats, 1 to MaxSeats, keeping the controls last written
// in last, which the caller owns. The next Encode writes every control. It writes nothing to last.
func (e *Encoder[C]) Reset(last []C) error {
	if len(last) < 1 || len(last) > MaxSeats {
		return inductance.ErrConfig
	}
	*e = Encoder[C]{last: last, full: true}
	return nil
}

// Full makes the next Encode write every control, whether it changed or not, as the first input
// a reader sees must hold them all. Call it after logging a keyframe, after a record a Log
// refused, and when a peer joins.
func (e *Encoder[C]) Full() { e.full = true }

// Encode writes the payload of in to dst and returns its length, 0 if in says nothing new. If dst
// is shorter than the payload it returns inductance.ErrCapacity, and e and dst are as they were:
// what in changed is still to be written. [InputSize] bytes are always enough. It panics if in has
// another number of seats than e, which is the caller's to keep.
func (e *Encoder[C]) Encode(dst []byte, in *Input[C]) (n int, err error) {
	seats := len(e.last)
	if len(in.Controls) != seats {
		panic("lockstep: an input of another number of seats than its encoder's")
	}
	changed := 0
	for i := range seats {
		if in.Controls[i] != e.last[i] {
			changed++
		}
	}
	var zero C
	var flags byte
	size, set := 1, 0 // Bytes of the payload, and of its set.
	whole := e.full || changed == seats
	switch {
	case whole:
		flags = inputWhole
		size += seats * int(unsafe.Sizeof(zero))
	case changed > 0:
		flags = inputSome
		set = (seats + 7) / 8
		size += set + changed*int(unsafe.Sizeof(zero))
	}
	if cmds := len(in.Commands); cmds > 0 {
		flags |= inputCommands
		size += uvarintLen(uint64(cmds)) + cmds*CommandSize
	}
	if flags == 0 {
		return 0, nil
	}
	if len(dst) < size {
		return 0, inductance.ErrCapacity
	}
	dst[0] = flags
	n = 1 + set
	clear(dst[1:n])
	for i := range seats {
		if whole || in.Controls[i] != e.last[i] {
			if !whole {
				dst[1+i/8] |= 1 << (i % 8)
			}
			n += copy(dst[n:], Bytes(&in.Controls[i]))
		}
	}
	copy(e.last, in.Controls)
	e.full = false
	if len(in.Commands) > 0 {
		n += binary.PutUvarint(dst[n:], uint64(len(in.Commands)))
		for i := range in.Commands {
			n += writeCommand(dst[n:], &in.Commands[i])
		}
	}
	return n, nil
}

// writeCommand writes c to dst, which must hold CommandSize bytes, and returns that.
func writeCommand(dst []byte, c *inductance.Command) int {
	le := binary.LittleEndian
	dst = dst[:CommandSize]
	le.PutUint16(dst, uint16(c.Kind))
	dst[2], dst[3] = byte(c.From), c.Options
	for i, a := range c.Args {
		le.PutUint32(dst[4+4*i:], uint32(a))
	}
	return CommandSize
}

func readCommand(p []byte) inductance.Command {
	le := binary.LittleEndian
	return inductance.Command{
		Kind:    inductance.CommandKind(le.Uint16(p)),
		From:    inductance.Seat(p[2]),
		Options: p[3],
		Args:    [3]int32{int32(le.Uint32(p[4:])), int32(le.Uint32(p[8:])), int32(le.Uint32(p[12:]))},
	}
}

// Decoder reads the payloads an Encoder wrote, in order. Its memory is the caller's.
type Decoder[C comparable] struct {
	held  []C                  // Controls held, one per seat.
	cmds  []inductance.Command // Its capacity is the most commands of one tick.
	ready bool                 // A whole input came: until then, held means nothing.
}

// Reset makes d read inputs of len(held) seats, 1 to MaxSeats, into held and cmds, which the
// caller owns: the capacity of cmds is the most commands an input may have. It writes nothing
// to either. The first payload d reads must hold every control.
func (d *Decoder[C]) Reset(held []C, cmds []inductance.Command) error {
	if len(held) < 1 || len(held) > MaxSeats {
		return inductance.ErrConfig
	}
	*d = Decoder[C]{held: held, cmds: cmds[:cap(cmds)]}
	return nil
}

// Decode reads the payload b into in, whose slices then alias d's memory until the next call. An
// empty b is a tick with nothing new: the controls held, and no commands.
//
// Bytes an Encoder does not write give ErrFormat, and so does anything but a whole input before
// the first whole one. More commands than d holds give ErrCapacity. On error, d and in are as
// they were. A Decoder that was never Reset gives ErrConfig.
func (d *Decoder[C]) Decode(b []byte, in *Input[C]) error {
	n := len(d.held)
	if n == 0 {
		return inductance.ErrConfig
	}
	if len(b) == 0 {
		if !d.ready {
			return inductance.ErrFormat
		}
		in.Controls, in.Commands = d.held, d.cmds[:0]
		return nil
	}
	var zero C
	size := int(unsafe.Sizeof(zero))
	flags, p := b[0], 1
	whole, some := flags&inputWhole != 0, flags&inputSome != 0
	switch {
	case flags&^(inputWhole|inputCommands|inputSome) != 0:
		return inductance.ErrFormat
	case whole && some, flags == 0:
		return inductance.ErrFormat // Both forms of controls, or nothing at all.
	case !whole && !d.ready:
		return inductance.ErrFormat
	}
	count := 0 // Controls that follow.
	var set []byte
	switch {
	case whole:
		count = n
	case some:
		m := (n + 7) / 8
		if len(b) < p+m {
			return inductance.ErrFormat
		}
		set, p = b[p:p+m], p+m
		if r := n % 8; r != 0 && set[m-1]>>r != 0 {
			return inductance.ErrFormat // A seat past the last.
		}
		for _, x := range set {
			count += bits.OnesCount8(x)
		}
		if count == 0 || count == n {
			return inductance.ErrFormat // Nothing changed, or all did: the payload is not some.
		}
	}
	if len(b)-p < count*size {
		return inductance.ErrFormat
	}
	ctrl := b[p : p+count*size]
	p += count * size
	if some { // A seat named whose control did not change.
		k := 0
		for i := range n {
			if set[i/8]>>(i%8)&1 != 0 {
				var c C
				copy(Bytes(&c), ctrl[k*size:])
				if c == d.held[i] {
					return inductance.ErrFormat
				}
				k++
			}
		}
	}
	ncmd := 0
	if flags&inputCommands != 0 {
		v, m := binary.Uvarint(b[p:])
		if m <= 0 || m != uvarintLen(v) || v == 0 {
			return inductance.ErrFormat
		}
		p += m
		if rest := len(b) - p; rest%CommandSize != 0 || uint64(rest/CommandSize) != v {
			return inductance.ErrFormat
		}
		if v > uint64(len(d.cmds)) {
			return inductance.ErrCapacity
		}
		ncmd = int(v)
	} else if p != len(b) {
		return inductance.ErrFormat
	}
	// Every check passed: only now is anything written.
	for i, k := 0, 0; count > 0 && i < n; i++ {
		if whole || set[i/8]>>(i%8)&1 != 0 {
			copy(Bytes(&d.held[i]), ctrl[k*size:])
			k++
		}
	}
	for i := range ncmd {
		d.cmds[i] = readCommand(b[p+i*CommandSize:])
	}
	d.ready = d.ready || whole
	in.Controls, in.Commands = d.held, d.cmds[:ncmd]
	return nil
}
