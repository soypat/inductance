package par

import (
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// countTask records how often each iteration ran and checks that no worker index is
// used by two runs at once.
type countTask struct {
	hits    []atomic.Int32
	busy    []atomic.Bool
	workers int
	overlap atomic.Bool
	badW    atomic.Bool
	sleep   time.Duration
}

func (c *countTask) Run(w, lo, hi int) {
	if w < 0 || w >= c.workers {
		c.badW.Store(true)
		return
	}
	if !c.busy[w].CompareAndSwap(false, true) {
		c.overlap.Store(true)
	}
	for i := lo; i < hi; i++ {
		c.hits[i].Add(1)
	}
	if c.sleep > 0 {
		time.Sleep(c.sleep)
	}
	c.busy[w].Store(false)
}

func TestForCoversEachIterationOnce(t *testing.T) {
	for _, workers := range []int{1, 2, 3, 8} {
		var p Pool
		if err := p.Configure(Config{Workers: workers}); err != nil {
			t.Fatal(err)
		}
		for _, n := range []int{0, 1, 7, 64, 1000} {
			for _, grain := range []int{0, 1, 3, 64, 5000} {
				c := &countTask{hits: make([]atomic.Int32, n), busy: make([]atomic.Bool, workers), workers: workers}
				p.For(c, n, grain)
				for i := range c.hits {
					if h := c.hits[i].Load(); h != 1 {
						t.Fatalf("workers=%d n=%d grain=%d: iteration %d ran %d times", workers, n, grain, i, h)
					}
				}
				if c.overlap.Load() || c.badW.Load() {
					t.Fatalf("workers=%d n=%d grain=%d: worker index misuse", workers, n, grain)
				}
			}
		}
		p.Shutdown()
	}
}

func TestForUsesAllWorkers(t *testing.T) {
	var p Pool
	const workers = 4
	if err := p.Configure(Config{Workers: workers}); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	var seen [workers]atomic.Bool
	task := taskFunc(func(w, lo, hi int) {
		seen[w].Store(true)
		time.Sleep(5 * time.Millisecond)
	})
	p.For(task, 4*workers, 1)
	for w := range seen {
		if !seen[w].Load() {
			t.Errorf("worker %d never ran", w)
		}
	}
}

type taskFunc func(w, lo, hi int)

func (f taskFunc) Run(w, lo, hi int) { f(w, lo, hi) }

func TestShutdownStopsGoroutines(t *testing.T) {
	base := runtime.NumGoroutine()
	var p Pool
	if err := p.Configure(Config{Workers: 6}); err != nil {
		t.Fatal(err)
	}
	if got := goroutines(base + 5); got != base+5 {
		t.Fatalf("goroutines after Configure: %d, want %d", got, base+5)
	}
	// Reconfiguring replaces, never adds to, the goroutines.
	if err := p.Configure(Config{Workers: 3}); err != nil {
		t.Fatal(err)
	}
	if got := goroutines(base + 2); got != base+2 {
		t.Fatalf("goroutines after reconfigure: %d, want %d", got, base+2)
	}
	gen := p.Generation()
	p.Shutdown()
	if got := goroutines(base); got != base {
		t.Fatalf("goroutines after Shutdown: %d, want %d", got, base)
	}
	if p.Generation() == gen || p.NumWorkers() != 1 {
		t.Fatal("Shutdown did not reset the pool")
	}
	// A shut down pool still runs loops, serially.
	c := &countTask{hits: make([]atomic.Int32, 10), busy: make([]atomic.Bool, 1), workers: 1}
	p.For(c, 10, 2)
	if c.hits[9].Load() != 1 || c.badW.Load() {
		t.Fatal("serial For after Shutdown failed")
	}
}

// goroutines waits up to a second for the goroutine count to reach want and returns the
// last count. An exited worker is still counted for a moment after the pool's WaitGroup
// lets Shutdown return.
func goroutines(want int) int {
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		if n := runtime.NumGoroutine(); n == want || time.Now().After(deadline) {
			return n
		}
	}
}

func TestForPropagatesPanic(t *testing.T) {
	var p Pool
	if err := p.Configure(Config{Workers: 4}); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	for _, bad := range []int{0, 37} { // first chunk (likely the caller) and a later one
		func() {
			defer func() {
				r := recover()
				if r == nil || !strings.Contains(r.(string), "boom") {
					t.Errorf("bad=%d: recovered %v", bad, r)
				}
			}()
			p.For(taskFunc(func(w, lo, hi int) {
				if lo <= bad && bad < hi {
					panic("boom")
				}
			}), 100, 1)
		}()
	}
	// The pool is still usable after a panic.
	c := &countTask{hits: make([]atomic.Int32, 50), busy: make([]atomic.Bool, 4), workers: 4}
	p.For(c, 50, 3)
	for i := range c.hits {
		if c.hits[i].Load() != 1 {
			t.Fatalf("iteration %d after panic ran %d times", i, c.hits[i].Load())
		}
	}
}

func TestConcurrentFor(t *testing.T) {
	var p Pool
	if err := p.Configure(Config{Workers: 3}); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	done := make(chan *countTask)
	for range 4 {
		go func() {
			c := &countTask{hits: make([]atomic.Int32, 200), busy: make([]atomic.Bool, 3), workers: 3, sleep: 50 * time.Microsecond}
			p.For(c, 200, 7)
			done <- c
		}()
	}
	for range 4 {
		c := <-done
		for i := range c.hits {
			if c.hits[i].Load() != 1 {
				t.Fatalf("iteration %d ran %d times", i, c.hits[i].Load())
			}
		}
	}
}

func TestForDoesNotAllocate(t *testing.T) {
	var p Pool
	if err := p.Configure(Config{Workers: 4}); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown()
	c := &countTask{hits: make([]atomic.Int32, 256), busy: make([]atomic.Bool, 4), workers: 4}
	if n := testing.AllocsPerRun(100, func() { p.For(c, 256, 8) }); n != 0 {
		t.Errorf("For allocates %v times", n)
	}
}

func TestConfigValidate(t *testing.T) {
	var p Pool
	if err := p.Configure(Config{Workers: 0}); err == nil {
		t.Error("accepted zero workers")
	}
	if p.NumWorkers() != 1 {
		t.Error("zero value pool should have one worker")
	}
}
