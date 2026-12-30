// Package rendersoft is the vertex stage of the software render backend: it culls, transforms, clips
// and projects meshes into the screen triangles that package raster fills.
//
// A [Stage] computes triangles and a [Sink] decides what becomes of them, the way a tcp.Policy
// steers a tcp.Handler in lneto. A [List] keeps a frame's triangles and fills them into each
// band of the screen: the microcontroller default. A *raster.Rasterizer fills triangles as they
// come, so drawing every mesh again for each band (replay) needs no triangle memory. Other
// strategies are further Sinks and need no change to the Stage.
//
// On a desktop, [Stages] runs a Stage per worker, each lane of the draw list into its own List,
// and [Bins] paints the lists in tiles on the same workers.
//
// Conventions are those of package render: right-handed Z-up world, WebGPU clip space. Front
// faces are counterclockwise seen from outside the mesh.
package rendersoft

import (
	"image/color"

	"github.com/soypat/geometry/ms3"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"

	"github.com/soypat/inductance"
)

// Mesh is triangle geometry for the software backend. The caller, usually the asset store, owns
// it; Draw only reads it, so it may live in flash.
type Mesh struct {
	Pos   []ms3.Vec     // Model-space vertex positions, at most Config.MaxVertices.
	Color []color.NRGBA // Vertex colours for smooth shading. Nil shades flat with Face.
	Face  []color.NRGBA // Triangle colours for flat shading, used when Color is nil.
	// Index holds three vertex indices per triangle, counterclockwise seen from the front.
	Index []uint16
	// Center and Radius bound every vertex: a mesh whose sphere misses the view is skipped.
	Center ms3.Vec
	Radius float32
	// TwoSided draws back faces too, for open surfaces seen from both sides.
	TwoSided bool
	// Lift draws the mesh that many steps of the depth buffer nearer than it lies, at any distance:
	// for what lies on another surface, as a mark on a wall, which would else show through it in
	// places. 3 is enough for what lies in the same plane. Zero draws the mesh where it lies.
	Lift uint8
}

// Sink receives the triangles of a [Stage] in batches and decides when and where they are filled.
type Sink interface {
	// Fill takes tris, which come after those of earlier calls. They are only read, and valid
	// during the call only: copy what you keep.
	Fill(tris []raster.Triangle)
}

// DefaultBatch is the Config.Batch that zero stands for.
const DefaultBatch = 32

// Config sizes a [Stage].
type Config struct {
	Width, Height int // Screen size in pixels, at most 65536.
	MaxVertices   int // Vertex count of the largest Mesh, at most 65536.
	// Batch is the most triangles handed to a Sink in one call, which the Stage gathers in 56 bytes
	// each. Zero is DefaultBatch, 1.8 KB. Where RAM is scarce, 8 take 448 bytes.
	Batch int
}

// Stats counts what a Stage did since its last Begin.
type Stats struct {
	Culled    int // Meshes whose bounding sphere missed the view.
	Rejected  int // Triangles wholly outside one plane of the view.
	BackFaces int // Triangles facing away, or with no area on screen.
	Clipped   int // Triangles cut by the near, far or guard-band planes.
	Emitted   int // Triangles handed to the Sink.
}

// Stage is the software vertex stage. It keeps no triangles beyond a call: everything Draw or
// Submit makes has gone to their Sink, in batches, when they return. Its scratch holds 34 bytes per
// vertex of the largest mesh and 56 per triangle of a batch, allocated by Configure. A Stage is
// used by one goroutine at a time.
type Stage struct {
	viewProj ms3.Mat4
	frustum  ms3.Frustum
	sx, sy   float32 // Subpixels per unit of normalized device coordinates, across and down.
	guard    float32 // Guard band: vertices with |x| or |y| beyond guard·w are clipped.
	lift     float32 // Mesh.Lift of the mesh being drawn.
	tint     *Tint   // What its instance is drawn under, or nil.
	tints    []Tint  // The caller's, see SetTints.

	clip []clipVert      // Clip-space position of each mesh vertex.
	proj []raster.Vertex // Screen position of each mesh vertex that needs no clipping.
	code []uint16        // Outcode of each mesh vertex.

	poly  [2][maxPoly]polyVert // Polygons while clipping.
	tris  []raster.Triangle    // The batch: Config.Batch triangles, of which the first n wait for the Sink.
	n     int
	poses [poseBatch]render.Transform // Of the items that submit is at.
	stats Stats
}

