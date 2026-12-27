// Package profile measures where a frame's time goes. A probe is one number per frame: the time
// spent in a stage, or a count. A Ring keeps the last frames' probes as rows of uint32, so an
// overlay, a resolution picker or a benchmark reads the median and the worst of each.
//
// The host owns the loop (DESIGN.md, section 4), so the host times around the engine calls it
// makes; engine packages do not import this one. Time comes from a clock the host gives, so a
// test gives a fake one and a benchmark may count cycles instead of nanoseconds.
//
//	var prof profile.Ring
//	prof.Allocate(nil, 128, int(ProbeLast)) // nil: nanoseconds since Allocate.
//	for {
//		prof.Begin()
//		s := prof.Start(profile.ProbeTick)
//		stepTicks()
//		prof.Stop(s)
//		s = prof.Start(profile.ProbePaint)
//		paint()
//		prof.Stop(s)
//	}
//	paint := prof.Summarize(profile.ProbePaint, scratch[:60]) // Median and worst of 60 frames.
package profile

import (
	"slices"
	"strconv"
	"time"
)

//go:generate stringer -type=Probe,Error -linecomment -output=profile_string.go

// Probe names one measure of a frame. Engine probes are below ProbeGame; a game numbers its own
// from ProbeGame, as commands do from inductance.CommandGame, and names them with a stringer of its
// own. A timer and a counter are both probes: Stop adds clock units to one, Add counts in another.
//
// The engine's probes, named for the stages of section 4 and Recoil's sim, update and draw:
//
//   - ProbeFrame: from one Begin to the next, written by Begin.
//   - ProbeTick: every sim tick a frame runs, together; ProbeTicks counts them.
//   - ProbeView: the view update: interpolation, culling, the UI's step.
//   - ProbeBuild: filling the draw list.
//   - ProbeVertex, ProbePaint: the software backend's vertex stage and rasterizer.
//   - ProbeCompose: what is drawn over the world: fog, light, edge smoothing, overlays.
//   - ProbePresent: uploading and showing the picture.
type Probe uint8

const (
	ProbeNone    Probe = iota // none
	ProbeFrame                // frame
	ProbeTick                 // tick
	ProbeTicks                // ticks
	ProbeView                 // view
	ProbeBuild                // build
	ProbeVertex               // vertex
	ProbePaint                // paint
	ProbeCompose              // compose
	ProbePresent              // present

	// ProbeGame is the first probe a game names.
	ProbeGame Probe = 16 // game
)

// MaxProbes is the most probes a row holds.
const MaxProbes = 64

// Error is an error of this package. It never allocates.
type Error uint8

const (
	_         Error = iota
	ErrConfig       // profile: invalid configuration
)

func (e Error) Error() string { return e.String() }

// Ring keeps the measures of the last frames: a row of uint32 per frame, a cell per probe, in a
// ring the caller owns (Reset) or that Allocate makes once. One goroutine uses it. Nothing
// allocates after Reset. The zero value measures nothing: its methods do nothing.
//
// A frame is a row: a headless run that begins a row per tick has a ring of ticks instead.
type Ring struct {
	clock  func() int64 // Monotonic time in any unit. Nil: nanoseconds since Reset.
	since  time.Time    // When Reset ran, for a nil clock.
	cells  []uint32     // Row r is cells[r*probes:][:probes]. Caller-owned or Allocate's.
	probes int          // Cells per row.
	rows   int          // Rows in cells.
	begun  int          // Rows ever begun. The current row is (begun-1) % rows.
	start  int64        // Clock when the current row began.
}

// Reset measures into buf, a row of probes cells per frame, with len(buf)/probes rows: at least
// two, for the frame in progress and the last finished one. buf is the caller's, such as a static
// array on a microcontroller, and is zeroed. clock gives monotonic time in any unit, such as
// nanoseconds or cycles; nil measures nanoseconds since Reset. No frame is in progress until
// Begin.
func (p *Ring) Reset(clock func() int64, buf []uint32, probes int) error {
	if probes < 1 || probes > MaxProbes || len(buf)/probes < 2 {
		return ErrConfig
	}
	clear(buf)
	*p = Ring{clock: clock, cells: buf, probes: probes, rows: len(buf) / probes}
	if clock == nil {
		p.since = time.Now()
	}
	return nil
}

// Allocate is Reset with a ring of frames rows that it makes, in one allocation of
// frames*probes*4 bytes.
func (p *Ring) Allocate(clock func() int64, frames, probes int) error {
	if probes < 1 || probes > MaxProbes || frames < 2 {
		return ErrConfig
	}
	return p.Reset(clock, make([]uint32, frames*probes), probes)
}

func (p *Ring) now() int64 {
	if p.clock != nil {
		return p.clock()
	}
	return time.Since(p.since).Nanoseconds()
}

