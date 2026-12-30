package rendersoft

import (
	"image/color"

	"github.com/soypat/inductance/par"
	"github.com/soypat/inductance/render/raster"

	"github.com/soypat/inductance"
)

// BinsConfig sizes a [Bins].
type BinsConfig struct {
	Width, Height int // Screen size in pixels.
	Tile          int // Side of the square tiles in pixels; tiles at the right and bottom edges may be smaller.
	Workers       int // Most workers of the par.Pool given to Paint, which sizes per-worker scratch.
	Lanes         int // Most lists given to Paint, at most MaxLanes.
}

// MaxLanes bounds BinsConfig.Lanes. A lane's list holds fewer than 2²⁴ triangles.
const MaxLanes = 256

const laneBits = 24 // A ref is a triangle's lane above laneBits and its index in the lane below.

// Bins paints lanes of [List]s, as [Stages] fills them, in square tiles of the screen on a
// worker pool. It bins the triangles into the tiles their bounding boxes touch, then paints each
// tile on one worker with its own depth buffer, so workers share nothing but the triangles they
// read. Every tile draws lane 0's triangles in order, then lane 1's, and so on: the pixels are
// those of the lists painted one after the other at once.
//
// A triangle takes 4 bytes of the refs buffer, which the caller owns, for every tile it touches.
// When the refs would not hold them all, the triangles are painted in order while they fit and
// the rest are dropped whole and counted: no tile ever shows part of a triangle that others
// lack.
type Bins struct {
	refs    []uint32 // Triangle refs, tile by tile, during Paint.
	dropped int

	w, h, tile, cols, rows int
	count                  []uint32 // Per lane and tile: kept triangles of the lane touching the tile.
	next                   []uint32 // Per lane and tile: the lane's next ref in the tile while binning.
	start                  []uint32 // Per tile and one more: where its refs begin.
	keep                   []int    // Per lane: how many of its triangles are painted.
	pairs                  []int    // Per lane: refs its triangles take.
	workers                []binWorker

	// During Paint.
	lists  []List
	dst    *raster.Image
	bg     color.NRGBA
	serial par.Pool // Paints when Paint is given no pool.
}

// binWorker is the scratch of one painting worker.
type binWorker struct {
	r     raster.Rasterizer
	tile  raster.Image // The tile being painted. A field, so that handing it to r never allocates.
	depth []uint16
}

// Configure sizes the bins for a screen, allocating 8 bytes per tile and lane, 4 per tile, and a
// tile of depth per worker, 2 bytes per pixel. The refs buffer set by Reset is kept.
func (b *Bins) Configure(cfg BinsConfig) error {
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Tile <= 0 || cfg.Workers <= 0 ||
		cfg.Lanes <= 0 || cfg.Lanes > MaxLanes ||
		cfg.Width > raster.MaxCoord/raster.SubPixel || cfg.Height > raster.MaxCoord/raster.SubPixel {
		return inductance.ErrConfig
	}
	cols := (cfg.Width + cfg.Tile - 1) / cfg.Tile
	rows := (cfg.Height + cfg.Tile - 1) / cfg.Tile
	tiles := cols * rows
	*b = Bins{
		refs: b.refs,
		w:    cfg.Width, h: cfg.Height, tile: cfg.Tile, cols: cols, rows: rows,
		count:   make([]uint32, cfg.Lanes*tiles),
		next:    make([]uint32, cfg.Lanes*tiles),
		start:   make([]uint32, tiles+1),
		keep:    make([]int, cfg.Lanes),
		pairs:   make([]int, cfg.Lanes),
		workers: make([]binWorker, cfg.Workers),
	}
	side := min(cfg.Tile, cfg.Width) * min(cfg.Tile, cfg.Height)
	for i := range b.workers {
		b.workers[i].depth = make([]uint16, side)
	}
	return nil
}

// Reset makes the bins hold up to cap(refs) triangle-tile pairs in refs. A nil refs keeps the
// current buffer.
func (b *Bins) Reset(refs []uint32) {
	if refs != nil {
		b.refs = refs[:0:cap(refs)]
	}
}

// tiles returns the columns c0 to c1 and rows r0 to r1 of the tiles that t's bounding box
// touches, or false if the box misses the screen.
func (b *Bins) tiles(t *raster.Triangle) (c0, r0, c1, r1 int, ok bool) {
	v := &t.V
	x0 := min(v[0].X, v[1].X, v[2].X) >> raster.SubBits
	x1 := max(v[0].X, v[1].X, v[2].X) >> raster.SubBits
	y0 := min(v[0].Y, v[1].Y, v[2].Y) >> raster.SubBits
	y1 := max(v[0].Y, v[1].Y, v[2].Y) >> raster.SubBits
	if x1 < 0 || y1 < 0 || int(x0) >= b.w || int(y0) >= b.h {
		return 0, 0, 0, 0, false
	}
	c0, c1 = max(int(x0), 0)/b.tile, min(int(x1), b.w-1)/b.tile
	r0, r1 = max(int(y0), 0)/b.tile, min(int(y1), b.h-1)/b.tile
	return c0, r0, c1, r1, true
}

