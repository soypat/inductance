//go:build !fixcheck

package fix

// checked enables overflow and argument checks. The compiler removes every check when false.
const checked = false
