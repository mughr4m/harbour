// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build !darwin

package awake

import "time"

const tool = ""

// Slept is not known on this system.
func Slept(time.Time) bool { return false }
