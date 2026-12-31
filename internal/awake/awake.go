// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package awake keeps the computer from going to sleep while nobody uses it, and
// tells whether it slept anyway.
package awake

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

// ErrUnsupported means that this system has no way to block sleep yet.
var ErrUnsupported = errors.New("this system has no way to block sleep")

// Hold blocks idle sleep until the returned function is called. The display can
// still turn off. The system's tool for this runs the given program and shows its
// name as the reason. The program must call Wait, and so the block also ends when
// this process is killed.
func Hold(program string, args ...string) (release func(), err error) {
	if tool == "" {
		return nil, ErrUnsupported
	}
	command := exec.Command(tool, append([]string{"-i", program}, args...)...)
	// Ctrl+C in a terminal reaches all programs of a group. The run still has to
	// remove its machine then, and the block lasts until that is done.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	input, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		input.Close()
		_ = command.Wait()
	}), nil
}

// Wait is what the program of Hold does. It returns when the process that wants
// the computer to stay awake ends the block or is gone.
func Wait() { _, _ = io.Copy(io.Discard, os.Stdin) }
