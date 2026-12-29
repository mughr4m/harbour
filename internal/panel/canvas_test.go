// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/mughr4m/harbour/internal/run"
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
		c := newCanvas(10, 1, page)
		for x := range 10 {
			c.set(x, 0, "·", 1, page)
		}
		c.text(2, 0, 6, page, text)
		if got := ansi.Strip(c.String()); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestHalfOfAWideCharacter(t *testing.T) {
	for x, want := range map[int]string{0: "x 界", 1: " x界", 2: "世x ", 3: "世 x"} {
		c := newCanvas(4, 1, page)
		c.text(0, 0, 4, page, "世界")
		c.set(x, 0, "x", 1, page)
		if got := ansi.Strip(c.String()); got != want || ansi.StringWidth(got) != c.width {
			t.Errorf("at %d: %q", x, got)
		}
	}
}

func TestColorsOfPrograms(t *testing.T) {
	plain := style{fg: soft, bg: night}
	for code, want := range map[string]style{
		"":                          plain,
		"\x1b[31m":                  {fg: red, bg: night},
		"\x1b[1;92m":                {fg: green, bg: night, bold: true},
		"\x1b[31m\x1b[39m":          {fg: soft, bg: night},
		"\x1b[4;33m\x1b[m":          plain,
		"\x1b[38;5;46m":             {fg: 0x00ff00, bg: night},
		"\x1b[38;2;255;255;0m":      {fg: 0xffff00, bg: night},
		"\x1b[38;5;0;4m":            {fg: white, bg: night, underline: true}, // Black on blue is not readable.
		"\x1b[34;48;2;255;255;255m": {fg: black, bg: white},
		"\x1b[7m":                   {fg: night, bg: soft, inverse: true},
		"\x1b[7m\x1b[27m":           plain,
	} {
		c := newCanvas(1, 1, page)
		c.text(0, 0, 1, plain, code+"x")
		if got := c.cells[0].style; got != want {
			t.Errorf("%q: %+v", code, got)
		}
	}
	if got := (style{fg: black, bg: white, inverse: true}).String(); got != "\x1b[0;7;38;2;255;255;255;48;2;0;0;0m" {
		t.Errorf("%q", got)
	}
}

// Text needs a contrast of 4.5 and lines need 3 (WCAG 2.2, 1.4.3 and 1.4.11).
func TestContrast(t *testing.T) {
	if got := contrast(white, black); got < 20.9 || got > 21.1 {
		t.Fatalf("white on black: %f", got)
	}
	check := func(name string, fg, bg ink, least float64) {
		if got := contrast(fg, bg); got < least {
			t.Errorf("%s: %.1f", name, got)
		}
	}
	for _, bg := range []ink{blue, night} {
		for _, fg := range []ink{white, soft, muted, yellow, cyan, green, red, pink} {
			check("text", fg, bg, minContrast)
		}
	}
	for _, s := range []style{page, bar, inset, frames, titles, focused, chosen, window, about, button} {
		check("style", s.fg, s.bg, minContrast)
	}
	check("a title in a question", yellow, alarm, minContrast)
	for _, status := range []run.Status{run.Running, run.Passed, run.Failed, run.Canceled, run.Exceeded, run.Interrupted, run.Broken} {
		chip := stateOf(&run.Overview{State: status}).chip
		check(string(status), chip.fg, chip.bg, minContrast)
	}
}

// The usual sixteen colors are different in every terminal, so this only makes
// sure that text and background are never the same or both dark.
func TestSixteenColors(t *testing.T) {
	dark := map[int]bool{30: true, 31: true, 34: true}
	for _, bg := range []ink{blue, night, sky, alarm} {
		for _, fg := range []ink{white, soft, muted, yellow, cyan, green, red, pink} {
			if !dark[bg.basic()] || dark[fg.basic()] {
				t.Errorf("%06x on %06x is %d on %d", fg, bg, fg.basic(), bg.basic())
			}
		}
	}
	if got := focused.code(true); got != "\x1b[0;1;7;96;40m" {
		t.Errorf("%q", got)
	}
}

func TestJoinedLines(t *testing.T) {
	c := newCanvas(12, 5, page)
	c.frame(area{0, 0, 12, 5}, double)
	c.across(0, 2, 11, single)
	c.down(5, 0, 4, single)
	c.labels = []label{{x: 1, y: 2, text: "a", style: page}, {x: 10, y: 0, text: "b", style: page, right: true}}
	c.join(frames)
	want := strings.Join([]string{"╔════╤╡ b ╞╗", "║    │     ║", "╟┤ a ├─────╢", "║    │     ║", "╚════╧═════╝"}, "\n")
	if got := ansi.Strip(c.String()); got != want {
		t.Errorf("\n%s", got)
	}
}
