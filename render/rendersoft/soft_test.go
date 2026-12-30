package rendersoft

import (
	"errors"
	"image/color"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/soypat/geometry/ms3"
	"github.com/soypat/inductance/par"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
)

// canvas is a raster.Target over shared RGBA pixels that counts writes per pixel. sub returns a
// band or tile sharing the pixels.
type canvas struct {
	w, h, ox, oy, stride int
	pix                  []color.NRGBA
	writes               []int
}

func newCanvas(w, h int) *canvas {
	return &canvas{w: w, h: h, stride: w, pix: make([]color.NRGBA, w*h), writes: make([]int, w*h)}
}

func (c *canvas) sub(x, y, w, h int) *canvas {
	s := *c
	s.ox, s.oy, s.w, s.h = c.ox+x, c.oy+y, w, h
	return &s
}

func (c *canvas) Size() (w, h int) { return c.w, c.h }

func (c *canvas) Span(y, x int, cov []uint8, col color.NRGBA) {
	for i, cv := range cov {
		if cv != 0 {
			c.set(x+i, y, col)
		}
	}
}

func (c *canvas) Pixels(y, x int, rgba []byte) {
	for i := 0; i+4 <= len(rgba); i += 4 {
		c.set(x+i/4, y, color.NRGBA{rgba[i], rgba[i+1], rgba[i+2], rgba[i+3]})
	}
}

func (c *canvas) set(x, y int, col color.NRGBA) {
	if x < 0 || x >= c.w || y < 0 || y >= c.h {
		panic("write outside target")
	}
	i := (c.oy+y)*c.stride + c.ox + x
	c.pix[i] = col
	c.writes[i]++
}

// writeRange returns the fewest and most writes to any pixel.
func (c *canvas) writeRange() (fewest, most int) {
	fewest = math.MaxInt
	for _, n := range c.writes {
		fewest, most = min(fewest, n), max(most, n)
	}
	return fewest, most
}

// box returns a cube of half size h around the origin, each face split into div×div quads.
// Faces point out, or in when inward is set: a room seen from inside. smooth colours vertices
// by position; otherwise each face has its own flat colour.
func box(h float32, div int, inward, smooth bool) *Mesh {
	m := &Mesh{Radius: h * float32(math.Sqrt(3))}
	faces := [6][3]ms3.Vec{ // Normal and two tangents u, v with u×v = normal.
		{{X: 1}, {Y: 1}, {Z: 1}}, {{X: -1}, {Z: 1}, {Y: 1}},
		{{Y: 1}, {Z: 1}, {X: 1}}, {{Y: -1}, {X: 1}, {Z: 1}},
		{{Z: 1}, {X: 1}, {Y: 1}}, {{Z: -1}, {Y: 1}, {X: 1}},
	}
	for f, nuv := range faces {
		base := uint16(len(m.Pos))
		for j := 0; j <= div; j++ {
			for i := 0; i <= div; i++ {
				s := -h + 2*h*float32(i)/float32(div)
				t := -h + 2*h*float32(j)/float32(div)
				p := ms3.Add(ms3.Scale(h, nuv[0]), ms3.Add(ms3.Scale(s, nuv[1]), ms3.Scale(t, nuv[2])))
				m.Pos = append(m.Pos, p)
				if smooth {
					m.Color = append(m.Color, color.NRGBA{uint8(128 + 120*p.X/h), uint8(128 + 120*p.Y/h), uint8(128 + 120*p.Z/h), 255})
				}
			}
		}
		at := func(i, j int) uint16 { return base + uint16(j*(div+1)+i) }
		for j := range div {
			for i := range div {
				a, b, c, d := at(i, j), at(i+1, j), at(i+1, j+1), at(i, j+1)
				if inward {
					b, d = d, b
				}
				m.Index = append(m.Index, a, b, c, a, c, d)
				if !smooth {
					col := color.NRGBA{uint8(40 * f), 200, uint8(255 - 40*f), 255}
					m.Face = append(m.Face, col, col)
				}
			}
		}
	}
	return m
}

// quad returns a flat rectangle on the ground plane z = 0, facing up.
func quad(x0, y0, x1, y1 float32, col color.NRGBA) *Mesh {
	return &Mesh{
		Pos:    []ms3.Vec{{X: x0, Y: y0}, {X: x1, Y: y0}, {X: x1, Y: y1}, {X: x0, Y: y1}},
		Face:   []color.NRGBA{col, col},
		Index:  []uint16{0, 1, 2, 0, 2, 3},
		Center: ms3.Vec{X: (x0 + x1) / 2, Y: (y0 + y1) / 2},
		Radius: float32(math.Hypot(float64(x1-x0), float64(y1-y0))),
	}
}

