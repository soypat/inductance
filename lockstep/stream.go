package lockstep

import (
	"encoding/binary"

	"github.com/soypat/inductance"
)

// Everyone addresses a [Stream] message to every reader.
const Everyone inductance.Seat = 255

// MaxMessage is the longest message a [Stream] holds: its header keeps the length in 24 bits.
const MaxMessage = 1<<24 - 1

// streamHead is the bytes of a message's header: its length in the low 24 bits and the seat it is
// for in the high 8, little endian. A length of zero marks the end of the buffer's data: the next
// message starts again at 0.
const streamHead = 4

// Stream is messages written once and read by each reader at its own pace, in order, from a byte
// ring the caller owns: the host's outbox, with a reader for each peer, or what a peer received
// and has not played yet, with one reader. A message is for Everyone or for one seat, so a joining
// peer's snapshot comes before the ticks put after it. A message stays until every open reader
// has passed it. Messages never wrap: one that does not fit before the end starts again at 0.
//
// It is not safe for concurrent use: every method goes under the caller's lock. A writer that
// sends without the lock copies its message out under it and calls Done before letting go; then
// any reader may be closed at any time, which matters because the peer to drop is the one stuck
// sending. A writer may instead send the message Next returns, which stays put until Done, and
// save the copy; then a reader may be closed only when its writer holds no message.
//
// The zero value has no readers: it refuses every message, and Next gives nil. A reader r out of
// range of the readers given to Reset panics.
type Stream struct {
	buf     []byte         // The caller's; its length a multiple of 4, as every message's place is.
	readers []StreamReader // The caller's: one per peer.
	tail    uint64         // Position, in bytes written since Reset, of the next message.
	lost    int            // Messages refused.
}

// StreamReader is a reader's place in a [Stream]. Its memory is the caller's, in the slice given
// to Reset; its fields are the Stream's.
type StreamReader struct {
	at   uint64 // Position of the next message it reads.
	seat inductance.Seat
	open bool
}

// Reset empties the stream into buf and closes every reader, whose places are the caller's in
// readers. It returns ErrConfig, and changes nothing, unless there are 1 to 255 readers and buf
// holds at least 64 bytes; bytes past a multiple of 4 go unused.
func (s *Stream) Reset(buf []byte, readers []StreamReader) error {
	if len(readers) == 0 || len(readers) > 255 || len(buf) < 64 {
		return inductance.ErrConfig
	}
	clear(readers)
	*s = Stream{buf: buf[:len(buf)&^3], readers: readers}
	return nil
}

// Open makes reader r read, as seat, the messages put from now on: a peer that joins, whose
// snapshot is put next.
func (s *Stream) Open(r int, seat inductance.Seat) {
	s.readers[r] = StreamReader{at: s.tail, seat: seat, open: true}
}

// Close makes reader r read nothing more and hold nothing.
func (s *Stream) Close(r int) { s.readers[r].open = false }

// Put copies msg in, for seat to or for Everyone, and returns true. It returns false, counts the
// message and changes nothing if msg is empty or longer than MaxMessage, or if it does not fit
// beside what the open readers have yet to pass: the host then drops or snapshots the slowest
// reader, as a stream that skipped a message would be no use to it.
func (s *Stream) Put(to inductance.Seat, msg []byte) bool {
	n := uint64(len(s.buf))
	size := uint64(streamHead + (len(msg)+3)&^3)
	if len(msg) == 0 || len(msg) > MaxMessage || size > n {
		s.lost++
		return false
	}
	at := s.tail % n
	held := s.held()
	if held == 0 && at != 0 {
		// Nobody holds anything: start again at 0, and the open readers with it, so that a
		// message as large as the ring fits.
		s.tail += n - at
		for i := range s.readers {
			if s.readers[i].open {
				s.readers[i].at = s.tail
			}
		}
		at = 0
	}
	need := size
	if at+size > n {
		need += n - at // The rest of the buffer, skipped.
	}
	if held+need > n {
		s.lost++
		return false
	}
	if need > size {
		binary.LittleEndian.PutUint32(s.buf[at:], 0)
		s.tail += n - at
		at = 0
	}
	binary.LittleEndian.PutUint32(s.buf[at:], uint32(len(msg))|uint32(to)<<24)
	copy(s.buf[at+streamHead:], msg)
	s.tail += size
	return true
}

// held returns the bytes the open readers have yet to pass.
func (s *Stream) held() uint64 {
	if r, held := s.Slowest(); r >= 0 {
		return uint64(held)
	}
	return 0
}

// Next returns reader r's next message, skipping those for other seats, or nil if it has read all.
// The message aliases the buffer, and stays put until Done(r).
func (s *Stream) Next(r int) []byte {
	if at, length := s.next(r); length > 0 {
		return s.buf[at+streamHead : at+streamHead+uint64(length)]
	}
	return nil
}

// Done makes reader r pass its next message, which Next returned. With none, it does nothing.
func (s *Stream) Done(r int) {
	if _, length := s.next(r); length > 0 {
		s.readers[r].at += uint64(streamHead + (length+3)&^3)
	}
}

// next moves reader r past what is not for it, and returns the index and length of its next
// message, or a length of 0 if there is none.
func (s *Stream) next(r int) (at uint64, length int) {
	if len(s.readers) == 0 {
		return 0, 0 // The zero value.
	}
	rd := &s.readers[r]
	n := uint64(len(s.buf))
	for rd.open && rd.at < s.tail {
		at = rd.at % n
		head := binary.LittleEndian.Uint32(s.buf[at:])
		length = int(head & MaxMessage)
		switch to := inductance.Seat(head >> 24); {
		case length == 0:
			rd.at += n - at
		case to != Everyone && to != rd.seat:
			rd.at += uint64(streamHead + (length+3)&^3)
		default:
			return at, length
		}
	}
	return 0, 0
}

// Slowest returns the open reader furthest behind and the bytes it holds, which no message can
// take until it reads on: the reader to drop, or to snapshot again, when Put refuses. It returns
// -1 when no reader is open.
func (s *Stream) Slowest() (r int, held int) {
	r = -1
	for i := range s.readers {
		if rd := &s.readers[i]; rd.open && (r < 0 || rd.at < s.readers[r].at) {
			r = i
		}
	}
	if r < 0 {
		return r, 0
	}
	return r, int(s.tail - s.readers[r].at)
}

// Lost returns how many messages Put refused.
func (s *Stream) Lost() int { return s.lost }
