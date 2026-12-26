// Package demo is the scene the cubes examples show: a grid of turning cubes on the ground, seen
// by an orbiting camera, drawn by the software backend in tiles painted in parallel. The host
// owns the loop and the window; the scene owns everything between a time and a finished image.
package demo

import (
	"errors"
	"image/color"
	"math"
	"time"

	"github.com/soypat/geometry/ms3"
	"github.com/soypat/inductance/par"
	"github.com/soypat/inductance/render"
	"github.com/soypat/inductance/render/raster"
	"github.com/soypat/inductance/render/rendersoft"
)

// Config configures a [Demo].
type Config struct {
	Width, Height int // Render resolution in pixels.
	Workers       int // Painting goroutines, the caller included; 1 paints serially.
	Grid          int // The cubes form a Grid by Grid square.
}

// Stats sums the work of the frames since the last TakeStats.
type Stats struct {
	Frames, Ticks int
	TicksDropped  int           // Ticks due beyond the catch-up cap, skipped: the sim fell behind.
	Cull          time.Duration // Culling and building the draw list, on every worker.
	Vertex        time.Duration // The vertex stage, on every worker.
	Paint         time.Duration // Binning and painting the tiles, on every worker.
	Triangles     int           // Triangles painted, summed over the frames.
	Dropped       int           // Triangles that did not fit, summed over the frames.
}

const (
	tickRate = 30 // Simulation ticks per second.
	tickNS   = int64(time.Second) / tickRate
	// maxCatchUp is the most ticks one Step runs, so that a frame is drawn even after a stall
	// (a dragged window, a laptop waking up). Time due beyond it is dropped.
	maxCatchUp = 4
	spacing    = 3 // World units between cubes.
)

// Meshes of the scene, by MeshID.
const (
	meshGround = iota
	meshFlat
	meshSmooth
)

// Demo is the scene and the software backend drawing it.
type Demo struct {
	cfg     Config
	meshes  []rendersoft.Mesh
	place   []ms3.Vec // Grid position of each slot's cube; slot 0 is the ground.
	poses   render.PoseTable
	tick    int64 // Ticks simulated.
	start   int64 // Time of tick 0.
	began   bool
	list    render.DrawList
	builder render.Builder
	frustum ms3.Frustum // Of the frame being drawn, for culling.
	stages  rendersoft.Stages
	lanes   []rendersoft.List // One per worker: Stages fills them, Bins paints them.
	sinks   []rendersoft.Sink // The lanes as Stages' sinks.
	bins    rendersoft.Bins
	pool    par.Pool
	img     raster.Image
	stats   Stats
}

// Configure builds the scene and allocates everything the frames use.
func (d *Demo) Configure(cfg Config) error {
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Workers <= 0 || cfg.Grid <= 0 {
		return errors.New("demo: invalid config")
	}
	d.Close()
	*d = Demo{cfg: cfg}
	n := cfg.Grid*cfg.Grid + 1
	half := float32(cfg.Grid) * spacing / 2
	d.meshes = []rendersoft.Mesh{
		meshGround: ground(half + spacing),
		meshFlat:   cube(false),
		meshSmooth: cube(true),
	}
	d.place = make([]ms3.Vec, n)
	for i := 1; i < n; i++ {
		x, y := (i-1)%cfg.Grid, (i-1)/cfg.Grid
		d.place[i] = ms3.Vec{X: float32(x)*spacing - half + spacing/2, Y: float32(y)*spacing - half + spacing/2, Z: 1.5}
	}
	d.poses = render.PoseTable{Prev: make([]render.Transform, n), Curr: make([]render.Transform, n)}
	d.simulate()
	copy(d.poses.Prev, d.poses.Curr)
	// One item per visible slot: the Builder's shares of a list of n items never overflow.
	d.list.Reset(make([]render.Item, n))
	if err := d.builder.Configure(render.BuilderConfig{Slots: n, Grain: 512, Workers: cfg.Workers}); err != nil {
		return err
	}
	d.builder.Reset(make([]render.Item, n))
	lanes := cfg.Workers
	err := d.stages.Configure(rendersoft.StagesConfig{
		Config:  rendersoft.Config{Width: cfg.Width, Height: cfg.Height, MaxVertices: 8},
		Workers: cfg.Workers,
		Lanes:   lanes,
	})
	if err != nil {
		return err
	}
	if err := d.bins.Configure(rendersoft.BinsConfig{Width: cfg.Width, Height: cfg.Height, Tile: 64, Workers: cfg.Workers, Lanes: lanes}); err != nil {
		return err
	}
	// Lanes get about equal work, so each holds twice its share of every triangle visible, plus
	// room for clipping, which can make several triangles of one.
	maxTris := 12*n + 64
	d.lanes = make([]rendersoft.List, lanes)
	d.sinks = make([]rendersoft.Sink, lanes)
	for i := range d.lanes {
		d.lanes[i].Reset(make([]raster.Triangle, 2*maxTris/lanes+64))
		d.sinks[i] = &d.lanes[i]
	}
	d.bins.Reset(make([]uint32, 16*maxTris))
	if err := d.pool.Configure(par.Config{Workers: cfg.Workers}); err != nil {
		return err
	}
	d.img = raster.NewImage(cfg.Width, cfg.Height)
	return nil
}

