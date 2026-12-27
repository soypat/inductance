package instrument_test

import (
	"testing"

	"github.com/soypat/inductance"
	"github.com/soypat/inductance/audio/synth"
	"github.com/soypat/inductance/audio/synth/instrument"
)

const rate = 22050

func TestGuitarPlay(t *testing.T) {
	var g instrument.Guitar
	if err := g.Allocate(rate, instrument.Nylon()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		note synth.Note
		want error
	}{
		{"open", synth.Note{Pitch: -29, Loud: 1}, nil},
		{"highest string", synth.Note{Pitch: 12, Loud: 1, String: 5}, nil},
		{"below open", synth.Note{Pitch: -6, Loud: 1, String: 5}, inductance.ErrBound},
		{"no such string", synth.Note{Loud: 1, String: 6}, inductance.ErrBound},
		{"beyond the frets", synth.Note{Pitch: 60, Loud: 1, String: 5}, inductance.ErrBound},
	} {
		if err := g.Play(test.note); err != test.want {
			t.Errorf("%s: %v, want %v", test.name, err, test.want)
		}
	}
}

// A note silences the one before on its string, and no other. Pan leaves one side as it is.
func TestGuitarStrings(t *testing.T) {
	const long = rate // Read in all: whether something still sounds tells which note does.
	for _, test := range []struct {
		name   string
		second synth.Note
		sounds bool
	}{
		{"same string", synth.Note{Pitch: -10, Long: 10, Loud: 1, String: 3}, false},
		{"another", synth.Note{Pitch: -10, Long: 10, Loud: 1, String: 4}, true},
		{"refused", synth.Note{Pitch: -20, Long: 10, Loud: 1, String: 3}, true},
	} {
		cfg := instrument.Nylon()
		cfg.Pan = -1
		var g instrument.Guitar
		if err := g.Allocate(rate, cfg); err != nil {
			t.Fatal(err)
		}
		l, r := make([]float32, rate/10), make([]float32, rate/10)
		g.Play(synth.Note{Pitch: -12, Long: long, Loud: 1, String: 3})
		g.AddTo(l, r)
		if l[500] == 0 || r[500] != 0 {
			t.Errorf("%s: %v on the left, %v on the right", test.name, l[500], r[500])
		}
		g.Play(test.second)
		if got := g.AddTo(l, r); got != test.sounds {
			t.Errorf("%s: sounds %v, want %v", test.name, got, test.sounds)
		}
		g.Reset()
		if clear(l); g.AddTo(l, r) || l[0] != 0 {
			t.Errorf("%s: sounds after Reset", test.name)
		}
	}
}

func TestGuitarConfig(t *testing.T) {
	small := instrument.Nylon()
	for _, test := range []struct {
		name string
		edit func(*instrument.GuitarConfig)
		buf  int // Less than needed.
		want error
	}{
		{"good", func(*instrument.GuitarConfig) {}, 0, nil},
		{"small buffer", func(*instrument.GuitarConfig) {}, 1, inductance.ErrCapacity},
		{"no strings", func(c *instrument.GuitarConfig) { c.Open = nil }, 0, inductance.ErrConfig},
		{"harp", func(c *instrument.GuitarConfig) { c.Open = make([]float32, 9) }, 0, inductance.ErrConfig},
		{"pan", func(c *instrument.GuitarConfig) { c.Pan = 2 }, 0, inductance.ErrConfig},
	} {
		cfg := small
		test.edit(&cfg)
		if err := new(instrument.Guitar).Configure(rate, cfg, make([]float32, cfg.Size(rate)-test.buf*min(cfg.Size(rate), 1))); err != test.want {
			t.Errorf("%s: %v, want %v", test.name, err, test.want)
		}
	}
}
