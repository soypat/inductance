// Package toy is a small deterministic game for the tests of the lockstep kit: two players aim at
// targets that drift around an arena with walls. A target is a cluster that carries up to two
// shards along with it. A shot kills the first target it meets that no wall hides: a cluster
// dies with its shards, a shard alone. A new cluster comes in elsewhere.
//
// As in a real shooter, the input sets the aim directly, so how well a player aims is a property
// of the input, not of the sim. That is what the cheat checks look at.
//
// The targets live in an intrusive LAOT inside the World, killed through an arena.Graveyard and
// swept through an arena.List of the moving clusters: the toy is also the test of arenas in
// lockstep state.
package toy

import (
	"github.com/soypat/inductance"
	"github.com/soypat/inductance/arena"
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/lockstep"
	"github.com/soypat/inductance/rng"
	"github.com/soypat/intrusive"
)

const (
	Size     = 8 // Cells on a side of the arena, a unit each.
	Players  = 2
	Clusters = 4                // Alive at once, but for the tick after one dies.
	Things   = 3 * Clusters     // Clusters with two shards each, at most.
	Radius   = fix.One * 3 / 10 // Of a target.
	speed    = fix.One / 16     // Of a cluster, per tick.
	beside   = fix.One * 4 / 10 // How far a shard rides from its cluster.
)

// BtnFire fires the gun.
const BtnFire uint16 = 1

// Cmd is the control a player holds: where it aims and what it presses, 4 bytes.
type Cmd struct {
	Aim     fix.Angle
	Buttons uint16
}

// Input is the input of a tick: a Cmd per player, and the commands given.
type Input = lockstep.Input[Cmd]

// Move is the toy's one command: its sender moves to the centre of the cell (Args[0], Args[1]),
// if it is a player and the cell is open. Otherwise it does nothing and is counted in Refused.
const Move = inductance.CommandGame

// Player is 16 bytes.
type Player struct {
	Pos   fix.Vec2
	Aim   fix.Angle
	Shots uint16
	Score uint32
}

// Kind is what a thing of the arena is.
type Kind uint32

const (
	_       Kind = iota
	Cluster      // Drifts around the arena, carrying its shards.
	Shard        // Rides beside its cluster.
)

// Target is a cluster or a shard, 20 bytes.
type Target struct {
	Pos  fix.Vec2
	Vel  fix.Vec2 // Of a cluster.
	Slot uint32   // A cluster's position in World.Movers.
}

// World is the whole state, plain: its bytes are what peers agree on.
type World struct {
	Tick    uint32
	RNG     rng.PCG32
	Walls   [Size * Size]uint8 // 1 for a wall.
	Players [Players]Player
	Refused uint32 // Commands that made no sense.
	Arena   intrusive.Header
	Things  [Things + 1]intrusive.Thing[Target, Kind] // The targets, and the null sink.
	Dying   arena.Header
	Dead    [Things]intrusive.Ref // Killed this tick, freed at the start of the next.
	Moving  arena.Header
	Movers  [Clusters]intrusive.Ref // The clusters, which drift.
}

// walls are the wall cells, x then y.
var walls = [...][2]int{{3, 1}, {3, 2}, {4, 5}, {4, 6}, {1, 4}, {2, 4}, {5, 3}, {6, 3}}

// View is a view of a World's arena: the LAOT of its targets, its graveyard and its movers.
// Attach it to a World before reading through it, at every tick, which is O(1). Keep a View
// where it lives long, as a Sim and the checks do: on TinyGo a view in a local variable escapes
// to the heap as soon as a ref is taken from it, as a ref points back at its view.
type View struct {
	w      *World
	things intrusive.LAOT[Target, Kind]
	grave  arena.Graveyard[Target, Kind]
	movers arena.List
}

// Attach makes v a view of w. It fails only on a corrupt header.
func (v *View) Attach(w *World) error {
	if err := v.things.Attach(&w.Arena, w.Things[:]); err != nil {
		return err
	}
	if err := v.grave.Attach(&v.things, &w.Dying, w.Dead[:]); err != nil {
		return err
	}
	if err := v.movers.Attach(&w.Moving, w.Movers[:]); err != nil {
		return err
	}
	v.w = w
	return nil
}

// Targets returns the LAOT of the targets.
func (v *View) Targets() *intrusive.LAOT[Target, Kind] { return &v.things }

// Target returns the position of the target in slot j of Things, if one lives there and was not
// killed this tick.
func (v *View) Target(j int) (pos fix.Vec2, ok bool) {
	t := &v.w.Things[j]
	if j == 0 || t.Kind() == 0 {
		return pos, false
	}
	if v.w.Dying.Len == 0 {
		return t.V.Pos, true // Nothing was killed this tick.
	}
	return t.V.Pos, !v.grave.Dying(v.things.At(uint32(j)).Ref())
}

// Sim advances a World; it implements lockstep.Machine. It attaches its View to the World again
// at every Step, so a World loaded or copied into it just works.
type Sim struct {
	World
	View
}

// New returns a game seeded with seed.
func New(seed uint64) *Sim {
	s := &Sim{World: World{RNG: rng.New(seed)}}
	for _, c := range walls {
		s.Walls[c[1]*Size+c[0]] = 1
	}
	s.Players[0].Pos = fix.Vec2{X: fix.Half, Y: fix.Half}
	s.Players[1].Pos = fix.Vec2{X: fix.Int(Size) - fix.Half, Y: fix.Int(Size) - fix.Half}
	s.attach()
	for range Clusters {
		s.spawn()
	}
	return s
}

// State implements lockstep.Machine.
func (s *Sim) State() *World { return &s.World }

