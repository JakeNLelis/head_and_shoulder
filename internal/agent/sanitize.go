package agent

import (
	"strings"
	"unicode/utf8"
)

// StripANSI removes ANSI/VT100 escape sequences (CSI, OSC, DCS/APC/PM/SOS,
// and two-byte ESC sequences) and unsafe control characters safely, never
// panicking on malformed or truncated escapes.
func StripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == 0x1b { // ESC
			if i+1 >= n {
				break
			}
			next := s[i+1]
			switch next {
			case '[': // CSI: ESC [ params intermediates final (0x40..0x7e)
				i += 2
				for i < n && (s[i] < 0x40 || s[i] > 0x7e) {
					i++
				}
				if i < n {
					i++
				}
			case ']': // OSC: terminated by BEL (0x07) or ST (ESC \)
				i += 2
				for i < n {
					if s[i] == 0x07 {
						i++
						break
					}
					if s[i] == 0x1b && i+1 < n && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
			case 'P', 'X', '^', '_': // DCS, SOS, PM, APC terminated by ST
				i += 2
				for i < n {
					if s[i] == 0x1b && i+1 < n && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
			case '(', ')', '*', '+': // charset designator (3 bytes)
				i += 3
			default: // 2-byte escape sequence
				i += 2
			}
			continue
		}
		if c == '\n' || c == '\t' || c == '\r' {
			b.WriteByte(c)
			i++
			continue
		}
		if c < 0x20 || c == 0x7f {
			i++
			continue
		}
		if c < utf8.RuneSelf {
			b.WriteByte(c)
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && sz == 1 {
			i++
			continue
		}
		b.WriteRune(r)
		i += sz
	}
	return b.String()
}
