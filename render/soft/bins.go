package soft

import (
	"image/color"

	"github.com/soypat/inductance/par"
	"github.com/soypat/inductance/render/raster"
)

// BinsConfig sizes a [Bins].
type BinsConfig struct {
	Width, Height int // Screen size in pixels.
	Tile          int // Side of the square tiles in pixels; tiles at the right and bottom edges may be smaller.
	Workers       int // Most workers of the par.Pool given to Paint, which sizes per-worker scratch.
}

// Bins is the tiled [Sink]: it keeps a frame's triangles, 56 bytes each, and bins them into
// square tiles of the screen, which Paint fills in parallel. Each tile is painted by one worker
// with its own depth buffer, so workers share nothing but the triangles they read, and every
// tile draws its triangles in Fill order: the pixels are those of a [List] painted at once.
//
// A triangle takes 4 bytes of the refs buffer for every tile its bounding box touches. When the
// triangles or the refs would not fit, the whole triangle is dropped and counted: no tile ever
// shows part of a triangle that others lack. The caller owns both buffers.
type Bins struct {
	tris    []raster.Triangle
	refs    []uint32 // Triangle indices, tile by tile, during Paint.
	pairs   int      // Refs the stored triangles take.
	dropped int

	w, h, tile, cols, rows int
	count                  []uint32 // Per tile: stored triangles touching it.
	start                  []uint32 // Per tile and one more: where its refs begin.
	next                   []uint32 // Per tile: its next free ref while binning.
	workers                []binWorker

	dst    *raster.Image // During Paint.
	bg     color.NRGBA
	serial par.Pool // Paints when Paint is given no pool.
}

// binWorker is the scratch of one painting worker.
type binWorker struct {
	r     raster.Rasterizer
	tile  raster.Image // The tile being painted. A field, so that handing it to r never allocates.
	depth []uint16
}

// Configure sizes the bins for a screen, allocating the per-tile tables, 12 bytes per tile, and
// a tile of depth per worker, 2 bytes per pixel. The triangle buffers set by Reset are kept.
func (b *Bins) Configure(cfg BinsConfig) error {
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Tile <= 0 || cfg.Workers <= 0 ||
		cfg.Width > raster.MaxCoord/raster.SubPixel || cfg.Height > raster.MaxCoord/raster.SubPixel {
		return errConfig
	}
	cols := (cfg.Width + cfg.Tile - 1) / cfg.Tile
	rows := (cfg.Height + cfg.Tile - 1) / cfg.Tile
	*b = Bins{
		tris: b.tris, refs: b.refs,
		w: cfg.Width, h: cfg.Height, tile: cfg.Tile, cols: cols, rows: rows,
		count:   make([]uint32, cols*rows),
		start:   make([]uint32, cols*rows+1),
		next:    make([]uint32, cols*rows),
		workers: make([]binWorker, cfg.Workers),
	}
	side := min(cfg.Tile, cfg.Width) * min(cfg.Tile, cfg.Height)
	for i := range b.workers {
		b.workers[i].depth = make([]uint16, side)
	}
	return nil
}

// Reset makes the bins keep up to cap(tris) triangles and cap(refs) triangle-tile pairs in the
// given buffers, and clears them. A nil buffer keeps the current one.
func (b *Bins) Reset(tris []raster.Triangle, refs []uint32) {
	if tris != nil {
		b.tris = tris[:0:cap(tris)]
	}
	if refs != nil {
		b.refs = refs[:0:cap(refs)]
	}
	b.Clear()
}

// Clear empties the bins for a new frame.
func (b *Bins) Clear() {
	b.tris = b.tris[:0]
	b.pairs, b.dropped = 0, 0
	clear(b.count)
}

// Fill implements [Sink]: it keeps a copy of t and counts it in every tile it may cover, or
// drops it whole when it does not fit. Triangles wholly off the screen are discarded.
func (b *Bins) Fill(t *raster.Triangle) {
	c0, r0, c1, r1, ok := b.tiles(t)
	if !ok {
		return
	}
	n := (c1 - c0 + 1) * (r1 - r0 + 1)
	if len(b.tris) == cap(b.tris) || b.pairs+n > cap(b.refs) {
		b.dropped++
		return
	}
	b.tris = append(b.tris, *t)
	b.pairs += n
	for r := r0; r <= r1; r++ {
		for c := c0; c <= c1; c++ {
			b.count[r*b.cols+c]++
		}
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

// Paint fills the kept triangles into dst, a Width by Height image, over background bg: it
// lists each tile's triangles, then paints the tiles on pool's workers, at most
// BinsConfig.Workers of them. A nil pool paints on the calling goroutine.
func (b *Bins) Paint(pool *par.Pool, dst *raster.Image, bg color.NRGBA) {
	if dst.W != b.w || dst.H != b.h {
		panic("soft: Bins.Paint image size differs from BinsConfig")
	}
	if pool == nil {
		pool = &b.serial
	}
	if pool.NumWorkers() > len(b.workers) {
		panic("soft: pool has more workers than BinsConfig.Workers")
	}
	// Counting sort of the triangle-tile pairs: tile starts, then the triangles in Fill order.
	b.start[0] = 0
	for i, n := range b.count {
		b.start[i+1] = b.start[i] + n
	}
	b.refs = b.refs[:b.pairs]
	copy(b.next, b.start)
	for i := range b.tris {
		c0, r0, c1, r1, _ := b.tiles(&b.tris[i])
		for r := r0; r <= r1; r++ {
			for c := c0; c <= c1; c++ {
				k := &b.next[r*b.cols+c]
				b.refs[*k] = uint32(i)
				*k++
			}
		}
	}
	b.dst, b.bg = dst, bg
	pool.For((*binPainter)(b), b.cols*b.rows, 1)
	b.dst = nil
}

// binPainter paints tiles as a par.Task, keeping Run out of the Bins API.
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
		for _, i := range b.refs[b.start[t]:b.start[t+1]] {
			wk.r.Fill(&b.tris[i])
		}
	}
}

// Len returns how many triangles the bins hold.
func (b *Bins) Len() int { return len(b.tris) }

// Dropped returns how many triangles did not fit since the last Clear.
func (b *Bins) Dropped() int { return b.dropped }
