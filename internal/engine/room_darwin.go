// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package engine

import "golang.org/x/sys/unix"

// lowMemory reports whether macOS itself calls its memory critically low.
func lowMemory() bool {
	const critical = 4 // 1 is normal and 2 is a warning.
	level, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	return err == nil && level >= critical
}

func memorySize() (int64, error) {
	size, err := unix.SysctlUint64("hw.memsize")
	return int64(size), err
}

// virtual reports whether this computer can run virtual machines.
func virtual() bool {
	support, err := unix.SysctlUint32("kern.hv_support")
	return err == nil && support == 1
}
