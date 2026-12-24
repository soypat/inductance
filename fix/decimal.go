package fix

// Parse returns the Q nearest to the decimal number in b, ties away from zero. b must match
// [+-]?[0-9]+(\.[0-9]+)? exactly; digits past the 17th after the point never change the result.
// Parse returns ErrSyntax for any other input and ErrRange when the value does not fit a Q.
// It never allocates.
func Parse(b []byte) (Q, error) {
	i := 0
	neg := false
	if i < len(b) && (b[i] == '+' || b[i] == '-') {
		neg = b[i] == '-'
		i++
	}
	start := i
	var ip uint64 // Integer part, saturated just past the range of Q.
	for ; i < len(b) && isDigit(b[i]); i++ {
		if ip <= 1<<15 {
			ip = 10*ip + uint64(b[i]-'0')
		}
	}
	if i == start {
		return 0, ErrSyntax
	}
	var frac uint64 // The first 17 fractional digits: the fraction is frac/10^17.
	if i < len(b) {
		if b[i] != '.' {
			return 0, ErrSyntax
		}
		i++
		start = i
		scale := uint64(1e16)
		for ; i < len(b) && isDigit(b[i]); i++ {
			frac += uint64(b[i]-'0') * scale
			scale /= 10 // Zero past the 17th digit.
		}
		if i == start || i < len(b) {
			return 0, ErrSyntax
		}
	}
	// frac/10^17 × 2^16 = frac/(2×5^17). Rounding half up is exact with 17 digits: every halfway
	// point (2k+1)/2^17 has exactly 17 decimals, and later digits only add less than one unit of
	// frac, which cannot carry a remainder below the halfway point past it.
	const den = 2 * 762939453125
	f := frac / den
	if frac%den >= den/2 {
		f++
	}
	mag := ip<<FracBits + f
	limit := uint64(1<<31 - 1)
	if neg {
		limit++
	}
	if mag > limit {
		return 0, ErrRange
	}
	if neg {
		return Q(-int64(mag)), nil
	}
	return Q(mag), nil
}

// AppendFormat appends to dst the decimal with the fewest digits that parses back to a, and
// returns the extended buffer: One/10 formats as 0.1, not 0.100006103515625.
func (a Q) AppendFormat(dst []byte) []byte {
	mag := uint64(absU(a))
	if a < 0 {
		dst = append(dst, '-')
	}
	dst = appendUint(dst, mag>>FracBits, 1)
	f := mag & (1<<FracBits - 1)
	if f == 0 {
		return dst
	}
	// Five digits always suffice: their step, 1e-5, is less than one unit of Q, 1.53e-5, and the
	// tests format every fraction. So the loop stops at five without checking the fifth.
	const maxDigits = 5
	n, pow := 1, uint64(10)
	c := (f*pow + 1<<(FracBits-1)) >> FracBits                // f/2^16 rounded to n digits, half up.
	for n < maxDigits && (c<<(FracBits+1)+pow)/(2*pow) != f { // What Parse makes of 0.c: c×2^16/10^n half up.
		n, pow = n+1, pow*10
		c = (f*pow + 1<<(FracBits-1)) >> FracBits
	}
	dst = append(dst, '.')
	return appendUint(dst, c, n)
}

// String returns a formatted as by [Q.AppendFormat]. It allocates; use it for debugging.
func (a Q) String() string {
	var buf [24]byte
	return string(a.AppendFormat(buf[:0]))
}

// appendUint appends v in decimal, zero padded to at least n digits.
func appendUint(dst []byte, v uint64, n int) []byte {
	var buf [20]byte
	i := len(buf)
	for v != 0 || n > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
		n--
	}
	return append(dst, buf[i:]...)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
