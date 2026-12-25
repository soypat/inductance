package audit_test

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/fix"
	"github.com/soypat/inductance/lockstep"
	"github.com/soypat/inductance/lockstep/audit"
	"github.com/soypat/inductance/lockstep/internal/toy"
	"github.com/soypat/inductance/rng"
)

func TestPlain(t *testing.T) {
	type unit struct {
		HP    int16
		Ammo  uint8
		Flags uint8
	}
	for _, tc := range []struct {
		name string
		typ  reflect.Type
		want string // In the error; empty if plain.
	}{
		{"integers, arrays, structs", reflect.TypeFor[struct {
			A uint32
			B [2]uint16
			C [4]int8
			D fix.Vec2
			R rng.PCG32
			U [3]unit
		}](), ""},
		{"toy world", reflect.TypeFor[toy.World](), ""},
		{"pointer", reflect.TypeFor[struct{ P *uint32 }](), "ptr"},
		{"slice", reflect.TypeFor[struct{ S []uint32 }](), "slice"},
		{"string", reflect.TypeFor[struct{ S string }](), "string"},
		{"map", reflect.TypeFor[struct{ M map[uint32]uint32 }](), "map"},
		{"bool", reflect.TypeFor[struct {
			A          uint32
			B, C, D, E bool
		}](), "bool"},
		{"float", reflect.TypeFor[struct{ F float32 }](), "float32"},
		{"int", reflect.TypeFor[struct{ I int }](), "int"},
		{"uint64", reflect.TypeFor[struct{ U uint64 }](), "uint64"},
		{"padding", reflect.TypeFor[struct {
			A uint8
			B uint32
		}](), "padding"},
		{"padding in an element", reflect.TypeFor[struct {
			X [2]struct {
				A uint16
				B uint32
			}
		}](), ".X[] has 2 bytes of padding"},
		{"size not a multiple of 4", reflect.TypeFor[struct{ A [3]uint8 }](), "multiple of 4"},
		{"aligned to bytes", reflect.TypeFor[struct{ A [4]uint8 }](), "aligned to 1"},
	} {
		err := audit.Plain(tc.typ)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

type unit struct {
	HP    int16
	Ammo  uint8
	Flags uint8
}

type state struct {
	Tick  uint32
	Units [3]unit
	Flow  [8]uint8 `audit:"-"`
	Gold  int32
}

// Diff names every field that changed, with its old and new value, in field order, and leaves
// out the hidden ones.
func TestDiff(t *testing.T) {
	l, err := audit.LayoutOf(reflect.TypeFor[state]())
	if err != nil {
		t.Fatal(err)
	}
	base := state{Tick: 7, Units: [3]unit{{10, 5, 1}, {10, 5, 1}, {10, 5, 1}}, Gold: 100}
	for _, tc := range []struct {
		name   string
		change func(s *state)
		want   []audit.Change
	}{
		{"nothing", func(*state) {}, nil},
		{"a signed field", func(s *state) { s.Units[1].HP = -5 }, []audit.Change{{Path: "Units[1].HP", Old: 10, New: -5}}},
		{"two fields of a word", func(s *state) { s.Units[2].Ammo, s.Units[2].Flags = 0, 255 }, []audit.Change{{Path: "Units[2].Ammo", Old: 5, New: 0}, {Path: "Units[2].Flags", Old: 1, New: 255}}},
		{"a hidden field", func(s *state) { s.Flow[3] = 9 }, nil},
		{"first and last", func(s *state) { s.Tick, s.Gold = 8, -1 }, []audit.Change{{Path: "Tick", Old: 7, New: 8}, {Path: "Gold", Old: 100, New: -1}}},
	} {
		next := base
		tc.change(&next)
		var got []audit.Change
		l.Diff(lockstep.Bytes(&base), lockstep.Bytes(&next), func(c audit.Change) { got = append(got, c) })
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// checks returns fresh checks for one toy game: Tracking remembers.
func checks() []lockstep.Check[toy.World, toy.Input] {
	return []lockstep.Check[toy.World, toy.Input]{
		toy.InArena, toy.ScoreKept, toy.ArenaKept(), toy.Snap(fix.Degrees(fix.Int(20))), toy.Tracking(fix.Degrees(fix.Int(3)), 20),
	}
}

const (
	checkBugs  = 3 // The checks before are bug checks.
	checkSnap  = 3
	checkTrack = 4
)

// play plays a toy game live, as a server would: it watches every transition and logs the
// inputs, a checksum every second, a keyframe every 30 and the findings. Every idle-th tick, if
// idle is not 0, both players rest: the input is zero and not logged.
func play(t *testing.T, seed uint64, policies [toy.Players]toy.Policy, ticks, idle int) (log []byte, findings []lockstep.Finding, end toy.World) {
	s := toy.New(seed)
	var l lockstep.Log
	if err := l.Configure(make([]byte, 0, 1<<20), lockstep.Header{Game: 1, Seed: seed, Size: uint32(unsafe.Sizeof(s.World))}); err != nil {
		t.Fatal(err)
	}
	var w lockstep.Watch[toy.World, toy.Input]
	w.Configure(checks(), make([]lockstep.Finding, 0, 64))
	w.Reset(s.State())
	l.Keyframe(s.Tick, lockstep.Words(s.State()))
	noise := [toy.Players]rng.PCG32{rng.New(seed + 100), rng.New(seed + 200)}
	var buf []byte
	for range ticks {
		var in toy.Input
		rest := idle > 0 && int(s.Tick+1)%idle == 0
		if !rest {
			for i := range in {
				in[i] = toy.Think(s, i, policies[i], &noise[i])
			}
		}
		s.Step(&in)
		w.Observe(s.Tick, s.State(), &in)
		if !rest {
			l.Input(s.Tick, in.Append(buf[:0]))
		}
		if s.Tick%30 == 0 {
			l.Sum(s.Tick, lockstep.Sum(lockstep.Words(s.State())))
		}
		if s.Tick%900 == 0 {
			l.Keyframe(s.Tick, lockstep.Words(s.State()))
		}
		for _, f := range w.All() {
			l.Finding(f)
		}
		findings = append(findings, w.All()...)
		w.Clear()
	}
	if l.Lost() != 0 || w.Lost() != 0 {
		t.Fatalf("lost %d records and %d findings", l.Lost(), w.Lost())
	}
	return l.Bytes(), findings, s.World
}

// count returns how many findings of check each player has.
func count(findings []lockstep.Finding, check uint16) (n [toy.Players]int) {
	for _, f := range findings {
		if f.Check == check {
			n[f.Subject]++
		}
	}
	return n
}

// A logged game replays offline to the same states and the same findings as it had live, so
// the checks can run on a server or afterwards; and they tell the cheats from honest play.
func TestReplay(t *testing.T) {
	for _, tc := range []struct {
		name     string
		policies [toy.Players]toy.Policy
		idle     int
		snaps    [toy.Players]bool // Whether each player should have snap findings.
		tracks   [toy.Players]bool
	}{
		{"honest pair", [2]toy.Policy{toy.Honest, toy.Honest}, 0, [2]bool{}, [2]bool{}},
		{"aimbot", [2]toy.Policy{toy.Honest, toy.Aimbot}, 0, [2]bool{false, true}, [2]bool{}},
		{"wallhack", [2]toy.Policy{toy.Wallhack, toy.Honest}, 0, [2]bool{}, [2]bool{true, false}},
		{"watcher", [2]toy.Policy{toy.Watcher, toy.Honest}, 0, [2]bool{}, [2]bool{}},
		{"rests unlogged", [2]toy.Policy{toy.Aimbot, toy.Honest}, 7, [2]bool{true, false}, [2]bool{}},
	} {
		for _, seed := range []uint64{1, 2, 3} {
			log, live, end := play(t, seed, tc.policies, 3000, tc.idle)
			m := &toy.Sim{}
			var w lockstep.Watch[toy.World, toy.Input]
			w.Configure(checks(), make([]lockstep.Finding, 0, 4096))
			var transitions bytes.Buffer
			l, err := audit.LayoutOf(reflect.TypeFor[toy.World]())
			if err != nil {
				t.Fatal(err)
			}
			if err := audit.Replay(log, m, toy.Decode, &w, audit.Transitions[toy.World](&transitions, l)); err != nil {
				t.Fatalf("%s seed %d: %v", tc.name, seed, err)
			}
			if m.World != end {
				t.Errorf("%s seed %d: the replay ended in another state", tc.name, seed)
			}
			if !slices.Equal(w.All(), live) {
				t.Errorf("%s seed %d: %d findings offline, %d live", tc.name, seed, len(w.All()), len(live))
			}
			snaps, tracks := count(live, checkSnap), count(live, checkTrack)
			for i := range toy.Players {
				if snaps[i] > 0 != tc.snaps[i] || tracks[i] > 0 != tc.tracks[i] {
					t.Errorf("%s seed %d player %d: %d snap and %d tracking findings", tc.name, seed, i, snaps[i], tracks[i])
				}
				if n := strings.Count(transitions.String(), " Players["+string(rune('0'+i))+"].Score "); n != int(end.Players[i].Score) {
					t.Errorf("%s seed %d player %d: %d score changes logged, score %d", tc.name, seed, i, n, end.Players[i].Score)
				}
			}
			if n := len(slices.DeleteFunc(slices.Clone(live), func(f lockstep.Finding) bool { return f.Check >= checkBugs })); n != 0 {
				t.Errorf("%s seed %d: %d findings of bugs", tc.name, seed, n)
			}
		}
	}
}

// A log altered after the fact does not replay: one fire button flipped changes a shot count,
// which the next checksum of the log catches, and a later keyframe must hold the replayed state.
func TestReplayRefusesAlteredLog(t *testing.T) {
	log, _, _ := play(t, 1, [2]toy.Policy{toy.Honest, toy.Honest}, 1000, 0)
	for _, tc := range []struct {
		name  string
		alter func(log []byte)
		want  error
	}{
		{"as logged", func([]byte) {}, nil},
		{"a fire button flipped", func(log []byte) {
			var r lockstep.Reader
			r.Reset(log)
			for n := 0; ; {
				rec, ok, _ := r.Next()
				if !ok {
					return
				}
				if rec.Kind == lockstep.KindInput {
					if n++; n == 100 {
						rec.Data[2] ^= byte(toy.BtnFire) // Data aliases the log.
						return
					}
				}
			}
		}, inductance.ErrChecksum},
		{"a later keyframe's state altered", func(log []byte) {
			var r lockstep.Reader
			r.Reset(log)
			for n := 0; ; {
				rec, ok, _ := r.Next()
				if !ok {
					return
				}
				if rec.Kind == lockstep.KindKeyframe {
					if n++; n == 2 {
						rec.Data[len(rec.Data)-1] ^= 1 // Its checksum stays as logged.
						return
					}
				}
			}
		}, inductance.ErrChecksum},
		{"another state size", func(log []byte) { log[24]++ }, inductance.ErrVersion},
		{"cut short", nil, nil},
	} {
		altered := slices.Clone(log)
		if tc.alter == nil {
			altered = altered[:len(altered)-1] // Inside the last record.
			tc.want = inductance.ErrFormat
		} else {
			tc.alter(altered)
		}
		err := audit.Replay(altered, &toy.Sim{}, toy.Decode, nil, nil)
		if !errors.Is(err, tc.want) && !(tc.want == nil && err == nil) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}
