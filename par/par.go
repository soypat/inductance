// Package par runs fork-join parallel loops on a fixed set of goroutines. It is pute's par
// package (codeberg.org/soypat/pute/par), copied because the engine depends on nothing but kui
// and geometry. Two changes keep it cheap under TinyGo: workers defer a method rather than a
// closure to recover panics, because TinyGo puts deferred closures on the heap, and For
// re-raises a task's panic value as is rather than formatting it, which linked fmt.
//
// A [Pool] spawns its goroutines in [Pool.Configure] and stops them in
// [Pool.Shutdown]; in between, [Pool.For] hands them work without spawning or
// allocating anything. The goroutine calling For takes part as worker 0, so a pool of
// N workers runs N-1 goroutines of its own.
package par

import (
	"errors"
	"sync"
	"sync/atomic"
)

var errInvalidConfig = errors.New("par: invalid config")

// Task is the body of a parallel loop.
type Task interface {
	// Run processes iterations [lo, hi) on worker w, where 0 <= w < NumWorkers. Runs
	// on different workers are concurrent; runs with the same w never are. Run must
	// only write state owned by its iterations or by worker w.
	Run(w, lo, hi int)
}

// Config configures a [Pool].
type Config struct {
	// Required [>0] total number of workers including the goroutine calling
	// [Pool.For]. Configure spawns Workers-1 goroutines.
	Workers int
}

// Validate returns a non-nil error if cfg cannot configure a [Pool].
func (cfg Config) Validate() error {
	if cfg.Workers <= 0 {
		return errInvalidConfig
	}
	return nil
}

// Pool is a fixed set of worker goroutines running fork-join loops. Its methods are
// safe for concurrent use; concurrent For calls run one after the other.
//
// The zero value is a pool with a single worker, the caller: For runs loops serially
// and nothing is spawned.
type Pool struct {
	mu      sync.Mutex
	gen     uint32
	workers int // including the caller; 0 means unconfigured (1).
	jobs    chan *dispatch
	exited  sync.WaitGroup // tracks spawned goroutines.
	d       dispatch       // reused by every For.
}

// dispatch is one parallel loop in flight.
type dispatch struct {
	t        Task
	n, grain int
	next     atomic.Int64 // next chunk to hand out.
	done     sync.WaitGroup
	panicked atomic.Bool
	pval     any
}

// Configure stops the pool's previous goroutines, if any, and spawns
// cfg.Workers-1 new ones that live until the next Configure or [Pool.Shutdown].
func (p *Pool) Configure(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shutdownLocked()
	p.gen++
	p.workers = cfg.Workers
	if cfg.Workers == 1 {
		return nil
	}
	// Each For sends at most one job per spawned goroutine and waits for all of them
	// before returning, so sends never block.
	p.jobs = make(chan *dispatch, cfg.Workers-1)
	p.exited.Add(cfg.Workers - 1)
	for w := 1; w < cfg.Workers; w++ {
		go p.worker(w, p.jobs)
	}
	return nil
}

// Shutdown stops the pool's goroutines and waits for them to exit. Afterwards For
// runs loops serially on the caller until the pool is configured again.
func (p *Pool) Shutdown() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shutdownLocked()
	p.gen++
	p.workers = 1
}

func (p *Pool) shutdownLocked() {
	if p.jobs != nil {
		close(p.jobs)
		p.jobs = nil
		p.exited.Wait()
	}
}

// NumWorkers returns the number of workers For may use, including the caller. Worker
// indices passed to [Task.Run] are below it.
func (p *Pool) NumWorkers() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return max(p.workers, 1)
}

// Generation returns a number that changes every time the pool is configured or shut
// down. Users sizing per-worker state with [Pool.NumWorkers] can compare it to detect
// a reconfiguration.
func (p *Pool) Generation() uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gen
}

// For runs t over iterations [0, n) in chunks of at most grain iterations, handing
// chunks to workers as they become free, and returns when all are done. A panic in
// any chunk is re-raised in the caller, with the same value, after every worker has
// stopped.
func (p *Pool) For(t Task, n, grain int) {
	if n <= 0 {
		return
	}
	grain = max(grain, 1)
	chunks := (n + grain - 1) / grain
	p.mu.Lock()
	defer p.mu.Unlock()
	helpers := min(max(p.workers, 1)-1, chunks-1)
	if helpers == 0 {
		for lo := 0; lo < n; lo += grain {
			t.Run(0, lo, min(lo+grain, n))
		}
		return
	}
	d := &p.d
	d.t, d.n, d.grain = t, n, grain
	d.next.Store(0)
	d.panicked.Store(false)
	d.pval = nil
	d.done.Add(helpers)
	for range helpers {
		p.jobs <- d
	}
	d.run(0)
	d.done.Wait()
	d.t = nil
	if d.panicked.Load() {
		v := d.pval
		d.pval = nil
		panic(v) // The task's own value: formatting it would link fmt into every program.
	}
}

func (p *Pool) worker(w int, jobs <-chan *dispatch) {
	defer p.exited.Done()
	for d := range jobs {
		d.run(w)
		d.done.Done()
	}
}

// run processes chunks on worker w until none are left. A panic stops further chunks
// from being handed out and is recorded for the caller.
func (d *dispatch) run(w int) {
	defer d.recover() // A method, not a closure: TinyGo allocates deferred closures.
	// Counted: next grows by grain each chunk and stops at n.
	for {
		lo := int(d.next.Add(int64(d.grain))) - d.grain
		if lo >= d.n || d.panicked.Load() {
			return
		}
		d.t.Run(w, lo, min(lo+d.grain, d.n))
	}
}

// recover records a panic of the worker running chunks and stops further chunks. It must be
// deferred directly, so the builtin recover stops the panic.
func (d *dispatch) recover() {
	if r := recover(); r != nil {
		if d.panicked.CompareAndSwap(false, true) {
			d.pval = r
		}
		d.next.Store(int64(d.n)) // stop handing out chunks.
	}
}
