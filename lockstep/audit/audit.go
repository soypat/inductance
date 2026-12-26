// Package audit holds the tools that read sim state by its type: whether a type is plain enough
// to be state, the names of its fields, what changed between two states, and the replay of a log
// that re-simulates every transition of a game, for the checks of a lockstep.Watch and for a
// transition log a person can read.
//
// It uses reflection and allocates: it is for tests, servers and offline tools, not for the
// tick of a game.
package audit

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"reflect"
	"sort"
	"unsafe"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/lockstep"
)

// Plain reports whether t can be sim state: integers of 8, 16 and 32 bits, in arrays and
// structs, with no padding anywhere, a size that is a multiple of 4 and an alignment of at least
// 4. It refuses:
//   - pointers, slices, strings, maps, interfaces, funcs and chans: they are not values to copy;
//   - bools: a byte other than 0 or 1 in a bool is undefined behaviour;
//   - floats: their arithmetic differs between compilers and targets;
//   - int, uint and uintptr: their size depends on the target;
//   - 64-bit integers: their alignment is 8 on 64-bit targets and 4 on 32-bit ones;
//   - padding: Go leaves its bytes undefined, so peers would sum them differently.
func Plain(t reflect.Type) error {
	if _, err := plain(t, t.String()); err != nil {
		return err
	}
	if t.Size()%4 != 0 || t.Align() < 4 {
		return fmt.Errorf("audit: %v is %d bytes aligned to %d, not a multiple of 4 aligned to 4 or more", t, t.Size(), t.Align())
	}
	return nil
}

// plain returns the bytes of t that are not padding, or why t is not plain.
func plain(t reflect.Type, path string) (uintptr, error) {
	switch t.Kind() {
	case reflect.Int8, reflect.Uint8, reflect.Int16, reflect.Uint16, reflect.Int32, reflect.Uint32:
		return t.Size(), nil
	case reflect.Array:
		n, err := plain(t.Elem(), path+"[]")
		return n * uintptr(t.Len()), err
	case reflect.Struct:
		var n uintptr
		for i := range t.NumField() {
			f := t.Field(i)
			m, err := plain(f.Type, path+"."+f.Name)
			if err != nil {
				return 0, err
			}
			n += m
		}
		if n != t.Size() {
			return 0, fmt.Errorf("audit: %s has %d bytes of padding", path, t.Size()-n)
		}
		return n, nil
	}
	return 0, fmt.Errorf("audit: %s is a %v, which state may not hold", path, t.Kind())
}

// Layout names the fields of a plain type by their offsets.
type Layout struct {
	size   uintptr
	leaves []leaf // In offset order. Each lies within one word, as a plain type aligns its fields.
}

type leaf struct {
	off    uintptr
	size   uintptr
	signed bool
	hidden bool // Tagged audit:"-": summed, but left out of diffs.
	path   string
}

// LayoutOf returns the layout of t, which must be plain. A field tagged audit:"-" is left out
// of diffs and transition logs, though it is still summed: use it for bulky derived state.
func LayoutOf(t reflect.Type) (*Layout, error) {
	if err := Plain(t); err != nil {
		return nil, err
	}
	l := &Layout{size: t.Size()}
	l.walk(t, 0, "", false)
	return l, nil
}

func (l *Layout) walk(t reflect.Type, off uintptr, path string, hidden bool) {
	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			p := f.Name
			if path != "" {
				p = path + "." + f.Name
			}
			l.walk(f.Type, off+f.Offset, p, hidden || f.Tag.Get("audit") == "-")
		}
	case reflect.Array:
		for i := range t.Len() {
			l.walk(t.Elem(), off+uintptr(i)*t.Elem().Size(), fmt.Sprintf("%s[%d]", path, i), hidden)
		}
	default:
		k := t.Kind()
		l.leaves = append(l.leaves, leaf{
			off: off, size: t.Size(), hidden: hidden, path: path,
			signed: k == reflect.Int8 || k == reflect.Int16 || k == reflect.Int32,
		})
	}
}

// Change is a field that differs between two states.
type Change struct {
	Path     string
	Old, New int64
}

// Diff calls fn for each field that differs between a and b, the bytes of two states of the
// layout's type, in offset order. It compares word by word and looks up only the words that
// differ.
func (l *Layout) Diff(a, b []byte, fn func(Change)) {
	if uintptr(len(a)) != l.size || uintptr(len(b)) != l.size {
		panic("audit: states of another size than the layout's")
	}
	for w := uintptr(0); w < l.size; w += 4 {
		if binary.LittleEndian.Uint32(a[w:]) == binary.LittleEndian.Uint32(b[w:]) {
			continue
		}
		k := sort.Search(len(l.leaves), func(i int) bool { return l.leaves[i].off >= w })
		for ; k < len(l.leaves) && l.leaves[k].off < w+4; k++ {
			f := &l.leaves[k]
			if old, cur := f.value(a), f.value(b); old != cur && !f.hidden {
				fn(Change{Path: f.path, Old: old, New: cur})
			}
		}
	}
}