func at(pos ms3.Vec) render.Transform { return render.NewTransform(pos, ms3.QuatIdent(), 1) }

// item is a mesh placed in the world.
type item struct {
	m *Mesh
	t render.Transform
}

// paint draws items with cam into a whole w×h canvas through a List, without depth unless
// depth is set.
func paint(t *testing.T, cam render.Camera, w, h int, depth bool, items ...item) (*canvas, Stats) {
	t.Helper()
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
	dst := newCanvas(w, h)
	var r raster.Rasterizer
	var zbuf []uint16
	if depth {
		zbuf = make([]uint16, w*h)
	}
	r.Reset(dst, 0, 0, zbuf)
	l.Paint(&r)
	return dst, st.Stats()
}

func TestProjection(t *testing.T) {
	const w, h = 64, 48
	white := color.NRGBA{255, 255, 255, 255}
	ortho := render.Camera{Eye: ms3.Vec{Z: 10}, Up: ms3.Vec{Y: 1}, OrthoHeight: h, Near: 1, Far: 20}
	persp := render.Camera{Eye: ms3.Vec{Z: 10}, Up: ms3.Vec{Y: 1}, FovY: math.Pi / 2, Near: 1, Far: 20}
	tests := []struct {
		name           string
		cam            render.Camera
		x0, y0, x1, y1 float32 // Ground rectangle.
		px0, py0       int     // Pixels expected covered once: [px0, px1) × [py0, py1).
		px1, py1       int
	}{
		// One world unit per pixel, world origin at the screen centre, world +Y up the screen.
		{"orthographic", ortho, -10, -4, 6, 8, 22, 16, 38, 28},
		{"orthographic off the bottom right", ortho, 20, -30, 50, -20, 52, 44, w, h},
		// At distance 10 a 90° view spans ±10 vertically and ±13.33 across.
		{"perspective", persp, -5, -5, 5, 5, 20, 12, 44, 36},
	}
	for _, tt := range tests {
		dst, _ := paint(t, tt.cam, w, h, false, item{quad(tt.x0, tt.y0, tt.x1, tt.y1, white), at(ms3.Vec{})})
		for y := range h {
			for x := range w {
				want := 0
				if x >= tt.px0 && x < tt.px1 && y >= tt.py0 && y < tt.py1 {
					want = 1
				}
				if got := dst.writes[y*w+x]; got != want {
					t.Fatalf("%s: pixel (%d, %d) written %d times, want %d", tt.name, x, y, got, want)
				}
			}
		}
	}
}

// TestGuardBand checks that triangles reaching far beyond the guard band keep their shape on
// screen. Each triangle covers the half plane a·X + b·Y > c around the screen and ends some
// hundred thousand units away, so its two edges across the screen are cut at the guard band.
// With a+b odd every pixel centre lies at least 0.5/√(a²+b²) pixels from the line.
func TestGuardBand(t *testing.T) {
	const w, h = 64, 48
	const far = 100_000
	cam := render.Camera{Eye: ms3.Vec{Z: 10}, Up: ms3.Vec{Y: 1}, OrthoHeight: h, Near: 1, Far: 20}
	tests := []struct {
		a, b, c float32
		px, py  float32 // A point on the line, exact.
	}{
		{1, 2, 3, 1, 1},
		{2, -1, -5, -2, 1},
		{-2, -1, 7, -3, -1},
		{-1, 4, 2, 2, 1},
	}
	for _, tt := range tests {
		d := ms3.Vec{X: -tt.b, Y: tt.a} // Along the line; the inside lies to its left.
		p := ms3.Vec{X: tt.px, Y: tt.py}
		m := &Mesh{
			Pos:    []ms3.Vec{ms3.Add(p, ms3.Scale(far, d)), ms3.Add(p, ms3.Scale(-far, d)), ms3.Add(p, ms3.Scale(far, ms3.Vec{X: tt.a, Y: tt.b}))},
			Face:   []color.NRGBA{{255, 255, 255, 255}},
			Index:  []uint16{0, 1, 2},
			Center: p,
			Radius: 10 * far,
		}
		dst, st := paint(t, cam, w, h, false, item{m, at(ms3.Vec{})})
		if st.Clipped != 1 {
			t.Fatalf("%v: stats %+v, want the triangle clipped", tt, st)
		}
		for y := range h {
			for x := range w {
				// One world unit per pixel, world origin at the screen centre, world +Y up.
				cx, cy := float32(x)+0.5-w/2, h/2-float32(y)-0.5
				want := 0
				if tt.a*cx+tt.b*cy > tt.c {
					want = 1
				}
				if got := dst.writes[y*w+x]; got != want {
					t.Fatalf("%v: pixel (%d, %d) written %d times, want %d", tt, x, y, got, want)
				}
			}
		}
	}
}

