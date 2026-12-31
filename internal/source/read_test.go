// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package source

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// several makes a project with more files than one reader takes at a time, in
// several folders and with sizes around the limit for small files.
func several(t testing.TB, count int) (folder string, files map[string]string) {
	t.Helper()
	folder, files = t.TempDir(), map[string]string{}
	for i := range count {
		text := strings.Repeat(fmt.Sprintf("%d ", i), i%50)
		if i%100 == 0 {
			text = strings.Repeat("x", smallFile-1+i/100)
		}
		name := fmt.Sprintf("folder %d/%d/%d.txt", i%7, i%3, i)
		files[name] = text
		full := filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return folder, files
}

// The readers work at the same time, and the copy must not show it.
func TestOrderAndChecksum(t *testing.T) {
	folder, files := several(t, 1000)
	var out bytes.Buffer
	result, err := Write(t.Context(), folder, &out, false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	want := sha256.New()
	for reader := tar.NewReader(&out); ; {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err != nil || string(content) != files[header.Name] {
			t.Fatalf("%s has %d bytes instead of %d, %v", header.Name, len(content), len(files[header.Name]), err)
		}
		names = append(names, header.Name)
		fmt.Fprintf(want, "file\x00%s\x00%o\x00%x\n", header.Name, 0o644, sha256.Sum256(content))
	}
	if !slices.IsSorted(names) || len(names) != len(files) || result.Files != len(files) {
		t.Errorf("%d names in the copy, %d counted", len(names), result.Files)
	}
	if got := fmt.Sprintf("sha256:%x", want.Sum(nil)); got != result.Checksum {
		t.Errorf("the checksum is %s instead of %s", result.Checksum, got)
	}
}

// A problem with one file must end the copy, and leave no reader behind.
func TestReadersEnd(t *testing.T) {
	folder, _ := several(t, 1000)
	if err := os.Symlink("/etc/hosts", filepath.Join(folder, "folder 3/link")); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(t.Context(), folder, io.Discard, false); err == nil || !strings.Contains(err.Error(), "folder 3/link points outside") {
		t.Errorf("%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	written := 0
	_, err := Write(ctx, folder, writer(func(data []byte) (int, error) {
		cancel()
		written++
		return len(data), nil
	}), false)
	if err == nil || written != 1 {
		t.Errorf("%v after %d pieces", err, written)
	}
}

type writer func([]byte) (int, error)

func (w writer) Write(data []byte) (int, error) { return w(data) }

// A folder that is a link must not lead the readers out of the project.
func TestLinkedFolder(t *testing.T) {
	outside := t.TempDir()
	put(t, outside, map[string]string{"a.txt": "secret"})
	folder := t.TempDir()
	run(t, folder, "init", "-q", "-b", "main")
	put(t, folder, map[string]string{"sub/a.txt": "a"})
	run(t, folder, "add", ".")
	if err := os.RemoveAll(filepath.Join(folder, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(folder, "sub")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := Write(t.Context(), folder, &out, false); err == nil || strings.Contains(out.String(), "secret") {
		t.Errorf("a file outside the project was copied: %v", err)
	}
}

func BenchmarkCopy(b *testing.B) {
	folder, files := several(b, 2000)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Write(b.Context(), folder, io.Discard, false); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N*len(files))/b.Elapsed().Seconds(), "files/s")
}
