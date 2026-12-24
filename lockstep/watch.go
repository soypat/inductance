package lockstep

import "github.com/soypat/inductance"

// Finding is what a check reported about one transition. It is plain, so a log keeps it as
// evidence.
type Finding struct {
	Tick    uint32
	Check   uint16 // Index of the check in its Watch.
	Subject uint16 // Whom it is about, as the check defines: a player, an entity slot.
	A, B    int32  // Values that show it, as the check defines.
}

// Findings holds what checks reported, in a buffer the caller owns. When it is full, further
// findings are dropped and counted. The caller drains it, after each tick or less often.
type Findings struct {
	buf   []Finding
	lost  int
	tick  uint32 // Of the transition being checked.
	check uint16 // Index of the check running.
}

// Report adds a finding about subject to the transition being checked.
func (f *Findings) Report(subject uint16, a, b int32) {
	f.Add(Finding{Tick: f.tick, Check: f.check, Subject: subject, A: a, B: b})
}

// Add adds x.
func (f *Findings) Add(x Finding) {
	if len(f.buf) == cap(f.buf) {
		f.lost++
		return
	}
	f.buf = append(f.buf, x)
}

// All returns the findings held, oldest first. It aliases the buffer until the next Clear.
func (f *Findings) All() []Finding { return f.buf }

// Clear drains the findings held.
func (f *Findings) Clear() { f.buf = f.buf[:0] }

// Lost returns how many findings did not fit.
func (f *Findings) Lost() int { return f.lost }

// Check looks at the transition of the state from prev to next, made by input in, and reports
// what it finds in f. It must not change the states. A check that remembers across ticks keeps
// that memory itself, made once with the check.
type Check[S, C any] func(prev, next *S, in *C, f *Findings)

// Watch runs checks over every transition of a sim: live on a server or host, and offline over a
// replayed log. It keeps a copy of the previous state, so it costs the size of the state in
// memory and a copy of it per tick, plus the checks.
type Watch[S, C any] struct {
	prev   S
	checks []Check[S, C]
	Findings
}

// Configure sets the checks to run and the buffer of findings, which the caller owns.
func (w *Watch[S, C]) Configure(checks []Check[S, C], findings []Finding) error {
	if cap(findings) == 0 {
		return inductance.ErrConfig
	}
	w.checks = checks
	w.Findings = Findings{buf: findings[:0]}
	return nil
}

// Reset takes s as the state before the next transition: at the start, and after a snapshot is
// loaded.
func (w *Watch[S, C]) Reset(s *S) { w.prev = *s }

// Observe runs the checks over the transition to next, the state after tick, made by in. Call
// it after every step.
func (w *Watch[S, C]) Observe(tick uint32, next *S, in *C) {
	w.tick = tick
	for i, c := range w.checks {
		w.check = uint16(i)
		c(&w.prev, next, in, &w.Findings)
	}
	w.prev = *next
}
