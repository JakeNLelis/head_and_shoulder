// Package generic implements tier-2 watching for CLI coding agents that have
// no structured session log parser. It captures and sanitizes PTY output,
// watches project file changes, and estimates coarse agent state from output
// idle time only.
package generic

import (
	"strings"
	"unicode/utf8"
)

// StripANSI removes terminal escape sequences (CSI, OSC, DCS/APC/PM/SOS,
// 2-byte ESC, and 8-bit C1 control introducers) and non-printable control
// characters from s. It normalizes CRLF to LF and applies bare CR carriage
// returns within each line so spinners/progress redraws do not leave garbled
// text. It never panics on malformed, truncated, or invalid UTF-8 input.
func StripANSI(s string) string {
	if s == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(s))
	var line []byte

	flushLine := func() {
		out.Write(line)
		line = line[:0]
	}

	i := 0
	n := len(s)
	for i < n {
		b := s[i]
		// 7-bit ESC sequence.
		if b == 0x1b {
			i = skipESC(s, i)
			continue
		}
		// 8-bit C1 control sequences encoded in UTF-8 (U+0080..U+009F -> 0xC2 0x80..0x9F).
		if b == 0xc2 && i+1 < n && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
			switch s[i+1] {
			case 0x9b: // CSI
				i = skipCSI(s, i+2)
			case 0x9d: // OSC
				i = skipOSC(s, i+2)
			case 0x90, 0x98, 0x9e, 0x9f: // DCS, SOS, PM, APC
				i = skipStringSeq(s, i+2)
			default:
				i += 2
			}
			continue
		}
		switch b {
		case '\n':
			flushLine()
			out.WriteByte('\n')
			i++
		case '\r':
			if i+1 < n && s[i+1] == '\n' {
				flushLine()
				out.WriteByte('\n')
				i += 2
			} else {
				// Bare CR resets the current line (spinner / progress redraw).
				line = line[:0]
				i++
			}
		case '\t':
			line = append(line, '\t')
			i++
		default:
			if b < 0x20 || b == 0x7f {
				i++
				continue
			}
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				i++
				continue
			}
			line = append(line, s[i:i+size]...)
			i += size
		}
	}
	flushLine()
	return out.String()
}

func skipESC(s string, i int) int {
	n := len(s)
	i++ // skip ESC
	if i >= n {
		return n
	}
	switch s[i] {
	case '[':
		return skipCSI(s, i+1)
	case ']':
		return skipOSC(s, i+1)
	case 'P', 'X', '^', '_':
		return skipStringSeq(s, i+1)
	case '(', ')', '*', '+', '-', '.', '/':
		// Character set designation: ESC ( B
		if i+2 <= n {
			return i + 2
		}
		return n
	default:
		// 2-byte ESC sequence (or malformed byte).
		return i + 1
	}
}

func skipCSI(s string, i int) int {
	n := len(s)
	for i < n {
		b := s[i]
		i++
		// CSI final byte is in 0x40..0x7E.
		if b >= 0x40 && b <= 0x7e {
			return i
		}
		// Abort safely on unexpected ESC so malformed CSI doesn't swallow text.
		if b == 0x1b {
			return i - 1
		}
	}
	return n
}

func skipOSC(s string, i int) int {
	n := len(s)
	for i < n {
		b := s[i]
		if b == 0x07 { // BEL
			return i + 1
		}
		if b == 0x1b && i+1 < n && s[i+1] == '\\' { // ST
			return i + 2
		}
		if b == 0xc2 && i+1 < n && s[i+1] == 0x9c { // 8-bit ST
			return i + 2
		}
		i++
	}
	return n
}

func skipStringSeq(s string, i int) int {
	n := len(s)
	for i < n {
		if s[i] == 0x1b && i+1 < n && s[i+1] == '\\' {
			return i + 2
		}
		if s[i] == 0xc2 && i+1 < n && s[i+1] == 0x9c {
			return i + 2
		}
		i++
	}
	return n
}
