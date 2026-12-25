package grid

import (
	"testing"
	"time"

	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/rng"
)

// bench is a 56×92 map, the size of zombies' level, a cell in n a wall and one a crate, with
// rays from open cells in every direction.
type bench struct {
	w     *world
	ps    []fix.Vec2
	dirs  []fix.Vec2
	cells int // Cells the level rays cross, over all of them.
}

const benchRays = 1024

func newBench(b *testing.B, n int) *bench {
	const shift = 16
	r := rng.New(10)
	be := &bench{w: randomWorld(b, &r, shift, 56, 92, n)}
	q := be.w.query()
	for len(be.ps) < benchRays {
		p := fix.Vec2{X: fix.Q(r.IntN(56 << shift)), Y: fix.Q(r.IntN(92 << shift))}
		if !q.Fits(p, Body{}) {
			continue
		}
		dir := fix.Polar(fix.Angle(r.Uint32()), fix.One)
		be.ps, be.dirs = append(be.ps, p), append(be.dirs, dir)
		t := q.Ray(p, dir, 0, 0, 64<<shift)
		var w Walker
		w.Start(p, dir, shift)
		for be.cells++; w.T < t; be.cells++ {
			w.Next()
		}
	}
	return be
}

// versus runs a and b over the same inputs in alternating blocks, each going first in turn, so
// a clock that changes speed slows both alike. It reports each one's ns per op, ns per cell
// crossed when cells is the cells over benchRays ops, and b's time over a's.
func versus(bb *testing.B, cells int, a, b func(i int)) {
	const block = 64
	var ta, tb time.Duration
	for i := 0; i < bb.N; i += block {
		m := min(block, bb.N-i)
		first, second, t1, t2 := a, b, &ta, &tb
		if i/block%2 == 1 {
			first, second, t1, t2 = b, a, &tb, &ta
		}
		s := time.Now()
		for j := range m {
			first(i + j)
		}
		mid := time.Now()
		for j := range m {
			second(i + j)
		}
		*t1 += mid.Sub(s)
		*t2 += time.Since(mid)
	}
	n := float64(bb.N)
	bb.ReportMetric(float64(ta.Nanoseconds())/n, "a-ns/op")
	bb.ReportMetric(float64(tb.Nanoseconds())/n, "b-ns/op")
	if cells > 0 {
		perOp := float64(cells) / benchRays
		bb.ReportMetric(float64(ta.Nanoseconds())/n/perOp, "a-ns/cell")
		bb.ReportMetric(float64(tb.Nanoseconds())/n/perOp, "b-ns/cell")
	}
	bb.ReportMetric(float64(tb)/float64(ta), "b/a")
}

// marchLocals is march with the walker's fields copied into locals and the step written out,
// as against a copied Walker stepped with Next: measured within 10%, so march keeps one copy of
// the step logic. Kept to measure again.
func (c *Cells) marchLocals(r *Rules, w *Walker, h, slope, limit fix.Q, test bool) (fix.Q, ending) {
	if w.sx == 0 && w.sy == 0 {
		return limit, reached
	}
	x, y, t := w.X, w.Y, w.T
	sx, sy := int(w.sx), int(w.sy)
	nx, ny, px, py := w.nx, w.ny, w.px, w.py
	kinds, cw, ch, rule := c.kinds, c.w, c.h, r.rule
	e := out
	for range cw + ch + 2 {
		if test {
			if t >= limit {
				t, e = limit, reached
				break
			}
			if uint(x) >= uint(cw) || uint(y) >= uint(ch) {
				break
			}
			i := y*cw + x
			top := Full
			if kd := kinds[i]; int(kd) < len(rule) {
				ru := &rule[kd]
				top = ru.Top
				if ru.Stand != Always {
					top = r.stand(ru, c.gate(i))
				}
			}
			if top > 0 && (top == Full || below(h, slope, t, min(nx, ny, limit), top)) {
				e = stopped
				break
			}
		}
		test = true
		if nx < ny {
			t, x, nx = nx, x+sx, nx+px
		} else {
			t, y, ny = ny, y+sy, ny+py
		}
	}
	w.X, w.Y, w.T, w.nx, w.ny = x, y, t, nx, ny
	return t, e
}

// a: march, stepping a copied Walker with Next; b: march on locals.
func BenchmarkMarch(b *testing.B) {
	be := newBench(b, 12)
	q := be.w.query()
	march := func(m func(c *Cells, r *Rules, w *Walker, h, slope, limit fix.Q, test bool) (fix.Q, ending), h, slope fix.Q) func(int) {
		return func(i int) {
			j := i % benchRays
			var w Walker
			w.Start(be.ps[j], be.dirs[j], 16)
			m(q.Cells, q.Rules, &w, h, slope, 64<<16, false)
		}
	}
	b.Run("level", func(b *testing.B) {
		versus(b, be.cells, march((*Cells).march, 0, 0), march((*Cells).marchLocals, 0, 0))
	})
	b.Run("climbing", func(b *testing.B) {
		versus(b, be.cells, march((*Cells).march, fix.One/4, fix.One/64), march((*Cells).marchLocals, fix.One/4, fix.One/64))
	})
}

