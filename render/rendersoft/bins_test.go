package rendersoft

import (
	"bytes"
	"image/color"
	"testing"

	"github.com/soypat/geometry/ms3"
	"github.com/soypat/inductance/par"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
)

// paintLists paints the triangles of lists one after the other, at once, over bg, with depth:
// the reference for Stages and Bins.
func paintLists(lists []List, w, h int, bg color.NRGBA) raster.Image {
	img := raster.NewImage(w, h)
	img.Fill(bg)
	var r raster.Rasterizer
	r.Reset(&img, 0, 0, make([]uint16, w*h))
	for i := range lists {
		lists[i].Paint(&r)
	}
	return img
}

// firstDiff returns the first pixel at which a and b differ, or -1, -1.
func firstDiff(a, b *raster.Image) (x, y int) {
	for y := range a.H {
		for x := range a.W {
			i := y*a.Stride + 4*x
			if !bytes.Equal(a.Pix[i:i+4], b.Pix[i:i+4]) {
				return x, y
			}
		}
	}
	return -1, -1
}

// sceneList returns the triangles of sinkScene on a w by h screen, in draw order.
func sceneList(t *testing.T, w, h int) List {
	cam, items := sinkScene()
	var st Stage
	if err := st.Configure(Config{Width: w, Height: h, MaxVertices: 1024}); err != nil {
		t.Fatal(err)
	}
	var l List
	l.Reset(make([]raster.Triangle, 4096))
	st.Begin(cam.ViewProj(float32(w) / float32(h)))
	for _, it := range items {
		st.Draw(it.m, it.t, &l)
	}
	return l
}

// splitList returns the triangles of l in n lanes of consecutive triangles.
func splitList(l *List, n int) []List {
	lanes := make([]List, n)
	for i := range lanes {
		lanes[i].tris = l.tris[i*l.Len()/n : (i+1)*l.Len()/n]
	}
	return lanes
}

// TestStages checks that the vertex stage split into lanes on workers hands out the triangles
// of one Stage, in list order: the lanes painted in order give its pixels.
func TestStages(t *testing.T) {
	const w, h = 53, 41
	bg := color.NRGBA{1, 2, 3, 255}
	cam, items := sinkScene()
	vp := cam.ViewProj(float32(w) / float32(h))
	// Mesh i at slot i draws items[order[i]], so the sorted list draws in that order. The two
	// coincident quads come first and last: any split puts them in different lanes, and their
	// depth ties show the lanes' order.
	// Mesh 2, the smooth cube, also draws at three more slots: a run that lanes split.
	order := []int{5, 0, 1, 2, 3, 4, 6}
	more := []ms3.Vec{{X: 4, Y: 1}, {X: 5, Y: 5}, {X: 3, Y: 8, Z: 2}} // Clear of the quads.
	meshes := make([]Mesh, len(items))
	poses := render.PoseTable{}
	var dl render.DrawList
	dl.Reset(make([]render.Item, len(items)+len(more)))
	for i, k := range order {
		meshes[i] = *items[k].m
		poses.Curr = append(poses.Curr, items[k].t)
		dl.Add(render.NewKey(0, 0, render.MeshID(i)), uint32(i))
	}
	for _, p := range more {
		dl.Add(render.NewKey(0, 0, 2), uint32(len(poses.Curr)))
		poses.Curr = append(poses.Curr, at(p))
	}
	poses.Prev = poses.Curr
	dl.Sort()
	cfg := Config{Width: w, Height: h, MaxVertices: 1024}
	var st Stage
	if err := st.Configure(cfg); err != nil {
		t.Fatal(err)
	}
	one := make([]List, 1)
	one[0].Reset(make([]raster.Triangle, 4096))
	st.Begin(vp)
	st.Submit(&dl, meshes, &poses, &one[0])
	want := paintLists(one, w, h, bg)

	tests := []struct {
		workers, lanes int
	}{
		{1, 1},
		{3, 2},
		{4, 4},
		{2, 7},
		{4, 12}, // More lanes than items: some lanes are empty.
	}
	for _, tt := range tests {
		var ss Stages
		if err := ss.Configure(StagesConfig{Config: cfg, Workers: tt.workers, Lanes: tt.lanes}); err != nil {
			t.Fatal(err)
		}
		var pool par.Pool
		if err := pool.Configure(par.Config{Workers: tt.workers}); err != nil {
			t.Fatal(err)
		}
		lanes := make([]List, tt.lanes)
		sinks := make([]Sink, tt.lanes)
		for i := range lanes {
			lanes[i].Reset(make([]raster.Triangle, 4096))
			sinks[i] = &lanes[i]
		}
		ss.Begin(vp)
		ss.Submit(&pool, &dl, meshes, &poses, sinks)
		pool.Shutdown()
		if ss.Stats() != st.Stats() {
			t.Fatalf("%d workers, %d lanes: stats %+v, want %+v", tt.workers, tt.lanes, ss.Stats(), st.Stats())
		}
		got := paintLists(lanes, w, h, bg)
		if x, y := firstDiff(&got, &want); x >= 0 {
			t.Fatalf("%d workers, %d lanes: pixel (%d, %d) differs from one Stage's", tt.workers, tt.lanes, x, y)
		}
	}
}