// Paint fills the triangles of lists into dst, a Width by Height image, over background bg, on
// pool's workers, at most BinsConfig.Workers of them; a nil pool paints on the calling goroutine.
// Lane counting, the lanes' binning and the tiles each run in parallel. The lists are only read:
// painting again repeats the frame.
func (b *Bins) Paint(pool *par.Pool, lists []List, dst *raster.Image, bg color.NRGBA) {
	if dst.W != b.w || dst.H != b.h {
		panic("rendersoft: Bins.Paint image size differs from BinsConfig")
	}
	if pool == nil {
		pool = &b.serial
	}
	if pool.NumWorkers() > len(b.workers) {
		panic("rendersoft: pool has more workers than BinsConfig.Workers")
	}
	if len(lists) > len(b.keep) {
		panic("rendersoft: more lists than BinsConfig.Lanes")
	}
	for i := range lists {
		if lists[i].Len() >= 1<<laneBits {
			panic("rendersoft: list holds 2²⁴ triangles or more")
		}
	}
	b.lists, b.dst, b.bg = lists, dst, bg
	pool.For((*binCounter)(b), len(lists), 1)
	b.fit()
	// Tile starts, with each lane's place inside each tile, so lanes bin in parallel.
	tiles := b.cols * b.rows
	var n uint32
	for t := range tiles {
		b.start[t] = n
		for l := range lists {
			b.next[l*tiles+t] = n
			n += b.count[l*tiles+t]
		}
	}
	b.start[tiles] = n
	b.refs = b.refs[:n]
	pool.For((*binScatter)(b), len(lists), 1)
	pool.For((*binPainter)(b), tiles, 1)
	b.lists, b.dst = nil, nil
}

// fit keeps the triangles, in lane order, while their refs fit, and drops the rest.
func (b *Bins) fit() {
	tiles := b.cols * b.rows
	b.dropped = 0
	used := 0
	for l := range b.lists {
		if used+b.pairs[l] <= cap(b.refs) {
			used += b.pairs[l]
			continue
		}
		// Lane l overflows: keep its first triangles that fit and recount them.
		row := b.count[l*tiles : (l+1)*tiles]
		clear(row)
		tris := b.lists[l].tris
		k := 0
		for ; k < len(tris); k++ {
			c0, r0, c1, r1, ok := b.tiles(&tris[k])
			if !ok {
				continue
			}
			n := (c1 - c0 + 1) * (r1 - r0 + 1)
			if used+n > cap(b.refs) {
				break
			}
			used += n
			countTiles(row, b.cols, c0, r0, c1, r1)
		}
		b.dropped += len(tris) - k
		b.keep[l] = k
		for l2 := l + 1; l2 < len(b.lists); l2++ {
			clear(b.count[l2*tiles : (l2+1)*tiles])
			b.dropped += b.keep[l2]
			b.keep[l2] = 0
		}
		return
	}
}

// countTiles adds one to the tiles of row, cols wide, from column c0 to c1 and row r0 to r1.
func countTiles(row []uint32, cols, c0, r0, c1, r1 int) {
	for r := r0; r <= r1; r++ {
		for c := c0; c <= c1; c++ {
			row[r*cols+c]++
		}
	}
}

// binCounter counts each lane's triangles per tile as a par.Task.
type binCounter Bins

func (p *binCounter) Run(_, lo, hi int) {
	b := (*Bins)(p)
	tiles := b.cols * b.rows
	for l := lo; l < hi; l++ {
		row := b.count[l*tiles : (l+1)*tiles]
		clear(row)
		tris := b.lists[l].tris
		pairs := 0
		for i := range tris {
			c0, r0, c1, r1, ok := b.tiles(&tris[i])
			if !ok {
				continue
			}
			pairs += (c1 - c0 + 1) * (r1 - r0 + 1)
			countTiles(row, b.cols, c0, r0, c1, r1)
		}
		b.pairs[l], b.keep[l] = pairs, len(tris)
	}
}

// binScatter writes each lane's kept triangles into the refs of their tiles as a par.Task.
type binScatter Bins

func (p *binScatter) Run(_, lo, hi int) {
	b := (*Bins)(p)
	tiles := b.cols * b.rows
	for l := lo; l < hi; l++ {
		next := b.next[l*tiles : (l+1)*tiles]
		tris := b.lists[l].tris[:b.keep[l]]
		for i := range tris {
			c0, r0, c1, r1, ok := b.tiles(&tris[i])
			if !ok {
				continue
			}
			for r := r0; r <= r1; r++ {
				for c := c0; c <= c1; c++ {
					k := &next[r*b.cols+c]
					b.refs[*k] = uint32(l)<<laneBits | uint32(i)
					*k++
				}
			}
		}
	}
}

// binPainter paints tiles as a par.Task.
type binPainter Bins

func (p *binPainter) Run(w, lo, hi int) {
	b := (*Bins)(p)
	wk := &b.workers[w]
	for t := lo; t < hi; t++ {
		x, y := (t%b.cols)*b.tile, (t/b.cols)*b.tile
		tw, th := min(b.tile, b.w-x), min(b.tile, b.h-y)
		wk.tile = b.dst.Sub(x, y, tw, th)
		wk.tile.Fill(b.bg)
		wk.r.Reset(&wk.tile, x, y, wk.depth)
		for _, ref := range b.refs[b.start[t]:b.start[t+1]] {
			i := ref & (1<<laneBits - 1)
			wk.r.Fill(b.lists[ref>>laneBits].tris[i : i+1])
		}
	}
}

// Dropped returns how many triangles the last Paint dropped because the refs were full.
func (b *Bins) Dropped() int { return b.dropped }