// attach views the World's arena. A World's own arrays always fit, so only a corrupt header,
// which the tests would have made, fails.
func (s *Sim) attach() {
	if s.View.Attach(&s.World) != nil {
		panic("toy: corrupt arena")
	}
}

// Step implements lockstep.Machine: last tick's dead are freed, clusters drift and come back
// up to their number, the commands are carried out, then each player aims and maybe fires. A
// player the input holds no control for holds still.
func (s *Sim) Step(in *Input) {
	s.attach()
	w := &s.World
	w.Tick++
	s.grave.Flush()
	s.sweep()
	for range Clusters - s.movers.Len() {
		s.spawn()
	}
	for i := range in.Commands {
		s.apply(&in.Commands[i])
	}
	for i := range w.Players {
		if i >= len(in.Controls) {
			break
		}
		p, c := &w.Players[i], in.Controls[i]
		p.Aim = c.Aim
		if c.Buttons&BtnFire == 0 {
			continue
		}
		p.Shots++
		if h := s.hit(p); s.grave.Kill(h) {
			p.Score++
		}
	}
}

// Wall reports whether at lies in a wall or outside the arena.
func (w *World) Wall(at fix.Vec2) bool {
	x, y := at.X.Floor(), at.Y.Floor()
	return x < 0 || y < 0 || x >= Size || y >= Size || w.Walls[y*Size+x] != 0
}

// Visible reports whether no wall lies between a and b, looking four times per unit.
func (w *World) Visible(a, b fix.Vec2) bool {
	d := b.Sub(a)
	n := int32(d.Len().Mul(4*fix.One).Floor()) + 1
	for k := int32(1); k < n; k++ {
		if w.Wall(a.Add(d.Scale(fix.Ratio(k, n)))) {
			return false
		}
	}
	return true
}

// hit returns the nearest target that a shot of p meets, or the zero handle.
func (s *Sim) hit(p *Player) intrusive.Ref {
	w := &s.World
	dir := fix.Polar(p.Aim, fix.One)
	var (
		best intrusive.Ref
		near fix.Q
	)
	for j := range w.Things {
		pos, ok := s.Target(j)
		if !ok {
			continue
		}
		rel := pos.Sub(p.Pos)
		along := rel.Dot(dir).Q()
		if along <= 0 || rel.Cross(dir).Q().Abs() >= Radius || !w.Visible(p.Pos, pos) {
			continue
		}
		if best == (intrusive.Ref{}) || along < near {
			best, near = s.things.At(uint32(j)).Ref(), along
		}
	}
	return best
}

// sweep drifts each cluster with its shards, and drops from Movers the clusters freed since.
func (s *Sim) sweep() {
	for i := 0; i < s.movers.Len(); { // Counted: each step moves i up or shortens the list.
		c := s.things.AtRef(s.movers.All()[i])
		if !c.IsValid() {
			if moved := s.movers.Remove(i); moved != (intrusive.Ref{}) {
				s.things.AtRef(moved).Value().Slot = uint32(i)
			}
			continue
		}
		t := c.Value()
		was := t.Pos
		s.drift(t)
		d := t.Pos.Sub(was)
		sh := c.FirstChild()
		for range c.NumChildren() {
			sh.Value().Pos = sh.Value().Pos.Add(d)
			sh = sh.Sib()
		}
		i++
	}
}

// drift moves t one tick, bouncing off walls and the edge, one axis at a time.
func (s *Sim) drift(t *Target) {
	if x := (fix.Vec2{X: t.Pos.X + t.Vel.X, Y: t.Pos.Y}); s.Wall(x) {
		t.Vel.X = -t.Vel.X
	} else {
		t.Pos = x
	}
	if y := (fix.Vec2{X: t.Pos.X, Y: t.Pos.Y + t.Vel.Y}); s.Wall(y) {
		t.Vel.Y = -t.Vel.Y
	} else {
		t.Pos = y
	}
}

// spawn puts a cluster in the middle of a random free cell, heading a random way, with zero to
// two shards on either side of it.
func (s *Sim) spawn() {
	w := &s.World
	cell := w.RNG.IntN(Size * Size)
	for range Size * Size { // Counted: the next free cell is at most a lap away.
		if w.Walls[cell] == 0 {
			break
		}
		cell = (cell + 1) % (Size * Size)
	}
	pos := fix.Vec2{X: fix.Int(cell%Size) + fix.Half, Y: fix.Int(cell/Size) + fix.Half}
	heading, side, shards := fix.Angle(w.RNG.Uint32()), fix.Angle(w.RNG.Uint32()), w.RNG.IntN(3)
	c := s.things.New(Cluster)
	if c.IsNull() {
		return // Counted by the arena's Full.
	}
	slot, ok := s.movers.Add(c.Ref())
	if !ok {
		c.Delete() // Counted by the list's Full.
		return
	}
	c.Set(Target{Pos: pos, Vel: fix.Polar(heading, speed), Slot: uint32(slot)})
	for k := range shards {
		c.NewChild(Shard).Set(Target{Pos: pos.Add(fix.Polar(side+fix.Angle(k<<15), beside))})
	}
}

// apply carries out c, given before this tick, or counts it as refused. Any command is valid
// input: one that makes no sense changes nothing else.
func (s *Sim) apply(c *inductance.Command) {
	w := &s.World
	x, y := c.Args[0], c.Args[1]
	switch {
	case c.Kind != Move, int(c.From) >= Players, x < 0, y < 0, x >= Size, y >= Size, w.Walls[y*Size+x] != 0:
		w.Refused++
	default:
		w.Players[c.From].Pos = fix.Vec2{X: fix.Int(int(x)) + fix.Half, Y: fix.Int(int(y)) + fix.Half}
	}
}