// a: rays through one grid; b: the same rays through strips 8 cells wide, crossing from strip to
// strip as a streamed world crosses chunks.
func BenchmarkComposed(b *testing.B) {
	be := newBench(b, 40)
	q := be.w.query()
	const strip = 8
	var strips [56 / strip]Cells
	for i := range strips {
		strips[i].Allocate(strip, 92, 16, true)
		for y := range 92 {
			for x := range strip {
				k, g, _ := be.w.cells.At(i*strip+x, y)
				strips[i].Set(x, y, k, g)
			}
		}
	}
	crossings := 0
	versus(b, be.cells, func(i int) {
		j := i % benchRays
		var w Walker
		w.Start(be.ps[j], be.dirs[j], 16)
		q.Cells.march(q.Rules, &w, 0, 0, 64<<16, false)
	}, func(i int) {
		j := i % benchRays
		p := be.ps[j]
		k := int(p.X>>16) / strip
		p.X -= fix.Q(k*strip) << 16
		var w Walker
		w.Start(p, be.dirs[j], 16)
		_, e := strips[k].march(q.Rules, &w, 0, 0, 64<<16, false)
		// Counted: each crossing moves one strip along X, in one direction.
		for range len(strips) {
			if e != out || uint(w.Y) >= 92 {
				break
			}
			dk := 1
			if w.X < 0 {
				dk = -1
			}
			if k += dk; uint(k) >= uint(len(strips)) {
				break
			}
			w.Rebase(-dk*strip, 0)
			crossings++
			_, e = strips[k].march(q.Rules, &w, 0, 0, 64<<16, true)
		}
	})
	b.ReportMetric(float64(crossings)/float64(b.N), "crossings/op")
}

// a: a box; b: a circle as wide.
func BenchmarkBody(b *testing.B) {
	be := newBench(b, 12)
	q := be.w.query()
	for _, s := range []struct {
		name string
		half fix.Q
	}{{"small", fix.One * 3 / 10}, {"wide", fix.One * 3 / 2}} {
		box := Body{Half: fix.Vec2{X: s.half, Y: s.half}}
		circle := Body{Half: box.Half, Round: s.half}
		b.Run("Fits/"+s.name, func(b *testing.B) {
			versus(b, 0, func(i int) { q.Fits(be.ps[i%benchRays], box) }, func(i int) { q.Fits(be.ps[i%benchRays], circle) })
		})
		b.Run("Slide/"+s.name, func(b *testing.B) {
			slide := func(body Body) func(int) {
				return func(i int) {
					j := i % benchRays
					q.Slide(be.ps[j], be.dirs[j].Scale(fix.One/8), body)
				}
			}
			versus(b, 0, slide(box), slide(circle))
		})
	}
}

// a: Start; b: Restart, which Walk uses for the parallel rays of a wide body.
func BenchmarkRestart(b *testing.B) {
	be := newBench(b, 12)
	var w Walker
	w.Start(be.ps[0], be.dirs[0], 16)
	versus(b, 0, func(i int) { w.Start(be.ps[i%benchRays], be.dirs[0], 16) }, func(i int) { w.Restart(be.ps[i%benchRays], 16) })
}

// BenchmarkField fills fields on a map the size of zombies' level, from four goals.
// Resolve and Downhill run alone; Spread pairs a: SpreadSides with b: SpreadOctile, per
// reached cell.
func BenchmarkField(b *testing.B) {
	const wd, h = 56, 92
	r := rng.New(10)
	q := randomWorld(b, &r, 16, wd, h, 12).query()
	var goals []Cell
	for len(goals) < 4 {
		if x, y := r.IntN(wd), r.IntN(h); q.Top(x, y) == 0 {
			goals = append(goals, Cell{x, y})
		}
	}
	var s Search
	var f Field
	s.Allocate(wd, h, true)
	f.Allocate(wd, h)
	s.Resolve(q)
	s.SpreadSides(&f, goals)
	var reached []Cell
	for y := range h {
		for x := range wd {
			if f.Dist(x, y) != Unreachable {
				reached = append(reached, Cell{x, y})
			}
		}
	}
	b.Run("Resolve", func(b *testing.B) {
		for b.Loop() {
			s.Resolve(q)
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/(wd*h), "ns/cell")
	})
	b.Run("Spread", func(b *testing.B) {
		// versus divides by cells/benchRays per op: pass the reached cells that many times.
		versus(b, len(reached)*benchRays, func(int) { s.SpreadSides(&f, goals) }, func(int) { s.SpreadOctile(&f, goals) })
	})
	b.Run("Downhill", func(b *testing.B) {
		i := 0
		for b.Loop() {
			c := reached[i%len(reached)]
			f.Downhill(c.X, c.Y)
			i++
		}
	})
}