// TestRoom checks clipping: from inside a closed room every pixel sees exactly one wall, also
// when walls cross the near plane, lie behind the eye or project far beyond the guard band. The
// near plane's window must lie inside the room, or rays would leave it through a clipped wall.
func TestRoom(t *testing.T) {
	const w, h = 40, 32
	tests := []struct {
		name      string
		cam       render.Camera
		half      float32 // Half size of the room.
		wantClips bool
	}{
		{"centre, three walls", render.Camera{Eye: ms3.Vec{}, Target: ms3.Vec{X: 1, Y: 0.8, Z: 0.4}, Up: ms3.Vec{Z: 1}, FovY: 1.6, Near: 0.1, Far: 100}, 10, true},
		{"along a wall", render.Camera{Eye: ms3.Vec{X: 9.5}, Target: ms3.Vec{X: 9.5, Y: 5}, Up: ms3.Vec{Z: 1}, FovY: 1.2, Near: 0.1, Far: 100}, 10, true},
		{"into a corner", render.Camera{Eye: ms3.Vec{X: 8, Y: 8, Z: 8}, Target: ms3.Vec{X: 10, Y: 9, Z: 10}, Up: ms3.Vec{Z: 1}, FovY: 1.5, Near: 0.05, Far: 100}, 10, true},
		// Near-clipped wall points 0.5 to the side at depth 1e-4 project 5000 widths out, past
		// the guard band of about 3300 for this screen.
		{"tiny near plane, far past the guard band", render.Camera{Eye: ms3.Vec{X: 9.5, Y: 0.5, Z: 0.3}, Target: ms3.Vec{X: 9.6, Y: 5, Z: 0.5}, Up: ms3.Vec{Z: 1}, FovY: 1.3, Near: 0.0001, Far: 100}, 10, true},
		{"far plane inside the room", render.Camera{Eye: ms3.Vec{Y: 6}, Target: ms3.Vec{Y: 7, Z: 0.3}, Up: ms3.Vec{Z: 1}, FovY: 1, Near: 0.1, Far: 4.5}, 10, true},
		{"orthographic", render.Camera{Eye: ms3.Vec{}, Target: ms3.Vec{X: 1, Y: 0.2}, Up: ms3.Vec{Z: 1}, OrthoHeight: 8, Near: 0.5, Far: 50}, 10, false},
	}
	for _, tt := range tests {
		for _, smooth := range []bool{false, true} {
			dst, st := paint(t, tt.cam, w, h, false, item{box(tt.half, 3, true, smooth), at(ms3.Vec{})})
			if tt.name == "far plane inside the room" {
				// The wall ahead is nearer than Far at the centre and beyond it at the top:
				// drawn once there, not at all here.
				if fewest, most := dst.writeRange(); fewest != 0 || most != 1 || dst.writes[h/2*w+w/2] != 1 {
					t.Fatalf("%s: pixels written between %d and %d times, centre %d, want 0, 1 and 1",
						tt.name, fewest, most, dst.writes[h/2*w+w/2])
				}
				continue
			}
			if fewest, most := dst.writeRange(); fewest != 1 || most != 1 {
				t.Fatalf("%s (smooth %v): pixels written between %d and %d times, want exactly once; stats %+v",
					tt.name, smooth, fewest, most, st)
			}
			if tt.wantClips && st.Clipped == 0 {
				t.Errorf("%s: no triangle was clipped; the case does not test clipping", tt.name)
			}
		}
	}
}

// TestClipShared checks the root of watertight clipping: two triangles sharing an edge that
// crosses a plane must cut it at the very same point though they walk it in opposite
// directions. A two-vertex polygon walks its one edge both ways.
func TestClipShared(t *testing.T) {
	const guard = 3
	rng := rand.New(rand.NewPCG(1, 2))
	r := func() float32 { return float32(rng.NormFloat64() * 4) }
	for p := range numPlanes {
		for range 2000 {
			var edge [2]polyVert
			for i := range edge {
				edge[i] = polyVert{clipVert: clipVert{r(), r(), r(), r()}, r: r(), g: r(), b: r()}
			}
			inside := edge[0]
			if da, db := dist(p, &edge[0].clipVert, guard), dist(p, &edge[1].clipVert, guard); (da >= 0) == (db >= 0) {
				continue
			} else if da < 0 {
				inside = edge[1]
			}
			var out [maxPoly]polyVert
			n := writeClipPolygon(out[:], edge[:], p, guard)
			var cuts []polyVert
			for _, v := range out[:n] {
				if v != inside {
					cuts = append(cuts, v)
				}
			}
			if len(cuts) != 2 || cuts[0] != cuts[1] {
				t.Fatalf("plane %d: edge %v cut at %v, want one point twice", p, edge, cuts)
			}
		}
	}
}

