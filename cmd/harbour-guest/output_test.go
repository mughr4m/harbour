// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestOutput(t *testing.T) {
	name := filepath.Join(t.TempDir(), "out")
	read := func() (string, error) {
		var out strings.Builder
		err := output([]string{name}, &out)
		return out.String(), err
	}
	if text, err := read(); text != "" || err != nil {
		t.Errorf("a missing file: %q, %v", text, err)
	}

	// Another step left a link to a file that it wants to change or to show.
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, name); err != nil {
		t.Fatal(err)
	}
	if text, err := read(); text != "" || err == nil {
		t.Errorf("a link: %q, %v", text, err)
	}
	if err := createOutput(name); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(other); err != nil || string(text) != "private" {
		t.Errorf("the other file has %q, %v", text, err)
	}
	if err := os.WriteFile(name, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, err := read(); text != "A=1\n" || err != nil {
		t.Errorf("%q, %v", text, err)
	}
	if err := os.WriteFile(name, make([]byte, maxOutput+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err == nil {
		t.Error("a large file was accepted")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(name, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err == nil { // It must also not wait.
		t.Error("a pipe was accepted")
	}
}
