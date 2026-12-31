// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package logsafe

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClean(t *testing.T) {
	for name, test := range map[string]struct{ in, want string }{
		"text":             {"héllo\tworld", "héllo\tworld"},
		"color":            {"\x1b[1;32mok\x1b[0m", "\x1b[1;32mok\x1b[0m\x1b[0m"},
		"open color":       {"\x1b[31mred", "\x1b[31mred\x1b[0m"},
		"title":            {"a\x1b]0;evil\ab", "ab"},
		"clipboard":        {"a\x1b]52;c;ZXZpbA==\x1b\\b", "ab"},
		"open title":       {"a\x1b]0;evil", "a"},
		"clear screen":     {"a\x1b[2Jb", "ab"},
		"cursor up":        {"a\x1b[1A\x1b[2Kb", "ab"},
		"private mode":     {"\x1b[?1049ha", "a"},
		"fake color":       {"\x1b[>4;2ma", "a"},
		"reset":            {"a\x1bcb", "ab"},
		"character set":    {"a\x1b(0b", "ab"},
		"8-bit control":    {"a\u009b2Jb", "a2Jb"},
		"raw 8-bit":        {"a\x9b2Jb", "a\ufffd2Jb"},
		"backspace":        {"abc\b\b\bxyz", "abcxyz"},
		"reversed text":    {"a\u202eb\u2066c", "abc"},
		"escape at end":    {"a\x1b", "a"},
		"escape in escape": {"a\x1b[\x1b[2Jb", "ab"},
	} {
		if got := Clean(test.in); got != test.want {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
	if got := Plain(Clean("\x1b[1;32mok\x1b[0m!")); got != "ok!" {
		t.Errorf("plain: %q", got)
	}
}

func TestSplitter(t *testing.T) {
	split := func(parts ...string) []string {
		var lines []string
		s := NewSplitter(nil, func(line string) { lines = append(lines, line) })
		for _, part := range parts {
			_, _ = s.Write([]byte(part))
		}
		_ = s.Close()
		return lines
	}
	for name, test := range map[string]struct{ got, want []string }{
		"lines":        {split("a\nb", "c\n\nd"), []string{"a", "bc", "", "d"}},
		"windows":      {split("a\r\nb\r", "\n"), []string{"a", "b"}},
		"progress bar": {split("10%\r50%\r100%\n"), []string{"100%"}},
		"open bar":     {split("10%\r50%\r"), []string{"50%"}},
	} {
		if !slices.Equal(test.got, test.want) {
			t.Errorf("%s: %q, want %q", name, test.got, test.want)
		}
	}
	long := split("a" + strings.Repeat("é", MaxLine))
	if len(long) != 3 {
		t.Fatalf("%d lines", len(long))
	}
	for _, line := range long {
		if !utf8.ValidString(line) || strings.ContainsRune(line, utf8.RuneError) {
			t.Error("a character was split")
		}
	}
}

func FuzzClean(f *testing.F) {
	f.Add("\x1b[1;32mok\x1b]0;x\a")
	f.Fuzz(func(t *testing.T, line string) {
		plain := Plain(Clean(line))
		for _, r := range plain {
			if r != '\t' && (r < ' ' || r >= 0x7f && r < 0xa0) {
				t.Fatalf("%q kept a control code: %q", line, plain)
			}
		}
	})
}

// The size of the pieces in which a program writes must not change its lines.
func FuzzPieces(f *testing.F) {
	f.Add("a\r\nb\rc\n\x1b[31mé\r\r\nlast", 3)
	f.Add(strings.Repeat("é", MaxLine)+"\r"+strings.Repeat("x", MaxLine+5)+"\ny", 1000)
	f.Fuzz(func(t *testing.T, text string, size int) {
		secrets := NewSecrets([]string{"a-long-secret-value"})
		split := func(size int) (lines []string) {
			s := NewSplitter(secrets, func(line string) { lines = append(lines, line) })
			for rest := []byte(text); len(rest) > 0; {
				n := min(size, len(rest))
				if written, err := s.Write(rest[:n]); written != n || err != nil {
					t.Fatalf("%d of %d bytes, %v", written, n, err)
				}
				rest = rest[n:]
			}
			_ = s.Close()
			return lines
		}
		if one, other := split(1), split(max(1, size)); !slices.Equal(one, other) {
			t.Fatalf("%q in single bytes, %q in pieces of %d", one, other, size)
		}
	})
}

func BenchmarkOutput(b *testing.B) {
	text := []byte(strings.Repeat("this is a usual line of a build log with some text\n", 1000))
	secrets := NewSecrets([]string{"password-one-abc", "another-long-secret"})
	s := NewSplitter(secrets, func(string) {})
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	for b.Loop() {
		_, _ = s.Write(text)
	}
}

// Projects print a lot, so an ordinary line may cost one allocation: its text.
func TestLineCost(t *testing.T) {
	text := []byte(strings.Repeat("an ordinary line with a\ttab\n", 100))
	s := NewSplitter(NewSecrets([]string{"a-long-secret-value"}), func(string) {})
	if got := testing.AllocsPerRun(10, func() { _, _ = s.Write(text) }); got > 100 {
		t.Errorf("%.0f allocations for 100 lines", got)
	}
}
