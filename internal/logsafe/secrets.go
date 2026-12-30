// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package logsafe

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
)

const (
	hidden = "[hidden]"

	// MaxSecret is the longest value in bytes that is looked for in one piece. It
	// must be shorter than a line.
	MaxSecret = 4 << 10

	minStart = 12 // The start of a value at the end of a text is hidden from this length on.
)

// Secrets hides known values in text. It protects against accidents only, since
// a program can encode or split a value. A nil one hides nothing.
type Secrets struct {
	values []string
}

// NewSecrets makes a Secrets for some values. Each one is cleaned like the lines
// in which it is looked for.
func NewSecrets(values []string) *Secrets {
	s := &Secrets{}
	for _, value := range values {
		for value = Plain(Clean(value)); len(value) > MaxSecret; value = value[MaxSecret:] {
			s.values = append(s.values, value[:MaxSecret])
		}
		if value != "" {
			s.values = append(s.values, value)
		}
	}
	slices.Sort(s.values)
	s.values = slices.Compact(s.values)
	return s
}

// Hide replaces every known value. Values that overlap are replaced as one.
func (s *Secrets) Hide(text string) string {
	if s == nil {
		return text
	}
	type span struct{ from, to int }
	var found []span
	for _, value := range s.values {
		for at := 0; ; {
			next := strings.Index(text[at:], value)
			if next < 0 {
				break
			}
			found = append(found, span{at + next, at + next + len(value)})
			at += next + 1
		}
		// A text that was cut can end inside a value.
		for length := min(len(value)-1, len(text)); length >= minStart; length-- {
			if strings.HasSuffix(text, value[:length]) {
				found = append(found, span{len(text) - length, len(text)})
				break
			}
		}
	}
	if len(found) == 0 {
		return text
	}
	slices.SortFunc(found, func(a, b span) int { return cmp.Compare(a.from, b.from) })
	var out strings.Builder
	done := 0
	for i := 0; i < len(found); {
		to := found[i].to
		out.WriteString(text[done:found[i].from])
		for i++; i < len(found) && found[i].from < to; i++ {
			to = max(to, found[i].to)
		}
		out.WriteString(hidden)
		done = to
	}
	out.WriteString(text[done:])
	return out.String()
}

// cut moves the place where a long line is cut in front of a value that would
// be split there.
func (s *Secrets) cut(line []byte, at int) int {
	if s == nil {
		return at
	}
	for moved := true; moved; {
		moved = false
		for _, value := range s.values {
			for from := max(0, at-len(value)+1); from < at; from++ {
				rest := line[from:]
				if rest[0] == value[0] && bytes.Equal(rest[:min(len(rest), len(value))], []byte(value[:min(len(rest), len(value))])) {
					at, moved = from, true
					break
				}
			}
		}
	}
	return at
}