// Begin ends the frame in progress, writing its ProbeFrame, and starts the next with its cells
// zeroed.
func (p *Ring) Begin() {
	if p.rows == 0 {
		return
	}
	now := p.now()
	if row := p.row(); row != nil && int(ProbeFrame) < p.probes {
		row[ProbeFrame] = sat(now - p.start)
	}
	p.begun++
	clear(p.row())
	p.start = now
}

// Start reads the clock for probe id and returns the span that Stop ends. Spans are values and
// may nest and overlap, but a probe should not be started again before it stops: both would add.
func (p *Ring) Start(id Probe) Span {
	if p.rows == 0 {
		return Span{}
	}
	return Span{id: id, t0: p.now()}
}

// Stop adds the clock units since s started to its probe, in the frame in progress, also when s
// started in an earlier one. It panics if the probe is past the row's width.
func (p *Ring) Stop(s Span) {
	if s.id == ProbeNone || p.begun == 0 {
		return
	}
	p.add(s.id, sat(p.now()-s.t0))
}

// Add adds n to probe id in the frame in progress: a count, such as ticks run or items dropped.
// It panics if id is past the row's width.
func (p *Ring) Add(id Probe, n uint32) {
	if p.begun == 0 {
		return
	}
	p.add(id, n)
}

func (p *Ring) add(id Probe, n uint32) {
	row := p.row()
	if int(id) >= len(row) {
		panic("profile: probe " + strconv.Itoa(int(id)) + " past a row of " + strconv.Itoa(len(row)))
	}
	if v := row[id] + n; v >= n {
		row[id] = v
	} else {
		row[id] = ^uint32(0) // Saturated: the measure is at least this.
	}
}

// row returns the cells of the frame in progress, nil before the first Begin.
func (p *Ring) row() []uint32 {
	if p.begun == 0 {
		return nil
	}
	return p.rowAt(p.begun - 1)
}

func (p *Ring) rowAt(n int) []uint32 {
	r := n % p.rows
	return p.cells[r*p.probes : (r+1)*p.probes]
}

// Frames returns how many finished frames the ring holds: at most its rows less one, the frame in
// progress.
func (p *Ring) Frames() int {
	return max(min(p.begun-1, p.rows-1), 0)
}

// Row returns the cells of the frame back frames before the last finished one, which is 0. It
// aliases the ring until that row is begun again: copy what you keep. It returns nil when back is
// not below Frames.
func (p *Ring) Row(back int) []uint32 {
	if back < 0 || back >= p.Frames() {
		return nil
	}
	return p.rowAt(p.begun - 2 - back)
}

// Summarize describes probe id over the last finished frames, as many as fit in scratch or as the
// ring holds, whichever is fewer. scratch is the caller's, sorted to find the median; nothing
// allocates. A probe past the row's width summarizes as zero.
func (p *Ring) Summarize(id Probe, scratch []uint32) Summary {
	n := min(len(scratch), p.Frames())
	if n == 0 || int(id) >= p.probes {
		return Summary{}
	}
	v := scratch[:n]
	var sum uint64
	for back := range v {
		v[back] = p.Row(back)[id]
		sum += uint64(v[back])
	}
	slices.Sort(v)
	return Summary{Frames: n, Min: v[0], Median: v[(n-1)/2], Max: v[n-1], Mean: uint32(sum / uint64(n))}
}

// sat returns d as a cell: negative as 0 (a clock that went back), too large as the largest.
func sat(d int64) uint32 {
	return uint32(min(max(d, 0), int64(^uint32(0))))
}

// Span is a started measure: its probe and the clock when it started. A value, made by Start and
// ended by Stop. The zero Span ends as nothing.
type Span struct {
	id Probe
	t0 int64
}

// Summary describes a probe over some frames, in the probe's unit. Median is the lower of the two
// middle values when Frames is even.
type Summary struct {
	Frames           int
	Min, Median, Max uint32
	Mean             uint32
}

// AppendText appends to dst, the caller's, a line for an overlay: name, the median and the worst.
// With unit, the clock units in a millisecond, they read as milliseconds with one decimal, such as
// "paint 9.4 12.0"; with unit 0, as counts.
func (s Summary) AppendText(dst []byte, name string, unit int64) []byte {
	dst = append(dst, name...)
	for _, v := range [2]uint32{s.Median, s.Max} {
		dst = append(dst, ' ')
		if unit <= 0 {
			dst = strconv.AppendUint(dst, uint64(v), 10)
			continue
		}
		tenths := (uint64(v)*10 + uint64(unit)/2) / uint64(unit)
		dst = strconv.AppendUint(dst, tenths/10, 10)
		dst = append(dst, '.', byte('0'+tenths%10))
	}
	return dst
}
