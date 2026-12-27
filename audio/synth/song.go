package synth

import (
	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio"
)

// Track is what one voice plays.
type Track struct {
	Voice Voice
	Notes []Note // In the order in which they start.
	Dry   bool   // The song's effect leaves it out.

	next int
}

// SongConfig describes a [Song].
type SongConfig struct {
	Rate   uint32
	Frames uint32  // Length.
	Fade   uint32  // Frames at the end in which it fades out.
	Gain   float32 // Of the whole. What then lies outside [-1, 1] is cut off by who plays it, so leave room.
	Effect Effect  // Or nil. It is lent to the song.
	Tracks []Track // Lent to the song with their voices, which must not be shared, and notes, which are only read.
}

// blockLen is how many frames ReadPCM makes at a time.
const blockLen = 128

// Song is a stereo audio.Source that plays notes as it is read, be it by a player or into memory. It has no view, so a player plays it on one voice at a time.
type Song struct {
	cfg     SongConfig
	pos     uint32 // Next frame to make.
	refused uint32

	left, right [blockLen]float32
	mixed       [2 * blockLen]float32
}

var _ audio.Source = (*Song)(nil)

// Configure sets what is played. It returns inductance.ErrFormat if the notes of a track are out of order.
func (s *Song) Configure(cfg SongConfig) error {
	if cfg.Rate == 0 || cfg.Frames == 0 || cfg.Fade > cfg.Frames || cfg.Gain != cfg.Gain {
		return inductance.ErrConfig
	}
	for i := range cfg.Tracks {
		t := &cfg.Tracks[i]
		if t.Voice == nil {
			return inductance.ErrConfig
		}
		for j := 1; j < len(t.Notes); j++ {
			if t.Notes[j].At < t.Notes[j-1].At {
				return inductance.ErrFormat
			}
		}
	}
	s.cfg = cfg
	s.Rewind()
	return nil
}

// Refused returns how many notes the voices could not play since the song began. It is 0 unless the song is written wrong.
func (s *Song) Refused() uint32 { return s.refused }

// Rewind starts the song over.
func (s *Song) Rewind() {
	s.pos, s.refused = 0, 0
	for i := range s.cfg.Tracks {
		s.cfg.Tracks[i].next = 0
		s.cfg.Tracks[i].Voice.Reset()
	}
	if s.cfg.Effect != nil {
		s.cfg.Effect.Reset()
	}
}

// Read makes the next frames, as many as fit in left and right, which are equally long and the caller's. It returns how
// many: less only at the end of the song, and 0 from then on until Rewind.
func (s *Song) Read(left, right []float32) (n int) {
	right = right[:len(left)]
	for n < len(left) && s.pos < s.cfg.Frames {
		n += s.block(left[n:], right[n:])
	}
	return n
}

// Format implements audio.Source.
func (s *Song) Format() audio.Format {
	return audio.Format{Rate: s.cfg.Rate, Frames: s.cfg.Frames, Channels: 2}
}

// View implements audio.Source: there is none.
func (s *Song) View() ([]byte, bool) { return nil, false }

// ReadPCM implements audio.Source: it is Read, with samples of 16 bits. It rewinds if off is 0, and goes nowhere else.
func (s *Song) ReadPCM(dst []byte, off uint32) (n int, err error) {
	if off != s.pos {
		if off != 0 {
			return 0, inductance.ErrBound
		}
		s.Rewind()
	}
	const frame = 4
	for len(dst)-n >= frame {
		fits := min((len(dst)-n)/frame, blockLen)
		k := s.Read(s.left[:fits], s.right[:fits])
		if k == 0 {
			break
		}
		for i := range k {
			s.mixed[2*i], s.mixed[2*i+1] = s.left[i], s.right[i]
		}
		n = len(audio.AppendPCM(dst[:n], s.mixed[:2*k]))
	}
	return n, nil
}

// block makes the next frames up to the next note, at most as many as fit in l and r, and returns how many.
func (s *Song) block(l, r []float32) int {
	n := min(uint64(len(l)), uint64(s.cfg.Frames-s.pos))
	for i := range s.cfg.Tracks {
		t := &s.cfg.Tracks[i]
		for t.next < len(t.Notes) && t.Notes[t.next].At <= s.pos {
			if t.Voice.Play(t.Notes[t.next]) != nil {
				s.refused++
			}
			t.next++
		}
		if t.next < len(t.Notes) {
			n = min(n, uint64(t.Notes[t.next].At-s.pos))
		}
	}
	l, r = l[:n], r[:n]
	clear(l)
	clear(r)
	s.add(l, r, false)
	if s.cfg.Effect != nil {
		s.cfg.Effect.Run(l, r)
	}
	s.add(l, r, true)
	for i := range l {
		gain := s.cfg.Gain
		if left := s.cfg.Frames - 1 - s.pos - uint32(i); left < s.cfg.Fade {
			gain *= float32(left) / float32(s.cfg.Fade)
		}
		l[i] *= gain
		r[i] *= gain
	}
	s.pos += uint32(n)
	return int(n)
}

func (s *Song) add(l, r []float32, dry bool) {
	for i := range s.cfg.Tracks {
		if s.cfg.Tracks[i].Dry == dry {
			s.cfg.Tracks[i].Voice.AddTo(l, r)
		}
	}
}
