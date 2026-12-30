package mix

import (
	"sync/atomic"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio"
)

// FrameReader fills dst with the next frames to be heard, all of it. It never blocks. The caller
// owns dst; it is not kept.
type FrameReader interface {
	ReadFrames(dst []audio.Frame)
}

// Output is a sound device. Like audio.Player's, its methods do not block, but for Stop, which
// may wait for a read of the device to end.
type Output interface {
	// Start opens the device at rate frames per second and returns at once. From then on the
	// device reads src, from a single goroutine, thread or interrupt at a time, into buffers of
	// its own.
	Start(rate uint32, src FrameReader) error
	// Poll returns what the device is doing, and why if it failed. A device that nobody else
	// drives, such as one in a microcontroller's super loop, reads src here.
	Poll() (audio.State, error)
	// Stop closes the device. Once it returns, also with an error, src is not read anymore: the
	// player's sounds may change from then on.
	Stop() error
}

var (
	_ audio.Player = (*Player)(nil)
	_ FrameReader  = (*Player)(nil)
)

// Player plays sounds with a [Mixer] on an [Output]. One goroutine, the game's, calls the methods
// of audio.Player, while the output calls ReadFrames from wherever it runs. Commands go from one
// to the other through a queue, so neither ever waits.
type Player struct {
	out   Output
	state audio.State
	bus   [audio.MaxBuses]float32 // Gains as last submitted.
	low   [audio.MaxBuses]float32 // Cutoffs as last submitted.
	room  audio.Cmd               // The last OpRoom.
	queue queue

	// The output's, unless stopped.
	mixer Mixer

	// Written by the output after each read.
	voices, stolen, refused, starved, clipped atomic.Uint32
}

// Configure allocates everything the player will need, cfg.Size() bytes, and sets its output. It
// empties the table of sounds, letting go of every source. It returns ErrBusy unless stopped.
//
// With a nil out the player is running from Start to Stop and the caller is the output: it calls
// ReadFrames, and has to have made its last call before it calls Stop, as an [Output] does. Stop
// itself, and once stopped Load, Start and Configure, touch what ReadFrames uses, without locks.
func (p *Player) Configure(out Output, cfg Config) error {
	if p.state != audio.StateStopped {
		return inductance.ErrBusy
	}
	// The gain and cutoff of every bus must fit, and the room if there is one, which Poll sends first.
	least := 2 * audio.MaxBuses
	if cfg.Room {
		least++
	}
	if cfg.Queue < least || cfg.Queue&(cfg.Queue-1) != 0 || cfg.Queue > 1<<20 {
		return inductance.ErrConfig
	}
	if err := p.mixer.Configure(cfg); err != nil {
		return err
	}
	if len(p.queue.buf) != cfg.Queue {
		p.queue.buf = make([]audio.Cmd, cfg.Queue)
	}
	p.out = out
	for i := range p.bus {
		p.bus[i] = 1
	}
	p.low, p.room = [audio.MaxBuses]float32{}, audio.Cmd{Op: audio.OpRoom}
	return nil
}

// Load implements audio.Player.
//
// Unless stopped, it takes effect at the output's next read, and up to 4 loads may wait for one.
// Voices playing what is replaced are cut.
func (p *Player) Load(id audio.SoundID, src audio.Source) error {
	if p.state == audio.StateStopped {
		return p.mixer.Load(id, src)
	}
	s, err := p.mixer.check(id, src)
	if err != nil {
		return err
	}
	if !p.queue.load(id, s) {
		return inductance.ErrBusy
	}
	return nil
}

// Loading implements audio.Player.
func (p *Player) Loading() bool { return p.queue.loading() }

// Start implements audio.Player.
func (p *Player) Start() error {
	if p.state != audio.StateStopped {
		return inductance.ErrBusy
	}
	if len(p.queue.buf) == 0 {
		return inductance.ErrConfig
	}
	p.mixer.Reset()
	p.publish()
	if p.out != nil {
		if err := p.out.Start(p.mixer.cfg.Rate, p); err != nil {
			return err
		}
	}
	p.state = audio.StateStarting
	_, err := p.Poll()
	return err
}

// Poll implements audio.Player.
func (p *Player) Poll() (audio.State, error) {
	if p.state == audio.StateStopped {
		return p.state, nil
	}
	state, err := audio.StateRunning, error(nil)
	if p.out != nil {
		state, err = p.out.Poll()
	}
	if state == audio.StateRunning && p.state != state {
		var all [2*audio.MaxBuses + 1]audio.Cmd
		cmds := all[:2*audio.MaxBuses]
		for i, g := range p.bus {
			cmds[i] = audio.Cmd{Op: audio.OpBus, Bus: audio.Bus(i), Params: audio.Params{Gain: g}}
			cmds[audio.MaxBuses+i] = audio.Cmd{Op: audio.OpLowPass, Bus: audio.Bus(i), Cutoff: p.low[i]}
		}
		if p.mixer.cfg.Room {
			cmds = append(cmds, p.room)
		}
		if p.queue.write(cmds) < len(cmds) {
			return p.state, nil // The output has not read what it was sent before. Try again.
		}
	}
	p.state = state
	return state, err
}

// Submit implements audio.Player.
func (p *Player) Submit(cmds []audio.Cmd) int {
	n := len(cmds)
	if p.state == audio.StateRunning {
		n = p.queue.write(cmds)
	}
	for i := range cmds[:n] {
		switch c := &cmds[i]; {
		case c.Bus >= audio.MaxBuses:
		case c.Op == audio.OpBus:
			p.bus[c.Bus] = c.Gain
		case c.Op == audio.OpLowPass && c.Cutoff >= 0:
			p.low[c.Bus] = c.Cutoff
		case c.Op == audio.OpRoom:
			p.room = *c
		}
	}
	return n
}

// Stop implements audio.Player.
func (p *Player) Stop() error {
	if p.state == audio.StateStopped {
		return nil
	}
	var err error
	if p.out != nil {
		err = p.out.Stop()
	}
	p.queue.finish(&p.mixer)
	p.state = audio.StateStopped
	return err
}

// Stats implements audio.Player. They are those of the last ReadFrames.
func (p *Player) Stats() audio.Stats {
	return audio.Stats{
		Voices:  int(p.voices.Load()),
		Stolen:  p.stolen.Load(),
		Refused: p.refused.Load(),
		Starved: p.starved.Load(),
		Clipped: p.clipped.Load(),
	}
}

// ReadFrames implements [FrameReader]: it applies the commands submitted so far and mixes. Only
// the output calls it, between Start and Stop.
func (p *Player) ReadFrames(dst []audio.Frame) {
	p.queue.drain(&p.mixer)
	p.mixer.Mix(dst)
	p.publish()
}

func (p *Player) publish() {
	st := p.mixer.Stats()
	p.voices.Store(uint32(st.Voices))
	p.stolen.Store(st.Stolen)
	p.refused.Store(st.Refused)
	p.starved.Store(st.Starved)
	p.clipped.Store(st.Clipped)
}
