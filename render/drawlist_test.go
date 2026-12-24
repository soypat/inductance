package render

import (
	"slices"
	"testing"
)

func TestKey(t *testing.T) {
	tests := []struct {
		p    Pass
		m    MaterialID
		mesh MeshID
	}{
		{0, 0, 0},
		{MaxPasses - 1, MaxMaterials - 1, 1<<16 - 1},
		{3, 1, 0},
		{0, MaxMaterials - 1, 7},
		{MaxPasses - 1, 0, 1<<16 - 1},
	}
	for _, tt := range tests {
		k := NewKey(tt.p, tt.m, tt.mesh)
		if k.Pass() != tt.p || k.Material() != tt.m || k.Mesh() != tt.mesh {
			t.Errorf("NewKey(%d, %d, %d) reads back as %d, %d, %d", tt.p, tt.m, tt.mesh, k.Pass(), k.Material(), k.Mesh())
		}
	}
}

func TestDrawList(t *testing.T) {
	type add struct {
		k    Key
		slot uint32
	}
	type run struct {
		k     Key
		slots []uint32
	}
	k1, k2 := NewKey(0, 0, 1), NewKey(0, 0, 2)
	tests := []struct {
		name     string
		capacity int
		adds     []add
		want     []run // After Sort.
		dropped  int
	}{
		{"empty", 4, nil, nil, 0},
		{"groups by key, slots ascending", 8,
			[]add{{k1, 7}, {k2, 3}, {k1, 2}, {k1, 5}, {k2, 1}},
			[]run{{k1, []uint32{2, 5, 7}}, {k2, []uint32{1, 3}}}, 0},
		{"pass before material before mesh before slot", 8,
			[]add{{NewKey(1, 0, 0), 0}, {NewKey(0, MaxMaterials-1, 0), 1}, {NewKey(0, 1, 0), 2}, {NewKey(0, 0, 1<<16-1), 3}, {NewKey(0, 0, 0), 4}},
			[]run{{NewKey(0, 0, 0), []uint32{4}}, {NewKey(0, 0, 1<<16-1), []uint32{3}}, {NewKey(0, 1, 0), []uint32{2}},
				{NewKey(0, MaxMaterials-1, 0), []uint32{1}}, {NewKey(1, 0, 0), []uint32{0}}}, 0},
		{"full list drops and counts", 2,
			[]add{{k2, 1}, {k1, 9}, {k1, 4}},
			[]run{{k1, []uint32{9}}, {k2, []uint32{1}}}, 1},
	}
	for _, tt := range tests {
		var l DrawList
		l.Reset(make([]Item, tt.capacity))
		for _, a := range tt.adds {
			l.Add(a.k, a.slot)
		}
		l.Sort()
		var got []run
		for i := 0; i < l.Len(); {
			end := l.Run(i)
			r := run{k: l.Items()[i].Key()}
			for _, it := range l.Items()[i:end] {
				r.slots = append(r.slots, it.Slot())
			}
			got, i = append(got, r), end
		}
		equal := slices.EqualFunc(got, tt.want, func(a, b run) bool { return a.k == b.k && slices.Equal(a.slots, b.slots) })
		if !equal || l.Dropped() != tt.dropped {
			t.Errorf("%s: runs %v dropped %d, want %v dropped %d", tt.name, got, l.Dropped(), tt.want, tt.dropped)
		}
	}
}
