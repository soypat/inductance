package lockstep

import "testing"

// counter adds its input to V each tick; at tick bugAt it adds 1000 more, a bug a check should see.
type counter struct {
	Tick, V uint32
	bugAt   uint32
}

func (c *counter) State() *counter { return c }

func (c *counter) Step(in *uint32) {
	c.Tick++
	c.V += *in
	if c.Tick == c.bugAt {
		c.V += 1000
	}
}

// adds checks that V grew by the input, and nothing more.
func adds(prev, next *counter, in *uint32, f *Findings) {
	if next.V-prev.V != *in {
		f.Report(0, int32(prev.V), int32(next.V))
	}
}

// ticks checks that the tick advanced by one.
func ticks(prev, next *counter, _ *uint32, f *Findings) {
	if next.Tick != prev.Tick+1 {
		f.Report(1, int32(prev.Tick), int32(next.Tick))
	}
}

// Checks see each transition against the state before it, and report under their own index and
// the tick of the transition.
func TestWatchFindsTransition(t *testing.T) {
	for _, tc := range []struct {
		bugAt uint32
		want  []Finding
	}{
		{0, nil},
		{1, []Finding{{Tick: 1, Check: 1, Subject: 0, A: 0, B: 1002}}},
		{50, []Finding{{Tick: 50, Check: 1, Subject: 0, A: 98, B: 1100}}},
	} {
		m := &counter{bugAt: tc.bugAt}
		var w Watch[counter, uint32]
		if err := w.Configure([]Check[counter, uint32]{ticks, adds}, make([]Finding, 0, 8)); err != nil {
			t.Fatal(err)
		}
		w.Reset(m.State())
		in := uint32(2)
		for range 100 {
			m.Step(&in)
			w.Observe(m.Tick, m.State(), &in)
		}
		if got := w.All(); len(got) != len(tc.want) || len(got) > 0 && got[0] != tc.want[0] {
			t.Errorf("bug at %d: found %+v, want %+v", tc.bugAt, got, tc.want)
		}
	}
}

// Findings past the buffer are dropped and counted; Clear makes room again.
func TestFindingsFull(t *testing.T) {
	var w Watch[counter, uint32]
	if w.Configure(nil, nil) == nil {
		t.Error("a watch without room for findings was configured")
	}
	always := func(_, next *counter, _ *uint32, f *Findings) { f.Report(0, int32(next.Tick), 0) }
	w.Configure([]Check[counter, uint32]{always}, make([]Finding, 0, 2))
	m, in := &counter{}, uint32(1)
	for range 5 {
		m.Step(&in)
		w.Observe(m.Tick, m.State(), &in)
	}
	if got := w.All(); len(got) != 2 || got[0].Tick != 1 || got[1].Tick != 2 || w.Lost() != 3 {
		t.Errorf("kept %+v, lost %d; want ticks 1 and 2, lost 3", got, w.Lost())
	}
	w.Clear()
	m.Step(&in)
	w.Observe(m.Tick, m.State(), &in)
	if got := w.All(); len(got) != 1 || got[0].Tick != 6 {
		t.Errorf("after Clear: %+v", got)
	}
}

func TestObserveDoesNotAllocate(t *testing.T) {
	var w Watch[[4096]uint32, uint32]
	w.Configure([]Check[[4096]uint32, uint32]{func(prev, next *[4096]uint32, _ *uint32, f *Findings) {
		if prev[0] != next[0] {
			f.Report(0, 0, 0)
		}
	}}, make([]Finding, 0, 1))
	var s [4096]uint32
	in := uint32(0)
	if n := testing.AllocsPerRun(100, func() {
		s[0]++
		w.Observe(1, &s, &in)
		w.Clear()
	}); n != 0 {
		t.Errorf("Observe allocated %v times", n)
	}
}

// Observe of a 16 KB state with one check that reads a word: the cost of keeping prev.
func BenchmarkObserve(b *testing.B) {
	type state struct{ Words [4096]uint32 }
	var w Watch[state, uint32]
	w.Configure([]Check[state, uint32]{func(prev, next *state, _ *uint32, f *Findings) {
		if next.Words[0] < prev.Words[0] {
			f.Report(0, 0, 0)
		}
	}}, make([]Finding, 0, 16))
	var s state
	w.Reset(&s)
	var in uint32
	tick := uint32(0)
	for b.Loop() {
		tick++
		s.Words[0] = tick
		w.Observe(tick, &s, &in)
	}
}
