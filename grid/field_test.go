package grid

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/rng"
)

// metrics are the two ways a Search fills a field, with the cost of a step to a side and to a
// corner, 0 when it never steps to one.
var metrics = []struct {
	name         string
	octile       bool
	side, corner int
}{
	{"sides", false, 1, 0},
	{"octile", true, 2, 3},
}

func spread(s *Search, f *Field, octile bool, goals []Cell) error {
	if octile {
		return s.SpreadOctile(f, goals)
	}
	return s.SpreadSides(f, goals)
}

// fill resolves q and fills a field over zeroed memory, as a game's state starts.
func fill(t testing.TB, q Query, octile bool, goals []Cell) *Field {
	t.Helper()
	wd, h, _ := q.Cells.Size()
	var s Search
	f := new(Field)
	if err := s.Allocate(wd, h, octile); err != nil {
		t.Fatal(err)
	}
	if err := f.Reset(make([]uint16, (wd+2)*(h+2)), wd, h); err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve(q); err != nil {
		t.Fatal(err)
	}
	if err := spread(&s, f, octile, goals); err != nil {
		t.Fatal(err)
	}
	return f
}

// doorWorld builds a random wd×h map of walls, crates and doors, the doors open or shut.
func doorWorld(t testing.TB, r *rng.PCG32, wd, h int) *world {
	t.Helper()
	w := randomWorld(t, r, 16, wd, h, 6)
	for range wd * h / 10 {
		w.cells.Set(r.IntN(wd), r.IntN(h), door, uint8(r.IntN(len(w.open))))
	}
	for i := range w.open {
		w.open[i] = uint8(r.IntN(2))
	}
	return w
}

// randomGoals returns 1 to 8 goals anywhere on a wd×h grid or up to 3 cells outside it, the
// first twice.
func randomGoals(r *rng.PCG32, wd, h int) []Cell {
	goals := make([]Cell, 1+r.IntN(8))
	for i := range goals {
		goals[i] = Cell{r.IntN(wd+6) - 3, r.IntN(h+6) - 3}
	}
	return append(goals, goals[0])
}

func open(q Query, x, y int) bool { return q.Top(x, y) == 0 }

// TestFieldIsShortest checks every cell against the equations that fix shortest distances: a
// goal is 0, a closed cell Unreachable, and any other cell the least of its neighbours plus the
// step, or Unreachable if none is reached.
func TestFieldIsShortest(t *testing.T) {
	r := rng.New(11)
	for trial := range 60 {
		wd, h := 1+r.IntN(30), 1+r.IntN(30)
		w := doorWorld(t, &r, wd, h)
		q := w.query()
		goals := randomGoals(&r, wd, h)
		for _, m := range metrics {
			f := fill(t, q, m.octile, goals)
			for y := range h {
				for x := range wd {
					want := Unreachable
					switch {
					case !open(q, x, y):
					case slices.Contains(goals, Cell{x, y}):
						want = 0
					default:
						best := Unreachable
						for _, n := range [8][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, 1}, {-1, 1}, {1, -1}, {-1, -1}} {
							nx, ny, step := x+n[0], y+n[1], m.side
							if n[0] != 0 && n[1] != 0 {
								step = m.corner
								if step == 0 || !open(q, nx, y) || !open(q, x, ny) {
									continue
								}
							}
							if d := f.Dist(nx, ny); open(q, nx, ny) && d != Unreachable {
								best = min(best, int(d)+step)
							}
						}
						if best != Unreachable {
							want = min(best, Unreachable-1)
						}
					}
					if got := f.Dist(x, y); int(got) != want {
						t.Fatalf("trial %d, %s: cell (%d, %d) is %d, want %d", trial, m.name, x, y, got, want)
					}
				}
			}
		}
	}
}

