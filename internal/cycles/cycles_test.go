package cycles

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// spin runs n iterations of 4 multiplications, each of which waits for the one before and cannot
// be folded: from 4 to 20 instructions that take at least 12 cycles, more cycles than
// instructions on any processor however busy.
func spin(n int, y uint64) (x uint64) {
	x = y
	for range n {
		x = x*x + y
		x = x*x + y
		x = x*x + y
		x = x*x + y
	}
	return x
}

const spinEnv = "CYCLES_TEST_SPIN" // Set in a child process: the iterations it spins.

// noCounters reports whether Open failed because the system offers no counters to this user:
// not Linux, no counters in the processor or virtual machine, or a kernel that denies them to all
// but root.
func noCounters(err error) bool {
	if errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.EOPNOTSUPP) {
		return true
	}
	b, _ := os.ReadFile("/proc/sys/kernel/perf_event_paranoid")
	level, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return errors.Is(err, syscall.EACCES) && level > 2
}

func TestCounter(t *testing.T) {
	if s := os.Getenv(spinEnv); s != "" {
		n, _ := strconv.Atoi(s)
		t.Log(spin(n, uint64(len(s)))) // Not a constant: some processors add one for free.
		return
	}
	const m = 1_000_000
	tests := []struct {
		name          string
		children      bool
		before, after int    // Iterations the thread spins before Reset and after it.
		child         int    // Iterations a child process spins after Reset.
		min, max      uint64 // Instructions counted.
		spun          bool   // What is counted is mostly spinning, so takes more cycles than instructions.
	}{
		{name: "thread", after: 2 * m, min: 8 * m, max: 40 * m, spun: true},
		{name: "since reset", before: 20 * m, after: 2 * m, min: 8 * m, max: 40 * m, spun: true},
		{name: "child not counted", child: 20 * m, max: 20 * m},
		{name: "child counted", children: true, child: 20 * m, min: 80 * m, max: 500 * m, spun: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime.LockOSThread() // The counter counts this thread, and children start from it.
			defer runtime.UnlockOSThread()
			var c Counter
			if err := c.Open(tt.children); err != nil {
				if noCounters(err) {
					t.Skip("no counters here:", err)
				}
				t.Fatal(err)
			}
			defer c.Close()
			y := uint64(len(tt.name)) // Not a constant, as in the child.
			x := spin(tt.before, y)
			if err := c.Reset(); err != nil {
				t.Fatal(err)
			}
			x += spin(tt.after, y)
			if tt.child > 0 {
				cmd := exec.Command(os.Args[0], "-test.run=^TestCounter$")
				cmd.Env = append(os.Environ(), spinEnv+"="+strconv.Itoa(tt.child))
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("child: %v\n%s", err, out)
				}
			}
			n, err := c.Read()
			if err != nil {
				t.Fatal(err)
			}
			if n.Instructions < tt.min || n.Instructions > tt.max || tt.spun && n.Cycles <= n.Instructions {
				t.Errorf("counted %d instructions in %d cycles, want %d to %d instructions (spun %x)",
					n.Instructions, n.Cycles, tt.min, tt.max, x)
			}
		})
	}
}