// clipVert is a position in clip space.
type clipVert struct{ x, y, z, w float32 }

// polyVert is a vertex of a polygon being clipped: position and colour.
type polyVert struct {
	clipVert
	r, g, b float32
}

// poseBatch is the most poses asked of a render.Poses in one call: 256 bytes of a Stage. More are no
// faster.
const poseBatch = 8

// maxPoly bounds a clipped triangle: each of the six planes adds at most one vertex.
const maxPoly = 3 + 6

// Outcode bits. The first four only reject triangles; the rest also mark planes to clip against.
const (
	outLeft    = 1 << iota // x < -w
	outRight               // x > w
	outBottom              // y < -w
	outTop                 // y > w
	clipNear               // z < 0
	clipFar                // z > w
	clipLeft               // x < -guard·w
	clipRight              // x > guard·w
	clipBottom             // y < -guard·w
	clipTop                // y > guard·w

	needClip = clipNear | clipFar | clipLeft | clipRight | clipBottom | clipTop
)

const numPlanes = 6 // Clip planes, in the order of their outcode bits from clipNear.

// Configure sizes the stage for a screen and its meshes. It allocates the scratch for vertices and
// the batch, reusing the previous ones when large enough.
func (s *Stage) Configure(cfg Config) error {
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.MaxVertices <= 0 || cfg.MaxVertices > 1<<16 || cfg.Batch < 0 {
		return inductance.ErrConfig
	}
	// Projected coordinates must stay within the rasterizer's: (1+guard)·SubPixel·size/2 <=
	// MaxCoord, with one guard unit of margin for float rounding at the clip planes.
	guard := 2*raster.MaxCoord/(raster.SubPixel*max(cfg.Width, cfg.Height)) - 2
	if guard < 1 {
		return inductance.ErrConfig
	}
	n := cfg.MaxVertices
	if cap(s.clip) < n {
		s.clip = make([]clipVert, n)
		s.proj = make([]raster.Vertex, n)
		s.code = make([]uint16, n)
	}
	batch := cfg.Batch
	if batch == 0 {
		batch = DefaultBatch
	}
	if cap(s.tris) < batch {
		s.tris = make([]raster.Triangle, batch)
	}
	*s = Stage{
		clip:  s.clip[:n],
		proj:  s.proj[:n],
		code:  s.code[:n],
		tris:  s.tris[:batch],
		sx:    float32(raster.SubPixel*cfg.Width) / 2,
		sy:    float32(raster.SubPixel*cfg.Height) / 2,
		guard: float32(guard),
	}
	return nil
}

// Begin starts drawing with the view-projection matrix viewProj, such as
// render.Camera.ViewProj, and resets the Stats. Call it once per frame, or once per band when
// replaying.
func (s *Stage) Begin(viewProj ms3.Mat4) {
	s.viewProj = viewProj
	s.frustum = ms3.FrustumFromMat4(viewProj)
	s.stats = Stats{}
}

// Stats returns what the stage did since Begin.
func (s *Stage) Stats() Stats { return s.stats }

// Draw hands the visible front-facing triangles of m, placed by t, to dst, in index order. A
// mesh with more vertices than Config.MaxVertices panics.
func (s *Stage) Draw(m *Mesh, t render.Transform, dst Sink) {
	s.tint = nil
	s.draw(m, t, dst)
	s.flush(dst)
}

// flush hands dst the triangles that wait in the batch. Kept out of next, so that next is inlined.
//
//go:noinline
func (s *Stage) flush(dst Sink) {
	if s.n > 0 {
		dst.Fill(s.tris[:s.n])
		s.stats.Emitted += s.n
		s.n = 0
	}
}

// next returns the place in the batch of one more triangle, for the caller to set all of. It hands
// the batch to dst first when it is full.
func (s *Stage) next(dst Sink) *raster.Triangle {
	if s.n == len(s.tris) {
		s.flush(dst)
	}
	s.n++
	return &s.tris[s.n-1]
}