func TestDownhill(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rows   []string
		goals  []Cell
		x, y   int
		nx, ny int
		ok     bool
	}{
		{"down a corridor", []string{"#####", "#...#", "#####"}, []Cell{{3, 1}}, 1, 1, 2, 1, true},
		{"a corner it will not cut", []string{"..", "#."}, []Cell{{1, 1}}, 0, 0, 1, 0, true},
		{"a corner it takes", []string{"..", ".."}, []Cell{{1, 1}}, 0, 0, 1, 1, true},
		{"a side before an equally low corner", []string{"..", ".."}, []Cell{{1, 0}, {1, 1}}, 0, 0, 1, 0, true},
		{"a tie goes to the first side", []string{"....."}, []Cell{{0, 0}, {4, 0}}, 2, 0, 3, 0, true},
		{"at a goal", []string{"..."}, []Cell{{1, 0}}, 1, 0, 1, 0, false},
		{"cut off", []string{"..#.."}, []Cell{{0, 0}}, 4, 0, 4, 0, false},
		{"a closed cell next to reached ones", []string{".#."}, []Cell{{0, 0}, {2, 0}}, 1, 0, 1, 0, false},
		{"outside", []string{"..."}, []Cell{{0, 0}}, -1, 0, -1, 0, false},
		{"far outside", []string{"..."}, []Cell{{0, 0}}, 100, -100, 100, -100, false},
		{"a kind with no rule is closed", []string{".x."}, []Cell{{0, 0}}, 2, 0, 2, 0, false},
	} {
		for _, m := range metrics {
			f := fill(t, newWorld(t, 16, tc.rows...).query(), m.octile, tc.goals)
			nx, ny, ok := f.Downhill(tc.x, tc.y)
			if nx != tc.nx || ny != tc.ny || ok != tc.ok {
				t.Errorf("%s, %s: got (%d, %d, %v), want (%d, %d, %v)", tc.name, m.name, nx, ny, ok, tc.nx, tc.ny, tc.ok)
			}
		}
	}
}

// TestDownhillArrives follows Downhill from every reached cell, on a field loaded from a copy of
// the distances alone, as a state loaded between refreshes: every step goes to a neighbour,
// lower, without cutting a corner, and the walk ends at a goal.
func TestDownhillArrives(t *testing.T) {
	r := rng.New(12)
	for trial := range 30 {
		wd, h := 1+r.IntN(30), 1+r.IntN(30)
		w := doorWorld(t, &r, wd, h)
		q := w.query()
		goals := randomGoals(&r, wd, h)
		for _, m := range metrics {
			f := fill(t, q, m.octile, goals)
			var loaded Field
			if err := loaded.Reset(slices.Clone(f.dist), wd, h); err != nil {
				t.Fatal(err)
			}
			for y := -2; y <= h+1; y++ {
				for x := -2; x <= wd+1; x++ {
					if got, want := loaded.Dist(x, y), f.Dist(x, y); got != want {
						t.Fatalf("trial %d, %s: loaded (%d, %d) is %d, want %d", trial, m.name, x, y, got, want)
					}
					d := loaded.Dist(x, y)
					if d == Unreachable {
						continue
					}
					cx, cy := x, y
					for range int(d) + 1 {
						nx, ny, ok := loaded.Downhill(cx, cy)
						if !ok {
							break
						}
						dx, dy := nx-cx, ny-cy
						switch {
						case max(dx, -dx, dy, -dy) != 1:
							t.Fatalf("trial %d, %s: (%d, %d) to (%d, %d) is no neighbour", trial, m.name, cx, cy, nx, ny)
						case dx != 0 && dy != 0 && (!open(q, nx, cy) || !open(q, cx, ny)):
							t.Fatalf("trial %d, %s: (%d, %d) to (%d, %d) cuts a corner", trial, m.name, cx, cy, nx, ny)
						case loaded.Dist(nx, ny) >= loaded.Dist(cx, cy):
							t.Fatalf("trial %d, %s: (%d, %d) to (%d, %d) does not descend", trial, m.name, cx, cy, nx, ny)
						}
						cx, cy = nx, ny
					}
					if loaded.Dist(cx, cy) != 0 {
						t.Fatalf("trial %d, %s: from (%d, %d) the walk stops at (%d, %d), distance %d",
							trial, m.name, x, y, cx, cy, loaded.Dist(cx, cy))
					}
				}
			}
		}
	}
}

func TestFieldGates(t *testing.T) {
	w := newWorld(t, 16, "..d..")
	q := w.query()
	for _, m := range metrics {
		w.open[0] = 0
		var s Search
		var f Field
		s.Allocate(5, 1, m.octile)
		f.Allocate(5, 1)
		goals := []Cell{{0, 0}}
		s.Resolve(q)
		spread(&s, &f, m.octile, goals)
		if d := f.Dist(4, 0); d != Unreachable {
			t.Errorf("%s: a shut door lets the field through: %d", m.name, d)
		}
		w.open[0] = 1
		spread(&s, &f, m.octile, goals)
		if d := f.Dist(4, 0); d != Unreachable {
			t.Errorf("%s: a door opened since Resolve counts: %d", m.name, d)
		}
		s.Resolve(q)
		spread(&s, &f, m.octile, goals)
		if d, want := f.Dist(4, 0), uint16(4*m.side); d != want {
			t.Errorf("%s: through the opened door: %d, want %d", m.name, d, want)
		}
	}
}