func (f *leaf) value(b []byte) int64 {
	b = b[f.off:]
	switch {
	case f.size == 1 && f.signed:
		return int64(int8(b[0]))
	case f.size == 1:
		return int64(b[0])
	case f.size == 2 && f.signed:
		return int64(int16(binary.LittleEndian.Uint16(b)))
	case f.size == 2:
		return int64(binary.LittleEndian.Uint16(b))
	case f.signed:
		return int64(int32(binary.LittleEndian.Uint32(b)))
	}
	return int64(binary.LittleEndian.Uint32(b))
}

// Replay re-simulates log on m. It loads the first keyframe into m's state, then steps m with
// each input that follows, decoded by decode. A tick without an input record is decoded from no
// bytes: for a [lockstep.Decoder], the controls held and no commands. decode is called once per
// tick, in order, so it may keep state, such as the controls to decode a change against. It stops
// at the log's last record: ticks after it are not stepped, so a host logs a sum of its last tick
// when it closes a log.
//
// It checks the state against every later keyframe and sum record of the log, and returns
// ErrChecksum at the first that differs: a log altered after the fact, or a sim that is not
// deterministic, does not replay. A checksum vouches for the state only. An input altered in a
// way that leaves every later checksummed state as it was goes unnoticed, and finding records are
// not read: compare them with the findings of w to check them.
//
// w, if not nil, observes every transition, and each, if not nil, is called with the states
// before and after it.
func Replay[S, C any](log []byte, m lockstep.Machine[S, C], decode func(b []byte, in *C) error, w *lockstep.Watch[S, C], each func(tick uint32, prev, next *S)) error {
	var r lockstep.Reader
	h, err := r.Reset(log)
	if err != nil {
		return err
	}
	state := m.State()
	if uintptr(h.Size) != unsafe.Sizeof(*state) {
		return fmt.Errorf("audit: a log of a %d byte state, not %d: %w", h.Size, unsafe.Sizeof(*state), inductance.ErrVersion)
	}
	words := lockstep.Words(state)
	var (
		started bool
		tick    uint32 // Of the state.
		prev    S
		in      C
	)
	step := func(in *C) {
		tick++
		if each != nil {
			prev = *state
		}
		m.Step(in)
		if w != nil {
			w.Observe(tick, state, in)
		}
		if each != nil {
			each(tick, &prev, state)
		}
	}
	// gap steps a tick the log has no input for.
	gap := func() error {
		if err := decode(nil, &in); err != nil {
			return fmt.Errorf("audit: tick %d, which has no input: %w", tick+1, err)
		}
		step(&in)
		return nil
	}
	for {
		rec, ok, err := r.Next()
		if err != nil {
			return fmt.Errorf("audit: after tick %d: %w", tick, err)
		}
		if !ok {
			break
		}
		if !started {
			if rec.Kind == lockstep.KindKeyframe {
				copy(lockstep.Bytes(state), rec.Data)
				if lockstep.Sum(words) != rec.Sum {
					return fmt.Errorf("audit: keyframe of tick %d: %w", rec.Tick, inductance.ErrChecksum)
				}
				started, tick = true, rec.Tick
				if w != nil {
					w.Reset(state)
				}
			}
			continue // What came before the first keyframe is in the state it holds.
		}
		switch rec.Kind {
		case lockstep.KindInput:
			if rec.Tick <= tick {
				return fmt.Errorf("audit: input of tick %d after tick %d: %w", rec.Tick, tick, inductance.ErrFormat)
			}
			for tick+1 < rec.Tick { // Counted: tick rises to rec.Tick.
				if err := gap(); err != nil {
					return err
				}
			}
			if err := decode(rec.Data, &in); err != nil {
				return fmt.Errorf("audit: input of tick %d: %w", rec.Tick, err)
			}
			step(&in)
		case lockstep.KindSum, lockstep.KindKeyframe:
			if rec.Tick < tick {
				return fmt.Errorf("audit: checksum of tick %d after tick %d: %w", rec.Tick, tick, inductance.ErrFormat)
			}
			for tick < rec.Tick { // Counted: tick rises to rec.Tick.
				if err := gap(); err != nil {
					return err
				}
			}
			if lockstep.Sum(words) != rec.Sum {
				return fmt.Errorf("audit: tick %d: %w", rec.Tick, inductance.ErrChecksum)
			}
			// The bytes too: a keyframe altered after its checksum would load wrong in a replay
			// that starts at it.
			if rec.Kind == lockstep.KindKeyframe && !bytes.Equal(lockstep.Bytes(state), rec.Data) {
				return fmt.Errorf("audit: keyframe of tick %d: %w", rec.Tick, inductance.ErrChecksum)
			}
		}
	}
	if !started {
		return fmt.Errorf("audit: a log without a keyframe: %w", inductance.ErrFormat)
	}
	return nil
}

// Transitions returns an each for Replay that writes every change of every transition to w, one
// line per field, as "tick 1200 Players[1].Score 4 -> 5".
func Transitions[S any](w io.Writer, l *Layout) func(tick uint32, prev, next *S) {
	return func(tick uint32, prev, next *S) {
		l.Diff(lockstep.Bytes(prev), lockstep.Bytes(next), func(c Change) {
			fmt.Fprintf(w, "tick %d %s %d -> %d\n", tick, c.Path, c.Old, c.New)
		})
	}
}