// draw is Draw that leaves the last triangles waiting in the batch, for flush.
func (s *Stage) draw(m *Mesh, t render.Transform, dst Sink) {
	if len(m.Pos) > len(s.clip) {
		panic("rendersoft: mesh has more vertices than Config.MaxVertices")
	}
	radius := m.Radius * t.Scale
	if radius < 0 {
		radius = -radius
	}
	if !s.frustum.IntersectsSphere(t.Apply(m.Center), radius) {
		s.stats.Culled++
		return
	}
	s.lift = float32(m.Lift)
	s.place(m.Pos, ms3.MulMat4(s.viewProj, t.Mat4()))
	smooth := m.Color != nil
	for i := 0; i+2 < len(m.Index); i += 3 {
		ia, ib, ic := m.Index[i], m.Index[i+1], m.Index[i+2]
		ca, cb, cc := s.code[ia], s.code[ib], s.code[ic]
		if ca|cb|cc != 0 {
			if ca&cb&cc != 0 {
				s.stats.Rejected++
				continue
			}
			if (ca|cb|cc)&needClip != 0 {
				var face color.NRGBA
				if !smooth {
					face = m.Face[i/3]
				}
				s.stats.Clipped++
				s.clipTriangle(m, [3]uint16{ia, ib, ic}, (ca|cb|cc)&needClip, face, dst)
				continue
			}
		}
		a, b, c := &s.proj[ia], &s.proj[ib], &s.proj[ic]
		if (int64(b.X)-int64(a.X))*(int64(c.Y)-int64(a.Y)) >= (int64(b.Y)-int64(a.Y))*(int64(c.X)-int64(a.X)) && !m.TwoSided {
			// Twice its area is not negative. Y grows down the screen, so that of front faces,
			// counterclockwise as seen, is.
			s.stats.BackFaces++
			continue
		}
		tri := s.next(dst)
		tri.V = [3]raster.Vertex{*a, *b, *c}
		if tri.Smooth = smooth; smooth {
			tri.V[0].Color, tri.V[1].Color, tri.V[2].Color = m.Color[ia], m.Color[ib], m.Color[ic]
			tri.Color = color.NRGBA{}
		} else {
			tri.Color = m.Face[i/3]
		}
		if s.tint != nil {
			s.tint.apply(tri)
		}
	}
}

// place works out where the vertices of a mesh get on the screen, under its transform and the
// projection.
func (s *Stage) place(pos []ms3.Vec, mvp ms3.Mat4) {
	k := mvp.Array()
	clip, proj, codes := s.clip[:len(pos)], s.proj[:len(pos)], s.code[:len(pos)]
	bias := 0.5 - s.lift
	for i := range pos {
		p := &pos[i]
		x := k[0]*p.X + k[1]*p.Y + k[2]*p.Z + k[3]
		y := k[4]*p.X + k[5]*p.Y + k[6]*p.Z + k[7]
		z := k[8]*p.X + k[9]*p.Y + k[10]*p.Z + k[11]
		w := k[12]*p.X + k[13]*p.Y + k[14]*p.Z + k[15]
		clip[i] = clipVert{x, y, z, w}
		if x >= -w && x <= w && y >= -w && y <= w && z >= 0 && z <= w {
			// In view, as most are: what project does, where nothing can get out of its range.
			inv := 1 / w
			codes[i] = 0
			q := &proj[i]
			q.X = int32(float32(float32(float32(x*inv)+1)*s.sx) + 0.5)
			q.Y = int32(float32(float32(1-float32(y*inv))*s.sy) + 0.5)
			d := int32(float32(z*inv)*65534 + bias)
			q.Z = uint16(d &^ (d >> 31)) // Not below zero, without a branch: in WebAssembly one costs more than this.
			continue
		}
		v := clipVert{x, y, z, w}
		if codes[i] = s.outcode(v); codes[i]&needClip == 0 {
			proj[i] = s.project(v)
		}
	}
}

// Submit hands dst the triangles of every item of l, in list order: item i draws mesh
// meshes[Key.Mesh()] where poses places it. Sort l first, so that passes are drawn in order and
// the items of a mesh one after the other. Meshes carry their colours: Key.Material only says under
// which tint, and nothing before SetTints. A mesh or slot out of range panics.
func (s *Stage) Submit(l *render.DrawList, meshes []Mesh, poses render.Poses, dst Sink) {
	s.submit(l, 0, l.Len(), meshes, poses, dst)
}

