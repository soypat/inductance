package synth

import (
	"strconv"
	"strings"

	"github.com/soypat/inductance"
)

// AppendScore appends the notes that text describes to dst and returns the extended slice. Text is pairs of a time in
// seconds and what then starts: one pitch, or some with commas between them, on the strings from 0 up.
//
//	0.00 B2,F#3,D4  0.82 C5  1.63
//
// A note lasts until the next time, and the last one until the time at the end, or until it dies away if there is none. Times
// count from from. The C of octave 4 is the one below the A of 440 Hz. All notes are of loudness 1.
//
// It returns inductance.ErrFormat, with the notes before the fault, if text is something else or goes back in time. It is
// for loading: times are not exact enough to go on for hours.
func AppendScore(dst []Note, rate uint32, from float64, text string) ([]Note, error) {
	last, chord := from, len(dst) // Where the notes begin that still have no length.
	for text = strings.TrimSpace(text); text != ""; {
		var word string
		word, text = cutWord(text)
		t, err := strconv.ParseFloat(word, 64)
		at := (from + t) * float64(rate)
		if err != nil || !(at >= 0 && at < 1<<32) || chord < len(dst) && from+t <= last {
			return dst, inductance.ErrFormat
		}
		for i := chord; i < len(dst); i++ {
			dst[i].Long = max(uint32(at)-dst[i].At, 1)
		}
		last, chord = from+t, len(dst)
		if text == "" {
			break
		}
		word, text = cutWord(text)
		for n := uint8(0); word != ""; n++ {
			var name string
			name, word, _ = strings.Cut(word, ",")
			pitch, ok := ParsePitch(name)
			if !ok || n == 255 {
				return dst[:chord], inductance.ErrFormat
			}
			dst = append(dst, Note{At: uint32(at), Pitch: pitch, Loud: 1, String: n})
		}
	}
	return dst, nil
}

func cutWord(s string) (word, rest string) {
	if i := strings.IndexAny(s, " \t\n"); i >= 0 {
		return s[:i], strings.TrimLeft(s[i:], " \t\n")
	}
	return s, ""
}

// ParsePitch returns the pitch of a name such as F#4 or Bb2, from octave 0 to 9.
func ParsePitch(name string) (pitch float32, ok bool) {
	const scale = "C.D.EF.G.A.B"
	if len(name) < 2 || len(name) > 3 || name[0] == '.' {
		return 0, false
	}
	half := strings.IndexByte(scale, name[0])
	octave := int(name[len(name)-1]) - '0'
	if half < 0 || octave < 0 || octave > 9 {
		return 0, false
	}
	if len(name) == 3 {
		switch name[1] {
		case '#':
			half++
		case 'b':
			half--
		default:
			return 0, false
		}
	}
	return float32(half + 12*octave - 57), true
}
