// Package soundoto plays an audio/mix mixer on the speakers through oto: PulseAudio or ALSA on
// Linux, Core Audio on macOS, WASAPI on Windows and an AudioWorklet in browsers. None of them
// needs cgo.
package soundoto

import (
	"encoding/binary"
	"io"
	"runtime"
	"sync"
	"time"

	"github.com/ebitengine/oto/v3"
	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio"
	"github.com/soypat/inductance/audio/mix"
)

var _ mix.Output = (*Output)(nil)

// Output is a [mix.Output] on the system's default device. oto has one context per process, for
// good: use a single Output, always at the same rate. Like every use of oto it runs goroutines,
// and allocates a little each time the device asks for sound.
//
// The mixer's frames go into a buffer inside the Output, and from there into oto's own. Stop
// waits for a read to end and lets go of the mixer; oto may then go on asking, and gets silence.
//
// The zero value is ready to use.
type Output struct {
	// Latency is the length of each of the two buffers between the mixer and the speakers, the
	// device's and oto's. Set it before the first Start. 0 is 30 ms, or 80 ms in browsers, where
	// the page's one thread both draws and mixes and a frame longer than that is heard.
	Latency time.Duration

	ctx     *oto.Context
	ready   <-chan struct{}
	player  *oto.Player
	rate    uint32
	started bool
	src     source
}

// source hands oto the frames of a mixer, or silence while there is none.
type source struct {
	mu     sync.Mutex // Held while reading, and by Start and Stop only.
	src    mix.FrameReader
	frames [512]audio.Frame
}

// Start implements [mix.Output].
func (o *Output) Start(rate uint32, src mix.FrameReader) error {
	if o.started {
		return inductance.ErrBusy
	}
	if src == nil || o.ctx != nil && rate != o.rate {
		return inductance.ErrConfig
	}
	if o.ctx == nil {
		latency := o.Latency
		if latency <= 0 {
			latency = 30 * time.Millisecond
			if runtime.GOOS == "js" {
				latency = 80 * time.Millisecond
			}
		}
		ctx, ready, err := oto.NewContext(&oto.NewContextOptions{
			SampleRate:   int(rate),
			ChannelCount: 2,
			Format:       oto.FormatSignedInt16LE,
			BufferSize:   latency,
		})
		if err != nil {
			return err
		}
		o.ctx, o.ready, o.rate = ctx, ready, rate
		o.player = ctx.NewPlayer(&o.src)
		o.player.SetBufferSize(4 * int(int64(latency)*int64(rate)/int64(time.Second)))
	} else if o.isReady() {
		if err := o.ctx.Resume(); err != nil {
			return err
		}
	}
	o.src.set(src)
	o.started = true
	o.player.Play()
	return nil
}

// Poll implements [mix.Output]. In a browser it runs after the user's first click or key.
func (o *Output) Poll() (audio.State, error) {
	if !o.started {
		return audio.StateStopped, nil
	}
	if !o.isReady() {
		return audio.StateStarting, nil
	}
	err := o.ctx.Err()
	if err == nil {
		err = o.player.Err()
	}
	if err != nil {
		return audio.StateFailed, err
	}
	return audio.StateRunning, nil
}

// Stop implements [mix.Output]. The device is suspended, as oto cannot close it.
func (o *Output) Stop() error {
	if !o.started {
		return nil
	}
	o.started = false
	o.src.set(nil) // Waits for a read to end.
	if !o.isReady() || o.ctx.Err() != nil {
		return nil // The player goes on with silence.
	}
	o.player.Pause()
	if _, err := o.player.Seek(0, io.SeekStart); err != nil { // Drops what is buffered.
		return err
	}
	return o.ctx.Suspend()
}

func (o *Output) isReady() bool {
	select {
	case <-o.ready:
		return true
	default:
		return false
	}
}

func (s *source) set(src mix.FrameReader) {
	s.mu.Lock()
	s.src = src
	s.mu.Unlock()
}

// Seek lets oto drop its buffer. There is no position to move.
func (s *source) Seek(int64, int) (int64, error) { return 0, nil }

// Read implements io.Reader for oto.
func (s *source) Read(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b = b[:len(b)&^3]
	if s.src == nil {
		clear(b)
		return len(b), nil
	}
	for at := 0; at < len(b); {
		f := s.frames[:min(len(s.frames), (len(b)-at)/4)]
		s.src.ReadFrames(f)
		for _, x := range f {
			binary.LittleEndian.PutUint32(b[at:], uint32(x))
			at += 4
		}
	}
	return len(b), nil
}