// submit is Submit for items lo up to hi of l. Meshes share batches, of poses and of triangles.
func (s *Stage) submit(l *render.DrawList, lo, hi int, meshes []Mesh, poses render.Poses, dst Sink) {
	for items := l.Items()[lo:hi]; len(items) > 0; {
		n := min(len(items), len(s.poses))
		poses.Poses(s.poses[:n], items[:n])
		for i, it := range items[:n] {
			k := it.Key()
			s.tint = s.tintOf(k.Material())
			s.draw(&meshes[k.Mesh()], s.poses[i], dst)
		}
		items = items[n:]
	}
	s.flush(dst)
}

// clipTriangle clips the triangle of m with vertex indices idx against the planes marked in
// planes, then hands the fan of the remaining polygon to dst.
func (s *Stage) clipTriangle(m *Mesh, idx [3]uint16, planes uint16, face color.NRGBA, dst Sink) {
	a, b, c := s.clip[idx[0]], s.clip[idx[1]], s.clip[idx[2]]
	// The sign of det[x y w] is the orientation of the triangle as seen from the eye: it holds
	// for every piece left after clipping, even when some vertices lie behind the eye, where
	// the projected area means nothing.
	det := a.x*(b.y*c.w-b.w*c.y) - a.y*(b.x*c.w-b.w*c.x) + a.w*(b.x*c.y-b.y*c.x)
	if !m.TwoSided && det <= 0 {
		s.stats.BackFaces++
		return
	}
	smooth := m.Color != nil
	in, out := s.poly[0][:], s.poly[1][:]
	n := len(idx) // Vertices of the polygon in in.
	for k, i := range idx {
		v := polyVert{clipVert: s.clip[i]}
		if smooth {
			col := m.Color[i]
			v.r, v.g, v.b = float32(col.R), float32(col.G), float32(col.B)
		}
		in[k] = v
	}
	for p := range numPlanes {
		if planes&(clipNear<<p) == 0 {
			continue
		}
		n = writeClipPolygon(out, in[:n], p, s.guard)
		in, out = out, in
		if n < 3 {
			return // Nothing of the triangle lies inside this plane.
		}
	}
	in = in[:n]
	var pv [maxPoly]raster.Vertex
	for i := range in {
		pv[i] = s.project(in[i].clipVert)
		if smooth {
			pv[i].Color = color.NRGBA{toByte(in[i].r), toByte(in[i].g), toByte(in[i].b), 255}
		}
	}
	for i := 1; i+1 < len(in); i++ {
		tri := s.next(dst)
		*tri = raster.Triangle{V: [3]raster.Vertex{pv[0], pv[i], pv[i+1]}, Color: face, Smooth: smooth}
		if s.tint != nil {
			s.tint.apply(tri)
		}
	}
}

// writeClipPolygon writes to dst the part of polygon src on the inside of plane p and returns how
// many vertices it has: at most one more than src, which is convex. dst must have room for them and
// not overlap src.
func writeClipPolygon(dst, src []polyVert, p int, guard float32) (n int) {
	prev := src[len(src)-1]
	dPrev := dist(p, &prev.clipVert, guard)
	for _, cur := range src {
		dCur := dist(p, &cur.clipVert, guard)
		if (dPrev >= 0) != (dCur >= 0) {
			// Always cut from the inside vertex toward the outside one: the neighbour sharing
			// this edge walks it the other way, and must get the very same point.
			if dPrev >= 0 {
				dst[n] = lerp(&prev, &cur, dPrev/(dPrev-dCur))
			} else {
				dst[n] = lerp(&cur, &prev, dCur/(dCur-dPrev))
			}
			n++
		}
		if dCur >= 0 {
			dst[n] = cur
			n++
		}
		prev, dPrev = cur, dCur
	}
	return n
}

// dist returns the signed distance of v inside clip plane p: negative outside. Its sign agrees
// with the outcode bits.
func dist(p int, v *clipVert, guard float32) float32 {
	switch p {
	case 0: // Near.
		return v.z
	case 1: // Far.
		return v.w - v.z
	case 2: // Left.
		return v.x + float32(guard*v.w)
	case 3: // Right.
		return float32(guard*v.w) - v.x
	case 4: // Bottom.
		return v.y + float32(guard*v.w)
	default: // Top.
		return float32(guard*v.w) - v.y
	}
}

