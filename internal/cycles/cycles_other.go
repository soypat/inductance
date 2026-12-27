//go:build !(linux && (amd64 || arm64))

package cycles

import "errors"

const configCycles, configInstructions = 0, 1

func openEvent(config uint64, children bool) (int, error) { return 0, errors.ErrUnsupported }

func readEvent(fd int) (uint64, error) { return 0, errors.ErrUnsupported }

func closeEvent(fd int) error { return errors.ErrUnsupported }
