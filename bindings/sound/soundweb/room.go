//go:build js

package soundweb

import (
	"encoding/binary"
	"math"
	"syscall/js"

	"github.com/soypat/inductance/audio"
	"github.com/soypat/inductance/audio/mix"
)

const (
	roomKinds  = 6 // Rooms that the browser keeps.
	roomChunks = 2 // How many chunks of one are made per Poll: 1 ms of the page's time.
)

// room is what comes back of the voices. The network of delays of audio/mix cannot be built of the browser's nodes: Chrome gives what goes in a
// circle a block of 128 frames too late, or not, in no order that it promises, and the circle then grows louder. So the browser convolves
// with what that network makes of an impulse. It keeps the last rooms, 0.9 MB for each second and room, and works only on those that sound.
//
// The voices go into in, then through onset into the gate of every room and out of it to the bus.
type room struct {
	in    js.Value // GainNode, undefined before there was a room.
	onset js.Value // DelayNode.
	out   js.Value // GainNode.
	bus   audio.Bus
	want  audio.Cmd // The last OpRoom.
	kinds [roomKinds]roomKind
	now   int // The kind whose gate is open, or -1.

	// One is made at a time, over some Polls. The buffer is the browser's.
	echo   mix.Echo
	making int // Its kind, or -1.
	buffer js.Value
	frames int // Its length,
	done   int // and how many are made.
}

type roomKind struct {
	decay      uint16 // 0 for none.
	cutoff     float32
	gate, node js.Value // GainNode, ConvolverNode.
	joined     bool     // The gate is on the onset,
	over       float64  // until this time of the context, if it is not open.
}

func (r *room) build(ctx js.Value) {
	r.in, r.onset, r.out = ctx.Call("createGain"), ctx.Call("createDelay", 1), ctx.Call("createGain")
	r.in.Set("channelCount", 1) // Both sides in one.
	r.in.Set("channelCountMode", "explicit")
	r.in.Call("connect", r.onset)
	r.now, r.making = -1, -1
}

// setRoom changes the room to p.room.want, over fade seconds. If there is none like it, it is made, and until then the nearest is heard.
func (p *Player) setRoom(now, fade float64) {
	r := &p.room
	c := &r.want
	if c.DecayMs == 0 {
		if !r.in.IsUndefined() {
			r.open(-1, now, fade)
		}
		return
	}
	if r.in.IsUndefined() {
		r.build(p.ctx)
		r.bus = audio.MaxBuses // None yet.
	}
	if r.bus != c.Bus {
		r.bus = c.Bus
		r.out.Call("disconnect")
		r.out.Call("connect", p.buses[c.Bus])
	}
	glide(r.onset.Get("delayTime"), float32(min(c.OnsetMs, audio.MaxOnsetMs))/1000, now, fade)
	best, off := r.now, math.Inf(1)
	for i := range r.kinds {
		k := &r.kinds[i]
		if i == r.making || k.decay == 0 {
			continue
		}
		if k.decay == c.DecayMs && k.cutoff == c.Cutoff {
			r.open(i, now, fade)
			return
		}
		if o := math.Abs(math.Log(float64(k.decay) / float64(c.DecayMs))); o < off || o == off && i == r.now {
			best, off = i, o
		}
	}
	r.open(best, now, fade)
	if r.making < 0 {
		p.beginRoom(now)
	}
}

// open opens the gate of kind i and closes that of the one before, which goes on sounding by what it holds.
func (r *room) open(i int, now, fade float64) {
	if i == r.now {
		return
	}
	if r.now >= 0 {
		k := &r.kinds[r.now]
		glide(k.gate.Get("gain"), 0, now, fade)
		k.over = now + 2*fade + float64(k.decay)/1000
	}
	if r.now = i; i >= 0 {
		k := &r.kinds[i]
		if !k.joined {
			k.joined = true
			r.onset.Call("connect", k.gate)
		}
		glide(k.gate.Get("gain"), 1, now, fade)
	}
}

// beginRoom begins to make the room that is wanted, in place of the one that was left the longest time ago.
func (p *Player) beginRoom(now float64) {
	r := &p.room
	best := -1
	for i := range r.kinds {
		if i != r.now && !r.kinds[i].joined && (best < 0 || r.kinds[i].over < r.kinds[best].over) {
			best = i
		}
	}
	rate := uint32(p.ctx.Get("sampleRate").Float())
	if best < 0 || r.echo.Configure(rate, r.want) != nil {
		return // All of them sound. It is asked for again.
	}
	if k := &r.kinds[best]; !k.node.IsUndefined() {
		k.node.Call("disconnect")
		k.gate.Call("disconnect")
	}
	r.making, r.done = best, 0
	r.kinds[best] = roomKind{decay: r.want.DecayMs, cutoff: r.want.Cutoff}
	r.frames = int(uint64(min(max(r.want.DecayMs, audio.MinDecayMs), audio.MaxDecayMs)) * uint64(rate) / 1000)
	r.buffer = js.Global().Get("AudioBuffer").New(map[string]any{"length": r.frames, "numberOfChannels": 2, "sampleRate": int(rate)})
}

// makeRoom goes on with the room that is being made, and opens it once it is whole. It cuts off those that are over.
func (p *Player) makeRoom(now float64) {
	r := &p.room
	if r.in.IsUndefined() {
		return
	}
	for i := range r.kinds {
		if k := &r.kinds[i]; k.joined && i != r.now && now >= k.over {
			k.gate.Call("disconnect")
			k.gate.Call("connect", k.node)
			r.onset.Call("disconnect", k.gate)
			k.joined = false
		}
	}
	if r.making < 0 {
		if r.want.DecayMs != 0 && (r.now < 0 || r.kinds[r.now].decay != r.want.DecayMs || r.kinds[r.now].cutoff != r.want.Cutoff) {
			p.setRoom(now, roomFade)
		}
		return
	}
	var sides [2][chunkLen / 4]float32
	for range 4 * roomChunks {
		n := min(r.frames-r.done, len(sides[0]))
		if n == 0 {
			break
		}
		r.echo.Read(sides[0][:n], sides[1][:n])
		for ch := range sides {
			for i, x := range sides[ch][:n] {
				binary.LittleEndian.PutUint32(p.floats[4*i:], math.Float32bits(x))
			}
			js.CopyBytesToJS(p.raw, p.floats[:4*n])
			r.buffer.Call("copyToChannel", p.chunk.Call("subarray", 0, n), ch, r.done)
		}
		r.done += n
	}
	if r.done < r.frames {
		return
	}
	k := &r.kinds[r.making]
	k.gate, k.node = p.ctx.Call("createGain"), p.ctx.Call("createConvolver")
	k.gate.Get("gain").Set("value", 0)
	k.node.Set("normalize", false)
	k.node.Set("buffer", r.buffer)
	k.gate.Call("connect", k.node)
	k.node.Call("connect", r.out)
	r.making, r.buffer = -1, js.Value{}
	p.setRoom(now, roomFade)
}

const roomFade = 0.06 // Seconds over which a room comes in that was not there when it was asked for.
