// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package engine

import "syscall"

// lowMemory reports whether macOS itself calls its memory critically low.
func lowMemory() bool {
	const critical = 4 // 1 is normal and 2 is a warning.
	level, err := syscall.SysctlUint32("kern.memorystatus_vm_pressure_level")
	return err == nil && level >= critical
}
