// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The recipe is read outside the virtual machine, so a hostile project must not
// lead the reader to another file of this computer.
func TestLoadParts(t *testing.T) {
	const part = "version: 1\nsteps: [{run: ls}]\n"
	outside := filepath.Join(t.TempDir(), "outside.yml")
	for name, test := range map[string]struct {
		make func(file string) error
		want string // Part of the message. Empty if it works.
	}{
		"file":         {func(file string) error { return os.WriteFile(file, []byte(part), 0o644) }, ""},
		"link inside":  {func(file string) error { return os.Symlink("../real.yml", file) }, ""},
		"link outside": {func(file string) error { return os.Symlink(outside, file) }, "leaves the project"},
		"link up":      {func(file string) error { return os.Symlink("../../../../../../../../../../../../etc/hosts", file) }, "leaves the project"},
		"folder":       {func(file string) error { return os.Mkdir(file, 0o755) }, "it is not a file"},
		"pipe":         {func(file string) error { return syscall.Mkfifo(file, 0o644) }, "it is not a file"},
		"nothing":      {func(string) error { return nil }, "the project has no file ci/p.yml"},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			for file, text := range map[string]string{
				outside:                               part,
				filepath.Join(project, "real.yml"):    part,
				filepath.Join(project, "harbour.yml"): "version: 1\nimage: debian:13\nparts: {p: ci/p.yml}\nsteps: [{use: p}]\n",
			} {
				if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(project, "ci"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := test.make(filepath.Join(project, "ci", "p.yml")); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := Load(project)
				done <- err
			}()
			select {
			case err := <-done:
				if (err == nil) != (test.want == "") || err != nil && !strings.Contains(err.Error(), test.want) {
					t.Errorf("want %q, got %v", test.want, err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("reading the recipe did not end")
			}
		})
	}
}

func TestLoadRefusesALinkedRecipe(t *testing.T) {
	outside, project := filepath.Join(t.TempDir(), "outside.yml"), t.TempDir()
	if err := os.WriteFile(outside, []byte("version: 1\nimage: debian:13\nsteps: [{run: ls}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, "harbour.yml")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(project); err == nil || !strings.Contains(err.Error(), "leaves the project") {
		t.Errorf("a recipe outside the project was read: %v", err)
	}
}
