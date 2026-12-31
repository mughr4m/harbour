// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build !linux

package main

import "errors"

var errLinuxOnly = errors.New("this helper runs only inside a Linux machine")

func hold([]string) error  { return errLinuxOnly }
func step([]string) error  { return errLinuxOnly }
func sweep([]string) error { return errLinuxOnly }

func addUser(int, string) error { return errLinuxOnly }
