//go:build linux && (amd64 || arm64)

package cycles

import (
	"encoding/binary"
	"errors"
	"syscall"
	"unsafe"
)

// From linux/perf_event.h.
const (
	attrSize           = 128 // Bytes of struct perf_event_attr this package passes; the kernel takes any size it knows.
	typeHardware       = 0   // PERF_TYPE_HARDWARE.
	configCycles       = 0   // PERF_COUNT_HW_CPU_CYCLES.
	configInstructions = 1   // PERF_COUNT_HW_INSTRUCTIONS.
	flagInherit        = 1 << 1
	flagExcludeKernel  = 1 << 5
	flagExcludeHV      = 1 << 6
	fdCloexec          = 1 << 3 // PERF_FLAG_FD_CLOEXEC: the descriptor does not pass to programs the thread starts.
)

// openEvent opens a counter of the calling thread, counting from now.
func openEvent(config uint64, children bool) (int, error) {
	// struct perf_event_attr, in the byte order of amd64 and arm64: type, size, config, and the
	// bit fields at byte 40, whose first is bit 0.
	var attr [attrSize]byte
	binary.LittleEndian.PutUint32(attr[0:], typeHardware)
	binary.LittleEndian.PutUint32(attr[4:], attrSize)
	binary.LittleEndian.PutUint64(attr[8:], config)
	flags := uint64(flagExcludeKernel | flagExcludeHV)
	if children {
		flags |= flagInherit
	}
	binary.LittleEndian.PutUint64(attr[40:], flags)
	// The calling thread (pid 0), on any processor (cpu -1), in no group (group_fd -1).
	fd, _, errno := syscall.Syscall6(syscall.SYS_PERF_EVENT_OPEN, uintptr(unsafe.Pointer(&attr[0])), 0, ^uintptr(0), ^uintptr(0), fdCloexec, 0)
	if errno != 0 {
		return 0, errno
	}
	return int(fd), nil
}

func readEvent(fd int) (uint64, error) {
	var b [8]byte
	n, err := syscall.Read(fd, b[:])
	if err != nil {
		return 0, err
	}
	if n != len(b) {
		return 0, errors.New("cycles: short read of a counter")
	}
	return binary.LittleEndian.Uint64(b[:]), nil
}

func closeEvent(fd int) error { return syscall.Close(fd) }