func TestBackFaces(t *testing.T) {
	const w, h = 40, 30
	cam := render.Camera{Eye: ms3.Vec{X: 4, Y: 3, Z: 2}, Up: ms3.Vec{Z: 1}, FovY: 1, Near: 0.5, Far: 20}
	tests := []struct {
		name     string
		twoSided bool
		most     int // Most writes to one pixel, without a depth buffer.
	}{
		{"back faces culled", false, 1},
		{"two sided draws both", true, 2},
	}
	for _, tt := range tests {
		m := box(1, 1, false, false)
		m.TwoSided = tt.twoSided
		dst, _ := paint(t, cam, w, h, false, item{m, at(ms3.Vec{})})
		if _, most := dst.writeRange(); most != tt.most {
			t.Errorf("%s: most writes to a pixel %d, want %d", tt.name, most, tt.most)
		}
	}
}

func TestDepth(t *testing.T) {
	const w, h = 32, 24
	cam := render.Camera{Eye: ms3.Vec{X: 8}, Target: ms3.Vec{X: -3}, Up: ms3.Vec{Z: 1}, FovY: 1, Near: 0.5, Far: 30}
	nearCube, farCube := box(1, 1, false, false), box(1, 1, false, false)
	for i := range farCube.Face {
		farCube.Face[i] = color.NRGBA{0, 0, 255, 255}
	}
	near, far := item{nearCube, at(ms3.Vec{})}, item{farCube, at(ms3.Vec{X: -3})}
	tests := []struct {
		name  string
		depth bool
		items []item
		blue  bool // Whether the centre pixel shows the far cube.
	}{
		{"near first", true, []item{near, far}, false},
		{"near last", true, []item{far, near}, false},
		{"no depth buffer: last drawn wins", false, []item{near, far}, true},
	}
	for _, tt := range tests {
		dst, _ := paint(t, cam, w, h, tt.depth, tt.items...)
		if got := dst.pix[(h/2)*w+w/2] == (color.NRGBA{0, 0, 255, 255}); got != tt.blue {
			t.Errorf("%s: centre pixel %v, want far cube: %v", tt.name, dst.pix[(h/2)*w+w/2], tt.blue)
		}
	}
}

func TestLift(t *testing.T) {
	const w, h = 64, 48
	cam := render.Camera{Eye: ms3.Vec{Y: -30, Z: 6}, Up: ms3.Vec{Z: 1}, FovY: 0.5, Near: 0.2, Far: 100}
	red := color.NRGBA{255, 0, 0, 255}
	floor := item{quad(-8, -8, 8, 8, color.NRGBA{90, 90, 90, 255}), at(ms3.Vec{})}
	board := item{quad(-8, -8, 8, 8, color.NRGBA{0, 0, 255, 255}), at(ms3.Vec{Z: 0.5})} // Above the floor: it hides what lies there.
	mark := func(lift uint8) item {
		m := quad(-2.3, -3.1, 3.7, 2.9, red) // In the plane of the floor, with corners of its own.
		m.Lift = lift
		return item{m, at(ms3.Vec{})}
	}
	reds := func(items ...item) (n int) {
		dst, _ := paint(t, cam, w, h, true, items...)
		for _, p := range dst.pix {
			if p == red {
				n++
			}
		}
		return n
	}
	all := reds(mark(0))
	if all == 0 {
		t.Fatal("the mark is not in the picture")
	}
	tests := []struct {
		name     string
		items    []item
		min, max int // Pixels of the mark that show.
	}{
		{"lifted, drawn first", []item{mark(3), floor}, all, all},
		{"lifted, drawn last", []item{floor, mark(3)}, all, all},
		{"not lifted, drawn last: the floor keeps pixels", []item{floor, mark(0)}, 0, all - 1},
		{"lifted under a board: stays hidden", []item{floor, mark(3), board}, 0, 0},
	}
	for _, tt := range tests {
		if got := reds(tt.items...); got < tt.min || got > tt.max {
			t.Errorf("%s: %d pixels of the mark show, want %d to %d", tt.name, got, tt.min, tt.max)
		}
	}
}

