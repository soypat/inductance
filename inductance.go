// Package inductance holds the vocabulary the engine's packages share. So far that is the error
// enum and the commands given to the sim; handles and events join it as the sim is built
// (DESIGN.md, section 2).
package inductance

//go:generate stringer -type=Error -linecomment -output=error_string.go

// Error is an engine error. It is a constant, so returning one never allocates.
type Error uint8

const (
	_           Error = iota
	ErrConfig         // invalid configuration
	ErrCapacity       // fixed buffer full
	ErrBound          // proven loop bound ran out
	ErrFormat         // malformed bytes
	ErrVersion        // other format or game version
	ErrChecksum       // checksum mismatch
	ErrBusy           // in use
)

func (e Error) Error() string { return e.String() }
