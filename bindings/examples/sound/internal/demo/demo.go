// Package demo is the sound example without its player: a hum that circles the listener, shots
// around it, and a tune streamed as if from a file.
package demo

import (
	"bytes"
	"math"
	"math/rand/v2"

	"github.com/soypat/geometry/ms3"
	"github.com/soypat/inductance/audio"
)

// Rate is the output rate to configure a mixer with. The sounds are made at half of it.
const Rate = 48000

// The sounds, and as many as a player needs slots for.
const (
	hum audio.SoundID = iota
	shot
	tune
	NumSounds
)

// Voices is few enough that shots run out of them now and then.
const Voices = 12

const (
	effects audio.Bus = iota
	music
)

const (
	humKey audio.Key = 1 + iota
	tuneKey
)

// Demo plays the example on an audio.Player.
type Demo struct {
	player   audio.Player
	list     audio.List
	listener audio.Listener
	stream   audio.Stream
	rng      *rand.Rand
	nextShot float64
	state    audio.State
}

// Configure makes the sounds, loads them into p and starts it.
func (d *Demo) Configure(p audio.Player) error {
	const rate = Rate / 2
	*d = Demo{
		player:   p,
		listener: audio.Listener{Right: ms3.Vec{X: 1}, Rolloff: 0.02, Far: 60},
		rng:      rand.New(rand.NewPCG(1, 2)),
		nextShot: 1,
	}
	d.list.Reset(make([]audio.Cmd, 0, 64))

	clip := func(channels uint8, samples []float32) *audio.Clip {
		return &audio.Clip{
			Fmt: audio.Format{Rate: rate, Frames: uint32(len(samples) / int(channels)), Channels: channels},
			PCM: audio.AppendPCM(nil, samples),
		}
	}
	// One second holds whole waves, so it repeats without a seam.
	humming := make([]float32, rate)
	for i := range humming {
		t := float64(i) / rate
		humming[i] = float32(0.3*math.Sin(2*math.Pi*110*t) + 0.15*math.Sin(2*math.Pi*221*t) + 0.1*math.Sin(2*math.Pi*331*t))
	}
	bang := make([]float32, rate/2)
	low := 0.0
	for i := range bang {
		t := float64(i) / rate
		low += 0.25 * (d.rng.Float64()*2 - 1 - low)
		bang[i] = float32(math.Exp(-14*t) * math.Tanh(4*low+math.Sin(2*math.Pi*70*t)))
	}
	var tuning []float32 // Stereo: every note leans to one side.
	for i, note := range []float64{0, 3, 7, 10, 12, 10, 7, 3} {
		f := 220 * math.Pow(2, note/12)
		side := float32(i%2) * 0.6
		for j := range rate / 4 {
			t := float64(j) / rate
			x := float32(0.3 * math.Sin(2*math.Pi*f*t) * math.Exp(-9*t) * min(1, 200*t))
			tuning = append(tuning, x*(1-side), x*(0.4+side))
		}
	}
	file := clip(2, tuning)
	if err := d.stream.Configure(bytes.NewReader(file.PCM), 0, file.Fmt, make([]byte, 1<<15)); err != nil {
		return err
	}
	if err := d.stream.Poll(); err != nil {
		return err
	}
	for id, src := range map[audio.SoundID]audio.Source{hum: clip(1, humming), shot: clip(1, bang), tune: &d.stream} {
		if err := p.Load(id, src); err != nil {
			return err
		}
	}
	return p.Start()
}

// Step submits what is heard at time t, in seconds, as a game does once per frame.
func (d *Demo) Step(t float64) (audio.State, error) {
	if err := d.stream.Poll(); err != nil {
		return d.state, err
	}
	state, err := d.player.Poll()
	if err != nil {
		return state, err
	}
	d.state = state
	circle := ms3.Vec{X: 6 * float32(math.Sin(t)), Y: 6 * float32(math.Cos(t))}
	if p, ok := d.listener.Hear(circle, 0.8); ok {
		d.list.Loop(humKey, hum, effects, 100, p)
	}
	d.list.Loop(tuneKey, tune, music, 255, audio.Params{Gain: 1, Rate: 1})
	// The music makes room for the shots every other 4 seconds.
	level := float32(0.7)
	if int(t/4)%2 == 1 {
		level = 0.2
	}
	d.list.SetBus(music, level)
	for ; d.nextShot < t; d.nextShot += 0.05 + 0.4*d.rng.Float64() {
		at := ms3.Vec{X: 40 * (d.rng.Float32() - 0.5), Y: 40 * (d.rng.Float32() - 0.5)}
		if t-d.nextShot > 0.5 {
			continue // Late, for example after a hidden tab.
		}
		if p, ok := d.listener.Hear(at, 0.9); ok {
			p.Rate = 0.8 + 0.4*d.rng.Float32()
			d.list.Play(shot, effects, 10, p)
		}
	}
	d.list.Flush(d.player)
	return state, nil
}

// Dropped returns how many commands never reached the player.
func (d *Demo) Dropped() int { return d.list.Dropped() }
