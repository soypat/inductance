// Package fix implements the fixed-point numbers of the deterministic simulation.
//
// Every operation is defined on integers only, so results are bit-identical on every
// architecture, under gc and TinyGo, and across the peers of a lockstep game. Floats appear only
// at the view boundary ([Q.Float32]); decimal data enters through [Parse].
//
// Rounding is to nearest with ties away from zero, so results are mirror symmetric:
// (-a).Mul(b) == -(a.Mul(b)). Mirrored maps then play out identically for both sides.
//
// Overflow wraps silently, as Go integer arithmetic does. Build with -tags fixcheck to make every
// method and function of this package panic on overflow and on invalid arguments instead. The
// operators + and - on [Q] cannot be checked.
package fix

import "math"

//go:generate go run gentables.go
//go:generate stringer -type=Error -linecomment -output=error_string.go

// Q is a signed fixed-point number with 16 fractional bits: range [-32768, 32768), step 1/65536.
// The operators + - < == work natively; multiply and divide with [Q.Mul] and [Q.Div].
type Q int32

const (
	FracBits   = 16            // Fractional bits of Q.
	One      Q = 1 << FracBits // 1.0
	Half     Q = One / 2       // 0.5
	Max      Q = math.MaxInt32 // Largest Q, 32767.99998.
	Min      Q = math.MinInt32 // Smallest Q, -32768.
)

// Int returns i as a Q. i must lie in [-32768, 32767].
func Int(i int) Q {
	if checked && (i < -1<<15 || i >= 1<<15) {
		panic(overflow)
	}
	return Q(i) << FracBits
}

// Ratio returns num/den rounded to nearest. den must not be zero. Use it for constants that
// are not exact in binary, as in Ratio(1, 3).
func Ratio(num, den int32) Q {
	return narrow(divRound(int64(num)<<FracBits, int64(den)))
}

// Mul returns a*b rounded to nearest.
func (a Q) Mul(b Q) Q {
	return narrow(shiftRound(int64(a)*int64(b), FracBits))
}

// Div returns a/b rounded to nearest. b must not be zero: like integer division, Div panics on
// a zero divisor whatever the build tags.
func (a Q) Div(b Q) Q {
	return narrow(divRound(int64(a)<<FracBits, int64(b)))
}

// Abs returns the absolute value of a. Abs(Min) overflows.
func (a Q) Abs() Q {
	if a >= 0 {
		return a
	}
	if checked && a == Min {
		panic(overflow)
	}
	return -a
}

// Floor returns the largest integer not greater than a.
func (a Q) Floor() int { return int(a >> FracBits) }

// Round returns the integer nearest to a, ties away from zero.
func (a Q) Round() int { return int(shiftRound(int64(a), FracBits)) }

// Float32 returns a as a float32, for the view. Never feed the result back into the simulation.
func (a Q) Float32() float32 { return float32(a) * (1.0 / float32(One)) }

// Wide is a signed fixed-point number with 32 fractional bits: the exact product of two Q.
// Accumulate products in Wide and compare squared lengths without rounding. Its + and - wrap.
type Wide int64

// MulWide returns the exact product a*b.
func (a Q) MulWide(b Q) Wide { return Wide(int64(a) * int64(b)) }

// Wide returns a as a Wide, exactly.
func (a Q) Wide() Wide { return Wide(int64(a) << FracBits) }

// Q returns w rounded to the nearest Q.
func (w Wide) Q() Q { return narrow(shiftRound(int64(w), FracBits)) }

// Sqrt returns the square root of w rounded to the nearest Q. w must not be negative: a
// negative w returns 0.
func (w Wide) Sqrt() Q {
	if w < 0 {
		if checked {
			panic(negativeSqrt)
		}
		return 0
	}
	r, rem := isqrt(uint64(w))
	if rem > r { // n lies above (r+1/2)², which is never an integer: no ties.
		r++
	}
	return narrow(int64(r))
}

// Sqrt returns the square root of a rounded to nearest. a must not be negative: a negative a
// returns 0.
func (a Q) Sqrt() Q { return a.Wide().Sqrt() }

// Error is a parse error. It never allocates.
type Error uint8

const (
	_         Error = iota
	ErrSyntax       // fix: invalid syntax
	ErrRange        // fix: value out of range
)

func (e Error) Error() string { return e.String() }

const (
	overflow     = "fix: overflow"
	negativeSqrt = "fix: square root of negative number"
)

// narrow converts x to a Q, wrapping on overflow.
func narrow(x int64) Q {
	if checked && x != int64(int32(x)) {
		panic(overflow)
	}
	return Q(x)
}

// add returns a+b, wrapping on overflow.
func add(a, b Q) Q {
	s := a + b
	if checked && (s < a) != (b < 0) {
		panic(overflow)
	}
	return s
}

// sub returns a-b, wrapping on overflow.
func sub(a, b Q) Q {
	d := a - b
	if checked && (d > a) != (b < 0) {
		panic(overflow)
	}
	return d
}

// shiftRound returns x/2^n rounded to nearest, ties away from zero. x>>63 is -1 for negative x:
// subtracting it moves negative ties down, away from zero, without a branch.
func shiftRound(x int64, n uint) int64 {
	return (x + 1<<(n-1) + x>>63) >> n
}

// divRound returns n/d rounded to nearest, ties away from zero. d must not be zero.
func divRound(n, d int64) int64 {
	h := d / 2 // Half of |d|, rounded down, with the sign of n: Go division truncates toward zero.
	if h < 0 {
		h = -h
	}
	if n < 0 {
		h = -h
	}
	return (n + h) / d
}

// isqrt returns r, the largest integer with r² <= n, and the remainder n-r², bit by bit with no
// division, as cheap on a microcontroller as on a desktop.
func isqrt(n uint64) (r, rem uint64) {
	bit := uint64(1) << 62
	for bit > n {
		bit >>= 2
	}
	for bit != 0 {
		if n >= r+bit {
			n -= r + bit
			r = r>>1 + bit
		} else {
			r >>= 1
		}
		bit >>= 2
	}
	return r, n
}
