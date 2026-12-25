package audio

import (
	"io"
	"sync/atomic"

	"github.com/soypat/inductance"
)

// Stream is a [Source] that reads ahead from a file, or anything else with ReadAt, into a ring.
// The host calls Poll, on the goroutine it picks; the player reads on its own. It locks nothing.
//
// After the last frame the ring goes on with the first ones, so a loop has no seam and the sound
// is ready to start again.
type Stream struct {
	r    io.ReaderAt
	base int64
	fmt  Format
	ring []byte
	mask uint32

	head atomic.Uint32 // Bytes written to the ring, modulo 2^32. Written by Poll.
	tail atomic.Uint32 // Bytes read from it. Written by ReadPCM.

	// A jump that the reader asks for: it reads nothing until Poll has answered.
	want  atomic.Uint32 // Frame to go to.
	asked atomic.Uint32 // Jumps asked for.
	done  atomic.Uint32 // Jumps answered.

	fill uint32 // Next frame to read from r. Poll's.
	next uint32 // Next frame to hand out. ReadPCM's.
}

// Configure sets where the samples are: f.Size() bytes of r from base on. ring's length must be a
// power of two and cover the time between two Polls: 8 KB hold 93 ms of 22 kHz stereo. Call Poll
// once before playing.
//
// The caller lends r and ring to the stream until it is configured again. Only Poll uses r, on
// the goroutine that calls it. Do not call Configure during a Poll, nor while the stream is
// loaded in a player that is not stopped; see Player.Loading for when that ends.
func (s *Stream) Configure(r io.ReaderAt, base int64, f Format, ring []byte) error {
	n := len(ring)
	if r == nil || base < 0 || n < 4 || n&(n-1) != 0 || n > 1<<30 {
		return inductance.ErrConfig
	}
	if !f.Valid() {
		return inductance.ErrFormat
	}
	*s = Stream{r: r, base: base, fmt: f, ring: ring, mask: uint32(n - 1)}
	return nil
}

// Poll fills the ring. It blocks for as long as the reader's ReadAt does. An error of ReadAt is
// returned, and the next Poll tries again.
func (s *Stream) Poll() error {
	head := s.head.Load()
	if a := s.asked.Load(); a != s.done.Load() {
		// The reader waits, so its tail stands still: drop everything up to it.
		s.fill = s.want.Load()
		head = s.tail.Load()
		s.head.Store(head)
		defer s.done.Store(a)
	}
	size := uint32(s.fmt.FrameSize())
	// Every turn reads at least one frame into the space free at the start.
	for free := uint32(len(s.ring)) - (head - s.tail.Load()); free > 0; {
		at := head & s.mask
		n := min(free, uint32(len(s.ring))-at)
		if left := int64(s.fmt.Frames-s.fill) * int64(size); int64(n) > left {
			n = uint32(left)
		}
		got, err := s.r.ReadAt(s.ring[at:at+n], s.base+int64(s.fill)*int64(size))
		if got < int(n) {
			if err == nil || err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return err
		}
		head += n
		free -= n
		s.head.Store(head)
		if s.fill += n / size; s.fill == s.fmt.Frames {
			s.fill = 0
		}
	}
	return nil
}

// Format implements [Source].
func (s *Stream) Format() Format { return s.fmt }

// View implements [Source]: there is none.
func (s *Stream) View() ([]byte, bool) { return nil, false }

// ReadPCM implements [Source].
func (s *Stream) ReadPCM(dst []byte, off uint32) (int, error) {
	if off >= s.fmt.Frames {
		return 0, nil
	}
	if off != s.next {
		s.next = off
		s.want.Store(off)
		s.asked.Add(1)
	}
	if s.asked.Load() != s.done.Load() {
		return 0, nil
	}
	size := uint32(s.fmt.FrameSize())
	tail := s.tail.Load()
	n := min(int64(len(dst)), int64(s.head.Load()-tail), int64(s.fmt.Frames-off)*int64(size))
	n -= n % int64(size)
	c := copy(dst[:n], s.ring[tail&s.mask:])
	copy(dst[c:n], s.ring)
	s.tail.Store(tail + uint32(n))
	if s.next += uint32(n) / size; s.next == s.fmt.Frames {
		s.next = 0
	}
	return int(n), nil
}
