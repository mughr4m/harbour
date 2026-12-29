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
}

func newCanvas(width, height int) *canvas {
	c := &canvas{width, height, make([]cell, width*height)}
	for i := range c.cells {
		c.cells[i].text = " "
	}
	return c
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

// band gives an area another background and keeps its text.
func (c *canvas) band(a area, bg ink) {
	for y := max(a.y, 0); y < min(a.y+a.height, c.height); y++ {
		for x := max(a.x, 0); x < min(a.x+a.width, c.width); x++ {
			if s := &c.cells[y*c.width+x].style; s.bg == "" && !s.invert {
				s.bg = bg
			}
		}
	}
}

// text writes one line and fills the rest of its width. It understands colors
// and ignores every other control code.
func (c *canvas) text(x, y, width int, text string) {
	parser := ansi.GetParser()
	defer ansi.PutParser(parser)
	var now style
	end, state := x+width, byte(0)
	for len(text) > 0 {
		parser.Reset()
		part, wide, read, next := ansi.DecodeSequence(text, state, parser)
		text, state = text[read:], next
		switch {
		case wide > 0 && x+wide > end:
			text = ""
		case wide > 0:
			c.set(x, y, part, wide, now)
			x += wide
		case ansi.HasCsiPrefix(part) && parser.Command() == 'm':
			now = now.apply(parser.Params())
		}
	}
	for ; x < end; x++ {
		c.set(x, y, " ", 1, style{})
	}
}

// apply follows a color code.
func (s style) apply(params ansi.Params) style {
	if len(params) == 0 {
		return style{}
	}
	for i := 0; i < len(params); i++ {
		switch code := params[i].Param(0); {
		case code == 0:
			s = style{}
		case code == 1:
			s.bold = true
		case code == 2:
			s.faint = true
		case code == 22:
			s.bold, s.faint = false, false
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
			s.fg = ""
		case code == 49:
			s.bg = ""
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

func indexed(n int) ink { return ink(fmt.Sprintf("5;%d", n)) }

func exact(c rgb) ink { return ink(fmt.Sprintf("2;%d;%d;%d", c>>16, c>>8&255, c&255)) }
