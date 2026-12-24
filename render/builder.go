package render

import (
	"errors"
	"math/bits"
	"slices"

	"github.com/soypat/inductance/par"
)

// A Culler adds to dst the items of slots lo up to hi: the instances a view sees, each with the
// key it draws with. Build calls Cull from several goroutines at once, each with its own range
// and dst, so Cull may only read state it shares with other calls.
type Culler interface {
	Cull(lo, hi int, dst *DrawList)
}

// BuilderConfig sizes a [Builder].
type BuilderConfig struct {
	Slots   int // Most slots Build is given.
	Grain   int // Slots per chunk. Each chunk is culled and sorted into its own share of the list.
	Workers int // Most workers of the par.Pool given to Build, which sizes per-worker scratch.
}

// Builder fills a DrawList on a worker pool in two parallel steps. First, chunks of slots are
// culled and sorted, each into its own share of a scratch buffer. Then the sorted chunks are
// merged into the list in one pass: each worker takes an equal part of the list, finds where
// that part begins and ends in every chunk, and merges those pieces. Equal items are the same
// integer, so the list does not depend on the number of workers.
//
// It allocates its tables in Configure: 64 bytes per chunk, 120 per worker, and 48 per chunk
// and worker. The scratch buffer given to Reset is caller-owned frame memory like the list's, 8
// bytes per item.
type Builder struct {
	grain   int
	scratch []Item
	shards  []shard  // Per chunk: the items Cull added, sorted.
	workers []merger // Per worker.
	culler  Culler   // During Build.
	serial  par.Pool
	// The current Build:
	n      int    // slots,
	chunks int    // their chunks,
	dst    []Item // the list's buffer,
	total  int    // the items of all chunks,
	parts  int    // and how many parts merge them.
}

// shard is a chunk's share of the scratch. Padded to a cache line, so that workers adding to
// neighbouring shards do not share one.
type shard struct {
	DrawList
	_ [32]byte
}

// merger is a worker's scratch for merging, with an entry per shard.
type merger struct {
	start, end []int  // Where the part being merged begins and ends in each shard.
	hi, rank   []int  // Scratch of split.
	heap       []head // The next item of each shard with items left in the part.
	failed     bool   // A split ran past its bound during the current Build.
}

// head is a shard's next item in a merge.
type head struct {
	item  Item
	shard int
}

var (
	errBuilderConfig = errors.New("render: invalid BuilderConfig")
	errSplitBound    = errors.New("render: Builder's merge split ran past its proven bound")
)

// Configure allocates the chunk and worker tables. The scratch buffer set by Reset is kept.
func (b *Builder) Configure(cfg BuilderConfig) error {
	if cfg.Slots <= 0 || cfg.Grain <= 0 || cfg.Workers <= 0 {
		return errBuilderConfig
	}
	chunks := (cfg.Slots + cfg.Grain - 1) / cfg.Grain
	*b = Builder{
		grain:   cfg.Grain,
		scratch: b.scratch,
		shards:  make([]shard, chunks),
		workers: make([]merger, cfg.Workers),
	}
	ints := make([]int, 4*chunks*cfg.Workers)
	heaps := make([]head, chunks*cfg.Workers)
	for w := range b.workers {
		at := ints[4*chunks*w:]
		b.workers[w] = merger{
			start: at[:chunks:chunks],
			end:   at[chunks : 2*chunks : 2*chunks],
			hi:    at[2*chunks : 3*chunks : 3*chunks],
			rank:  at[3*chunks : 4*chunks : 4*chunks],
			heap:  heaps[chunks*w : chunks*(w+1) : chunks*(w+1)],
		}
	}
	return nil
}

// Reset makes the builder sort chunks in scratch, which must hold as many items as any list
// given to Build. A nil scratch keeps the current one.
func (b *Builder) Reset(scratch []Item) {
	if scratch != nil {
		b.scratch = scratch[:cap(scratch)]
	}
}

// Build clears l and fills it with the sorted items c adds for slots 0 up to n, at most
// BuilderConfig.Slots, on pool's workers, at most BuilderConfig.Workers of them; a nil pool
// builds on the calling goroutine. Each chunk may add up to its share of the buffer given to
// l's Reset, in proportion to its slots: a list holding k items per slot drops nothing from a
// Culler adding at most k per slot. What a chunk adds beyond its share is dropped and counted
// in l.Dropped.
//
// Build returns an error, and leaves l empty, only when a loop runs past the bound its proof
// gives: a bug in Build, reported rather than left to hang the frame.
func (b *Builder) Build(pool *par.Pool, l *DrawList, n int, c Culler) error {
	if pool == nil {
		pool = &b.serial
	}
	workers := pool.NumWorkers()
	if workers > len(b.workers) {
		panic("render: pool has more workers than BuilderConfig.Workers")
	}
	chunks := (n + b.grain - 1) / b.grain
	if chunks > len(b.shards) {
		panic("render: Build given more slots than BuilderConfig.Slots")
	}
	buf := l.items[:cap(l.items)]
	if len(b.scratch) < len(buf) {
		panic("render: Builder scratch smaller than the list")
	}
	l.Clear()
	if chunks == 0 {
		return nil
	}
	// Cull and sort each chunk into its share of the scratch.
	for i := range chunks {
		lo, hi := b.share(i, n, len(buf)), b.share(i+1, n, len(buf))
		b.shards[i].Reset(b.scratch[lo:hi:hi])
	}
	b.culler, b.n, b.chunks = c, n, chunks
	pool.For((*cullTask)(b), chunks, 1)
	b.culler = nil
	shards := b.shards[:chunks]
	total := 0
	for i := range shards {
		total += shards[i].Len()
		l.dropped += shards[i].Dropped()
	}
	// Merge the chunks into the list, a part per worker. A part holds at least Grain items, so a
	// short list wakes fewer workers.
	b.dst, b.total = buf, total
	b.parts = min(workers, (total+b.grain-1)/b.grain)
	pool.For((*mergeTask)(b), b.parts, 1)
	b.dst = nil
	for w := range b.workers {
		if b.workers[w].failed {
			b.workers[w].failed = false
			l.Clear()
			return errSplitBound
		}
	}
	l.items = buf[:total]
	return nil
}

