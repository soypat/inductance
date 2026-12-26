package toy_test

import (
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/arena"
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/lockstep"
	"github.com/soypat/inductance/lockstep/internal/toy"
	"github.com/soypat/inductance/rng"
	"github.com/soypat/intrusive"
)

// A move takes its sender to the centre of an open cell. One from no player, to a wall or
// outside the arena, or of another kind, changes nothing but the count of refusals.
func TestMove(t *testing.T) {
	centre := func(x, y int) fix.Vec2 { return fix.Vec2{X: fix.Int(x) + fix.Half, Y: fix.Int(y) + fix.Half} }
	start := toy.New(1).Players
	for _, tc := range []struct {
		name    string
		c       inductance.Command
		want    [toy.Players]fix.Vec2
		refused uint32
	}{
		{"player 1 to an open cell", inductance.Command{Kind: toy.Move, From: 1, Args: [3]int32{2, 2}}, [2]fix.Vec2{start[0].Pos, centre(2, 2)}, 0},
		{"player 0 to the far corner", inductance.Command{Kind: toy.Move, From: 0, Args: [3]int32{7, 7}}, [2]fix.Vec2{centre(7, 7), start[1].Pos}, 0},
		{"into a wall", inductance.Command{Kind: toy.Move, From: 0, Args: [3]int32{3, 1}}, [2]fix.Vec2{start[0].Pos, start[1].Pos}, 1},
		{"outside, east", inductance.Command{Kind: toy.Move, From: 0, Args: [3]int32{8, 0}}, [2]fix.Vec2{start[0].Pos, start[1].Pos}, 1},
		{"outside, south", inductance.Command{Kind: toy.Move, From: 0, Args: [3]int32{0, -1}}, [2]fix.Vec2{start[0].Pos, start[1].Pos}, 1},
		{"from a seat with no player", inductance.Command{Kind: toy.Move, From: 2, Args: [3]int32{2, 2}}, [2]fix.Vec2{start[0].Pos, start[1].Pos}, 1},
		{"from the host", inductance.Command{Kind: toy.Move, From: inductance.Host, Args: [3]int32{2, 2}}, [2]fix.Vec2{start[0].Pos, start[1].Pos}, 1},
		{"of an engine kind", inductance.Command{Kind: inductance.CommandJoin, From: inductance.Host, Args: [3]int32{0}}, [2]fix.Vec2{start[0].Pos, start[1].Pos}, 1},
	} {
		s := toy.New(1)
		cmds := [1]inductance.Command{tc.c}
		var ctl [toy.Players]toy.Cmd
		s.Step(&toy.Input{Controls: ctl[:], Commands: cmds[:]})
		if got := [2]fix.Vec2{s.Players[0].Pos, s.Players[1].Pos}; got != tc.want || s.Refused != tc.refused {
			t.Errorf("%s: players at %v with %d refused, want %v with %d", tc.name, got, s.Refused, tc.want, tc.refused)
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
			ctl := [toy.Players]toy.Cmd{toy.Think(s, 0, toy.Aimbot, &noise), {Aim: fix.Angle(r.Uint32()), Buttons: uint16(r.Uint32() & 1)}}
			in := toy.Input{Controls: ctl[:]}
			s.Step(&in)
			w.Observe(s.Tick, s.State(), &in)
			if len(w.All()) != 0 {
				t.Fatalf("seed %d tick %d: %+v", seed, s.Tick, w.All())
			}
			if err := s.Targets().Check(); err != nil {
				t.Fatalf("seed %d tick %d: %v", seed, s.Tick, err)
			}
			for _, h := range s.Dead[:s.Dying.Len] {
				switch d := s.Targets().AtRef(h); {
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
	s.Moving, s.Movers = arena.Header{}, [toy.Clusters]intrusive.Ref{}
	var m arena.List
	m.Attach(&s.Moving, s.Movers[:])
	place := func(x, y fix.Q) intrusive.Ref {
		c := l.New(toy.Cluster)
		pos, _ := m.Add(c.Ref())
		c.Set(toy.Target{Pos: fix.Vec2{X: x, Y: y}, Slot: uint32(pos)})
		return c.Ref()
	}
	half := func(n int) fix.Q { return fix.Int(n) + fix.Half }
	a := place(half(2), half(0)) // Two east of player 0, the nearest.
	place(half(0), half(3))      // Three north.
	place(half(7), half(0))      // Behind a, east.
	place(half(7), half(6))
	east, north := fix.Angle(0), fix.Angle(1<<14)
	ctl := [toy.Players]toy.Cmd{{Aim: east, Buttons: toy.BtnFire}}
	s.Step(&toy.Input{Controls: ctl[:]})
	noise := rng.New(1)
	if s.Players[0].Score != 1 || !l.AtRef(a).IsValid() {
		t.Fatalf("the shot east scored %d, and the target it killed is gone: %v", s.Players[0].Score, !l.AtRef(a).IsValid())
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
	var ( // Reused, as a game's input buffers are: the checks are func values, which in escapes to.
		ctl  [toy.Players]toy.Cmd
		cmds [1]inductance.Command
		in   = toy.Input{Controls: ctl[:], Commands: cmds[:]}
	)
	if n := testing.AllocsPerRun(500, func() {
		ctl = [toy.Players]toy.Cmd{toy.Think(s, 0, toy.Aimbot, &noise), toy.Think(s, 1, toy.Wallhack, &noise)}
		cmds[0] = inductance.Command{Kind: toy.Move, From: inductance.Seat(s.Tick % 3), Args: [3]int32{int32(s.Tick % 9), 2}}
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
	var ctl [toy.Players]toy.Cmd
	in := toy.Input{Controls: ctl[:]}
	for b.Loop() {
		for i := range ctl {
			ctl[i] = toy.Cmd{Aim: fix.Angle(r.Uint32()), Buttons: uint16(r.Uint32() & 3 / 3)}
		}
		s.Step(&in)
	}
}
