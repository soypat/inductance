package render

import "slices"

// Pass is a render pass. Passes are drawn in increasing order: opaque geometry first, then
// later passes such as transparent geometry and overlays. At most [MaxPasses].
type Pass uint8

// MaterialID names a pipeline together with its bindings. Assign IDs so that the materials of
// one pipeline are contiguous: sorting by material then changes pipelines least often. At most
// [MaxMaterials].
type MaterialID uint16

// MeshID indexes a backend's mesh table.
type MeshID uint16

// Limits of the fields of a [Key].
const (
	MaxPasses    = 1 << 4
	MaxMaterials = 1 << 12
)

// Key orders draws: by pass, then material, then mesh. Bits 28 to 31 hold the pass, 16 to 27
// the material and 0 to 15 the mesh.
type Key uint32

// NewKey returns the key of mesh drawn with material m in pass p. It panics if p or m are out
// of range: they come from the program and its assets, not from players.
func NewKey(p Pass, m MaterialID, mesh MeshID) Key {
	if p >= MaxPasses || m >= MaxMaterials {
		panic("render: pass or material out of range")
	}
	return Key(p)<<28 | Key(m)<<16 | Key(mesh)
}

// Pass returns the pass of k.
func (k Key) Pass() Pass { return Pass(k >> 28) }

// Material returns the material of k.
func (k Key) Material() MaterialID { return MaterialID(k>>16) & (MaxMaterials - 1) }

// Mesh returns the mesh of k.
func (k Key) Mesh() MeshID { return MeshID(k) }

// Item is one instance to draw: its [Key] in the high 32 bits and its slot in the low 32. The
// slot names the instance's pose (see [Poses]) and, on the GPU, its per-instance data. Sorting
// items orders them by key, then by slot: the result is deterministic and walks pose tables in
// order.
type Item uint64

// Key returns the key of it.
func (it Item) Key() Key { return Key(it >> 32) }

// Slot returns the instance slot of it.
func (it Item) Slot() uint32 { return uint32(it) }

// DrawList is the instances a view draws in one frame, 8 bytes each. Its memory is frame
// scratch owned by the caller and given with Reset; the list never grows. When full, Add drops
// the instance and counts it.
//
// After Sort, items sharing a key form runs: each run is one instanced draw of one mesh.
type DrawList struct {
	items   []Item
	dropped int
}

// Reset makes the list use buf, holding up to cap(buf) items, and clears it. A nil buf keeps
// the current buffer.
func (l *DrawList) Reset(buf []Item) {
	if buf != nil {
		l.items = buf[:0:cap(buf)]
	}
	l.Clear()
}

// Clear empties the list for a new frame.
func (l *DrawList) Clear() {
	l.items = l.items[:0]
	l.dropped = 0
}

// Add appends the instance in slot drawn with k, or counts a drop when the list is full.
func (l *DrawList) Add(k Key, slot uint32) {
	if len(l.items) == cap(l.items) {
		l.dropped++
		return
	}
	l.items = append(l.items, Item(k)<<32|Item(slot))
}

// Sort orders the items by key, then by slot.
func (l *DrawList) Sort() { slices.Sort(l.items) }

// Items returns the items in the list, valid until the list is next modified.
func (l *DrawList) Items() []Item { return l.items }

// Run returns the end of the run of items from i that share the key of item i: items i up to
// the result draw the same mesh in the same pass with the same material.
func (l *DrawList) Run(i int) int {
	k := l.items[i].Key()
	j := i + 1
	for j < len(l.items) && l.items[j].Key() == k {
		j++
	}
	return j
}

// Len returns the number of items in the list.
func (l *DrawList) Len() int { return len(l.items) }

// Dropped returns how many instances did not fit since the last Clear.
func (l *DrawList) Dropped() int { return l.dropped }
