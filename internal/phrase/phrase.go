// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package phrase formats numbers for people, so that the commands, the panel and
// the logs show the same value in the same way.
package phrase

import (
	"fmt"
	"strings"
)

// Plural returns the first form for one, and the second for every other number.
func Plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Count returns a number with its word, such as "1 file" or "3 files".
func Count(n int, word string) string {
	return fmt.Sprintf("%d %s", n, Plural(n, word, word+"s"))
}

// Size returns a number of bytes in the largest unit that fits, such as "1.5 GB".
func Size(n int64) string {
	switch {
	case n >= 100<<30:
		return fmt.Sprintf("%d GB", n>>30)
	case n >= 1<<30:
		return strings.Replace(fmt.Sprintf("%.1f GB", float64(n)/(1<<30)), ".0", "", 1)
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
