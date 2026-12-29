// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"fmt"
	"image/color"
	"math"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// ink is a color as 0xRRGGBB. All inks of the panel are in the palette of 256
// colors, so they look the same in terminals that have no more than these.
type ink uint32

const (
	black  ink = 0x000000
	white  ink = 0xffffff
	night  ink = 0x00005f // The bars and the output.
	blue   ink = 0x0000af // The background.
	sky    ink = 0x005fd7 // The chosen line of a pane without the focus.
	soft   ink = 0xd7d7ff // Text.
	muted  ink = 0x87afff // Frames and less important text.
	yellow ink = 0xffff5f // Labels, warnings.
	cyan   ink = 0x5fffff // The focus, and what runs now.
	green  ink = 0x5fff87
	red    ink = 0xff8787
	pink   ink = 0xffafff
	alarm  ink = 0xaf0000 // The background of a failure and of a question.
)

type style struct {
	fg, bg    ink
	bold      bool
	underline bool
	inverse   bool // Also visible in a terminal without colors.
}

// code starts the style. Few is for terminals with only sixteen colors.
func (s style) code(few bool) string {
	codes, inks := "0", s.turn()
	if s.bold {
		codes += ";1"
	}
	if s.underline {
		codes += ";4"
	}
	if s.inverse {
		codes += ";7"
	}
	if few {
		return fmt.Sprintf("\x1b[%s;%d;%dm", codes, inks.fg.basic(), inks.bg.basic()+10)
	}
	fg, bg := inks.fg, inks.bg
	return fmt.Sprintf("\x1b[%s;38;2;%d;%d;%d;48;2;%d;%d;%dm", codes, fg>>16, fg>>8&255, fg&255, bg>>16, bg>>8&255, bg&255)
}

func (s style) String() string { return s.code(false) }

// basic is the code of the nearest ink of the sixteen colors, as text. A
// calculated one would put blue text on blue.
func (i ink) basic() int {
	switch i {
	case black, night, sky:
		return 30
	case blue:
		return 34
	case alarm:
		return 31
	case soft:
		return 37
	case muted:
		return 36
	case white:
		return 97
	case yellow:
		return 93
	case cyan:
		return 96
	case green:
		return 92
	case red:
		return 91
	case pink:
		return 95
	}
	if luminance(i) > 0.18 {
		return 37
	}
	return 30
}

// cell is one place on the screen. The right half of a wide character is empty.
type cell struct {
	text  string
	style style
}

// canvas is the screen while it is drawn. Text cannot leave the width that it
// was given, whatever it contains.
type canvas struct {
	width, height int
	few           bool // The terminal has only sixteen colors.
	cells         []cell
	lines         map[[2]int]joint
	labels        []label
}

func newCanvas(width, height int, base style) *canvas {
	c := &canvas{width: width, height: height, cells: make([]cell, width*height), lines: map[[2]int]joint{}}
	c.fill(area{0, 0, width, height}, base)
	return c
}

func (c *canvas) String() string {
	var out strings.Builder
	for y := range c.height {
		if y > 0 {
			out.WriteByte('\n')
		}
		var last style
		for x, cell := range c.cells[y*c.width : (y+1)*c.width] {
			if x == 0 || cell.style != last {
				out.WriteString(cell.style.code(c.few))
				last = cell.style
			}
			out.WriteString(cell.text)
		}
		out.WriteString("\x1b[0m")
	}
	return out.String()
}

// set writes one character. The other half of a wide character that it
// replaces becomes a space.
func (c *canvas) set(x, y int, text string, width int, s style) {
	if x < 0 || y < 0 || y >= c.height || x+width > c.width {
		return
	}
	at := y*c.width + x
	if c.cells[at].text == "" && x > 0 {
		c.cells[at-1].text = " "
	}
	if end := at + width; x+width < c.width && c.cells[end].text == "" {
		c.cells[end].text = " "
	}
	c.cells[at] = cell{text, s}
	for i := 1; i < width; i++ {
		c.cells[at+i] = cell{"", s}
	}
}

