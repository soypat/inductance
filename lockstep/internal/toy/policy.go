package toy

import (
	"github.com/soypat/inductance/arena"
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/lockstep"
	"github.com/soypat/inductance/rng"
	"github.com/soypat/intrusive"
)

// Policy is how a player makes its input.
type Policy uint8

const (
	Honest   Policy = iota // Turns toward the nearest visible target at a human speed, and fires when on it.
	Aimbot                 // Aims straight at the nearest visible target and fires.
	Wallhack               // Turns like Honest, but follows the nearest target even behind walls.
	Watcher                // Turns like Honest, and never fires: it follows a visible target for long.
)

// turn is the most an honest player turns in a tick: 5 degrees, 150 a second at 30 ticks.
var turn = fix.Degrees(fix.Int(5))

// Think returns the input of player i under policy p, from the state of s as of its last Step.
// noise is the player's own generator: it belongs to the view, not the world.
func Think(s *Sim, i int, p Policy, noise *rng.PCG32) Cmd {
	w := &s.World
	me := &w.Players[i]
	c := Cmd{Aim: me.Aim}
	var (
		at    fix.Vec2
		found bool
		near  fix.Wide
	)
	for k := range w.Things {
		pos, ok := s.Target(k)
		if !ok || p != Wallhack && !w.Visible(me.Pos, pos) {
			continue
		}
		if d := pos.Sub(me.Pos).LenSq(); !found || d < near {
			at, found, near = pos, true, d
		}
	}
	if !found {
		return c
	}
	bearing := at.Sub(me.Pos).Angle()
	if p == Aimbot {
		c.Aim = bearing
	} else {
		d := diff(me.Aim, bearing)
		d = min(max(d, -int32(turn)), int32(turn)) + int32(noise.IntN(2*int(fix.Degrees(fix.One))+1)) - int32(fix.Degrees(fix.One))
		c.Aim = me.Aim + fix.Angle(d)
	}
	if p != Watcher && abs(diff(c.Aim, bearing)) < int32(fix.Degrees(2*fix.One)) && w.Visible(me.Pos, at) {
		c.Buttons |= BtnFire
	}
	return c
}

// diff returns the signed turn from a to b, in angle units.
func diff(a, b fix.Angle) int32 { return int32(int16(b - a)) }

func abs(v int32) int32 { return max(v, -v) }

// The checks the tests watch the toy with. The first three find bugs; the others find cheats.

// InArena reports a cluster outside the arena or inside a wall; the subject is its slot. A shard
// rides beside its cluster, and may overlap a wall.
func InArena(_, next *World, _ *Input, f *lockstep.Findings) {
	for j := range next.Things {
		if t := &next.Things[j]; t.Kind() == Cluster && next.Wall(t.V.Pos) {
			f.Report(uint16(j), int32(t.V.Pos.X), int32(t.V.Pos.Y))
		}
	}
}

// ScoreKept reports a score that dropped, or rose by more than a kill; the subject is the player.
func ScoreKept(prev, next *World, _ *Input, f *lockstep.Findings) {
	for i := range next.Players {
		if a, b := prev.Players[i].Score, next.Players[i].Score; b < a || b > a+1 {
			f.Report(uint16(i), int32(a), int32(b))
		}
	}
}

// ArenaKept returns a check that reports the bookkeeping of the arena gone wrong. The subject
// says what:
//   - 0: the arena or the movers were full; A and B count the refusals.
//   - 1: a mover that is freed, or whose Slot is not its position; A is the position, B the slot.
//   - 2: a cluster that is not a mover; A is its slot of Things.
//   - 3: a shard whose parent is not a cluster, or that is not beside it; A is its slot, B its
//     parent's.
//
// It keeps its own View, made once.
func ArenaKept() lockstep.Check[World, Input] {
	var v View
	return func(_, next *World, _ *Input, f *lockstep.Findings) {
		if v.Attach(next) != nil {
			f.Report(0, -1, -1)
			return
		}
		arenaKept(next, &v.things, &v.movers, f)
	}
}

func arenaKept(next *World, l *intrusive.LAOT[Target, Kind], m *arena.List, f *lockstep.Findings) {
	if l.Full() != 0 || m.Full() != 0 {
		f.Report(0, int32(l.Full()), int32(m.Full()))
	}
	for pos, h := range m.All() {
		if c := l.Resolve(h); !c.IsValid() || c.Value().Slot != uint32(pos) {
			f.Report(1, int32(pos), int32(c.Value().Slot))
		}
	}
	for j := range next.Things {
		ref := l.Ref(uint32(j))
		switch next.Things[j].Kind() {
		case Cluster:
			if m.Index(ref.Handle()) < 0 {
				f.Report(2, int32(j), 0)
			}
		case Shard:
			p := ref.Parent()
			if d := ref.Value().Pos.Sub(p.Value().Pos).Len(); p.Kind() != Cluster || (d-beside).Abs() > fix.One/64 {
				f.Report(3, int32(j), int32(p.Idx()))
			}
		}
	}
}

// Snap returns a check that reports a kill made on a tick in which the aim moved more than limit:
// no hand turns that fast and hits. A is the turn, in angle units.
func Snap(limit fix.Angle) lockstep.Check[World, Input] {
	return func(prev, next *World, _ *Input, f *lockstep.Findings) {
		for i := range next.Players {
			if next.Players[i].Score > prev.Players[i].Score {
				if d := abs(diff(prev.Players[i].Aim, next.Players[i].Aim)); d > int32(limit) {
					f.Report(uint16(i), d, 0)
				}
			}
		}
	}
}

// Tracking returns a check that reports a player whose aim followed a target hidden behind a
// wall for ticks ticks running: the aim moved, stayed within eps of the hidden target, and was on
// no visible one. An aim that rests while a hidden target crosses it, or that follows a visible
// target with a hidden one behind it, follows nothing. It reports once per run; A is the run
// length and B the target. It remembers the runs, so it watches one game.
func Tracking(eps fix.Angle, ticks int) lockstep.Check[World, Input] {
	var (
		run [Players]int
		v   View
	)
	return func(prev, next *World, _ *Input, f *lockstep.Findings) {
		if v.Attach(next) != nil {
			return
		}
		for i := range next.Players {
			me, on, seen := &next.Players[i], -1, false
			for j := range next.Things {
				pos, ok := v.Target(j)
				if !ok || abs(diff(me.Aim, pos.Sub(me.Pos).Angle())) >= int32(eps) {
					continue
				}
				if next.Visible(me.Pos, pos) {
					seen = true
				} else if on < 0 {
					on = j
				}
			}
			if on < 0 || seen || me.Aim == prev.Players[i].Aim {
				run[i] = 0
				continue
			}
			if run[i]++; run[i] == ticks {
				f.Report(uint16(i), int32(ticks), int32(on))
			}
		}
	}
}
