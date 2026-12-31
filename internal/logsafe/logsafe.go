// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package logsafe turns the output of untrusted programs into lines that are
// safe to show in a terminal and to save.
package logsafe

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// MaxLine is the longest line in bytes. Longer lines are cut into several.
const MaxLine = 16 << 10

// Splitter cuts a stream into lines. A progress bar that rewrites its line
// becomes one line with its last state.
type Splitter struct {
	line     []byte
	returned bool // The last byte was a carriage return.
	secrets  *Secrets
	emit     func(string)
}

// NewSplitter calls emit with every cleaned line, without the known secrets.
func NewSplitter(secrets *Secrets, emit func(string)) *Splitter {
	return &Splitter{secrets: secrets, emit: emit}
}

func (s *Splitter) Write(data []byte) (int, error) {
	whole := len(data)
	for len(data) > 0 {
		// Most of the output is ordinary text, which is added in one piece.
		if n := ordinary(data[:min(len(data), MaxLine-1-len(s.line))]); n > 0 && !s.returned {
			s.line = append(s.line, data[:n]...)
			data = data[n:]
			continue
		}
		b := data[0]
		data = data[1:]
		if s.returned && b != '\n' && b != '\r' {
			s.line = s.line[:0]
		}
		s.returned = b == '\r'
		switch b {
		case '\r':
		case '\n':
			s.flush(len(s.line))
		default:
			s.line = append(s.line, b)
			if len(s.line) >= MaxLine {
				at := wholeRunes(s.line)
				if before := s.secrets.cut(s.line, at); before > 0 {
					at = before
				}
				s.flush(at)
			}
		}
	}
	return whole, nil
}

// ordinary counts the bytes before the next line break or carriage return.
func ordinary(data []byte) int {
	if at := bytes.IndexByte(data, '\n'); at >= 0 {
		data = data[:at]
	}
	if at := bytes.IndexByte(data, '\r'); at >= 0 {
		return at
	}
	return len(data)
}

// Close emits a last line that had no line break.
func (s *Splitter) Close() error {
	if len(s.line) > 0 {
		s.flush(len(s.line))
	}
	return nil
}

func (s *Splitter) flush(n int) {
	s.emit(s.secrets.Hide(Clean(string(s.line[:n]))))
	s.line = append(s.line[:0], s.line[n:]...)
}

// wholeRunes returns how much of a line can be cut off without splitting a
// character.
func wholeRunes(line []byte) int {
	for i := 1; i <= utf8.UTFMax && i < len(line); i++ {
		if at := len(line) - i; utf8.RuneStart(line[at]) {
			if !utf8.FullRune(line[at:]) {
				return at
			}
			break
		}
	}
	return len(line)
}

const escape = '\x1b'

// Clean keeps text, tabs and colors. It removes every other control code, such
// as the ones that move the cursor, change the window title or fill the
// clipboard, and characters that reorder the text around them.
func Clean(line string) string {
	if isPlain(line) {
		return line
	}
	var out strings.Builder
	colored := false
	for i := 0; i < len(line); {
		r, size := utf8.DecodeRuneInString(line[i:])
		switch {
		case r == escape:
			length, color := sequence(line[i:])
			if color {
				out.WriteString(line[i : i+length])
				colored = true
			}
			i += length
			continue
		case r == '\t':
			out.WriteByte('\t')
		case r == utf8.RuneError && size <= 1:
			out.WriteRune(utf8.RuneError)
		case r < ' ', r >= 0x7f && r < 0xa0:
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x2028, r == 0x2029:
		default:
			out.WriteRune(r)
		}
		i += size
	}
	if colored {
		out.WriteString("\x1b[0m")
	}
	return out.String()
}

// isPlain reports whether a line has only printable ASCII characters and tabs, so
// that nothing in it can need a change. This is true for most lines.
func isPlain(line string) bool {
	for i := range len(line) {
		if b := line[i]; (b < ' ' || b > '~') && b != '\t' {
			return false
		}
	}
	return true
}

// Plain removes the colors from a cleaned line.
func Plain(line string) string {
	if !strings.ContainsRune(line, escape) {
		return line
	}
	var out strings.Builder
	for i := 0; i < len(line); {
		if line[i] == escape {
			length, _ := sequence(line[i:])
			i += length
			continue
		}
		out.WriteByte(line[i])
		i++
	}
	return out.String()
}

// sequence measures the control sequence at the start of the text and reports
// whether it only sets colors.
func sequence(text string) (length int, color bool) {
	if len(text) < 2 {
		return len(text), false
	}
	switch text[1] {
	case '[':
		for i := 2; i < len(text); i++ {
			switch b := text[i]; {
			case b >= 0x40 && b <= 0x7e:
				return i + 1, b == 'm' && onlyDigits(text[2:i])
			case b < 0x20 || b > 0x3f:
				return i, false
			}
		}
		return len(text), false
	case ']', 'P', 'X', '^', '_': // These carry text up to a terminator.
		for i := 2; i < len(text); i++ {
			if text[i] == '\a' {
				return i + 1, false
			}
			if text[i] == escape {
				if i+1 < len(text) && text[i+1] == '\\' {
					return i + 2, false
				}
				return i, false
			}
		}
		return len(text), false
	}
	for i := 1; i < len(text); i++ {
		if text[i] < 0x20 || text[i] > 0x2f {
			if text[i] >= 0x30 && text[i] <= 0x7e {
				return i + 1, false
			}
			return i, false
		}
	}
	return len(text), false
}

func onlyDigits(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool { return (r < '0' || r > '9') && r != ';' && r != ':' })
}