// sinkScene returns a camera and items that cover a 53 by 41 screen with smooth and flat
// meshes, near clipping, overlaps and depth ties.
func sinkScene() (render.Camera, []item) {
	cam := render.Camera{Eye: ms3.Vec{X: 3, Y: -7, Z: 4}, Target: ms3.Vec{Y: 2}, Up: ms3.Vec{Z: 1}, FovY: 1.4, Near: 0.2, Far: 40}
	return cam, []item{
		{box(12, 2, true, false), at(ms3.Vec{})},                        // Room around everything.
		{box(1, 2, false, true), at(ms3.Vec{X: 1, Y: 1})},               // Smooth cube.
		{box(0.7, 1, false, false), at(ms3.Vec{X: -2, Y: 4})},           // Flat cube.
		{box(0.4, 1, false, false), at(ms3.Vec{X: 3, Y: -5.5, Z: 3.5})}, // Close to the eye.
		{quad(-6, -6, 6, 6, color.NRGBA{9, 99, 9, 255}), at(ms3.Vec{Z: -1})},
		// Two coincident quads: every pixel is a depth tie, which the first drawn wins, so the
		// draw order shows.
		{quad(-3, 1, 1, 4, color.NRGBA{200, 50, 50, 255}), at(ms3.Vec{Z: -0.5})},
		{quad(-3, 1, 1, 4, color.NRGBA{50, 50, 200, 255}), at(ms3.Vec{Z: -0.5})},
	}
}

// TestSinks checks that every way of storing and painting triangles gives the same pixels.
func TestSinks(t *testing.T) {
	const w, h = 53, 41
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
	var r raster.Rasterizer
	want := newCanvas(w, h)
	r.Reset(want, 0, 0, make([]uint16, w*h))
	l.Paint(&r)

	tests := []struct {
		name   string
		tw, th int  // Band or tile size.
		replay bool // Draw every mesh again for each band, filling directly.
	}{
		{"list in bands of 7", w, 7, false},
		{"list in tiles of 13 by 11", 13, 11, false},
		{"replay in bands of 5", w, 5, true},
		{"replay in rows", w, 1, true},
	}
	for _, tt := range tests {
		got := newCanvas(w, h)
		depth := make([]uint16, tt.tw*tt.th)
		for y := 0; y < h; y += tt.th {
			for x := 0; x < w; x += tt.tw {
				r.Reset(got.sub(x, y, min(tt.tw, w-x), min(tt.th, h-y)), x, y, depth)
				if !tt.replay {
					l.Paint(&r)
					continue
				}
				st.Begin(cam.ViewProj(float32(w) / float32(h)))
				for _, it := range items {
					st.Draw(it.m, it.t, &r)
				}
			}
		}
		for i := range want.pix {
			if got.pix[i] != want.pix[i] || got.writes[i] != want.writes[i] {
				t.Fatalf("%s: pixel (%d, %d) is %v written %d times, want %v written %d times",
					tt.name, i%w, i/w, got.pix[i], got.writes[i], want.pix[i], want.writes[i])
			}
		}
	}
}

// batches is a Sink that keeps the triangles of each call apart.
type batches [][]raster.Triangle

func (b *batches) Fill(tris []raster.Triangle) { *b = append(*b, slices.Clone(tris)) }

// TestBatch checks that a Sink gets the same triangles in the same order for any Config.Batch, in
// full batches but for the last, and all of them by the time Draw or Submit returns.
func TestBatch(t *testing.T) {
	const w, h = 53, 41
	cam, items := sinkScene()
	var meshes []Mesh
	var poses render.PoseTable
	var dl render.DrawList
	dl.Reset(make([]render.Item, len(items)))
	for i, it := range items {
		meshes = append(meshes, *it.m)
		poses.Curr = append(poses.Curr, it.t)
		dl.Add(render.NewKey(0, 0, render.MeshID(i)), uint32(i))
	}
	poses.Prev = poses.Curr
	tests := []struct {
		batch, want int // Config.Batch and the most triangles of a call, zero for an error.
	}{
		{1, 1}, {7, 7}, {0, DefaultBatch}, {4096, 4096}, {-1, 0},
	}
	var all []raster.Triangle // What the first case got.
	for _, tt := range tests {
		var st Stage
		err := st.Configure(Config{Width: w, Height: h, MaxVertices: 1024, Batch: tt.batch})
		if (err == nil) != (tt.want > 0) {
			t.Fatalf("batch %d: error %v", tt.batch, err)
		} else if err != nil {
			continue
		}
		for _, submit := range []bool{false, true} {
			var got []raster.Triangle
			// take checks the calls that one Draw or Submit made.
			take := func(calls batches) {
				for i, tris := range calls {
					if len(tris) == 0 || len(tris) > tt.want || len(tris) < tt.want && i < len(calls)-1 {
						t.Errorf("batch %d, submit %v: call %d of %d has %d triangles", tt.batch, submit, i, len(calls), len(tris))
					}
					got = append(got, tris...)
				}
				if n := st.Stats().Emitted; n != len(got) {
					t.Errorf("batch %d, submit %v: %d triangles arrived of %d emitted", tt.batch, submit, len(got), n)
				}
			}
			st.Begin(cam.ViewProj(float32(w) / float32(h)))
			if submit {
				var b batches
				st.Submit(&dl, meshes, &poses, &b)
				take(b)
			} else {
				for _, it := range items {
					var b batches
					st.Draw(it.m, it.t, &b)
					take(b)
				}
			}
			if all == nil {
				all = got
			}
			if len(got) == 0 || !slices.Equal(got, all) {
				t.Errorf("batch %d, submit %v: %d triangles differ from the %d of batch 1", tt.batch, submit, len(got), len(all))
			}
		}
	}
}