// Close stops the painting goroutines.
func (d *Demo) Close() { d.pool.Shutdown() }

// Image returns the last frame painted.
func (d *Demo) Image() *raster.Image { return &d.img }

// TakeStats returns the stats of the frames since the last call and resets them.
func (d *Demo) TakeStats() Stats {
	s := d.stats
	d.stats = Stats{}
	return s
}

// Step advances the scene to now, in nanoseconds of any monotonic clock, and paints a frame:
// the ticks due run first, at most maxCatchUp of them, then the frame is drawn between the last
// two ticks. It returns an error only when rendering hits a bug that it caught.
func (d *Demo) Step(now int64) error {
	if !d.began {
		d.began, d.start = true, now
	}
	due := (now - d.start) / tickNS
	if behind := due - d.tick; behind > maxCatchUp {
		// Drop what the cap leaves: the sim runs late from here on, instead of in a burst.
		d.start += (behind - maxCatchUp) * tickNS
		d.stats.TicksDropped += int(behind - maxCatchUp)
		due = d.tick + maxCatchUp
	}
	for d.tick < due {
		copy(d.poses.Prev, d.poses.Curr)
		d.tick++
		d.simulate()
		d.stats.Ticks++
	}
	// Draw one tick behind: the fraction of a tick since the last one, between Prev and Curr.
	d.poses.Alpha = min(float32(now-d.start-d.tick*tickNS)/float32(tickNS), 1)

	t0 := time.Now()
	// The camera orbits with wall time: it is view state, not simulation.
	angle := float64(now) / float64(time.Second) * 0.15
	r := float32(d.cfg.Grid) * spacing * 0.9
	cam := render.Camera{
		Eye:  ms3.Vec{X: r * float32(math.Cos(angle)), Y: r * float32(math.Sin(angle)), Z: r * 0.55},
		Up:   ms3.Vec{Z: 1},
		FovY: 0.9,
		Near: 1,
		Far:  4 * r,
	}
	vp := cam.ViewProj(float32(d.cfg.Width) / float32(d.cfg.Height))
	d.frustum = ms3.FrustumFromMat4(vp)
	if err := d.builder.Build(&d.pool, &d.list, len(d.place), (*culler)(d)); err != nil {
		return err
	}
	tc := time.Now()
	for i := range d.lanes {
		d.lanes[i].Clear()
	}
	d.stages.Begin(vp)
	d.stages.Submit(&d.pool, &d.list, d.meshes, &d.poses, d.sinks)
	t1 := time.Now()
	d.bins.Paint(&d.pool, d.lanes, &d.img, color.NRGBA{120, 160, 210, 255})
	t2 := time.Now()

	d.stats.Frames++
	d.stats.Cull += tc.Sub(t0)
	d.stats.Vertex += t1.Sub(tc)
	d.stats.Paint += t2.Sub(t1)
	for i := range d.lanes {
		d.stats.Triangles += d.lanes[i].Len()
		d.stats.Dropped += d.lanes[i].Dropped()
	}
	d.stats.Triangles -= d.bins.Dropped()
	d.stats.Dropped += d.bins.Dropped()
	return nil
}

