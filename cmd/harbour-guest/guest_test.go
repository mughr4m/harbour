// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"archive/tar"
	"bytes"
	"maps"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestInactive(t *testing.T) {
	for stat, want := range map[string]bool{
		"7 (sleep) S 1 7 7 0":     false,
		"7 (sleep) Z 1 7 7 0":     true,
		"9 (kworker/0:1) I 2 0 0": true,
		"7 (a) Z 2 (b) R 1 7 7 0": false, // The name imitates a finished process.
		"":                        false,
		"7 (cut":                  false,
	} {
		if got := inactive(stat); got != want {
			t.Errorf("%q: %v", stat, got)
		}
	}
}

func TestHasID(t *testing.T) {
	text := "root:x:0:0:root:/root:/bin/sh\nnode:x:1000:1000::/home/node:/bin/bash"
	if !hasID(text, "1000") || hasID(text, "100") || hasID("", "0") {
		t.Error("wrong answer")
	}
}

func nobody(*os.Root, string) error { return nil } // Only root can give files away.

func TestExtract(t *testing.T) {
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	_ = w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "a/b/run.sh", Mode: 0o755, Size: 2})
	_, _ = w.Write([]byte("hi"))
	_ = w.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "link", Linkname: "a/b/run.sh"})
	_ = w.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "empty/folder", Mode: 0o755})
	_ = w.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "a", Mode: 0o755})
	_ = w.Close()
	folder := t.TempDir()
	if err := extract(folder, &archive, nobody); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(folder, "link"))
	if err != nil || string(text) != "hi" {
		t.Errorf("%q, %v", text, err)
	}
	if info, err := os.Stat(filepath.Join(folder, "a/b/run.sh")); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("%v, %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(folder, "empty/folder")); err != nil || !info.IsDir() {
		t.Errorf("%v, %v", info, err)
	}
}

func TestExtractStaysInside(t *testing.T) {
	for _, name := range []string{"../out.txt", "/out.txt", "..", "a/../../out.txt", "link/out.txt"} {
		var archive bytes.Buffer
		w := tar.NewWriter(&archive)
		_ = w.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "link", Linkname: ".."})
		_ = w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: 1})
		_, _ = w.Write([]byte("x"))
		if err := w.Close(); err != nil {
			t.Fatalf("%s: the test archive is not complete: %v", name, err)
		}
		parent := t.TempDir()
		folder := filepath.Join(parent, "work")
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := extract(folder, &archive, nobody); err == nil {
			t.Errorf("%s was accepted", name)
		}
		if _, err := os.Lstat(filepath.Join(folder, "link")); err != nil {
			t.Errorf("%s: the archive was refused before its second entry: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(parent, "out.txt")); err == nil {
			t.Errorf("%s was written outside the folder", name)
		}
	}
}

func TestFoldersStayInside(t *testing.T) {
	for _, name := range []string{"link/out", "link/out/deeper", "../out"} {
		var archive bytes.Buffer
		w := tar.NewWriter(&archive)
		_ = w.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "link", Linkname: ".."})
		_ = w.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name, Mode: 0o755})
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		parent := t.TempDir()
		folder := filepath.Join(parent, "work")
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := extract(folder, &archive, nobody); err == nil {
			t.Errorf("%s was accepted", name)
		}
		if _, err := os.Lstat(filepath.Join(folder, "link")); err != nil {
			t.Errorf("%s: the archive was refused before its second entry: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(parent, "out")); err == nil {
			t.Errorf("%s was made outside the folder", name)
		}
	}
}

func TestMarked(t *testing.T) {
	environment := "PATH=/bin\x00HARBOUR_STEP=3\x00TEXT=HARBOUR_STEP=4\x00"
	for mark, want := range map[string]bool{"HARBOUR_STEP=3": true, "HARBOUR_STEP=4": false, "HARBOUR_STEP=": false, "HARBOUR_STEP=33": false} {
		if got := marked(environment, []string{"HARBOUR_DOOR=0", mark}); got != want {
			t.Errorf("%s: %v", mark, got)
		}
	}
}

func TestKilledIn(t *testing.T) {
	for text, want := range map[string]int{"nr_free_pages 9\noom_kill 3\nballoon_inflate 1\n": 3, "oom_kill_disable 4\n": 0, "oom_kill x\n": 0, "": 0} {
		if got := killedIn(text); got != want {
			t.Errorf("%q: %d", text, got)
		}
	}
}

func TestLastValues(t *testing.T) {
	got := lastValues("PATH=/bin\x00A=1=2\x00B=\x00PATH=/mine:/bin\x00broken\x00=x\x00")
	want := map[string]string{"PATH": "/mine:/bin", "A": "1=2", "B": ""}
	if !maps.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

func TestListenWithoutFolder(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "hb") // Short enough for the path of a socket.
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	socket := filepath.Join(base, "run", "a.sock")
	for range 2 { // The second time, the folder and an old socket are there.
		listener, err := listen(socket)
		if err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(socket); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%v %v", info, err)
		}
		listener.(*net.UnixListener).SetUnlinkOnClose(false)
		listener.Close()
	}
}
