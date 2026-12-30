// Package audio is the backend-neutral vocabulary of sound. A game's view collects a frame's
// commands in a [List] and submits them to a [Player], as it hands a render.DrawList to a
// rendering backend. Who mixes is the player's business: audio/mix does it in Go for any device,
// and the bindings module has a player that leaves it to the browser.
//
// Sound belongs to the view: nothing here is deterministic across players, and the sim never
// hears of it (DESIGN.md, section 5.1).
//
// # Memory
//
// Whoever makes a buffer owns it, and lends it as follows:
//   - The buffer of a [List] is the caller's, lent until Reset replaces it. Submit copies commands.
//   - A [Source], with the samples behind it, is the caller's, lent to a player by Load. Neither
//     modify nor reuse them until something else is loaded in the slot and then Loading returns
//     false, or the player is configured again. Stopping alone does not end the loan: Start may
//     play them.
//   - The ring of a [Stream] is lent until the stream is configured again. Only the stream
//     touches it.
//   - What a player allocates in its Configure is its own, and no method returns any of it.
package audio

//go:generate stringer -type=Op,State -linecomment -output=audio_string.go

// SoundID indexes a player's table of sounds. The game assigns them.
type SoundID uint16

// Key names a playing voice so that later commands can reach it. The game picks it, for example
// from an entity's slot, so no handle has to come back from the player. 0 is fire and forget.
type Key uint32

// Bus groups voices under one volume: effects, music, UI. The game assigns them, below [MaxBuses].
type Bus uint8

// MaxBuses is the number of buses of every player. Their gains start at 1.
const MaxBuses = 8

// Op is what a [Cmd] does.
type Op uint8

const (
	_ Op = iota
	// OpPlay starts a voice that plays its sound once. If Key is not 0 and names a voice, that
	// one gives way. FadeMs fades the start in; 0 keeps the attack as recorded.
	OpPlay // play
	// OpLoop keeps the voice Key names repeating its sound, and starts it if it is not playing
	// and Gain is not 0. Send it every frame: a loop that lost its voice, or was asked for while
	// the output was not running, then comes back by itself.
	OpLoop // loop
	// OpSet moves the voice Key names to new Params. It does nothing if none does.
	OpSet // set
	// OpStop fades out and ends the voice Key names.
	OpStop // stop
	// OpStopAll fades out and ends every voice.
	OpStopAll // stop all
	// OpBus sets the gain of Bus.
	OpBus // bus
	// OpLowPass dulls Bus: what lies above Cutoff hertz fades, by 12 dB an octave, as the high
	// notes fade first for tired ears or through a wall. The cutoff glides there over FadeMs, in
	// equal steps of pitch. A Cutoff of 0, or MaxCutoff and above, lets all through again. Other
	// buses stay clear.
	OpLowPass // low pass
	// OpRoom sets the room around the listener, which answers each voice as its Params.Room says. What comes back fades by 60 dB over
	// DecayMs, twice as fast at Cutoff, and faster above, as high notes go first; a Cutoff of 0 is for none. The first of it is
	// heard 10 ms after OnsetMs, and it takes 50 ms more to be as dense as noise: so a room of less than 0.3 s lasts longer than asked. It is on Bus, with the gain and the cutoff of that, whatever bus the voices are on. The room changes over
	// FadeMs, and what still sounds goes on in the new one. A DecayMs of 0 is no room: nothing more goes into it. A player that has none
	// ignores this.
	OpRoom // room
)

// Limits of [Params]. Players clamp what lies outside.
const (
	MaxGain = 4
	MinRate = 1.0 / 16
	MaxRate = 16
)

// Limits of Cmd.Cutoff, in hertz. A player lifts a lower cutoff to MinCutoff, and lets all
// through from MaxCutoff, or from 0.45 of its output's rate if that is lower.
const (
	MinCutoff = 20
	MaxCutoff = 20000
)

// Limits of Cmd.DecayMs, but for 0, and of Cmd.OnsetMs. Players clamp what lies outside.
const (
	MinDecayMs = 50
	MaxDecayMs = 5000
	MaxOnsetMs = 60
)

// SmoothMs is the FadeMs that [List.Loop] and [List.Set] use. It spans a few video frames, so a
// value sent once a frame is heard as a smooth change.
const SmoothMs = 40

