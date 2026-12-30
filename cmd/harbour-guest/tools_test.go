// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"archive/tar"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackAndMerge(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	write(t, from, map[string]string{
		"usr/local/bin/tool": "tool", "usr/local/bin/same": "theirs", "opt/more/file": "more", "usr/bin/other": "system",
		"usr/lib/aarch64-linux-gnu/libone.so.1.2": "one", "usr/lib/aarch64-linux-gnu/libunused.so": "unused",
	})
	write(t, to, map[string]string{"usr/local/bin/same": "ours", "usr/local/share/man/page": "page"})
	for _, err := range []error{
		os.Link(filepath.Join(from, "usr/local/bin/tool"), filepath.Join(from, "usr/local/bin/twin")),
		os.Symlink("tool", filepath.Join(from, "usr/local/bin/link")),
		os.Symlink("libone.so.1.2", filepath.Join(from, "usr/lib/aarch64-linux-gnu/libone.so.1")),
		os.Mkdir(filepath.Join(from, "usr/local/shared"), 0o755),
		os.Chmod(filepath.Join(from, "usr/local/shared"), 0o777|fs.ModeSticky),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := pack([]string{from}, &out); err != nil {
		t.Fatal(err)
	}
	// The files here are no real programs, so the library is requested directly.
	p := &packer{root: from, out: tar.NewWriter(&out), sent: map[string]bool{}, needed: []string{"libone.so.1", "libtool.so", "../../../etc/passwd"}}
	if err := p.libraries(); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 2 || !p.sent["usr/lib/aarch64-linux-gnu/libone.so.1.2"] {
		t.Errorf("libraries: %v", p.sent)
	}
	owned := 0
	if err := merge(to, &out, func(*os.Root, string, int, int) error { owned++; return nil }); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"usr/local/bin/tool": "tool", "usr/local/bin/twin": "tool", "usr/local/bin/link": "tool",
		"usr/local/bin/same": "ours", "opt/more/file": "more", "usr/local/share/man/page": "page",
	} {
		if text, err := os.ReadFile(filepath.Join(to, name)); err != nil || string(text) != want {
			t.Errorf("%s: %q %v", name, text, err)
		}
	}
	if _, err := os.Stat(filepath.Join(to, "usr/bin/other")); err == nil {
		t.Error("a file of the system was sent")
	}
	if info, err := os.Stat(filepath.Join(to, "usr/local/shared")); err != nil || info.Mode() != fs.ModeDir|fs.ModeSticky|0o777 {
		t.Errorf("%v %v", info, err)
	}
	one, _ := os.Stat(filepath.Join(to, "usr/local/bin/tool"))
	if two, err := os.Stat(filepath.Join(to, "usr/local/bin/twin")); err != nil || !os.SameFile(one, two) {
		t.Error("the file was copied twice")
	}
	if owned == 0 {
		t.Error("nothing got an owner")
	}
}

func TestMergeStaysInside(t *testing.T) {
	for name, header := range map[string]*tar.Header{
		"path":   {Typeflag: tar.TypeReg, Name: "../outside"},
		"device": {Typeflag: tar.TypeChar, Name: "device"},
	} {
		var out bytes.Buffer
		w := tar.NewWriter(&out)
		if err := w.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		if err := merge(t.TempDir(), &out, func(*os.Root, string, int, int) error { return nil }); err == nil || strings.Contains(err.Error(), "EOF") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