// TestSubmit checks that a draw list draws each item's mesh at its slot's pose, in list order:
// without a depth buffer the last triangle drawn on a pixel decides its colour.
func TestSubmit(t *testing.T) {
	const w, h = 53, 41
	cam := render.Camera{Eye: ms3.Vec{X: 3, Y: -7, Z: 4}, Target: ms3.Vec{Y: 1}, Up: ms3.Vec{Z: 1}, FovY: 1.2, Near: 0.2, Far: 40}
	meshes := []Mesh{*box(1, 1, false, false), *box(0.6, 2, false, true), *quad(-3, -3, 3, 3, color.NRGBA{9, 99, 9, 255})}
	poses := []render.Transform{
		at(ms3.Vec{X: -2}),
		at(ms3.Vec{X: 1, Y: 1}),
		at(ms3.Vec{Z: -1}),
		render.NewTransform(ms3.Vec{X: 2, Y: 3, Z: -0.5}, ms3.Rotation(0.5, ms3.Vec{Z: 1}), 0.7),
		at(ms3.Vec{X: -1, Y: 0.5, Z: 0.5}),
		render.NewTransform(ms3.Vec{X: 0.5, Y: -1}, ms3.Rotation(1, ms3.Vec{X: 1}), 1.5),
	}
	type draw struct{ mesh, slot int }
	added := []draw{{1, 5}, {0, 4}, {2, 3}, {0, 1}, {1, 0}, {2, 2}}
	tests := []struct {
		name string
		sort bool
		want []draw // Order of the equivalent Draw calls.
	}{
		{"sorted by mesh, then slot", true, []draw{{0, 1}, {0, 4}, {1, 0}, {1, 5}, {2, 2}, {2, 3}}},
		{"unsorted, in order added", false, added},
	}
	var st Stage
	if err := st.Configure(Config{Width: w, Height: h, MaxVertices: 256}); err != nil {
		t.Fatal(err)
	}
	vp := cam.ViewProj(float32(w) / float32(h))
	pt := render.PoseTable{Prev: poses, Curr: poses}
	var dl render.DrawList
	dl.Reset(make([]render.Item, len(added)))
	var got, want List
	got.Reset(make([]raster.Triangle, 1024))
	want.Reset(make([]raster.Triangle, 1024))
	for _, tt := range tests {
		dl.Clear()
		for _, d := range added {
			dl.Add(render.NewKey(0, 0, render.MeshID(d.mesh)), uint32(d.slot))
		}
		if tt.sort {
			dl.Sort()
		}
		got.Clear()
		st.Begin(vp)
		st.Submit(&dl, meshes, &pt, &got)
		want.Clear()
		st.Begin(vp)
		for _, d := range tt.want {
			st.Draw(&meshes[d.mesh], poses[d.slot], &want)
		}
		var r raster.Rasterizer
		gc, wc := newCanvas(w, h), newCanvas(w, h)
		r.Reset(gc, 0, 0, nil)
		got.Paint(&r)
		r.Reset(wc, 0, 0, nil)
		want.Paint(&r)
		if _, most := wc.writeRange(); most < 2 {
			t.Fatalf("%s: no instances overlap, so the test cannot see the draw order", tt.name)
		}
		for i := range wc.pix {
			if gc.pix[i] != wc.pix[i] || gc.writes[i] != wc.writes[i] {
				t.Fatalf("%s: pixel (%d, %d) is %v written %d times, want %v written %d times",
					tt.name, i%w, i/w, gc.pix[i], gc.writes[i], wc.pix[i], wc.writes[i])
			}
		}
	}
}

// strictPoses is a game's own Poses. It counts what it is asked for and leaves nothing of dst alone.
type strictPoses struct {
	t     *testing.T
	poses []render.Transform
	asked int
}

func (p *strictPoses) Poses(dst []render.Transform, items []render.Item) {
	if len(dst) != len(items) || len(items) == 0 {
		p.t.Errorf("asked for %d poses of %d items", len(dst), len(items))
	}
	for i, it := range items {
		dst[i] = p.poses[it.Slot()]
	}
	p.asked += len(items)
}

