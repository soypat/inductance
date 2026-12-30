package audio

import (
	"encoding/binary"

	"github.com/soypat/inductance"
)

// Format describes samples: signed 16-bit little-endian PCM, channels interleaved, left first.
type Format struct {
	Rate     uint32 // Frames per second.
	Frames   uint32 // Length. A frame is one sample of every channel.
	Channels uint8  // 1 or 2.
}

// Valid reports whether f describes a sound: neither empty nor of an odd number of channels.
func (f Format) Valid() bool {
	return f.Rate > 0 && f.Frames > 0 && (f.Channels == 1 || f.Channels == 2)
}

// FrameSize returns the bytes per frame.
func (f Format) FrameSize() int { return 2 * int(f.Channels) }

// Size returns the bytes of the whole sound.
func (f Format) Size() int64 { return int64(f.Frames) * int64(f.FrameSize()) }

// Source is the samples of a sound, wherever they live. As with a certificate chain that may be
// in memory or in a file, copying out always works, and a view only if they are addressable.
type Source interface {
	// Format returns the same value for as long as the source is loaded.
	Format() Format
	// ReadPCM copies whole frames, from frame off on, into dst and returns the bytes written.
	// It runs on the audio thread, so it must not block nor allocate. Fewer bytes than fit in
	// dst mean that the rest is not ready yet or that the sound ends. An error means that the
	// source is broken.
	//
	// Players read each frame once and in order. off only goes back to 0, to repeat the sound
	// or to start it again, so a source may forget what it has handed out.
	ReadPCM(dst []byte, off uint32) (n int, err error)
	// View returns all samples without copying them, or false if they are not addressable.
	// The caller must not modify them, and the source must not either while it is loaded: they
	// are read from the audio thread, without locks. Any number of voices may play a source with a view. One
	// without has a single reader, so a player plays it on one voice at a time.
	View() ([]byte, bool)
}

// CheckSource returns the format and view of src, or inductance.ErrFormat if it is not a valid
// sound or its view is too short for its format. Players call it in Load.
func CheckSource(src Source) (f Format, view []byte, err error) {
	f = src.Format()
	if !f.Valid() {
		return f, nil, inductance.ErrFormat
	}
	view, ok := src.View()
	if !ok {
		return f, nil, nil
	}
	if int64(len(view)) < f.Size() {
		return f, nil, inductance.ErrFormat
	}
	return f, view[:f.Size()], nil
}

// Clip is a [Source] in memory. PCM may be at any alignment and is only read, so it can be in
// flash. The caller owns it and lends it with the clip: neither field may change, nor PCM be
// reused, while the clip is loaded in a player: see Player.Loading for when that ends. Many clips may share the same PCM.
type Clip struct {
	Fmt Format
	PCM []byte
}

// Format implements [Source].
func (c *Clip) Format() Format { return c.Fmt }

// View implements [Source].
func (c *Clip) View() ([]byte, bool) { return c.PCM, true }

// ReadPCM implements [Source].
func (c *Clip) ReadPCM(dst []byte, off uint32) (int, error) {
	size := int64(c.Fmt.FrameSize())
	at := int64(off) * size
	if size == 0 || at >= int64(len(c.PCM)) {
		return 0, nil
	}
	n := min(len(dst), len(c.PCM)-int(at))
	n -= n % int(size)
	return copy(dst[:n], c.PCM[at:]), nil
}

// WritePCM writes samples to dst as 16-bit PCM, 2 bytes each, and returns the bytes written: less
// than 2*len(samples) only where dst holds no more whole samples. Samples outside [-1, 1] are
// clamped, and one that is not a number is silence.
func WritePCM(dst []byte, samples []float32) (n int) {
	fits := min(len(dst)/2, len(samples))
	dst = dst[:2*fits]
	for i, x := range samples[:fits] {
		// In Go's WebAssembly min and max of floats are calls, so these are comparisons.
		switch {
		case x > 1:
			x = 1
		case x >= -1: // Most.
		case x == x:
			x = -1
		default: // Not a number.
			x = 0
		}
		binary.LittleEndian.PutUint16(dst[2*i:], uint16(int16(x*32767)))
	}
	return len(dst)
}

// Frame is one stereo sample of an output, left in the low half. In memory that is interleaved
// 16-bit little-endian PCM, and it is the word that TinyGo's machine.I2S.WriteStereo takes.
type Frame uint32

// NewFrame returns the frame of l and r.
func NewFrame(l, r int16) Frame { return Frame(uint16(l)) | Frame(uint16(r))<<16 }

// L returns the left sample.
func (f Frame) L() int16 { return int16(f) }

// R returns the right sample.
func (f Frame) R() int16 { return int16(f >> 16) }