// TestBins checks that painting lanes in tiles in parallel gives the pixels of the lanes painted
// at once, for tiles that divide the screen unevenly or exceed it, and any number of workers.
func TestBins(t *testing.T) {
	const w, h = 53, 41
	bg := color.NRGBA{1, 2, 3, 255}
	l := sceneList(t, w, h)
	want := paintLists([]List{l}, w, h, bg)

	tests := []struct {
		tile, workers, lanes int
	}{
		{64, 1, 1},
		{13, 3, 2},
		{7, 8, 5},
		{512, 4, 3},          // One tile larger than the screen.
		{9, 4, l.Len()},      // One triangle per lane: every depth tie crosses lanes.
		{11, 2, 2 * l.Len()}, // Half the lanes are empty.
	}
	for _, tt := range tests {
		var b Bins
		if err := b.Configure(BinsConfig{Width: w, Height: h, Tile: tt.tile, Workers: tt.workers, Lanes: tt.lanes}); err != nil {
			t.Fatal(err)
		}
		b.Reset(make([]uint32, 1<<16))
		var pool par.Pool
		if err := pool.Configure(par.Config{Workers: tt.workers}); err != nil {
			t.Fatal(err)
		}
		lanes := splitList(&l, tt.lanes)
		for pass := range 2 { // Painting again repeats the frame.
			got := raster.NewImage(w, h)
			b.Paint(&pool, lanes, &got, bg)
			if b.Dropped() != 0 {
				t.Fatalf("tile %d, %d lanes: dropped %d triangles with refs to spare", tt.tile, tt.lanes, b.Dropped())
			}
			if x, y := firstDiff(&got, &want); x >= 0 {
				t.Fatalf("tile %d, %d workers, %d lanes, pass %d: pixel (%d, %d) differs from the lanes painted at once",
					tt.tile, tt.workers, tt.lanes, pass, x, y)
			}
		}
		pool.Shutdown()
	}
}

// TestBinsOverflow checks that when the refs cannot hold every triangle, Bins paints the first
// triangles in lane order, whole, as many as fit, and drops the rest.
func TestBinsOverflow(t *testing.T) {
	const w, h = 53, 41
	bg := color.NRGBA{1, 2, 3, 255}
	l := sceneList(t, w, h)
	tests := []struct {
		name        string
		tile, lanes int
		num, den    int // The refs hold num/den of what all triangles need,
		minus       int // minus this many.
	}{
		{"exact fit", 9, 4, 1, 1, 0},
		{"one short", 9, 4, 1, 1, 1},
		{"one tile, one lane", 512, 1, 1, 2, 0},
		{"cut in a middle lane", 9, 4, 1, 2, 0},
		{"one ref", 9, 3, 0, 1, -1},
	}
	for _, tt := range tests {
		var b Bins
		if err := b.Configure(BinsConfig{Width: w, Height: h, Tile: tt.tile, Workers: 2, Lanes: tt.lanes}); err != nil {
			t.Fatal(err)
		}
		var pool par.Pool
		if err := pool.Configure(par.Config{Workers: 2}); err != nil {
			t.Fatal(err)
		}
		lanes := splitList(&l, tt.lanes)
		got := raster.NewImage(w, h)
		b.Reset(make([]uint32, 1<<16))
		b.Paint(&pool, lanes, &got, bg)
		all := len(b.refs)
		refs := all*tt.num/tt.den - tt.minus
		b.Reset(make([]uint32, refs))
		b.Paint(&pool, lanes, &got, bg)
		pool.Shutdown()
		kept := l.Len() - b.Dropped()
		if (b.Dropped() == 0) != (refs >= all) {
			t.Fatalf("%s: dropped %d of %d triangles with %d of %d refs", tt.name, b.Dropped(), l.Len(), refs, all)
		}
		if kept < l.Len() {
			// The first dropped triangle must not have fit: kept and dropped as soon as needed.
			var one Bins
			scratch := raster.NewImage(w, h)
			one.Configure(BinsConfig{Width: w, Height: h, Tile: tt.tile, Workers: 1, Lanes: 1})
			one.Reset(make([]uint32, 1<<16))
			one.Paint(nil, []List{{tris: l.tris[:kept+1]}}, &scratch, bg)
			if len(one.refs) <= refs {
				t.Fatalf("%s: dropped triangle %d, though the first %d need only %d of %d refs", tt.name, kept, kept+1, len(one.refs), refs)
			}
		}
		want := paintLists([]List{{tris: l.tris[:kept]}}, w, h, bg)
		if x, y := firstDiff(&got, &want); x >= 0 {
			t.Fatalf("%s: pixel (%d, %d) differs from the first %d triangles painted at once", tt.name, x, y, kept)
		}
	}
}