// culler culls the scene's slots as a render.Culler, keeping Cull out of the Demo API.
type culler Demo

// Cull adds the slots from lo up to hi whose bounding spheres the frustum sees.
func (c *culler) Cull(lo, hi int, dst *render.DrawList) {
	d := (*Demo)(c)
	for slot := lo; slot < hi; slot++ {
		id := render.MeshID(meshFlat + slot%2)
		if slot == 0 {
			id = meshGround
		}
		m := &d.meshes[id]
		pose := d.poses.Curr[slot]
		if d.frustum.IntersectsSphere(pose.Apply(m.Center), m.Radius*pose.Scale) {
			dst.Add(render.NewKey(0, 0, id), uint32(slot))
		}
	}
}

// simulate sets the current poses for tick d.tick: each cube turns about its own axis and bobs.
func (d *Demo) simulate() {
	d.poses.Curr[0] = render.NewTransform(ms3.Vec{}, ms3.QuatIdent(), 1)
	t := float32(d.tick) / tickRate
	for i := 1; i < len(d.place); i++ {
		phase := float32(i) * 0.7
		axis := ms3.Unit(ms3.Vec{X: float32(math.Sin(float64(phase))), Y: float32(math.Cos(float64(phase))), Z: 1})
		rot := ms3.Rotation(t*(0.6+0.05*float32(i%7))+phase, axis)
		pos := d.place[i]
		pos.Z += 0.4 * float32(math.Sin(float64(2*t+phase)))
		d.poses.Curr[i] = render.NewTransform(pos, rot, 0.8)
	}
}

// ground returns a flat square of half size h on the plane z = 0, facing up.
func ground(h float32) rendersoft.Mesh {
	c := color.NRGBA{90, 130, 70, 255}
	return rendersoft.Mesh{
		Pos:    []ms3.Vec{{X: -h, Y: -h}, {X: h, Y: -h}, {X: h, Y: h}, {X: -h, Y: h}},
		Face:   []color.NRGBA{c, c},
		Index:  []uint16{0, 1, 2, 0, 2, 3},
		Radius: h * math.Sqrt2,
	}
}

// cube returns a cube of half size 1 around the origin, with its corners coloured by position
// when smooth, or a colour per face otherwise.
func cube(smooth bool) rendersoft.Mesh {
	m := rendersoft.Mesh{
		Pos: []ms3.Vec{
			{X: -1, Y: -1, Z: -1}, {X: 1, Y: -1, Z: -1}, {X: 1, Y: 1, Z: -1}, {X: -1, Y: 1, Z: -1},
			{X: -1, Y: -1, Z: 1}, {X: 1, Y: -1, Z: 1}, {X: 1, Y: 1, Z: 1}, {X: -1, Y: 1, Z: 1},
		},
		// Bottom, top, front (-Y), right (+X), back (+Y), left (-X): counterclockwise from outside.
		Index:  []uint16{0, 3, 2, 0, 2, 1, 4, 5, 6, 4, 6, 7, 0, 1, 5, 0, 5, 4, 1, 2, 6, 1, 6, 5, 2, 3, 7, 2, 7, 6, 3, 0, 4, 3, 4, 7},
		Radius: 1.7320508, // √3, to the corners.
	}
	if smooth {
		for _, p := range m.Pos {
			m.Color = append(m.Color, color.NRGBA{uint8(127 + 120*p.X), uint8(127 + 120*p.Y), uint8(127 + 120*p.Z), 255})
		}
		return m
	}
	faces := []color.NRGBA{{60, 60, 70, 255}, {230, 200, 90, 255}, {200, 90, 60, 255}, {170, 70, 50, 255}, {150, 60, 45, 255}, {190, 80, 55, 255}}
	for _, c := range faces {
		m.Face = append(m.Face, c, c)
	}
	return m
}
