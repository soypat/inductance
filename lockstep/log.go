package lockstep

import (
	"encoding/binary"
	"math"

	"github.com/soypat/inductance"
)

// Header opens a log. A replay refuses a log of another game version or state size.
type Header struct {
	Game    uint32 // Version of the game: what its inputs mean and what Step does.
	Content uint32 // Hash of the content played with: defs, maps, scripts.
	Seed    uint64
	Size    uint32 // Bytes of the state.
}

// HeaderSize is the bytes a header takes at the start of a log.
const HeaderSize = 28

const (
	magic  = "ILS1"
	format = 1
)

// Kind is what a record holds.
type Kind uint8

const (
	_            Kind = iota
	KindInput         // The input of a tick, encoded by the game.
	KindKeyframe      // The checksum and the bytes of the state after a tick.
	KindSum           // The checksum of the state after a tick.
	KindFinding       // What a check reported.
)

// findingSize is the payload of a finding record: its tick is the record's.
const findingSize = 12

// Log records a game in a buffer the caller owns: the header, then records of a kind, the tick
// as a delta from the previous record's (uvarint), the payload length (uvarint) and the payload.
//
// The same format serves as replay, save and late join: a save is a log of one keyframe, and a
// late joiner gets one. A record that does not fit is dropped whole and counted; the caller
// drains the buffer to a file or flash in time.
type Log struct {
	buf       []byte
	tick      uint32 // Of the last record.
	lastInput uint32 // Tick of the last input, 0 if none.
	lost      int
}

// Configure starts a log in buf[:0]. buf must hold at least the header.
func (l *Log) Configure(buf []byte, h Header) error {
	if cap(buf) < HeaderSize {
		return inductance.ErrCapacity
	}
	b := append(buf[:0], magic...)
	b = append(b, format, 0, 0, 0)
	b = binary.LittleEndian.AppendUint32(b, h.Game)
	b = binary.LittleEndian.AppendUint32(b, h.Content)
	b = binary.LittleEndian.AppendUint64(b, h.Seed)
	b = binary.LittleEndian.AppendUint32(b, h.Size)
	*l = Log{buf: b}
	return nil
}

// Bytes returns what was logged since Configure or the last Drain. It aliases the buffer.
func (l *Log) Bytes() []byte { return l.buf }

// Drain empties the buffer, once its bytes were written out. The records that follow continue
// the stream: their deltas start from the last tick logged.
func (l *Log) Drain() { l.buf = l.buf[:0] }

// Lost returns how many records did not fit.
func (l *Log) Lost() int { return l.lost }

// Input logs the input of tick, as an [Encoder] or the game wrote it. Ticks of inputs must
// increase. A replay decodes a tick that has none from no bytes, which for an Encoder's payloads
// is a tick with nothing new: the log may skip an empty payload. A replay ends at the last record,
// so the ticks after the last input that wrote nothing are not replayed: log a [Log.Sum] of the
// last tick when closing a log.
func (l *Log) Input(tick uint32, in []byte) bool {
	if tick <= l.lastInput && l.lastInput != 0 || tick == 0 {
		panic("lockstep: input ticks must start at 1 and increase")
	}
	if !l.record(KindInput, tick, len(in)) {
		return false
	}
	l.buf = append(l.buf, in...)
	l.lastInput = tick
	return true
}

// Keyframe logs state, the words of the state after tick, with their checksum.
func (l *Log) Keyframe(tick uint32, state []uint32) bool {
	if !l.record(KindKeyframe, tick, 4+4*len(state)) {
		return false
	}
	l.buf = binary.LittleEndian.AppendUint32(l.buf, Sum(state))
	l.buf = append(l.buf, wordBytes(state)...)
	return true
}

// Sum logs the checksum of the state after tick.
func (l *Log) Sum(tick, sum uint32) bool {
	if !l.record(KindSum, tick, 4) {
		return false
	}
	l.buf = binary.LittleEndian.AppendUint32(l.buf, sum)
	return true
}

// Finding logs what a check reported.
func (l *Log) Finding(f Finding) bool {
	if !l.record(KindFinding, f.Tick, findingSize) {
		return false
	}
	l.buf = binary.LittleEndian.AppendUint16(l.buf, f.Check)
	l.buf = binary.LittleEndian.AppendUint16(l.buf, f.Subject)
	l.buf = binary.LittleEndian.AppendUint32(l.buf, uint32(f.A))
	l.buf = binary.LittleEndian.AppendUint32(l.buf, uint32(f.B))
	return true
}