type area struct{ x, y, width, height int }

func (c *canvas) fill(a area, s style) {
	for y := a.y; y < a.y+a.height; y++ {
		for x := a.x; x < a.x+a.width; x++ {
			c.set(x, y, " ", 1, s)
		}
	}
}

// shade darkens an area, as the shadow of a window.
func (c *canvas) shade(a area) {
	for y := max(a.y, 0); y < min(a.y+a.height, c.height); y++ {
		for x := max(a.x, 0); x < min(a.x+a.width, c.width); x++ {
			c.cells[y*c.width+x].style = style{fg: 0x5f5f87, bg: black}
		}
	}
}

// text writes one line that fills its width exactly. It understands colors and
// ignores every other control code.
func (c *canvas) text(x, y, width int, base style, text string) {
	parser := ansi.GetParser()
	defer ansi.PutParser(parser)
	end, state, rest := x+width, byte(0), base
	base = base.turn() // While a text is read, the inks are not exchanged yet.
	now := base
	defer func() { c.fill(area{x, y, end - x, 1}, rest) }()
	for len(text) > 0 {
		parser.Reset()
		part, wide, read, next := ansi.DecodeSequence(text, state, parser)
		text, state = text[read:], next
		switch {
		case wide > 0:
			if x+wide > end {
				return
			}
			c.set(x, y, part, wide, now.turn().readable())
			x += wide
		case ansi.HasCsiPrefix(part) && parser.Command() == 'm':
			now = now.apply(parser.Params(), base)
		}
	}
}

// turn exchanges the two inks of an inverse style.
func (s style) turn() style {
	if s.inverse {
		s.fg, s.bg = s.bg, s.fg
	}
	return s
}

// apply follows a color code. The sixteen basic colors become the ones of the
// panel, because a terminal's own red is hard to read on blue.
func (s style) apply(params ansi.Params, base style) style {
	if len(params) == 0 {
		return base
	}
	for i := 0; i < len(params); i++ {
		switch code := params[i].Param(0); {
		case code == 0:
			s = base
		case code == 1:
			s.bold = true
			if s.fg == soft {
				s.fg = white
			}
		case code == 2 && s.fg == base.fg:
			s.fg = muted
		case code == 22:
			s.bold = false
			if s.fg == muted || s.fg == white {
				s.fg = base.fg
			}
		case code == 4:
			s.underline = true
		case code == 24:
			s.underline = false
		case code == 7:
			s.inverse = true
		case code == 27:
			s.inverse = false
		case code >= 30 && code <= 37:
			s.fg = basic(code - 30)
		case code >= 90 && code <= 97:
			s.fg = basic(code - 90)
		case code >= 40 && code <= 47:
			s.bg = basic(code - 40)
		case code >= 100 && code <= 107:
			s.bg = basic(code - 100)
		case code == 39:
			s.fg = base.fg
		case code == 49:
			s.bg = base.bg
		case code == 38 || code == 48 || code == 58:
			var found color.Color
			if read := ansi.ReadStyleColor(params[i:], &found); read > 0 {
				i += read - 1
			}
			if found == nil {
				continue
			}
			r, g, b, _ := found.RGBA()
			value := ink(r>>8<<16 | g>>8<<8 | b>>8)
			if code == 38 {
				s.fg = value
			} else if code == 48 {
				s.bg = value
			}
		}
	}
	return s
}

func basic(code int) ink {
	return [...]ink{muted, red, green, yellow, muted, pink, cyan, white}[code&7]
}

// readable replaces a color that a program chose for another background.
func (s style) readable() style {
	if contrast(s.fg, s.bg) < minContrast {
		s.fg = white
		if contrast(black, s.bg) > contrast(white, s.bg) {
			s.fg = black
		}
	}
	return s
}