// Params is how a voice sounds. They are floats, as all of the view's numbers; the Go mixer
// converts them to integers once per command and uses no floats per sample.
type Params struct {
	Gain float32 // 0 is silent, 1 as recorded.
	// Pan goes from -1 for left to 1 for right, at equal power: a mono sound in the middle
	// plays on each side at 0.71 of its level. For a stereo sound it is a balance.
	Pan  float32
	Rate float32 // Speed and pitch: 1 is as recorded. The zero value is not useful: set it.
	// Room is how loud the room answers, see [OpRoom]: at 1 all that comes back has the energy of the sound as recorded. It is apart from
	// Gain, as what comes back is as loud far from a sound as near it.
	Room float32
}

// Clamp returns p within the limits, or false if a field is not a number.
func (p Params) Clamp() (Params, bool) {
	if p.Gain != p.Gain || p.Pan != p.Pan || p.Rate != p.Rate || p.Room != p.Room {
		return Params{}, false
	}
	return Params{
		Gain: min(max(p.Gain, 0), MaxGain),
		Pan:  min(max(p.Pan, -1), 1),
		Rate: min(max(p.Rate, MinRate), MaxRate),
		Room: min(max(p.Room, 0), MaxGain),
	}, true
}

// Cmd is one command, 36 bytes without pointers. Which fields matter depends on Op.
type Cmd struct {
	Op       Op
	Bus      Bus
	Priority uint8 // When voices run out, the lowest gives way.
	_        uint8
	Sound    SoundID
	FadeMs   uint16 // Time to reach Params, or silence. 0 is as fast as it goes without a click.
	Key      Key
	Params
	Cutoff  float32 // Of OpLowPass and OpRoom, in hertz.
	DecayMs uint16  // Of OpRoom, from MinDecayMs to MaxDecayMs, or 0,
	OnsetMs uint16  // and up to MaxOnsetMs.
}

// State is what a player's output is doing.
type State uint8

const (
	// StateStopped is before Start and after Stop.
	StateStopped State = iota // stopped
	// StateStarting is until the output runs. Browsers stay here until the user clicks or types.
	StateStarting // starting
	StateRunning  // running
	// StateFailed lasts until Stop.
	StateFailed // failed
)

// Stats counts what a player did since Start.
type Stats struct {
	Voices  int    // Playing now.
	Stolen  uint32 // Voices cut short to make room.
	Refused uint32 // Sounds not played because every voice had a higher priority.
	Starved uint32 // Times a source had no samples ready, or failed. The voice was silent meanwhile.
	Clipped uint32 // Frames the limiter had to bend. Always 0 where the player cannot tell.
}

// Player plays sounds. A game holds one and does not know who mixes. One goroutine calls it.
// No method blocks: what takes time is started and then finished by Poll, so a blocking wrapper
// is a loop over Poll with a backoff.
type Player interface {
	// Load puts src in slot id, also while sounds play. Commands submitted later play src; the
	// voices that play what was there end, and a loop starts again with src at its next OpLoop.
	// A nil src empties the slot. It returns inductance.ErrBusy, and changes nothing, if too
	// many loads are unfinished: try again next frame. If the output is not running they may
	// not finish until it does, so load what a game needs from the start before Start.
	//
	// The player may keep src and read its samples until the slot is loaded again, or the
	// player configured: they must not change until then. See Loading.
	Load(id SoundID, src Source) error
	// Loading reports whether any Load is unfinished. While it is, the player may still read
	// the sources that were replaced. Once it returns false, they are the caller's again.
	Loading() bool
	// Start opens the output and returns at once. Poll reports when it runs.
	Start() error
	// Poll advances pending work and returns the output's state. Call it every frame. The error
	// says why the output failed.
	Poll() (State, error)
	// Submit copies cmds in order and returns how many it took, which may be fewer than all.
	// While the output is not running it takes all of them, remembers the gains and cutoffs of
	// the buses and the room, and discards the rest, so that nothing piles up to be heard later. See
	// [List.Flush].
	Submit(cmds []Cmd) int
	// Stop silences and closes the output. Loaded sounds, the gains and cutoffs of the buses
	// and the room stay.
	Stop() error
	// Stats returns the counters, for an overlay.
	Stats() Stats
}
