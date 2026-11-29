package applog

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Escape is s safe to print to a terminal: every control character, a byte
// that isn't UTF-8 and a bidirectional override is written as a Go escape
// (\x1b, ‮), and everything else is left as it was. Tab stays a tab.
//
// What a log holds is largely chosen by others: a request's path is decoded
// before it is logged, so %1b%5d52%3b... sent from the internet through
// Funnel reaches the access log and the daemon's own as a real escape
// sequence, which printed as it is could set the reader's clipboard, retitle
// their window or rewrite what the lines above say.
func Escape(s string) string {
	clean := true
	for i, r := range s {
		if unsafeRune(r) || (r == utf8.RuneError && isBadByte(s, i)) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == utf8.RuneError && isBadByte(s, i):
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case unsafeRune(r) && r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		case unsafeRune(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// unsafeRune is a rune a terminal acts on rather than shows: C0 and C1
// controls and DEL, and the bidirectional controls that reorder what follows
// them on the screen.
func unsafeRune(r rune) bool {
	switch {
	case r == '\t':
		return false
	case unicode.IsControl(r):
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
		return true
	}
	return false
}

// isBadByte reports whether the RuneError at s[i] stands for an invalid byte
// rather than a U+FFFD written as such.
func isBadByte(s string, i int) bool {
	_, size := utf8.DecodeRuneInString(s[i:])
	return size == 1
}
