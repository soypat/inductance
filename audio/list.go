package audio

// List collects the commands of one frame, 36 bytes each. Its memory is owned by the caller and
// given with Reset; the list never grows. When full, it drops commands and counts them.
type List struct {
	cmds    []Cmd
	dropped int
}

// Reset makes the list use buf, holding up to cap(buf) commands, and empties it. The caller
// owns buf and must not use it until another replaces it. A nil buf keeps the current buffer.
func (l *List) Reset(buf []Cmd) {
	if buf != nil {
		l.cmds = buf[:0:cap(buf)]
	}
	l.cmds = l.cmds[:0]
	l.dropped = 0
}

// Add appends any command, for the fields the other methods do not cover.
func (l *List) Add(c Cmd) {
	if len(l.cmds) == cap(l.cmds) {
		l.dropped++
		return
	}
	l.cmds = append(l.cmds, c)
}

// Play plays s once.
func (l *List) Play(s SoundID, bus Bus, priority uint8, p Params) {
	l.Add(Cmd{Op: OpPlay, Sound: s, Bus: bus, Priority: priority, Params: p})
}

// Loop keeps s repeating as voice k. Call it every frame while s should be heard, and with a
// Gain of 0 or [List.Stop] when it should not.
func (l *List) Loop(k Key, s SoundID, bus Bus, priority uint8, p Params) {
	l.Add(Cmd{Op: OpLoop, Key: k, Sound: s, Bus: bus, Priority: priority, FadeMs: SmoothMs, Params: p})
}

// Set moves voice k to p, if it still plays.
func (l *List) Set(k Key, p Params) { l.Add(Cmd{Op: OpSet, Key: k, FadeMs: SmoothMs, Params: p}) }

// Stop fades voice k out over fadeMs and ends it.
func (l *List) Stop(k Key, fadeMs uint16) { l.Add(Cmd{Op: OpStop, Key: k, FadeMs: fadeMs}) }

// StopAll fades every voice out over fadeMs and ends it.
func (l *List) StopAll(fadeMs uint16) { l.Add(Cmd{Op: OpStopAll, FadeMs: fadeMs}) }

// SetBus sets the gain of bus b.
func (l *List) SetBus(b Bus, gain float32) {
	l.Add(Cmd{Op: OpBus, Bus: b, FadeMs: SmoothMs, Params: Params{Gain: gain}})
}

// SetLowPass dulls bus b above hz, as [OpLowPass] says. Send it each frame while it lasts, and 0
// when it should end, as [List.SetBus].
func (l *List) SetLowPass(b Bus, hz float32) {
	l.Add(Cmd{Op: OpLowPass, Bus: b, FadeMs: SmoothMs, Cutoff: hz})
}

// SetRoom sets the room around the listener, as [OpRoom] says. The change takes fadeMs.
func (l *List) SetRoom(b Bus, decayMs, onsetMs uint16, cutoff float32, fadeMs uint16) {
	l.Add(Cmd{Op: OpRoom, Bus: b, FadeMs: fadeMs, Cutoff: cutoff, DecayMs: decayMs, OnsetMs: onsetMs})
}

// Flush submits the commands to p. Those p did not take stay, in order, for the next Flush.
func (l *List) Flush(p Player) {
	if len(l.cmds) == 0 {
		return
	}
	n := p.Submit(l.cmds)
	l.cmds = l.cmds[:copy(l.cmds, l.cmds[n:])]
}

// Cmds returns the commands in the list, valid until it is next modified.
func (l *List) Cmds() []Cmd { return l.cmds }

// Dropped returns how many commands did not fit since the last Reset.
func (l *List) Dropped() int { return l.dropped }
