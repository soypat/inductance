//go:build ppc64 || mips || mips64 || s390x

package lockstep

// Snapshots and logs are the little-endian bytes of the state, which peers on every supported
// target share. This line stops a big-endian build.
var _ = "lockstep: big-endian targets are not supported" + 0
