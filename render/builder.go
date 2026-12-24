package render

import (
	"errors"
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
	Slots int // Most slots Build is given.
	Grain int // Slots per chunk. Each chunk is culled and sorted into its own share of the list.
}

// Builder fills a DrawList on a worker pool: chunks of slots are culled and sorted in parallel,
// each into its own share of the list's buffer, then merged in pairs, every pair of a round in
// parallel. Sorted items are unique integers, so the list does not depend on the number of
// workers.
//
// It allocates its tables, 96 bytes per chunk, in Configure. The scratch buffer given to Reset
// is caller-owned frame memory like the list's, 8 bytes per item.
type Builder struct {
	grain   int
	scratch []Item
	shards  []shard // Per chunk: the items Cull added.
	runs    [2][]run
	culler  Culler // During Build.
	src     []Item // During a merge round: the runs being merged,
	dst     []Item // and where they go.
	round   []run  // Runs of the current round, in src.
	merged  []run  // Runs it makes, in dst.
	serial  par.Pool
	n       int // Slots of the current Build.
}

// shard is a chunk's part of the list. Padded to a cache line, so that workers adding to
// neighbouring shards do not share one.
type shard struct {
	DrawList
	_ [32]byte
}

// run is a sorted run of items.
type run struct{ start, len int }

var errBuilderConfig = errors.New("render: invalid BuilderConfig")

// Configure allocates the chunk tables. The scratch buffer set by Reset is kept.
func (b *Builder) Configure(cfg BuilderConfig) error {
	if cfg.Slots <= 0 || cfg.Grain <= 0 {
		return errBuilderConfig
	}
	chunks := (cfg.Slots + cfg.Grain - 1) / cfg.Grain
	*b = Builder{
		grain:   cfg.Grain,
		scratch: b.scratch,
		shards:  make([]shard, chunks),
		runs:    [2][]run{make([]run, chunks), make([]run, chunks)},
	}
	return nil
}

// Reset makes the builder merge through scratch, which must hold as many items as any list
// given to Build. A nil scratch keeps the current one.
func (b *Builder) Reset(scratch []Item) {
	if scratch != nil {
		b.scratch = scratch[:cap(scratch)]
	}
}

// Build clears l and fills it with the sorted items c adds for slots 0 up to n, at most
// BuilderConfig.Slots, on pool's workers; a nil pool builds on the calling goroutine. Each chunk
// may add up to its share of the buffer given to l's Reset, in proportion to its slots: a list
// holding k items per slot drops nothing from a Culler adding at most k per slot. What a chunk
// adds beyond its share is dropped and counted in l.Dropped.
func (b *Builder) Build(pool *par.Pool, l *DrawList, n int, c Culler) {
	if pool == nil {
		pool = &b.serial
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
		return
	}
	// Cull and sort each chunk into its share of the scratch.
	runs := b.runs[0][:chunks]
	for i := range runs {
		lo, hi := b.share(i, n, len(buf)), b.share(i+1, n, len(buf))
		runs[i] = run{start: lo}
		b.shards[i].Reset(b.scratch[lo:hi:hi])
	}
	b.culler, b.n = c, n
	pool.For((*cullTask)(b), chunks, 1)
	b.culler = nil
	for i := range runs {
		runs[i].len = b.shards[i].Len()
		l.dropped += b.shards[i].Dropped()
	}
	// Merge pairs of runs until one is left, between the scratch and the list's buffer.
	src, dst := b.scratch, buf
	other, inScratch := 1, true
	for len(runs) > 1 {
		merged := b.runs[other][:(len(runs)+1)/2]
		at := 0
		for i := range merged {
			merged[i] = run{start: at, len: runs[2*i].len}
			if 2*i+1 < len(runs) {
				merged[i].len += runs[2*i+1].len
			}
			at += merged[i].len
		}
		b.src, b.dst, b.round, b.merged = src, dst, runs, merged
		pool.For((*mergeTask)(b), len(merged), 1)
		runs, src, dst, other, inScratch = merged, dst, src, 1-other, !inScratch
	}
	b.src, b.dst, b.round, b.merged = nil, nil, nil, nil
	r := runs[0]
	l.items = buf[:r.len]
	if inScratch {
		copy(l.items, b.scratch[r.start:r.start+r.len])
	}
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

// mergeTask merges pairs of runs as a par.Task.
type mergeTask Builder

func (t *mergeTask) Run(_, lo, hi int) {
	b := (*Builder)(t)
	for i := lo; i < hi; i++ {
		out := b.merged[i]
		dst := b.dst[out.start : out.start+out.len]
		a := b.round[2*i]
		x := b.src[a.start : a.start+a.len]
		if 2*i+1 == len(b.round) {
			copy(dst, x)
			continue
		}
		c := b.round[2*i+1]
		merge(dst, x, b.src[c.start:c.start+c.len])
	}
}

// merge writes the sorted items of x and y into dst, sorted.
func merge(dst, x, y []Item) {
	i, j, k := 0, 0, 0
	for i < len(x) && j < len(y) {
		if y[j] < x[i] {
			dst[k] = y[j]
			j++
		} else {
			dst[k] = x[i]
			i++
		}
		k++
	}
	k += copy(dst[k:], x[i:])
	copy(dst[k:], y[j:])
}
