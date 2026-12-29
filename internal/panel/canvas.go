// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// ink is a color code without its place: nothing for the terminal's own color,
// "5;n" for one of 256, or "2;r;g;b".
type ink string

func (i ink) code(base int) string {
	if i == "" {
		return ""
	}
	return fmt.Sprintf(";%d;%s", base+8, string(i))
}

type style struct {
	fg, bg                         ink
	bold, faint, underline, invert bool
}

func (s style) String() string {
	codes := "\x1b[0"
	for _, part := range []struct {
		on   bool
		code string
	}{{s.bold, ";1"}, {s.faint, ";2"}, {s.underline, ";4"}, {s.invert, ";7"}} {
		if part.on {
			codes += part.code
		}
	}
	return codes + s.fg.code(30) + s.bg.code(40) + "m"
}

// cell is one place on the screen. The right half of a wide character is empty.
type cell struct {
	text  string
	style style
}

type area struct{ x, y, width, height int }

// canvas is the screen while it is drawn. Text cannot leave the width that it
// was given, whatever it contains.
type canvas struct {
	width, height int
	cells         []cell
	readable      map[style]style // What became of the colors of programs.
}

func newCanvas(width, height int, base style) *canvas {
	c := &canvas{width, height, make([]cell, width*height), map[style]style{}}
	c.fill(area{0, 0, width, height}, base)
	return c
}

func (c *canvas) fill(a area, s style) {
	for y := a.y; y < a.y+a.height; y++ {
		for x := a.x; x < a.x+a.width; x++ {
			c.set(x, y, " ", 1, s)
		}
	}
}

