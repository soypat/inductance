package arena

import (
	"errors"
	"slices"
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/intrusive"
)

func h(i uint32) intrusive.Ref { return intrusive.Ref{Idx: i, Gen: 1} }

func TestListAttach(t *testing.T) {
	for _, tc := range []struct {
		name  string
		h     *Header
		items []intrusive.Ref
		want  error
	}{
		{"fits", &Header{Len: 3}, make([]intrusive.Ref, 3), nil},
		{"no header", nil, make([]intrusive.Ref, 3), inductance.ErrConfig},
		{"no items", &Header{}, nil, inductance.ErrConfig},
		{"more than fits", &Header{Len: 4}, make([]intrusive.Ref, 3), inductance.ErrFormat},
	} {
		var l List
		if err := l.Attach(tc.h, tc.items); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}

// A list keeps its handles packed: a removal moves the last one into the hole and says which
// it moved, and the slots past the end stay zero.
func TestList(t *testing.T) {
	var (
		hdr   Header
		items [3]intrusive.Ref
		l     List
	)
	if err := l.Attach(&hdr, items[:]); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		do    func() (int, intrusive.Ref, bool) // Position or moved handle, and ok.
		pos   int
		moved intrusive.Ref
		ok    bool
		want  []intrusive.Ref
		full  int
	}{
		{"add", func() (int, intrusive.Ref, bool) { p, ok := l.Add(h(1)); return p, intrusive.Ref{}, ok }, 0, intrusive.Ref{}, true, []intrusive.Ref{h(1)}, 0},
		{"add", func() (int, intrusive.Ref, bool) { p, ok := l.Add(h(2)); return p, intrusive.Ref{}, ok }, 1, intrusive.Ref{}, true, []intrusive.Ref{h(1), h(2)}, 0},
		{"add", func() (int, intrusive.Ref, bool) { p, ok := l.Add(h(3)); return p, intrusive.Ref{}, ok }, 2, intrusive.Ref{}, true, []intrusive.Ref{h(1), h(2), h(3)}, 0},
		{"add when full", func() (int, intrusive.Ref, bool) { p, ok := l.Add(h(4)); return p, intrusive.Ref{}, ok }, -1, intrusive.Ref{}, false, []intrusive.Ref{h(1), h(2), h(3)}, 1},
		{"remove the first", func() (int, intrusive.Ref, bool) { return 0, l.Remove(0), true }, 0, h(3), true, []intrusive.Ref{h(3), h(2)}, 1},
		{"remove the last", func() (int, intrusive.Ref, bool) { return 1, l.Remove(1), true }, 1, intrusive.Ref{}, true, []intrusive.Ref{h(3)}, 1},
		{"add again", func() (int, intrusive.Ref, bool) { p, ok := l.Add(h(5)); return p, intrusive.Ref{}, ok }, 1, intrusive.Ref{}, true, []intrusive.Ref{h(3), h(5)}, 1},
	} {
		pos, moved, ok := tc.do()
		if pos != tc.pos || moved != tc.moved || ok != tc.ok || !slices.Equal(l.All(), tc.want) || l.Full() != tc.full {
			t.Errorf("%s: got %d %v %v %v full %d, want %d %v %v %v full %d", tc.name, pos, moved, ok, l.All(), l.Full(), tc.pos, tc.moved, tc.ok, tc.want, tc.full)
		}
		for i := l.Len(); i < len(items); i++ {
			if items[i] != (intrusive.Ref{}) {
				t.Errorf("%s: slot %d past the end holds %v", tc.name, i, items[i])
			}
		}
	}
	if l.Index(h(5)) != 1 || l.Index(h(2)) != -1 {
		t.Errorf("Index found %d and %d, want 1 and -1", l.Index(h(5)), l.Index(h(2)))
	}
}

type (
	laot = intrusive.LAOT[uint32, uint32]
	ref  = intrusive.LAOTRef[uint32, uint32]
)

