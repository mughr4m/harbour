// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestTextStaysInItsPlace(t *testing.T) {
	for text, want := range map[string]string{
		"abc":                        "··abc   ··",
		"abcdefgh":                   "··abcdef··",
		"abcde世":                     "··abcde ··",
		"世界":                         "··世界  ··",
		"a\x1b[2Jb\x1b[5;5Hc\ad\r\n": "··abcd  ··",
		"\x1b[31mred\x1b[0m":         "··red   ··",
		"":                           "··      ··",
	} {
		c := newCanvas(10, 1)
		for x := range 10 {
			c.set(x, 0, "·", 1, style{})
		}
		c.text(2, 0, 6, text)
		if got := ansi.Strip(c.String()); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestHalfOfAWideCharacter(t *testing.T) {
	for x, want := range map[int]string{0: "x 界", 1: " x界", 2: "世x ", 3: "世 x"} {
		c := newCanvas(4, 1)
		c.text(0, 0, 4, "世界")
		c.set(x, 0, "x", 1, style{})
		if got := ansi.Strip(c.String()); got != want || ansi.StringWidth(got) != c.width {
			t.Errorf("at %d: %q", x, got)
		}
	}
}

func TestColorsOfPrograms(t *testing.T) {
	for code, want := range map[string]style{
		"":                          {},
		"\x1b[31m":                  {fg: "5;1"},
		"\x1b[1;92m":                {fg: "5;10", bold: true},
		"\x1b[31m\x1b[39m":          {},
		"\x1b[4;33m\x1b[m":          {},
		"\x1b[38;5;46m":             {fg: "5;46"},
		"\x1b[38;2;255;254;0m":      {fg: "2;255;254;0"},
		"\x1b[38;5;0;4m":            {fg: "5;0", underline: true},
		"\x1b[34;48;2;255;255;255m": {fg: "5;4", bg: "2;255;255;255"},
		"\x1b[107;2m":               {bg: "5;15", faint: true},
		"\x1b[7m":                   {invert: true},
		"\x1b[7m\x1b[27m":           {},
	} {
		c := newCanvas(1, 1)
		c.text(0, 0, 1, code+"x")
		if got := c.cells[0].style; got != want {
			t.Errorf("%q: %+v", code, got)
		}
	}
	s := style{fg: "5;1", bg: "2;1;2;3", bold: true, invert: true}
	if got := s.String(); got != "\x1b[0;1;7;38;5;1;48;2;1;2;3m" {
		t.Errorf("%q", got)
	}
}

func TestBand(t *testing.T) {
	c := newCanvas(4, 1)
	c.text(0, 0, 4, "a\x1b[41mb\x1b[0m\x1b[7mc")
	c.band(area{0, 0, 9, 9}, "5;8")
	want := "\x1b[0;48;5;8ma\x1b[0;48;5;1mb\x1b[0;7mc\x1b[0;48;5;8m \x1b[0m"
	if got := c.String(); got != want {
		t.Errorf("%q", got)
	}
}

// Text must be readable with the colors of any terminal, also on the band.
func TestContrast(t *testing.T) {
	if got := contrast(0xffffff, 0); got < 20.9 || got > 21.1 {
		t.Fatalf("white on black: %f", got)
	}
	read := func(code string) rgb {
		var r, g, b rgb
		if _, err := fmt.Sscanf(strings.ReplaceAll(strings.TrimPrefix(code, "38;"), ";", " "), "2 %d %d %d", &r, &g, &b); err != nil {
			t.Fatalf("%q: %v", code, err)
		}
		return r<<16 | g<<8 | b
	}
	for name, colors := range map[string][2]rgb{
		"white on black": {0xffffff, 0x000000}, "black on white": {0x000000, 0xffffff},
		"dark": {0xd6d8dc, 0x16181c}, "light": {0x24262b, 0xfbfaf7},
		"solarized dark": {0x839496, 0x002b36}, "solarized light": {0x657b83, 0xfdf6e3},
		"gray": {0xffffff, 0x5a5a5a}, "blue": {0xffffff, 0x0000aa},
	} {
		text, ground := colors[0], colors[1]
		theme, band := newTheme(text, ground), mix(ground, text, 0.08)
		if theme.band != exact(band) {
			t.Errorf("%s: another band", name)
		}
		for part, code := range map[string]string{"accent": theme.accent, "good": theme.good, "bad": theme.bad, "notice": theme.notice, "muted": theme.muted} {
			for _, behind := range []rgb{ground, band} {
				least := minContrast
				if part == "muted" { // It cannot be more readable than the text of the terminal.
					least = min(least, contrast(text, behind))
				}
				if got := contrast(read(code), behind); got < least {
					t.Errorf("%s: %s has %.2f", name, part, got)
				}
			}
		}
	}
}
