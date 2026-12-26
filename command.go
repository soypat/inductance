package inductance

//go:generate stringer -type=CommandKind -linecomment -output=command_string.go

// Seat is a player's place in a game, 0 to 254: who gave a command, and whose control is whose.
type Seat uint8

// Host is the seat of the commands the host gives itself.
const Host Seat = 255

// CommandKind is what a command does. Kinds below CommandGame are the engine's, which only the
// host gives; a game numbers its own from CommandGame up. A kind the sim does not know does
// nothing.
type CommandKind uint16

const (
	CommandNone  CommandKind = iota // none
	CommandJoin                     // join
	CommandLeave                    // leave
	CommandBack                     // back
	CommandGame  CommandKind = 16   // game
)

// The engine's kinds:
//   - CommandNone is the zero command, and does nothing.
//   - CommandJoin: a new player takes seat Args[0]. Whatever the sim kept of whoever held it
//     before is forgotten.
//   - CommandLeave: seat Args[0] empties.
//   - CommandBack: the player who left seat Args[0] takes it again, and finds what the sim kept of
//     them. A reconnect is a Back; a new player is a Join. To a seat the sim never had a player in,
//     or has since forgotten, a Back is a Join: the host cannot always know what the sim kept. To
//     a seat still taken, it does nothing.
//
// A seat out of range does nothing. The sim checks From == Host where it applies an engine kind,
// as a log it replays does not pass through Commands.Push.

// Command is one discrete act given to the sim: an order, a purchase, a console edit, a join. It
// is 16 bytes and plain, so it sits in arrays, logs and messages as is. The tick it applies to is
// that of the input it travels in.
type Command struct {
	Kind    CommandKind
	From    Seat     // Who gave it. The host writes it: whatever a sender put there is overwritten.
	Options uint8    // Modifiers, as the kind defines: queue instead of replace, a mode.
	Args    [3]int32 // As the kind defines: fix.Q coordinates, a handle's index and generation, values.
}

// Commands collects commands in a buffer the caller owns: those the host gathers for the next
// tick, or those a phase of the sim gives. Push order is kept, and is the order the sim applies
// them in. The zero value holds nothing and refuses every command.
type Commands struct {
	buf     []Command
	lost    int // Refused because the buffer was full.
	refused int // Refused because their sender may not give their kind.
}

// Reset empties c into buf[:0], which the caller owns, and zeroes the counters.
func (c *Commands) Reset(buf []Command) { *c = Commands{buf: buf[:0]} }

// Push adds x as given by seat from, which overwrites x.From: the host names the sender, never the
// sender itself. It returns false and counts x if from is not the Host and x is of an engine kind,
// or if the buffer is full.
func (c *Commands) Push(from Seat, x Command) bool {
	if x.Kind < CommandGame && from != Host {
		c.refused++
		return false
	}
	if len(c.buf) == cap(c.buf) {
		c.lost++
		return false
	}
	x.From = from
	c.buf = append(c.buf, x)
	return true
}

// All returns the commands held, in push order. It aliases the buffer until the next Clear.
func (c *Commands) All() []Command { return c.buf }

// Clear empties the buffer and keeps the counters.
func (c *Commands) Clear() { c.buf = c.buf[:0] }

// Lost returns how many commands were refused because the buffer was full.
func (c *Commands) Lost() int { return c.lost }

// Refused returns how many commands were refused because their sender may not give their kind.
func (c *Commands) Refused() int { return c.refused }
