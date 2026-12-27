// Cycles runs a program and reports the user-space cycles and instructions that it and every
// thread and process it starts ran, counted as package internal/cycles describes. The program's
// output passes through and cycles exits with its status; the counts follow on standard error
// as one line:
//
//	123456789 cycles 234567890 instructions
//
// A whole run includes start-up. To count one operation, such as a benchmark's in node, run two
// lengths and divide the differences by the difference of lengths:
//
//	exec=$(go env GOROOT)/lib/wasm/wasm_exec_node.js
//	GOOS=js GOARCH=wasm go test -c -o raster.wasm ./render/raster
//	for n in 20 80; do
//		go run ./internal/cmd/cycles node $exec raster.wasm -test.run x -test.bench Busy -test.benchtime ${n}x
//	done
//
// gives cycles per frame as (cycles of 80 − cycles of 20) / 60.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"github.com/soypat/inductance/internal/cycles"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: cycles program [arguments]")
		os.Exit(2)
	}
	runtime.LockOSThread() // The program starts from the thread that counts.
	var c cycles.Counter
	if err := c.Open(true); err != nil {
		fmt.Fprintln(os.Stderr, "cycles:", err)
		os.Exit(1)
	}
	cmd := exec.Command(os.Args[1], os.Args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		fmt.Fprintln(os.Stderr, "cycles:", err)
		os.Exit(1)
	}
	n, rerr := c.Read()
	if rerr != nil {
		fmt.Fprintln(os.Stderr, "cycles:", rerr)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "%d cycles %d instructions\n", n.Cycles, n.Instructions)
	if exit != nil {
		os.Exit(exit.ExitCode())
	}
}