// minContrast is the least contrast of text in WCAG 2.2, level AA.
const minContrast = 4.5

// contrast is calculated as in WCAG 2.2. It goes from 1 to 21.
func contrast(a, b ink) float64 {
	light, dark := luminance(a), luminance(b)
	if light < dark {
		light, dark = dark, light
	}
	return (light + 0.05) / (dark + 0.05)
}

var linear = func() (table [256]float64) {
	for i := range table {
		if v := float64(i) / 255; v <= 0.04045 {
			table[i] = v / 12.92
		} else {
			table[i] = math.Pow((v+0.055)/1.055, 2.4)
		}
	}
	return table
}()

func luminance(i ink) float64 {
	return 0.2126*linear[i>>16&255] + 0.7152*linear[i>>8&255] + 0.0722*linear[i&255]
}

// joint says which lines leave a place: up, right, down and left. A line is
// single (1) or double (2).
type joint [4]int

const (
	single = 1
	double = 2
)

// joints has every meeting of lines that the panel uses.
var joints = map[joint]string{
	{0, 1, 0, 1}: "─", {1, 0, 1, 0}: "│", {0, 1, 1, 0}: "┌", {0, 0, 1, 1}: "┐", {1, 1, 0, 0}: "└", {1, 0, 0, 1}: "┘",
	{1, 1, 1, 0}: "├", {1, 0, 1, 1}: "┤", {0, 1, 1, 1}: "┬", {1, 1, 0, 1}: "┴", {1, 1, 1, 1}: "┼",
	{0, 2, 0, 2}: "═", {2, 0, 2, 0}: "║", {0, 2, 2, 0}: "╔", {0, 0, 2, 2}: "╗", {2, 2, 0, 0}: "╚", {2, 0, 0, 2}: "╝",
	{0, 2, 1, 2}: "╤", {1, 2, 0, 2}: "╧", {2, 1, 2, 0}: "╟", {2, 0, 2, 1}: "╢",
}

func (c *canvas) line(x, y, to int, down bool, weight int) {
	first, second := 1, 3 // Right, then left.
	at := x
	if down {
		first, second, at = 2, 0, y
	}
	for i := at; i <= to; i++ {
		place := [2]int{i, y}
		if down {
			place = [2]int{x, i}
		}
		here := c.lines[place]
		if i < to {
			here[first] = max(here[first], weight)
		}
		if i > at {
			here[second] = max(here[second], weight)
		}
		c.lines[place] = here
	}
}

func (c *canvas) across(x, y, to, weight int) { c.line(x, y, to, false, weight) }
func (c *canvas) down(x, y, to, weight int)   { c.line(x, y, to, true, weight) }

func (c *canvas) frame(a area, weight int) {
	right, bottom := a.x+a.width-1, a.y+a.height-1
	c.across(a.x, a.y, right, weight)
	c.across(a.x, bottom, right, weight)
	c.down(a.x, a.y, bottom, weight)
	c.down(right, a.y, bottom, weight)
}

// label is a text that is set into a line. A negative place counts from the
// end of the line, which is at x.
type label struct {
	x, y  int
	text  string
	style style
	right bool
}

// join draws the lines and labels that were collected.
func (c *canvas) join(s style) {
	for place, here := range c.lines {
		sign, known := joints[here]
		if !known {
			sign = "╳" // The tests look for it.
		}
		c.set(place[0], place[1], sign, 1, s)
	}
	for _, l := range c.labels {
		width := ansi.StringWidth(l.text) + 2
		x := l.x
		if l.right {
			x -= width + 1
		}
		left, right := "┤", "├"
		if c.lines[[2]int{x, l.y}][1] == double {
			left, right = "╡", "╞"
		}
		c.set(x, l.y, left, 1, s)
		c.text(x+1, l.y, width, l.style, " "+l.text+" ")
		c.set(x+width+1, l.y, right, 1, s)
	}
	clear(c.lines)
	c.labels = nil
}