// A killed thing and its subtree stay readable until the next flush, and are freed then; a thing
// is killed once, whoever asks.
func TestGraveyard(t *testing.T) {
	var (
		l     laot
		hdr   Header
		items [8]intrusive.Ref
		g     Graveyard[uint32, uint32]
	)
	l.Allocate(8)
	if g.Attach(&l, &hdr, items[:7]) != inductance.ErrConfig {
		t.Error("a graveyard smaller than its arena was attached")
	}
	if err := g.Attach(&l, &hdr, items[:]); err != nil {
		t.Fatal(err)
	}
	r := l.New(1)
	a, b := r.NewChild(1), r.NewChild(1)
	c := a.NewChild(1)
	x := l.New(1)
	y := l.New(1)
	stale := y.Ref()
	y.Delete()
	keep := l.New(1)
	for _, tc := range []struct {
		name  string
		kill  ref
		h     intrusive.Ref // Used when kill is the zero ref.
		want  bool
		dying []ref
	}{
		{"a live thing", a, intrusive.Ref{}, true, []ref{a, c}},
		{"again", a, intrusive.Ref{}, false, []ref{a, c}},
		{"a child of a dying thing", c, intrusive.Ref{}, false, []ref{a, c}},
		{"a stale handle", ref{}, stale, false, []ref{a, c}},
		{"the zero handle", ref{}, intrusive.Ref{}, false, []ref{a, c}},
		{"an ancestor of a dying thing", r, intrusive.Ref{}, true, []ref{r, a, b, c}},
		{"another tree", x, intrusive.Ref{}, true, []ref{r, a, b, c, x}},
	} {
		hk := tc.h
		if tc.kill != (ref{}) {
			hk = tc.kill.Ref()
		}
		if got := g.Kill(hk); got != tc.want {
			t.Errorf("%s: Kill %v, want %v", tc.name, got, tc.want)
		}
		for _, d := range []ref{r, a, b, c, x, keep} {
			if want := slices.Contains(tc.dying, d); g.Dying(d.Ref()) != want {
				t.Errorf("%s: thing %d dying %v, want %v", tc.name, d.Idx(), !want, want)
			}
		}
	}
	for _, d := range []ref{r, a, b, c, x} {
		if !d.IsValid() {
			t.Errorf("thing %d was freed before the flush", d.Idx())
		}
	}
	g.Flush()
	for _, d := range []ref{r, a, b, c, x} {
		if d.IsValid() {
			t.Errorf("thing %d survived the flush", d.Idx())
		}
	}
	if !keep.IsValid() || l.Len() != 1 || g.Len() != 0 || items != [8]intrusive.Ref{} {
		t.Errorf("after the flush: keep %v, %d things, %d dying, items %v", keep.IsValid(), l.Len(), g.Len(), items)
	}
	if err := l.Check(); err != nil {
		t.Error(err)
	}
}

func TestNoAllocs(t *testing.T) {
	var (
		l     laot
		hdr   Header
		items [16]intrusive.Ref
		g     Graveyard[uint32, uint32]
		list  List
		lhdr  Header
		litem [4]intrusive.Ref
	)
	l.Allocate(16)
	g.Attach(&l, &hdr, items[:])
	list.Attach(&lhdr, litem[:])
	if n := testing.AllocsPerRun(100, func() {
		r := l.New(1)
		r.NewChild(1)
		g.Kill(r.Ref())
		g.Dying(r.Ref())
		g.Flush()
		list.Add(r.Ref())
		list.Remove(0)
	}); n != 0 {
		t.Errorf("%v allocations per kill, flush, add and remove", n)
	}
}

func BenchmarkKillFlush(b *testing.B) {
	var (
		l     laot
		hdr   Header
		items [64]intrusive.Ref
		g     Graveyard[uint32, uint32]
	)
	l.Allocate(64)
	g.Attach(&l, &hdr, items[:])
	var hs [32]intrusive.Ref
	for b.Loop() {
		for i := range hs {
			hs[i] = l.New(1).Ref()
		}
		for _, h := range hs {
			g.Kill(h)
		}
		g.Flush()
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/32, "ns/thing")
}

func BenchmarkAddRemove(b *testing.B) {
	var (
		hdr   Header
		items [64]intrusive.Ref
		l     List
	)
	l.Attach(&hdr, items[:])
	for range 32 {
		l.Add(h(1))
	}
	for b.Loop() {
		l.Add(h(2))
		l.Remove(3)
	}
}