// TestFieldPlateau fills a serpentine longer than the distances go: every cell along it stays
// reached, and the walk stops where they stop rising.
func TestFieldPlateau(t *testing.T) {
	const wd, h = 400, 330
	rows := make([]string, h)
	var path []Cell
	for y := range h {
		b := []byte(strings.Repeat("#", wd))
		switch {
		case y%2 == 0:
			for i := range wd {
				x := i
				if y%4 == 2 {
					x = wd - 1 - i
				}
				b[x] = '.'
				path = append(path, Cell{x, y})
			}
		case y%4 == 1:
			b[wd-1] = '.'
			path = append(path, Cell{wd - 1, y})
		default:
			b[0] = '.'
			path = append(path, Cell{0, y})
		}
		rows[y] = string(b)
	}
	w := newWorld(t, 16, rows...)
	for _, m := range metrics {
		f := fill(t, w.query(), m.octile, path[:1])
		top := -1 // The first cell on the plateau.
		for k, c := range path {
			want := min(k*m.side, Unreachable-1)
			if got := f.Dist(c.X, c.Y); int(got) != want {
				t.Fatalf("%s: step %d, cell (%d, %d) is %d, want %d", m.name, k, c.X, c.Y, got, want)
			}
			if top < 0 && want == Unreachable-1 {
				top = k
			}
		}
		for k, want := range map[int]bool{top: true, top + 1: false, len(path) - 1: false} {
			if _, _, ok := f.Downhill(path[k].X, path[k].Y); ok != want {
				t.Errorf("%s: Downhill at step %d of %d: %v, want %v", m.name, k, len(path), ok, want)
			}
		}
	}
}

// TestFieldConcurrent fills fields over one Query, each search on its own goroutine, and checks
// they equal the same fields filled one after another. Run with -race.
func TestFieldConcurrent(t *testing.T) {
	const wd, h, n = 40, 40, 6
	r := rng.New(13)
	q := doorWorld(t, &r, wd, h).query()
	var goals [n][]Cell
	var want [n][]uint16
	var s Search
	s.Allocate(wd, h, true)
	s.Resolve(q)
	for i := range n {
		goals[i] = randomGoals(&r, wd, h)
		var f Field
		f.Allocate(wd, h)
		spread(&s, &f, i%2 == 1, goals[i])
		want[i] = f.dist
	}
	var got [n]Field
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			var s Search
			s.Allocate(wd, h, true)
			got[i].Allocate(wd, h)
			s.Resolve(q)
			spread(&s, &got[i], i%2 == 1, goals[i])
		})
	}
	wg.Wait()
	for i := range n {
		if !slices.Equal(got[i].dist, want[i]) {
			t.Errorf("field %d filled in parallel differs", i)
		}
	}
}