// TestSubmitPoses checks that Submit asks once for the pose of every item and draws each item with its
// own, however many there are, on one Stage and in lanes.
func TestSubmitPoses(t *testing.T) {
	const w, h, lanes = 64, 48, 3
	cam := render.Camera{Eye: ms3.Vec{Y: -12, Z: 9}, Up: ms3.Vec{Z: 1}, FovY: 1.2, Near: 0.2, Far: 60}
	vp := cam.ViewProj(float32(w) / h)
	meshes := []Mesh{*box(0.3, 1, false, false), *box(0.2, 1, false, true)}
	cfg := Config{Width: w, Height: h, MaxVertices: 64}
	var st Stage
	var ss Stages
	if err := errors.Join(st.Configure(cfg), ss.Configure(StagesConfig{Config: cfg, Workers: 1, Lanes: lanes})); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1, poseBatch - 1, poseBatch, poseBatch + 1, 5*poseBatch + 3} {
		p := strictPoses{t: t}
		var dl render.DrawList
		dl.Reset(make([]render.Item, n))
		var want, got, laned List
		for _, l := range []*List{&want, &got, &laned} {
			l.Reset(make([]raster.Triangle, 12*n))
		}
		st.Begin(vp)
		for i := range n {
			p.poses = append(p.poses, at(ms3.Vec{X: float32(i%7) - 3, Y: float32(i / 7)}))
			dl.Add(render.NewKey(0, 0, render.MeshID(i%2)), uint32(i))
			st.Draw(&meshes[i%2], p.poses[i], &want)
		}
		st.Submit(&dl, meshes, &p, &got)
		var parts [lanes]List
		sinks := make([]Sink, lanes)
		for i := range parts {
			parts[i].Reset(make([]raster.Triangle, 12*n))
			sinks[i] = &parts[i]
		}
		ss.Begin(vp)
		ss.Submit(nil, &dl, meshes, &p, sinks)
		for i := range parts {
			parts[i].Paint(&laned)
		}
		if p.asked != 2*n {
			t.Errorf("%d items: asked for %d poses in 2 Submits", n, p.asked)
		}
		if n > 0 && want.Len() == 0 || !slices.Equal(got.tris, want.tris) || !slices.Equal(laned.tris, want.tris) {
			t.Errorf("%d items: Submit gave %d triangles and in lanes %d, not the %d of Draw", n, got.Len(), laned.Len(), want.Len())
		}
	}
}

// TestSubmitInterpolates checks that Submit draws a PoseTable's slots between their two ticks.
func TestSubmitInterpolates(t *testing.T) {
	const w, h = 64, 48
	// One world unit per pixel, world origin at the screen centre, world +Y up the screen.
	cam := render.Camera{Eye: ms3.Vec{Z: 10}, Up: ms3.Vec{Y: 1}, OrthoHeight: h, Near: 1, Far: 20}
	meshes := []Mesh{*quad(-4, -4, 4, 4, color.NRGBA{255, 255, 255, 255})}
	pt := render.PoseTable{Prev: []render.Transform{at(ms3.Vec{X: -8})}, Curr: []render.Transform{at(ms3.Vec{X: 8})}}
	tests := []struct {
		alpha    float32
		px0, px1 int // Columns expected covered, [px0, px1), in rows [20, 28).
	}{
		{0, 20, 28},
		{0.5, 28, 36},
		{1, 36, 44},
	}
	var st Stage
	if err := st.Configure(Config{Width: w, Height: h, MaxVertices: 16}); err != nil {
		t.Fatal(err)
	}
	var dl render.DrawList
	dl.Reset(make([]render.Item, 1))
	dl.Add(render.NewKey(0, 0, 0), 0)
	var l List
	l.Reset(make([]raster.Triangle, 16))
	for _, tt := range tests {
		pt.Alpha = tt.alpha
		l.Clear()
		st.Begin(cam.ViewProj(float32(w) / h))
		st.Submit(&dl, meshes, &pt, &l)
		dst := newCanvas(w, h)
		var r raster.Rasterizer
		r.Reset(dst, 0, 0, nil)
		l.Paint(&r)
		for y := range h {
			for x := range w {
				want := 0
				if x >= tt.px0 && x < tt.px1 && y >= 20 && y < 28 {
					want = 1
				}
				if got := dst.writes[y*w+x]; got != want {
					t.Fatalf("alpha %v: pixel (%d, %d) written %d times, want %d", tt.alpha, x, y, got, want)
				}
			}
		}
	}
}

