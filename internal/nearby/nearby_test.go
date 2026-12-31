// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package nearby

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAt(t *testing.T) {
	outside, inside := t.TempDir(), t.TempDir()
	for _, name := range []string{"a/b", "c"} {
		if err := os.MkdirAll(filepath.Join(inside, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"absolute": outside, "above": "..", "a/link": "../../", "near": "a/b"} {
		if err := os.Symlink(target, filepath.Join(inside, name)); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(inside)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	folder := In(root)
	defer folder.Close()
	for _, name := range []string{"a/b", "a/b", "c", ".", "near", "a/b"} {
		at, err := folder.At(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want, _ := os.Stat(filepath.Join(inside, name))
		if got, err := at.Stat("."); err != nil || !os.SameFile(got, want) {
			t.Errorf("%s leads to another folder: %v", name, err)
		}
	}
	for _, name := range []string{"absolute", "above", "a/link", "../" + filepath.Base(outside), outside, "missing"} {
		if _, err := folder.At(name); err == nil {
			t.Errorf("%s was opened", name)
		}
	}
	if _, err := folder.At("c"); err != nil {
		t.Errorf("after a problem: %v", err)
	}
}
