// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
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
		c := newCanvas(10, 1, style{})
		for x := range 10 {
			c.set(x, 0, "·", 1, style{})
		}
		c.text(2, 0, 6, style{}, text)
		if got := ansi.Strip(c.String()); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestHalfOfAWideCharacter(t *testing.T) {
	for x, want := range map[int]string{0: "x 界", 1: " x界", 2: "世x ", 3: "世 x"} {
		c := newCanvas(4, 1, style{})
		c.text(0, 0, 4, style{}, "世界")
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
		c := newCanvas(1, 1, style{})
		c.text(0, 0, 1, style{}, code+"x")
		if got := c.cells[0].style; got != want {
			t.Errorf("%q: %+v", code, got)
		}
	}
	s := style{fg: "5;1", bg: "2;1;2;3", bold: true, invert: true}
	if got := s.String(); got != "\x1b[0;1;7;38;5;1;48;2;1;2;3m" {
		t.Errorf("%q", got)
	}
}

// A program does not know the background of the panel.
func TestColorsOfProgramsOnAPage(t *testing.T) {
	page := style{fg: exact(0xd7d7d7), bg: exact(0x0000af)}
	c := newCanvas(9, 1, page)
	c.text(0, 0, 9, page, "a\x1b[34mb\x1b[2;37mc\x1b[0md\x1b[42;32me\x1b[mf\x1b[7;34mg\x1b[27;39mh")
	for x, at := range c.cells {
		shown := at.style
		if shown.invert {
			shown = shown.turn()
		}
		if got := contrast(shown.fg.rgb(), shown.bg.rgb()); got < minContrast || shown.faint {
			t.Errorf("%d: %q has %.2f, %+v", x, at.text, got, at.style)
		}
	}
	for x, want := range map[int]style{0: page, 3: page, 5: page, 7: page, 8: page} {
		if c.cells[x].style != want {
			t.Errorf("%d: %+v", x, c.cells[x].style)
		}
	}
	// The end of a color goes back to a bar with exchanged inks, too.
	bar := style{fg: exact(0x00afaf), bg: exact(0x00005f), invert: true}
	c.text(0, 0, 9, bar, "\x1b[38;5;15ma\x1b[39mb")
	if c.cells[0].style.bg.rgb() == bar.bg.rgb() || c.cells[0].style.fg != bar.fg || c.cells[1].style != bar || c.cells[8].style != bar {
		t.Errorf("%+v", c.cells)
	}
}

func TestLinesJoin(t *testing.T) {
	c := newCanvas(7, 5, style{})
	c.box(area{0, 0, 7, 5}, style{})
	c.down(4, 0, 4, style{})
	c.across(0, 2, 4, style{})
	want := "┌───┬─┐\n│   │ │\n├───┤ │\n│   │ │\n└───┴─┘"
	if got := ansi.Strip(c.String()); got != want {
		t.Errorf("\n%s", got)
	}
}

func colorOf(t *testing.T, code string) rgb {
	t.Helper()
	_, code, _ = strings.Cut(code, "38;") // Bold can come first.
	if !strings.HasPrefix(code, "2;") {
		t.Fatalf("%q is not an exact color", code)
	}
	return ink(code).rgb()
}

func checkContrast(t *testing.T, name string, look theme, page style, least float64) {
	t.Helper()
	ground := page.bg.rgb()
	for part, code := range map[string]string{"label": look.label, "value": look.value, "good": look.good, "bad": look.bad, "notice": look.notice, "busy": look.busy, "faint": look.faint} {
		if code == "1" {
			continue // The text of the terminal.
		}
		least := minContrast
		if part == "faint" { // It cannot be more readable than the text.
			least = min(least, contrast(page.fg.rgb(), ground))
		}
		if got := contrast(colorOf(t, code), ground); got < least {
			t.Errorf("%s: %s has %.2f", name, part, got)
		}
	}
	for part, s := range map[string]style{"page": page, "bar": look.bar, "menus": look.menus, "menu": look.menu, "chosen": look.chosen, "window": look.window} {
		if s.bg == "" {
			continue
		}
		if got := contrast(s.fg.rgb(), s.bg.rgb()); got < least {
			t.Errorf("%s: %s has %.2f", name, part, got)
		}
	}
	if !look.chosen.invert || !look.menu.invert {
		t.Errorf("%s: the choice cannot be seen without colors", name)
	}
}

func TestContrast(t *testing.T) {
	if got := contrast(0xffffff, 0); got < 20.9 || got > 21.1 {
		t.Fatalf("white on black: %f", got)
	}
	checkContrast(t, "blue", blue, blue.page, minContrast)
	checkContrast(t, "gray", gray, gray.page, minContrast)
	for name, colors := range map[string][2]rgb{
		"white on black": {0xffffff, 0x000000}, "black on white": {0x000000, 0xffffff},
		"dark": {0xd6d8dc, 0x16181c}, "light": {0x24262b, 0xfbfaf7},
		"solarized dark": {0x839496, 0x002b36}, "solarized light": {0x657b83, 0xfdf6e3},
		"middle": {0xffffff, 0x5a5a5a}, "old blue": {0xffffff, 0x0000aa},
	} {
		text, ground := colors[0], colors[1]
		checkContrast(t, name, ownColors(text, ground), style{fg: exact(text), bg: exact(ground)}, min(minContrast, contrast(text, ground)))
	}
}