func TestListOverflow(t *testing.T) {
	const w, h = 32, 24
	cam := render.Camera{Eye: ms3.Vec{}, Target: ms3.Vec{X: 1, Y: 0.3}, Up: ms3.Vec{Z: 1}, FovY: 1.2, Near: 0.1, Far: 50}
	var st Stage
	if err := st.Configure(Config{Width: w, Height: h, MaxVertices: 256}); err != nil {
		t.Fatal(err)
	}
	var l List
	l.Reset(make([]raster.Triangle, 5))
	st.Begin(cam.ViewProj(float32(w) / float32(h)))
	st.Draw(box(10, 3, true, false), at(ms3.Vec{}), &l)
	if l.Len() != 5 || l.Dropped() != st.Stats().Emitted-5 {
		t.Fatalf("list holds %d and dropped %d of %d emitted, want 5 and the rest", l.Len(), l.Dropped(), st.Stats().Emitted)
	}
	dst := newCanvas(w, h)
	var r raster.Rasterizer
	r.Reset(dst, 0, 0, nil)
	l.Paint(&r)
	if fewest, most := dst.writeRange(); fewest != 0 || most != 1 {
		t.Errorf("pixels written between %d and %d times, want a partial room drawn at most once", fewest, most)
	}
}

func TestBehindCamera(t *testing.T) {
	cam := render.Camera{Eye: ms3.Vec{}, Target: ms3.Vec{X: 1}, Up: ms3.Vec{Z: 1}, FovY: 1, Near: 0.1, Far: 50}
	dst, st := paint(t, cam, 16, 16, false, item{box(1, 1, false, false), at(ms3.Vec{X: -5})})
	if st.Culled != 1 || st.Emitted != 0 {
		t.Errorf("stats %+v, want the mesh culled and nothing emitted", st)
	}
	if _, most := dst.writeRange(); most != 0 {
		t.Errorf("something was drawn")
	}
}

func TestAllocs(t *testing.T) {
	const w, h = 64, 48
	cam := render.Camera{Eye: ms3.Vec{X: 3, Y: -7, Z: 4}, Target: ms3.Vec{Y: 2}, Up: ms3.Vec{Z: 1}, FovY: 1.4, Near: 0.2, Far: 40}
	room, cube := box(12, 2, true, false), box(1, 2, false, true)
	vp := cam.ViewProj(float32(w) / float32(h))
	var st Stage
	if err := st.Configure(Config{Width: w, Height: h, MaxVertices: 256}); err != nil {
		t.Fatal(err)
	}
	var l List
	l.Reset(make([]raster.Triangle, 1024))
	var dl render.DrawList
	dl.Reset(make([]render.Item, 8))
	meshes := []Mesh{*room, *cube}
	pt := render.PoseTable{Prev: []render.Transform{at(ms3.Vec{}), at(ms3.Vec{X: 1})}, Alpha: 0.3}
	pt.Curr = []render.Transform{at(ms3.Vec{}), at(ms3.Vec{X: 2})}
	dst := newCanvas(w, 16)
	depth := make([]uint16, w*16)
	var r raster.Rasterizer
	var ss Stages
	if err := ss.Configure(StagesConfig{Config: Config{Width: w, Height: h, MaxVertices: 256}, Workers: 4, Lanes: 3}); err != nil {
		t.Fatal(err)
	}
	lanes := make([]List, 3)
	sinks := make([]Sink, 3)
	for i := range lanes {
		lanes[i].Reset(make([]raster.Triangle, 1024))
		sinks[i] = &lanes[i]
	}
	var bins Bins
	if err := bins.Configure(BinsConfig{Width: w, Height: h, Tile: 16, Workers: 4, Lanes: 3}); err != nil {
		t.Fatal(err)
	}
	bins.Reset(make([]uint32, 8192))
	var pool par.Pool
	if err := pool.Configure(par.Config{Workers: 4}); err != nil {
		t.Fatal(err)
	}
	defer pool.Shutdown()
	frame := raster.NewImage(w, h)
	allocs := testing.AllocsPerRun(10, func() {
		l.Clear()
		st.Begin(vp)
		st.Draw(room, at(ms3.Vec{}), &l)
		st.Draw(cube, at(ms3.Vec{X: 1}), &l)
		dl.Clear()
		dl.Add(render.NewKey(0, 0, 1), 1)
		dl.Add(render.NewKey(0, 0, 0), 0)
		dl.Sort()
		st.Submit(&dl, meshes, &pt, &l)
		r.Reset(dst, 0, 16, depth)
		l.Paint(&r)
		st.Draw(cube, at(ms3.Vec{X: 1}), &r) // Replay into the band.
		for i := range lanes {
			lanes[i].Clear()
		}
		ss.Begin(vp)
		ss.Submit(&pool, &dl, meshes, &pt, sinks)
		bins.Paint(&pool, lanes, &frame, color.NRGBA{A: 255})
	})
	if allocs != 0 {
		t.Errorf("a frame allocated %v times, want 0", allocs)
	}
}
