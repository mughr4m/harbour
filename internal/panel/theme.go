// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"image/color"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// theme has the colors of the panel. A word always repeats what a color says.
type theme struct {
	name string

	page   style // Everything inside the frame.
	lines  style
	bar    style // The title and the keys.
	menus  style // The row of menus.
	menu   style // The chosen menu. This and the next are also visible without colors.
	chosen style // The chosen item or answer.
	window style // A question.

	// Codes for parts of a text on the page.
	label, value, faint     string
	good, bad, notice, busy string
	key                     string // A key in the bar.
}

func fg(c rgb) string { return "38;" + string(exact(c)) }

// Every color of the first two is close to one of the palette of 256 colors, so
// they look the same in terminals that have no more.
var (
	blue = theme{
		name:   "Blue",
		page:   style{fg: exact(0xd7d7d7), bg: exact(0x0000af)},
		lines:  style{fg: exact(0xafafff), bg: exact(0x0000af)},
		bar:    style{fg: exact(0x00afaf), bg: exact(0x00005f), invert: true},
		menus:  style{fg: exact(0xd7d7d7), bg: exact(0x0000af)},
		menu:   style{fg: exact(0xd7d7d7), bg: exact(0x0000af), invert: true, bold: true},
		chosen: style{fg: exact(0xd7d7d7), bg: exact(0x0000af), invert: true, bold: true},
		window: style{fg: exact(0xffffff), bg: exact(0x870000)},
		label:  fg(0xffff5f), value: "1;" + fg(0xffffff), faint: fg(0x9f9fff),
		good: fg(0x5fff5f), bad: fg(0xff8787), notice: fg(0xffff5f), busy: fg(0x5fffff),
		key: "1;" + fg(0x000000),
	}
	gray = theme{
		name:   "Gray",
		page:   style{fg: exact(0x000087), bg: exact(0xc6c6c6)},
		lines:  style{fg: exact(0x000087), bg: exact(0xc6c6c6)},
		bar:    style{fg: exact(0x00afaf), bg: exact(0x00005f), invert: true},
		menus:  style{fg: exact(0xc6c6c6), bg: exact(0x000087)},
		menu:   style{fg: exact(0xc6c6c6), bg: exact(0x000087), invert: true, bold: true},
		chosen: style{fg: exact(0x000087), bg: exact(0xffffff), invert: true, bold: true},
		window: style{fg: exact(0xffffff), bg: exact(0x870000)},
		label:  fg(0x000087), value: "1;" + fg(0x000000), faint: fg(0x4e4e6e),
		good: "1;" + fg(0x005000), bad: "1;" + fg(0x870000), notice: "1;" + fg(0x5f3700), busy: "1;" + fg(0x005060),
		key: "1;" + fg(0x000000),
	}
	// simple uses the sixteen colors of the terminal, for terminals that have
	// no more or do not tell their background.
	simple = theme{
		name:   "Terminal",
		bar:    style{invert: true},
		menu:   style{fg: "5;6", invert: true, bold: true},
		chosen: style{fg: "5;6", invert: true, bold: true},
		label:  "36", value: "1", faint: "39",
		good: "32", bad: "31", notice: "33", busy: "36",
		key: "1",
	}
)

const minContrast = 4.5 // For text in WCAG 2.2, level AA.

// ownColors is the theme that keeps the colors of the terminal.
func ownColors(text, ground rgb) theme {
	accent, good, bad, notice := rgb(0x5fafff), rgb(0x5fd787), rgb(0xff8787), rgb(0xffd75f)
	if luminance(ground) > 0.18 {
		accent, good, bad, notice = 0x005faf, 0x005f00, 0xaf0000, 0x875f00
	}
	readable := func(c rgb) string {
		if contrast(c, ground) < minContrast {
			c = toward(c, ground)
		}
		return fg(c)
	}
	faint := mix(text, ground, 0.4)
	for part := 0.4; contrast(faint, ground) < minContrast+0.5 && part > 0; part -= 0.05 {
		faint = mix(text, ground, part)
	}
	t := simple
	t.label, t.busy = readable(accent), readable(accent)
	t.good, t.bad, t.notice, t.faint = readable(good), readable(bad), readable(notice), fg(faint)
	t.lines = style{fg: exact(faint)}
	t.bar = style{fg: exact(text), bg: exact(ground), invert: true}
	t.chosen = style{fg: ink(strings.TrimPrefix(t.label, "38;")), bg: exact(ground), invert: true, bold: true}
	t.menu = t.chosen
	return t
}

// toward changes a color no more than it needs to be readable.
func toward(c, ground rgb) rgb {
	limit := rgb(0xffffff)
	if contrast(limit, ground) < contrast(0, ground) {
		limit = 0
	}
	for part := 0.1; part < 1; part += 0.1 {
		if now := mix(c, limit, part); contrast(now, ground) >= minContrast {
			return now
		}
	}
	return limit
}

// paintUp chooses the theme that the user wants and that the terminal can show.
func (m *model) paintUp() {
	switch {
	case m.few || m.colors == simple.name && (m.text == nil || m.ground == nil):
		m.theme = simple
	case m.colors == simple.name:
		m.theme = ownColors(*m.text, *m.ground)
	case m.colors == gray.name:
		m.theme = gray
	default:
		m.theme = blue
	}
}

// recolor goes to the next theme and remembers it.
func (m *model) recolor() {
	if m.few {
		m.note = "This terminal has too few colors for a choice."
		return
	}
	names := []string{blue.name, gray.name, simple.name}
	m.colors = names[(slices.Index(names, m.colors)+1)%len(names)]
	m.paintUp()
	m.note = "Colors: " + m.colors
	if err := os.WriteFile(filepath.Join(m.Data, colorsFile), []byte(m.colors+"\n"), 0o600); err != nil {
		m.note += ". Not saved: " + clean(err.Error())
	}
}

const colorsFile = "colors" // In Harbour's own folder.

func savedColors(data string) string {
	saved, _ := os.ReadFile(filepath.Join(data, colorsFile))
	if name := strings.TrimSpace(string(saved)); name == gray.name || name == simple.name {
		return name
	}
	return blue.name
}

// rgb is a color as 0xRRGGBB.
type rgb uint32

func rgbOf(c color.Color) rgb {
	r, g, b, _ := c.RGBA()
	return rgb(r>>8<<16 | g>>8<<8 | b>>8)
}

// mix goes from one color to another. Part is between 0 and 1.
func mix(from, to rgb, part float64) (out rgb) {
	for _, shift := range []int{16, 8, 0} {
		a, b := float64(from>>shift&255), float64(to>>shift&255)
		out |= rgb(math.Round(a+(b-a)*part)) << shift
	}
	return out
}

// contrast is calculated as in WCAG 2.2. It goes from 1 to 21.
func contrast(a, b rgb) float64 {
	light, dark := luminance(a), luminance(b)
	if light < dark {
		light, dark = dark, light
	}
	return (light + 0.05) / (dark + 0.05)
}

func luminance(c rgb) float64 {
	part := func(shift int) float64 {
		v := float64(c>>shift&255) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*part(16) + 0.7152*part(8) + 0.0722*part(0)
}