// record appends the head of a record of n payload bytes if the whole record fits.
func (l *Log) record(k Kind, tick uint32, n int) bool {
	if tick < l.tick {
		panic("lockstep: records must be logged in tick order")
	}
	delta := uint64(tick - l.tick)
	if len(l.buf)+1+uvarintLen(delta)+uvarintLen(uint64(n))+n > cap(l.buf) {
		l.lost++
		return false
	}
	l.buf = append(l.buf, byte(k))
	l.buf = binary.AppendUvarint(l.buf, delta)
	l.buf = binary.AppendUvarint(l.buf, uint64(n))
	l.tick = tick
	return true
}

func uvarintLen(v uint64) int {
	n := 1
	for ; v >= 0x80; v >>= 7 { // Counted: at most ten steps for 64 bits.
		n++
	}
	return n
}

// Record is one record of a log.
type Record struct {
	Kind    Kind
	Tick    uint32
	Sum     uint32  // Of a keyframe or sum record.
	Data    []byte  // The input of an input record, the state of a keyframe. It aliases the log.
	Finding Finding // Of a finding record.
}

// Reader reads the records of a log in place, without allocating.
type Reader struct {
	b    []byte
	size uint32 // Of the state, from the header.
	tick uint32
	err  error
}

// Reset starts reading log and returns its header.
func (r *Reader) Reset(log []byte) (Header, error) {
	*r = Reader{}
	if len(log) < HeaderSize || string(log[:4]) != magic {
		r.err = inductance.ErrFormat
		return Header{}, r.err
	}
	if log[4] != format {
		r.err = inductance.ErrVersion
		return Header{}, r.err
	}
	le := binary.LittleEndian
	h := Header{
		Game:    le.Uint32(log[8:]),
		Content: le.Uint32(log[12:]),
		Seed:    le.Uint64(log[16:]),
		Size:    le.Uint32(log[24:]),
	}
	r.b, r.size = log[HeaderSize:], h.Size
	return h, nil
}

// Next returns the next record, or ok false at the end of the log. Malformed bytes give
// ErrFormat, and every later call the same error.
func (r *Reader) Next() (rec Record, ok bool, err error) {
	if r.err != nil || len(r.b) == 0 {
		return Record{}, false, r.err
	}
	rec, n, err := r.parse()
	if err != nil {
		r.err, r.b = err, nil
		return Record{}, false, err
	}
	r.b, r.tick = r.b[n:], rec.Tick
	return rec, true, nil
}

func (r *Reader) parse() (rec Record, n int, err error) {
	b := r.b
	rec.Kind = Kind(b[0])
	delta, m := binary.Uvarint(b[1:])
	if m <= 0 || delta > uint64(math.MaxUint32-r.tick) {
		return rec, 0, inductance.ErrFormat
	}
	n = 1 + m
	size, m := binary.Uvarint(b[n:])
	if m <= 0 || size > uint64(len(b)-n-m) {
		return rec, 0, inductance.ErrFormat
	}
	n += m
	p := b[n : n+int(size)]
	n += int(size)
	rec.Tick = r.tick + uint32(delta)
	le := binary.LittleEndian
	switch rec.Kind {
	case KindInput:
		rec.Data = p
	case KindKeyframe:
		if uint64(len(p)) != 4+uint64(r.size) {
			return rec, 0, inductance.ErrFormat
		}
		rec.Sum, rec.Data = le.Uint32(p), p[4:]
	case KindSum:
		if len(p) != 4 {
			return rec, 0, inductance.ErrFormat
		}
		rec.Sum = le.Uint32(p)
	case KindFinding:
		if len(p) != findingSize {
			return rec, 0, inductance.ErrFormat
		}
		rec.Finding = Finding{
			Tick: rec.Tick, Check: le.Uint16(p), Subject: le.Uint16(p[2:]),
			A: int32(le.Uint32(p[4:])), B: int32(le.Uint32(p[8:])),
		}
	default:
		return rec, 0, inductance.ErrFormat
	}
	return rec, n, nil
}
