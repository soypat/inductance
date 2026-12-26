// Package lockstep holds what keeps the peers of a deterministic simulation in step: views of the
// state as words and bytes, its checksum, a ring of recent checksums, the input of a tick and its
// bytes, the log that records a game, the checks that watch each transition of the state, the
// pacer of the ticks, and the network's rings: at the host, the inbox of each seat's controls and
// the stream of messages to the peers; at a peer, the stream it received and the controls it sent
// that the host has not taken.
//
// The state of a sim is one plain value: integers of 8, 16 and 32 bits, in arrays and structs,
// with no padding, no pointers, no bools and no floats (package lockstep/audit checks a type). A
// snapshot is then a copy of its bytes, its checksum a hash of its words, and a log of the inputs
// of every tick reproduces every state of a game: the log of the commands is the log of the state.
//
// Nothing here allocates after Configure, and none of it runs on its own: the caller steps the
// sim and hands each state over.
package lockstep

import (
	"unsafe"

	"github.com/soypat/inductance"
)

// Machine is a deterministic simulation: its state S and its input C of one tick. Step must
// depend on nothing but the state and the input. What a tick reports, such as its events, is kept
// beside the state, so it is not summed, snapshotted or saved; a check reads it from the machine
// it was built over.
type Machine[S, C any] interface {
	State() *S
	Step(in *C)
}

// Words returns the memory of s as words, for [Sum] and snapshots. It panics unless the size of
// S is a multiple of 4 and its alignment at least 4, which a plain state type meets.
func Words[S any](s *S) []uint32 {
	var zero S
	if unsafe.Sizeof(zero)%4 != 0 || unsafe.Alignof(zero) < 4 {
		panic("lockstep: state size must be a multiple of 4 and its alignment at least 4")
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(s)), unsafe.Sizeof(zero)/4)
}

// Bytes returns the memory of s, which a snapshot copies. Peers are little endian.
func Bytes[S any](s *S) []byte {
	return unsafe.Slice((*byte)(unsafe.Pointer(s)), unsafe.Sizeof(*s))
}

// wordBytes returns the memory of words.
func wordBytes(words []uint32) []byte {
	if len(words) == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), 4*len(words))
}

// Sum hashes words. Each step mixes in a word by xor, multiplies by an odd constant and folds the
// high bits down by a shift and xor. Every step is a bijection of the running hash, so states that
// differ in a single word always sum differently, and the fold makes differences in high bits
// reach every bit, so they do not cancel each other as they do in plain FNV-1a.
func Sum(words []uint32) uint32 {
	h := uint32(2166136261)
	for _, w := range words {
		h = (h ^ w) * 0x9e3779b1
		h ^= h >> 15
	}
	return h
}

// Entry is the checksum of the state after a tick.
type Entry struct{ Tick, Sum uint32 }

// Ring keeps the checksums of the latest ticks, to compare with those other peers report. It
// holds len(buf) consecutive ticks: to keep one tick in n, Put and Get tick/n.
type Ring struct {
	e      []Entry
	newest uint32
	any    bool
}

// Configure makes the ring keep len(buf) ticks in buf, which the caller owns.
func (r *Ring) Configure(buf []Entry) error {
	if len(buf) == 0 {
		return inductance.ErrConfig
	}
	*r = Ring{e: buf}
	return nil
}

// Reset forgets every checksum.
func (r *Ring) Reset() { r.newest, r.any = 0, false }

// Put records the checksum of tick.
func (r *Ring) Put(tick, sum uint32) {
	r.e[tick%uint32(len(r.e))] = Entry{Tick: tick, Sum: sum}
	if !r.any || tick > r.newest {
		r.newest, r.any = tick, true
	}
}

// Get returns the checksum of tick, if the ring still holds it.
func (r *Ring) Get(tick uint32) (sum uint32, ok bool) {
	if !r.any || tick > r.newest || r.newest-tick >= uint32(len(r.e)) {
		return 0, false
	}
	e := r.e[tick%uint32(len(r.e))]
	return e.Sum, e.Tick == tick
}