func (c *canvas) String() string {
	var out strings.Builder
	for y := range c.height {
		if y > 0 {
			out.WriteByte('\n')
		}
		var last style
		for _, cell := range c.cells[y*c.width : (y+1)*c.width] {
			if cell.style != last {
				out.WriteString(cell.style.String())
				last = cell.style
			}
			out.WriteString(cell.text)
		}
		if last != (style{}) {
			out.WriteString("\x1b[0m")
		}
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

// across draws a line. It joins the lines that it meets at its ends.
func (c *canvas) across(x, y, to int, s style) {
	for at := x; at <= to; at++ {
		sign := "─"
		switch c.cells[y*c.width+at].text {
		case "│":
			sign = map[bool]string{true: "├", false: "┤"}[at == x]
		case "┌", "┐", "└", "┘":
			continue
		}
		c.set(at, y, sign, 1, s)
	}
}

// down draws a line between two others.
func (c *canvas) down(x, y, to int, s style) {
	c.set(x, y, "┬", 1, s)
	for at := y + 1; at < to; at++ {
		c.set(x, at, "│", 1, s)
	}
	c.set(x, to, "┴", 1, s)
}

func (c *canvas) box(a area, s style) {
	right, bottom := a.x+a.width-1, a.y+a.height-1
	for x := a.x + 1; x < right; x++ {
		c.set(x, a.y, "─", 1, s)
		c.set(x, bottom, "─", 1, s)
	}
	for y := a.y + 1; y < bottom; y++ {
		c.set(a.x, y, "│", 1, s)
		c.set(right, y, "│", 1, s)
	}
	c.set(a.x, a.y, "┌", 1, s)
	c.set(right, a.y, "┐", 1, s)
	c.set(a.x, bottom, "└", 1, s)
	c.set(right, bottom, "┘", 1, s)
}

// shadow makes a part of the screen dark.
func (c *canvas) shadow(a area) {
	for y := a.y; y < min(a.y+a.height, c.height); y++ {
		for x := a.x; x < min(a.x+a.width, c.width); x++ {
			c.cells[y*c.width+x].style = style{fg: exact(0x808080), bg: exact(0)}
		}
	}
}

// text writes one line and fills the rest of its width. It understands colors
// and ignores every other control code.
func (c *canvas) text(x, y, width int, base style, text string) {
	parser := ansi.GetParser()
	defer ansi.PutParser(parser)
	now := base
	end, state := x+width, byte(0)
	for len(text) > 0 {
		parser.Reset()
		part, wide, read, next := ansi.DecodeSequence(text, state, parser)
		text, state = text[read:], next
		switch {
		case wide > 0 && x+wide > end:
			text = ""
		case wide > 0:
			c.set(x, y, part, wide, c.legible(now))
			x += wide
		case ansi.HasCsiPrefix(part) && parser.Command() == 'm':
			now = now.apply(parser.Params(), base)
		}
	}
	c.fill(area{x, y, end - x, 1}, base)
}

// legible changes a color that a program chose for another background.
func (c *canvas) legible(s style) style {
	if s.bg == "" || s.fg == "" {
		return s // These depend on the terminal, which knows what fits.
	}
	out, known := c.readable[s]
	if !known {
		out = s
		if s.invert {
			out = out.turn()
		}
		text, ground := out.fg.rgb(), out.bg.rgb()
		if s.faint {
			out.fg, out.faint = exact(mix(text, ground, 0.4)), false
			text = out.fg.rgb()
		}
		if contrast(text, ground) < minContrast {
			out.fg = exact(toward(text, ground))
		}
		if s.invert {
			out = out.turn()
		}
		c.readable[s] = out
	}
	return out
}

// apply follows a color code.
func (s style) apply(params ansi.Params, base style) style {
	if base.invert {
		// The two inks of such a style are exchanged when they are shown.
		base.invert, s.invert = false, false
		s = s.turn().apply(params, base.turn()).turn()
		s.invert = true
		return s
	}
	if len(params) == 0 {
		return base
	}
	for i := 0; i < len(params); i++ {
		switch code := params[i].Param(0); {
		case code == 0:
			s = base
		case code == 1:
			s.bold = true
		case code == 2:
			s.faint = true
		case code == 22:
			s.bold, s.faint = base.bold, false
		case code == 4:
			s.underline = true
		case code == 24:
			s.underline = false
		case code == 7:
			s.invert = true
		case code == 27:
			s.invert = false
		case code >= 30 && code <= 37:
			s.fg = indexed(code - 30)
		case code >= 90 && code <= 97:
			s.fg = indexed(code - 82)
		case code >= 40 && code <= 47:
			s.bg = indexed(code - 40)
		case code >= 100 && code <= 107:
			s.bg = indexed(code - 92)
		case code == 39:
			s.fg = base.fg
		case code == 49:
			s.bg = base.bg
		case code == 38 || code == 48 || code == 58:
			var found color.Color
			if read := ansi.ReadStyleColor(params[i:], &found); read > 0 {
				i += read - 1
			}
			var value ink
			switch found := found.(type) {
			case nil:
				continue
			case ansi.BasicColor:
				value = indexed(int(found))
			case ansi.IndexedColor:
				value = indexed(int(found))
			default:
				value = exact(rgbOf(found))
			}
			if code == 38 {
				s.fg = value
			} else if code == 48 {
				s.bg = value
			}
		}
	}
	return s
}

func (s style) turn() style {
	s.fg, s.bg = s.bg, s.fg
	return s
}

func indexed(n int) ink { return ink(fmt.Sprintf("5;%d", n)) }

func exact(c rgb) ink { return ink(fmt.Sprintf("2;%d;%d;%d", c>>16, c>>8&255, c&255)) }

// rgb is the color of an ink. The first sixteen are those of a VGA card.
func (i ink) rgb() rgb {
	var r, g, b, n int
	if read, _ := fmt.Sscanf(string(i), "2;%d;%d;%d", &r, &g, &b); read == 3 {
		return rgb(r<<16 | g<<8 | b)
	}
	_, _ = fmt.Sscanf(string(i), "5;%d", &n)
	vga := [16]rgb{0, 0xaa0000, 0x00aa00, 0xaa5500, 0x0000aa, 0xaa00aa, 0x00aaaa, 0xaaaaaa,
		0x555555, 0xff5555, 0x55ff55, 0xffff55, 0x5555ff, 0xff55ff, 0x55ffff, 0xffffff}
	if n < len(vga) {
		return vga[n]
	}
	return rgbOf(ansi.IndexedColor(n))
}
