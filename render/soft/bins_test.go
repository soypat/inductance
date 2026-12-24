package soft

import (
	"bytes"
	"image/color"
	"testing"

	"github.com/soypat/inductance/par"
	"github.com/soypat/inductance/render/raster"
)

// listImage paints the triangles of l at once over bg, with depth: the reference for Bins.
func listImage(l *List, w, h int, bg color.NRGBA) raster.Image {
	img := raster.NewImage(w, h)
	img.Fill(bg)
	var r raster.Rasterizer
	r.Reset(&img, 0, 0, make([]uint16, w*h))
	l.Paint(&r)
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

// TestBins checks that painting tiles in parallel gives the pixels of a List painted at once,
// for tiles that divide the screen unevenly or exceed it, and any number of workers.
func TestBins(t *testing.T) {
	const w, h = 53, 41
	bg := color.NRGBA{1, 2, 3, 255}
	cam, items := sinkScene()
	vp := cam.ViewProj(float32(w) / float32(h))
	var st Stage
	if err := st.Configure(Config{Width: w, Height: h, MaxVertices: 1024}); err != nil {
		t.Fatal(err)
	}
	var l List
	l.Reset(make([]raster.Triangle, 4096))
	st.Begin(vp)
	for _, it := range items {
		st.Draw(it.m, it.t, &l)
	}
	want := listImage(&l, w, h, bg)

	tests := []struct {
		tile, workers int
	}{
		{64, 1},
		{13, 3},
		{7, 8},
		{512, 4}, // One tile larger than the screen.
	}
	for _, tt := range tests {
		var b Bins
		if err := b.Configure(BinsConfig{Width: w, Height: h, Tile: tt.tile, Workers: tt.workers}); err != nil {
			t.Fatal(err)
		}
		b.Reset(make([]raster.Triangle, 4096), make([]uint32, 1<<16))
		var pool par.Pool
		if err := pool.Configure(par.Config{Workers: tt.workers}); err != nil {
			t.Fatal(err)
		}
		st.Begin(vp)
		for _, it := range items {
			st.Draw(it.m, it.t, &b)
		}
		if b.Len() != l.Len() || b.Dropped() != 0 {
			t.Fatalf("tile %d: bins hold %d triangles and dropped %d, want %d and 0", tt.tile, b.Len(), b.Dropped(), l.Len())
		}
		for pass := range 2 { // Painting again repeats the frame.
			got := raster.NewImage(w, h)
			b.Paint(&pool, &got, bg)
			if x, y := firstDiff(&got, &want); x >= 0 {
				t.Fatalf("tile %d, %d workers, pass %d: pixel (%d, %d) differs from the List painting", tt.tile, tt.workers, pass, x, y)
			}
		}
		pool.Shutdown()
	}
}

// keptTee hands triangles to b and copies to l those b keeps.
type keptTee struct {
	b *Bins
	l *List
}

func (k *keptTee) Fill(t *raster.Triangle) {
	n := k.b.Len()
	k.b.Fill(t)
	if k.b.Len() > n {
		k.l.Fill(t)
	}
}

// TestBinsOverflow checks that full bins drop whole triangles: what they paint is exactly the
// triangles they kept, complete in every tile.
func TestBinsOverflow(t *testing.T) {
	const w, h = 53, 41
	bg := color.NRGBA{1, 2, 3, 255}
	cam, items := sinkScene()
	tests := []struct {
		name       string
		tile       int
		tris, refs int
	}{
		{"few triangles", 8, 20, 1 << 16},
		{"few refs, one tile", 512, 4096, 30},
		{"few refs, small tiles", 9, 4096, 150},
	}
	var st Stage
	if err := st.Configure(Config{Width: w, Height: h, MaxVertices: 1024}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		var b Bins
		if err := b.Configure(BinsConfig{Width: w, Height: h, Tile: tt.tile, Workers: 1}); err != nil {
			t.Fatal(err)
		}
		b.Reset(make([]raster.Triangle, tt.tris), make([]uint32, tt.refs))
		var kept List
		kept.Reset(make([]raster.Triangle, 4096))
		st.Begin(cam.ViewProj(float32(w) / float32(h)))
		for _, it := range items {
			st.Draw(it.m, it.t, &keptTee{&b, &kept})
		}
		if b.Dropped() == 0 || b.Len()+b.Dropped() != st.Stats().Emitted {
			t.Fatalf("%s: kept %d and dropped %d of %d emitted, want some dropped and none lost",
				tt.name, b.Len(), b.Dropped(), st.Stats().Emitted)
		}
		got := raster.NewImage(w, h)
		b.Paint(nil, &got, bg)
		want := listImage(&kept, w, h, bg)
		if x, y := firstDiff(&got, &want); x >= 0 {
			t.Fatalf("%s: pixel (%d, %d) differs from the kept triangles painted at once", tt.name, x, y)
		}
	}
}
