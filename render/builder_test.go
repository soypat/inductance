package render

import (
	"slices"
	"testing"

	"github.com/soypat/inductance/par"
)

// hashCuller sees a pseudo-random two thirds of the slots, each drawn with one of five meshes,
// and every seventh slot also with a second pass, as a unit and its shadow.
type hashCuller struct{}

func (hashCuller) Cull(lo, hi int, dst *DrawList) {
	for s := lo; s < hi; s++ {
		h := uint32(s) * 2654435761
		if h%3 == 0 {
			continue
		}
		dst.Add(NewKey(0, 0, MeshID(h>>8%5)), uint32(s))
		if s%7 == 0 {
			dst.Add(NewKey(1, 0, 0), uint32(s))
		}
	}
}

// everySlot sees every slot, with one mesh.
type everySlot struct{}

func (everySlot) Cull(lo, hi int, dst *DrawList) {
	for s := lo; s < hi; s++ {
		dst.Add(NewKey(0, 0, 0), uint32(s))
	}
}

// TestBuild checks that building a list in chunks on workers gives the list built by adding every
// slot and sorting, for any number of workers and chunks.
func TestBuild(t *testing.T) {
	tests := []struct {
		name              string
		c                 Culler
		slots, grain      int
		workers, capacity int
	}{
		{"no slots", hashCuller{}, 0, 8, 2, 16},
		{"one chunk", hashCuller{}, 100, 1000, 4, 200},
		{"chunks on one worker", hashCuller{}, 100, 9, 1, 200},
		{"uneven chunks on workers", hashCuller{}, 1000, 64, 4, 1000},
		{"a slot per chunk", hashCuller{}, 37, 1, 8, 200},
		{"an item per slot fills the list", everySlot{}, 401, 64, 3, 401},
	}
	for _, tt := range tests {
		var want DrawList
		want.Reset(make([]Item, 4*tt.slots))
		tt.c.Cull(0, tt.slots, &want)
		want.Sort()

		var b Builder
		if err := b.Configure(BuilderConfig{Slots: max(tt.slots, 1), Grain: tt.grain, Workers: tt.workers}); err != nil {
			t.Fatal(err)
		}
		b.Reset(make([]Item, tt.capacity))
		var pool par.Pool
		if err := pool.Configure(par.Config{Workers: tt.workers}); err != nil {
			t.Fatal(err)
		}
		var l DrawList
		l.Reset(make([]Item, tt.capacity))
		for pass := range 2 { // Building again rebuilds the same list.
			if err := b.Build(&pool, &l, tt.slots, tt.c); err != nil {
				t.Fatalf("%s, pass %d: %v", tt.name, pass, err)
			}
			if !slices.Equal(l.Items(), want.Items()) || l.Dropped() != 0 {
				t.Fatalf("%s, pass %d: built %d items, dropped %d; want the %d items of one sorted list",
					tt.name, pass, l.Len(), l.Dropped(), want.Len())
			}
		}
		pool.Shutdown()
	}
}

// TestBuildOverflow checks that a chunk adding more than its share of the list drops and counts
// what does not fit, and that the list stays sorted.
func TestBuildOverflow(t *testing.T) {
	tests := []struct {
		name            string
		slots, grain    int
		capacity, share int // share: what each chunk keeps.
	}{
		{"one chunk", 50, 64, 10, 10},
		{"many chunks", 200, 20, 50, 5},
	}
	for _, tt := range tests {
		var b Builder
		if err := b.Configure(BuilderConfig{Slots: tt.slots, Grain: tt.grain, Workers: 1}); err != nil {
			t.Fatal(err)
		}
		b.Reset(make([]Item, tt.capacity))
		var l DrawList
		l.Reset(make([]Item, tt.capacity))
		// Each chunk keeps the first items it adds, up to its share.
		var want []Item
		for lo := 0; lo < tt.slots; lo += tt.grain {
			var chunk DrawList
			chunk.Reset(make([]Item, tt.share))
			hashCuller{}.Cull(lo, min(lo+tt.grain, tt.slots), &chunk)
			want = append(want, chunk.Items()...)
		}
		slices.Sort(want)
		var all DrawList
		all.Reset(make([]Item, 4*tt.slots))
		hashCuller{}.Cull(0, tt.slots, &all)
		for pass := range 2 { // Building again drops and counts the same.
			if err := b.Build(nil, &l, tt.slots, hashCuller{}); err != nil {
				t.Fatalf("%s, pass %d: %v", tt.name, pass, err)
			}
			if !slices.Equal(l.Items(), want) || l.Len()+l.Dropped() != all.Len() {
				t.Errorf("%s, pass %d: kept %d and dropped %d of %d, want the first %d of each chunk, sorted",
					tt.name, pass, l.Len(), l.Dropped(), all.Len(), tt.share)
			}
		}
	}
}

func TestBuildAllocs(t *testing.T) {
	var b Builder
	if err := b.Configure(BuilderConfig{Slots: 1000, Grain: 64, Workers: 4}); err != nil {
		t.Fatal(err)
	}
	b.Reset(make([]Item, 2000))
	var l DrawList
	l.Reset(make([]Item, 2000))
	var pool par.Pool
	if err := pool.Configure(par.Config{Workers: 4}); err != nil {
		t.Fatal(err)
	}
	defer pool.Shutdown()
	var err error
	if n := testing.AllocsPerRun(10, func() { err = b.Build(&pool, &l, 1000, hashCuller{}) }); n != 0 || err != nil {
		t.Errorf("Build allocated %v times, want 0; error %v", n, err)
	}
}