func TestFieldReset(t *testing.T) {
	w := newWorld(t, 16, "...", "...")
	q := w.query()
	plane := (3 + 2) * (2 + 2)
	var other, taller Field
	other.Allocate(2, 3)
	taller.Allocate(3, 3)
	for _, tc := range []struct {
		name string
		f    func() error
		want error
	}{
		{"a field", func() error { var f Field; return f.Reset(make([]uint16, plane), 3, 2) }, nil},
		{"a field of the wrong length", func() error { var f Field; return f.Reset(make([]uint16, plane-1), 3, 2) }, inductance.ErrConfig},
		{"a field of no width", func() error { var f Field; return f.Reset(make([]uint16, 2*4), 0, 2) }, inductance.ErrConfig},
		{"a field too large", func() error { var f Field; return f.Allocate(1<<16, 1<<16) }, inductance.ErrConfig},
		{"a search", func() error { var s Search; return s.Reset(make([]uint8, plane), make([]uint32, 6), 3, 2) }, nil},
		{"a search with a short plane", func() error { var s Search; return s.Reset(make([]uint8, plane-1), make([]uint32, 6), 3, 2) }, inductance.ErrConfig},
		{"a search with a short queue", func() error { var s Search; return s.Reset(make([]uint8, plane), make([]uint32, 5), 3, 2) }, inductance.ErrConfig},
		{"a search too large", func() error { var s Search; return s.Allocate(1<<16, 1<<16, false) }, inductance.ErrConfig},
		{"resolving another size", func() error { var s Search; s.Allocate(2, 3, false); return s.Resolve(q) }, inductance.ErrConfig},
		{"resolving no grid", func() error { var s Search; s.Allocate(3, 2, false); return s.Resolve(Query{Rules: &w.rules}) }, inductance.ErrConfig},
		{"resolving with no search", func() error { var s Search; return s.Resolve(q) }, inductance.ErrConfig},
		{"resolving an empty grid", func() error { var s Search; return s.Resolve(Query{Cells: &Cells{}, Rules: &w.rules}) }, inductance.ErrConfig},
		{"filling another size", func() error { var s Search; s.Allocate(3, 2, true); return s.SpreadSides(&other, nil) }, inductance.ErrConfig},
		{"filling another height", func() error { var s Search; s.Allocate(3, 2, true); return s.SpreadSides(&taller, nil) }, inductance.ErrConfig},
		{"filling another size by octile", func() error { var s Search; s.Allocate(3, 2, true); return s.SpreadOctile(&other, nil) }, inductance.ErrConfig},
		{"octile on a queue for sides", func() error {
			var s Search
			var f Field
			s.Allocate(3, 2, false)
			f.Allocate(3, 2)
			return s.SpreadOctile(&f, nil)
		}, inductance.ErrCapacity},
		{"a goal given more times than there are cells", func() error {
			var s Search
			var f Field
			s.Allocate(3, 2, false)
			f.Allocate(3, 2)
			s.Resolve(q)
			return s.SpreadSides(&f, slices.Repeat([]Cell{{1, 1}}, 10))
		}, nil},
	} {
		if err := tc.f(); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}

	t.Run("octile on a short queue writes nothing", func(t *testing.T) {
		var s Search
		var f Field
		s.Reset(make([]uint8, plane), make([]uint32, 4*6-1), 3, 2)
		f.Reset(slices.Repeat([]uint16{7}, plane), 3, 2)
		s.Resolve(q)
		s.SpreadOctile(&f, []Cell{{0, 0}})
		if f.Dist(0, 0) != 7 || f.Dist(2, 1) != 7 {
			t.Error("the field was written")
		}
	})

	t.Run("Allocate reuses its own memory", func(t *testing.T) {
		var s Search
		var f Field
		s.Allocate(3, 2, true)
		f.Allocate(3, 2)
		s.Resolve(q)
		s.SpreadOctile(&f, []Cell{{0, 0}})
		was, wasOpen := &f.dist[0], &s.open[0]
		if allocs := testing.AllocsPerRun(10, func() {
			f.Allocate(2, 3)
			s.Allocate(2, 3, true)
		}); allocs != 0 {
			t.Errorf("%v allocations", allocs)
		}
		if &f.dist[0] != was || &s.open[0] != wasOpen {
			t.Error("Allocate made new memory")
		}
		for y := -1; y <= 3; y++ {
			for x := -1; x <= 2; x++ {
				if d := f.Dist(x, y); d != Unreachable {
					t.Errorf("(%d, %d) is %d after Allocate", x, y, d)
				}
			}
		}
		if slices.Contains(s.open, 1) {
			t.Error("a cell is open after Allocate")
		}
	})

	t.Run("Allocate never writes lent memory", func(t *testing.T) {
		dist, op, queue := slices.Repeat([]uint16{7}, plane), slices.Repeat([]uint8{0}, plane), slices.Repeat([]uint32{7}, 6)
		var s Search
		var f Field
		f.Reset(dist, 3, 2)
		s.Reset(op, queue, 3, 2)
		op[0] = 7
		f.Allocate(3, 2)
		s.Allocate(3, 2, false)
		s.Resolve(q)
		s.SpreadSides(&f, []Cell{{0, 0}})
		if slices.ContainsFunc(dist, func(d uint16) bool { return d != 7 }) || op[0] != 7 || slices.ContainsFunc(queue, func(i uint32) bool { return i != 7 }) {
			t.Error("lent memory was written")
		}
	})

	t.Run("Reset closes the plane", func(t *testing.T) {
		var s Search
		var f Field
		s.Reset(slices.Repeat([]uint8{1}, plane), make([]uint32, 6), 3, 2)
		f.Allocate(3, 2)
		s.SpreadSides(&f, []Cell{{0, 0}})
		if d := f.Dist(0, 0); d != Unreachable {
			t.Errorf("a goal on a plane never resolved is %d", d)
		}
	})

	t.Run("scratch shared by grids of two sizes", func(t *testing.T) {
		// Both planes are 30 bytes, and the cells of the first lie on the border of the second.
		box, row := newWorld(t, 16, "....", "....", "...."), newWorld(t, 16, "........")
		pl, queue := make([]uint8, 6*5), make([]uint32, 12)
		var a, b Search
		a.Reset(pl, queue, 4, 3)
		b.Reset(pl, queue, 8, 1)
		var got, want Field
		got.Allocate(8, 1)
		a.Resolve(box.query())
		b.Resolve(row.query())
		b.SpreadSides(&got, []Cell{{0, 0}})
		want = *fill(t, row.query(), false, []Cell{{0, 0}})
		if !slices.Equal(got.dist, want.dist) {
			t.Error("a search reads the plane another left")
		}
	})
}
