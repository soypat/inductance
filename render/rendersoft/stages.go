package rendersoft

import (
	"github.com/soypat/geometry/ms3"
	"github.com/soypat/inductance/par"
	"github.com/soypat/inductance/render"

	"github.com/soypat/inductance"
)

// StagesConfig sizes a [Stages].
type StagesConfig struct {
	Config      // Screen size and largest mesh, as for one Stage.
	Workers int // Most workers of the par.Pool given to Submit: each has its own Stage.
	Lanes   int // Most sinks given to Submit.
}

// Stages runs the vertex stage on a worker pool. Submit splits the draw list into lanes: runs
// of consecutive items of about equal work, as many as there are sinks. Lane i hands its
// triangles to sink i, so painting the sinks in order paints the triangles in list order: the
// pixels do not depend on the number of workers. [Bins] paints a frame's lanes of [List]s that
// way, on the same pool.
//
// Each worker has its own Stage: 34 bytes per vertex of the largest mesh and 56 per triangle of
// Config.Batch. Meshes and poses are read by all workers at once, so the Poses must allow concurrent
// reads, as a PoseTable does.
type Stages struct {
	stages []Stage
	bounds []int // Per lane and one more: the first item of each lane.

	// During Submit.
	list   *render.DrawList
	meshes []Mesh
	poses  render.Poses
	dst    []Sink
	serial par.Pool // Runs Submit when it is given no pool.
}

// Configure sizes a Stage per worker and the lane table.
func (s *Stages) Configure(cfg StagesConfig) error {
	if cfg.Workers <= 0 || cfg.Lanes <= 0 {
		return inductance.ErrConfig
	}
	if len(s.stages) != cfg.Workers {
		s.stages = make([]Stage, cfg.Workers)
	}
	for i := range s.stages {
		if err := s.stages[i].Configure(cfg.Config); err != nil {
			return err
		}
	}
	if len(s.bounds) != cfg.Lanes+1 {
		s.bounds = make([]int, cfg.Lanes+1)
	}
	return nil
}

// Begin starts a frame with the view-projection matrix viewProj and resets the Stats.
func (s *Stages) Begin(viewProj ms3.Mat4) {
	for i := range s.stages {
		s.stages[i].Begin(viewProj)
	}
}

// Stats returns what the workers did since Begin, summed.
func (s *Stages) Stats() Stats {
	var sum Stats
	for i := range s.stages {
		st := &s.stages[i].stats
		sum.Culled += st.Culled
		sum.Rejected += st.Rejected
		sum.BackFaces += st.BackFaces
		sum.Clipped += st.Clipped
		sum.Emitted += st.Emitted
	}
	return sum
}

// Submit does what Stage.Submit does on pool's workers, at most StagesConfig.Workers of them,
// with the items split into len(dst) lanes, at most StagesConfig.Lanes. A nil pool runs every
// lane on the calling goroutine. Each sink is used by one worker at a time.
func (s *Stages) Submit(pool *par.Pool, l *render.DrawList, meshes []Mesh, poses render.Poses, dst []Sink) {
	if pool == nil {
		pool = &s.serial
	}
	if pool.NumWorkers() > len(s.stages) {
		panic("rendersoft: pool has more workers than StagesConfig.Workers")
	}
	if len(dst) >= len(s.bounds) {
		panic("rendersoft: more sinks than StagesConfig.Lanes")
	}
	s.split(l, meshes, len(dst))
	s.list, s.meshes, s.poses, s.dst = l, meshes, poses, dst
	pool.For((*stagesTask)(s), len(dst), 1)
	s.list, s.meshes, s.poses, s.dst = nil, nil, nil, nil
}

// split sets the bounds of n lanes of about equal work. An item's work is estimated as its
// mesh's vertices plus triangles: what transforming and emitting it costs before culling.
func (s *Stages) split(l *render.DrawList, meshes []Mesh, n int) {
	items := l.Items()
	var total int64
	for i := 0; i < len(items); {
		end := l.Run(i)
		total += int64(end-i) * work(&meshes[items[i].Key().Mesh()])
		i = end
	}
	// Lane k starts at the first item whose preceding work reaches k/n of the total. Items of
	// a run cost the same, so each boundary inside a run is found by division.
	b := s.bounds[:n+1]
	b[0] = 0
	lane := 1
	var done int64 // Work of the items before run i.
	for i := 0; i < len(items) && lane < n; {
		end := l.Run(i)
		c := work(&meshes[items[i].Key().Mesh()])
		for lane < n {
			k := (int64(lane)*total/int64(n) - done + c - 1) / c // Items of the run before the boundary.
			if k > int64(end-i) {
				break
			}
			b[lane] = i + int(k)
			lane++
		}
		done += int64(end-i) * c
		i = end
	}
	for ; lane <= n; lane++ {
		b[lane] = len(items)
	}
}

// work estimates what drawing m costs, at least 1.
func work(m *Mesh) int64 { return int64(max(len(m.Pos)+len(m.Index)/3, 1)) }

// stagesTask runs lanes as a par.Task, keeping Run out of the Stages API.
type stagesTask Stages

func (t *stagesTask) Run(w, lo, hi int) {
	s := (*Stages)(t)
	st := &s.stages[w]
	for lane := lo; lane < hi; lane++ {
		st.submit(s.list, s.bounds[lane], s.bounds[lane+1], s.meshes, s.poses, s.dst[lane])
	}
}
