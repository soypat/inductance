// Package cycles counts the processor cycles and instructions that code runs in user space.
//
// A desktop processor changes its clock speed, up to 5 times over under some power settings, so
// two runs of the same build can differ in wall time by more than the change being measured.
// Cycles and instructions do not move with the clock: two builds compared by cycles agree within
// about 2% (DESIGN §18).
//
// The counts come from Linux's perf_event_open. Only user space is counted, which needs no
// privileges at the default perf_event_paranoid of 2. Elsewhere, and where the kernel offers no
// counters (some virtual machines), Open fails.
//
// Within a process, lock the thread and read around the work:
//
//	runtime.LockOSThread()
//	defer runtime.UnlockOSThread()
//	var c cycles.Counter
//	if err := c.Open(false); err != nil {
//		return err
//	}
//	defer c.Close()
//	work()
//	n, err := c.Read()
//
// For a whole program, such as node running a wasm test binary, the program in
// internal/cmd/cycles counts it and every process it starts.
package cycles

// Count is what a Counter counted.
type Count struct {
	Cycles       uint64 // Processor cycles spent in user space.
	Instructions uint64 // Instructions retired in user space.
}

// Counter counts the cycles and instructions of the thread that opened it, which the caller
// keeps locked with runtime.LockOSThread while it counts. Its zero value is closed. While open it
// holds two file descriptors of the kernel's, until Close.
type Counter struct {
	fd   [2]int // Cycles, instructions.
	base Count  // The counts at the last Reset, or zero.
	open bool
}

// Open starts counting. With children, the threads and processes that the thread starts
// afterwards are counted too, each from its start until it ends, once it has ended.
func (c *Counter) Open(children bool) error {
	if c.open {
		panic("cycles: Open of an open Counter")
	}
	for i, config := range [2]uint64{configCycles, configInstructions} {
		fd, err := openEvent(config, children)
		if err != nil {
			for _, fd := range c.fd[:i] {
				closeEvent(fd)
			}
			return err
		}
		c.fd[i] = fd
	}
	*c = Counter{fd: c.fd, open: true}
	return nil
}

// Read returns the counts since Open or the last Reset.
func (c *Counter) Read() (Count, error) {
	n, err := c.total()
	return Count{Cycles: n.Cycles - c.base.Cycles, Instructions: n.Instructions - c.base.Instructions}, err
}

// Reset counts from zero again.
func (c *Counter) Reset() error {
	n, err := c.total()
	if err == nil {
		c.base = n
	}
	return err
}

// Close stops counting and releases the file descriptors.
func (c *Counter) Close() error {
	if !c.open {
		return nil
	}
	err0, err1 := closeEvent(c.fd[0]), closeEvent(c.fd[1])
	*c = Counter{}
	if err0 != nil {
		return err0
	}
	return err1
}

// total returns the counts since Open.
func (c *Counter) total() (n Count, err error) {
	if !c.open {
		panic("cycles: read of a closed Counter")
	}
	if n.Cycles, err = readEvent(c.fd[0]); err != nil {
		return Count{}, err
	}
	if n.Instructions, err = readEvent(c.fd[1]); err != nil {
		return Count{}, err
	}
	return n, nil
}
