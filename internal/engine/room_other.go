// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build unix && !darwin

package engine

import "errors"

func lowMemory() bool { return false }

func memorySize() (int64, error) { return 0, errors.New("this system is not supported") }

func virtual() bool { return false }
