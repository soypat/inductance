package toy_test

import (
	"errors"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/arena"
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/lockstep"
	"github.com/soypat/inductance/lockstep/internal/toy"
	"github.com/soypat/inductance/rng"
	"github.com/soypat/intrusive"
)

// An input decodes from the bytes it appends, and from no other length: a log cut or padded
// mid-input does not replay.
func TestDecode(t *testing.T) {
	in := toy.Input{{Aim: 0x1234, Buttons: toy.BtnFire}, {Aim: 0xfedc, Buttons: 0x8000}}
	b := in.Append([]byte{0xaa})[1:]
	for _, tc := range []struct {
		name string
		b    []byte
		want error
	}{
		{"as appended", b, nil},
		{"empty", nil, inductance.ErrFormat},
		{"cut short", b[:len(b)-1], inductance.ErrFormat},
		{"padded", append(b[:len(b):len(b)], 0), inductance.ErrFormat},
	} {
		var got toy.Input
		err := toy.Decode(tc.b, &got)
		if !errors.Is(err, tc.want) || err == nil && got != in {
			t.Errorf("%s: got %v and %v, want %v", tc.name, got, err, tc.want)
		}
	}
}

// The arena keeps its books over games with many kills: after every tick the LAOT is sound,
// every cluster is a mover at its own slot, and every shard rides a cluster; and the games kill
// shards alone and clusters with their shards, so both paths ran.
func TestArena(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3} {
		s := toy.New(seed)
		var w lockstep.Watch[toy.World, toy.Input]
		w.Configure([]lockstep.Check[toy.World, toy.Input]{toy.InArena, toy.ArenaKept()}, make([]lockstep.Finding, 0, 16))
		w.Reset(s.State())
		r, noise := rng.New(seed), rng.New(seed+1)
		var shards, clusters int // Killed: shards alone, clusters with shards.
		for range 3000 {
			in := toy.Input{toy.Think(s, 0, toy.Aimbot, &noise)}
			in[1] = toy.Cmd{Aim: fix.Angle(r.Uint32()), Buttons: uint16(r.Uint32() & 1)}
			s.Step(&in)
			w.Observe(s.Tick, s.State(), &in)
			if len(w.All()) != 0 {
				t.Fatalf("seed %d tick %d: %+v", seed, s.Tick, w.All())
			}
			if err := s.Targets().Check(); err != nil {
				t.Fatalf("seed %d tick %d: %v", seed, s.Tick, err)
			}
			for _, h := range s.Dead[:s.Dying.Len] {
				switch d := s.Targets().Resolve(h); {
				case d.Kind() == toy.Shard:
					shards++
				case d.HasChildren():
					clusters++
				}
			}
		}
		if shards == 0 || clusters == 0 {
			t.Errorf("seed %d: killed %d shards and %d clusters with shards", seed, shards, clusters)
		}
	}
}

// A target killed this tick is no target until it is freed: the next aim goes to another.
func TestDeadAreNoTargets(t *testing.T) {
	s := toy.New(1)
	l := s.Targets()
	l.Clear()
	s.Moving, s.Movers = arena.Header{}, [toy.Clusters]intrusive.Handle{}
	var m arena.List
	m.Attach(&s.Moving, s.Movers[:])
	place := func(x, y fix.Q) intrusive.Handle {
		c := l.New(toy.Cluster)
		pos, _ := m.Add(c.Handle())
		c.Set(toy.Target{Pos: fix.Vec2{X: x, Y: y}, Slot: uint32(pos)})
		return c.Handle()
	}
	half := func(n int) fix.Q { return fix.Int(n) + fix.Half }
	a := place(half(2), half(0)) // Two east of player 0, the nearest.
	place(half(0), half(3))      // Three north.
	place(half(7), half(0))      // Behind a, east.
	place(half(7), half(6))
	east, north := fix.Angle(0), fix.Angle(1<<14)
	in := toy.Input{{Aim: east, Buttons: toy.BtnFire}}
	s.Step(&in)
	noise := rng.New(1)
	if s.Players[0].Score != 1 || !l.Resolve(a).IsValid() {
		t.Fatalf("the shot east scored %d, and the target it killed is gone: %v", s.Players[0].Score, !l.Resolve(a).IsValid())
	}
	if aim := toy.Think(s, 0, toy.Aimbot, &noise).Aim; aim != north {
		t.Errorf("the aimbot aims at %d after killing the target east, want %d, north", aim, north)
	}
}

// A tick and its checks allocate nothing.
func TestStepDoesNotAllocate(t *testing.T) {
	s := toy.New(1)
	var w lockstep.Watch[toy.World, toy.Input]
	w.Configure([]lockstep.Check[toy.World, toy.Input]{toy.InArena, toy.ScoreKept, toy.ArenaKept(), toy.Snap(fix.Degrees(fix.Int(20))), toy.Tracking(fix.Degrees(fix.Int(3)), 20)}, make([]lockstep.Finding, 0, 1024))
	w.Reset(s.State())
	noise := rng.New(2)
	var in toy.Input // Reused, as a game's input buffer is: the checks are func values, which in escapes to.
	if n := testing.AllocsPerRun(500, func() {
		in = toy.Input{toy.Think(s, 0, toy.Aimbot, &noise), toy.Think(s, 1, toy.Wallhack, &noise)}
		s.Step(&in)
		w.Observe(s.Tick, s.State(), &in)
		w.Clear()
	}); n != 0 {
		t.Errorf("%v allocations per tick", n)
	}
}

// BenchmarkStep steps the toy on garbage input that fires a quarter of the time.
func BenchmarkStep(b *testing.B) {
	s := toy.New(1)
	r := rng.New(2)
	var in toy.Input
	for b.Loop() {
		for i := range in {
			in[i] = toy.Cmd{Aim: fix.Angle(r.Uint32()), Buttons: uint16(r.Uint32() & 3 / 3)}
		}
		s.Step(&in)
	}
}
