// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

const maxOutput = 256 << 10

// createOutput makes the empty file in which a step writes its outputs. An
// earlier step can have put something else in its place, such as a link.
func createOutput(name string) error {
	if err := os.RemoveAll(name); err != nil {
		return err
	}
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return file.Close()
}

// output prints what a step wrote. It never waits for a pipe, and a missing file
// has no outputs.
func output(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: output <file>")
	}
	file, err := os.OpenFile(args[0], os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.New("the file with the outputs is not an ordinary file")
	}
	size, err := io.Copy(out, io.LimitReader(file, maxOutput+1))
	if err == nil && size > maxOutput {
		err = fmt.Errorf("the file with the outputs is larger than %d KB", maxOutput>>10)
	}
	return err
}