// share returns where chunk i's share of a list of size items begins, for n slots.
func (b *Builder) share(i, n, size int) int {
	return int(int64(size) * int64(min(i*b.grain, n)) / int64(n))
}

// cullTask culls and sorts chunks as a par.Task.
type cullTask Builder

func (t *cullTask) Run(_, lo, hi int) {
	b := (*Builder)(t)
	for i := lo; i < hi; i++ {
		s := &b.shards[i].DrawList
		b.culler.Cull(i*b.grain, min((i+1)*b.grain, b.n), s)
		slices.Sort(s.items)
	}
}

// mergeTask merges parts of the list as a par.Task.
type mergeTask Builder

func (t *mergeTask) Run(w, lo, hi int) {
	b := (*Builder)(t)
	m := &b.workers[w]
	start, end := m.start[:b.chunks], m.end[:b.chunks]
	hiScratch, rank := m.hi[:b.chunks], m.rank[:b.chunks]
	for p := lo; p < hi; p++ {
		from := int(int64(b.total) * int64(p) / int64(b.parts))
		to := int(int64(b.total) * int64(p+1) / int64(b.parts))
		if !b.split(start, hiScratch, rank, from) || !b.split(end, hiScratch, rank, to) {
			m.failed = true
			continue
		}
		b.merge(b.dst[from:to], start, end, m.heap[:0])
	}
}

// split sets at[i] to how many items of shard i go before item r of the merged shards: the
// counts sum to r, and no item counted is greater than one not counted. It narrows a window of
// each shard around the split, between the counts of the last pivots found below and above it.
// Each step takes the middle item of the widest window as the pivot and counts the items below
// it by a binary search in every window. hi and rank are scratch as long as at.
//
// A step halves the widest window at least and grows none, so the sum over windows of the bit
// lengths of their sizes drops by one at least: split ends within that sum's first value, plus
// a step to find every window empty. It reports false if it has not ended by then.
func (b *Builder) split(at, hi, rank []int, r int) bool {
	steps := 1
	for i := range at {
		at[i], hi[i] = 0, b.shards[i].Len()
		steps += bits.Len(uint(hi[i]))
	}
	if r == 0 {
		return true
	}
	if r == b.total {
		copy(at, hi)
		return true
	}
	for range steps {
		// The pivot is the middle item of the widest window.
		j, wide := 0, 0
		for i := range at {
			if w := hi[i] - at[i]; w > wide {
				j, wide = i, w
			}
		}
		if wide == 0 {
			return true
		}
		mid := at[j] + wide/2
		pivot := b.shards[j].items[mid]
		// The pivot goes after the items of each window below it, and after its own shard's
		// items before it. Every count stays in its window, so the cut between the last pivot
		// below r and the last above keeps every item left of it no greater than those right.
		before := 0
		for i := range at {
			rank[i] = mid
			if i != j {
				rank[i] = at[i] + below(b.shards[i].items[at[i]:hi[i]], pivot)
			}
			before += rank[i]
		}
		switch {
		case before == r: // The pivot is item r.
			copy(at, rank)
			return true
		case before < r:
			copy(at, rank)
			at[j] = mid + 1
		default:
			copy(hi, rank)
		}
	}
	return false
}

// below returns how many of the sorted items s are less than x.
func below(s []Item, x Item) int {
	lo, hi := 0, len(s)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if s[m] < x {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return lo
}

// merge writes into dst the items of each shard i from start[i] up to end[i], sorted, keeping
// the next item of every shard in a binary min-heap. It moves start along as it goes.
func (b *Builder) merge(dst []Item, start, end []int, heap []head) {
	for i := range start {
		if start[i] < end[i] {
			heap = append(heap, head{b.shards[i].items[start[i]], i})
		}
	}
	for i := len(heap)/2 - 1; i >= 0; i-- {
		siftDown(heap, i)
	}
	for k := range dst {
		top := &heap[0]
		if len(heap) == 1 { // One shard left: the rest is its items in order.
			copy(dst[k:], b.shards[top.shard].items[start[top.shard]:end[top.shard]])
			return
		}
		dst[k] = top.item
		s := top.shard
		start[s]++
		if start[s] < end[s] {
			top.item = b.shards[s].items[start[s]]
		} else {
			heap[0] = heap[len(heap)-1]
			heap = heap[:len(heap)-1]
		}
		siftDown(heap, 0)
	}
}

// siftDown moves heap[i] down to where it is no greater than its children.
func siftDown(heap []head, i int) {
	for { // Counted: i at least doubles each step and stops past len(heap).
		c := 2*i + 1
		if c >= len(heap) {
			return
		}
		if c+1 < len(heap) && heap[c+1].item < heap[c].item {
			c++
		}
		if heap[i].item <= heap[c].item {
			return
		}
		heap[i], heap[c] = heap[c], heap[i]
		i = c
	}
}