// lerp returns the point a fraction t of the way from a to b. The explicit conversions keep the
// compiler from fusing multiply-adds, so every call computes the same bits from the same input.
func lerp(a, b *polyVert, t float32) polyVert {
	l := func(x, y float32) float32 { return x + float32(t*(y-x)) }
	return polyVert{
		clipVert: clipVert{l(a.x, b.x), l(a.y, b.y), l(a.z, b.z), l(a.w, b.w)},
		r:        l(a.r, b.r), g: l(a.g, b.g), b: l(a.b, b.b),
	}
}

// outcode returns the planes v lies outside of.
func (s *Stage) outcode(v clipVert) uint16 {
	var code uint16
	gw := float32(s.guard * v.w)
	if v.x < -v.w {
		code |= outLeft
	}
	if v.x > v.w {
		code |= outRight
	}
	if v.y < -v.w {
		code |= outBottom
	}
	if v.y > v.w {
		code |= outTop
	}
	if v.z < 0 {
		code |= clipNear
	}
	if v.w-v.z < 0 {
		code |= clipFar
	}
	if v.x+gw < 0 {
		code |= clipLeft
	}
	if gw-v.x < 0 {
		code |= clipRight
	}
	if v.y+gw < 0 {
		code |= clipBottom
	}
	if gw-v.y < 0 {
		code |= clipTop
	}
	return code
}

// project returns the screen position and depth of v, which lies within the near, far and
// guard-band planes.
func (s *Stage) project(v clipVert) raster.Vertex {
	inv := 1 / v.w
	z := float32(v.z*inv)*65534 + 0.5 - s.lift
	if z < 0 {
		z = 0
	} else if z > 65534 {
		z = 65534
	}
	return raster.Vertex{
		X: toCoord(float32(float32(v.x*inv)+1) * s.sx),
		Y: toCoord(float32(1-float32(v.y*inv)) * s.sy),
		Z: uint16(z),
	}
}

// toCoord rounds a subpixel coordinate to nearest, clamped to the rasterizer's range against
// float rounding at the guard band. In Go's WebAssembly min and max of floats are calls, so these are
// comparisons.
func toCoord(f float32) int32 {
	if f += 0.5; f < -raster.MaxCoord {
		f = -raster.MaxCoord
	} else if f > raster.MaxCoord {
		f = raster.MaxCoord
	}
	i := int32(f)
	if float32(i) > f {
		i-- // Floor for negative values.
	}
	return i
}

// toByte rounds an interpolated colour channel.
func toByte(f float32) uint8 { return uint8(min(max(f+0.5, 0), 255)) }

// List is the store-per-frame [Sink]: it keeps a frame's triangles, 56 bytes each, in a buffer
// the caller owns, and fills them into each band. It never grows: a full list drops triangles
// and counts them. The zero value holds nothing; Reset it with a buffer.
type List struct {
	tris    []raster.Triangle
	dropped int
}

// Reset makes the list use buf, holding up to cap(buf) triangles, and clears it. A nil buf keeps
// the current buffer. On a microcontroller buf can be a static array, which then shows in the
// program's size.
func (l *List) Reset(buf []raster.Triangle) {
	if buf != nil {
		l.tris = buf[:0:cap(buf)]
	}
	l.Clear()
}

// Clear empties the list for a new frame.
func (l *List) Clear() {
	l.tris = l.tris[:0]
	l.dropped = 0
}

// Fill implements [Sink]: it keeps copies of the first of tris that fit and counts the rest as
// dropped.
func (l *List) Fill(tris []raster.Triangle) {
	held := len(l.tris)
	n := copy(l.tris[held:cap(l.tris)], tris)
	l.tris = l.tris[:held+n]
	l.dropped += len(tris) - n
}

// Paint fills the kept triangles into the band or tile that r was Reset to, a [raster.Rasterizer]
// or a [raster.Painter], in the order received and in one call.
func (l *List) Paint(r Sink) { r.Fill(l.tris) }

// Len returns how many triangles the list holds.
func (l *List) Len() int { return len(l.tris) }

// Dropped returns how many triangles did not fit since the last Clear.
func (l *List) Dropped() int { return l.dropped }
