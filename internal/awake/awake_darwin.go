// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package awake

import (
	"time"

	"golang.org/x/sys/unix"
)

// tool is a part of macOS and needs no administrator rights.
const tool = "/usr/bin/caffeinate"

// Slept reports whether the computer went to sleep after a time. The system notes
// the last time only, which is enough for that.
func Slept(after time.Time) bool {
	last, err := unix.SysctlTimeval("kern.sleeptime")
	return err == nil && time.Unix(last.Unix()).After(after)
}
