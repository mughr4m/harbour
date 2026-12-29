// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"image/color"
	"math"
)

// theme has the colors of the panel. The background and normal text always stay
// those of the terminal, and the other colors are calculated from these two. A
// word or a sign always repeats what a color says.
type theme struct {
	muted  string // Less important text.
	rule   string // The empty part of a progress line.
	accent string // The choice, and what runs now.
	good   string
	bad    string
	notice string
	band   ink // The background of the chosen item.
}

// simple is for terminals that do not tell their colors or have only sixteen.
// Their palette fits their background. Nothing there is known to be a readable
// gray, so less important text is normal text.
var simple = theme{muted: "39", rule: "2", accent: "36", good: "32", bad: "31", notice: "33"}

const (
	minContrast = 4.5 // For text in WCAG 2.2, level AA.
	safe        = 5   // Leaves room for terminals that round to 256 colors.
)

func newTheme(text, ground rgb) theme {
	accent, good, bad, notice := rgb(0x7cb7ff), rgb(0x7fd4a0), rgb(0xff8a80), rgb(0xe8c07a)
	limit := rgb(0xffffff)
	if contrast(limit, ground) < contrast(0, ground) {
		accent, good, bad, notice = 0x1f5fbf, 0x1f7a45, 0xc02f2a, 0x8a5a00
		limit = 0
	}
	band := mix(ground, text, 0.08)
	// The least change that is readable, also on the band.
	readable := func(c, toward rgb) string {
		for part := 0.0; part < 1; part += 0.05 {
			if now := mix(c, toward, part); min(contrast(now, band), contrast(now, ground)) >= safe {
				return "38;" + string(exact(now))
			}
		}
		return "38;" + string(exact(toward))
	}
	return theme{
		muted:  readable(mix(text, ground, 0.6), text),
		rule:   "38;" + string(exact(mix(ground, text, 0.25))),
		accent: readable(accent, limit),
		good:   readable(good, limit),
		bad:    readable(bad, limit),
		notice: readable(notice, limit),
		band:   exact(band),
	}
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
