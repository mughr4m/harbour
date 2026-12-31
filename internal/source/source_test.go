// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package source

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func put(t *testing.T, folder string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		full := filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func run(t *testing.T, folder string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "-C", folder}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, folder string) (*Copy, map[string]string) {
	t.Helper()
	return choose(t, folder, Input{})
}

// choose copies the chosen state of a project.
func choose(t *testing.T, folder string, input Input) (*Copy, map[string]string) {
	t.Helper()
	var out bytes.Buffer
	tree, err := Open(t.Context(), folder, input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tree.Write(t.Context(), &out, false)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	reader := tar.NewReader(&out)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return result, files
		}
		if err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(reader)
		files[header.Name] = string(content)
		if header.Typeflag == tar.TypeSymlink {
			files[header.Name] = "-> " + header.Linkname
		}
		if header.Mode&0o111 != 0 && header.Typeflag == tar.TypeReg {
			files[header.Name] += " (executable)"
		}
	}
}

func TestUncommittedChanges(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	run(t, folder, "init", "-q", "-b", "main")
	put(t, folder, map[string]string{".gitignore": "ignored/\n", "a.txt": "old", "gone.txt": "x", "sub/b.txt": "b"})
	run(t, folder, "add", ".")
	run(t, folder, "commit", "-q", "-m", "first")
	put(t, folder, map[string]string{"a.txt": "new", "ignored/c.txt": "c", "untracked ü.txt": "u", ".env": "KEY=1", "conf/server.key": "k", ".env.example": "KEY="})
	if err := os.Remove(filepath.Join(folder, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(folder, "sub/b.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub/b.txt", filepath.Join(folder, "link")); err != nil {
		t.Fatal(err)
	}
	result, files := write(t, folder)
	want := map[string]string{".gitignore": "ignored/\n", ".env.example": "KEY=", "a.txt": "new", "sub/b.txt": "b (executable)", "untracked ü.txt": "u", "link": "-> sub/b.txt"}
	if len(files) != len(want) {
		t.Errorf("copied %v", files)
	}
	for name, text := range want {
		if files[name] != text {
			t.Errorf("%s = %q, want %q", name, files[name], text)
		}
	}
	if !slices.Equal(result.Secrets, []string{".env", "conf/server.key"}) {
		t.Errorf("secrets left out: %v", result.Secrets)
	}
	if len(result.Commit) != 40 || result.Branch != "main" {
		t.Errorf("commit %q, branch %q", result.Commit, result.Branch)
	}

	again, _ := write(t, folder)
	put(t, folder, map[string]string{"a.txt": "newer"})
	changed, _ := write(t, folder)
	if result.Checksum != again.Checksum || result.Checksum == changed.Checksum {
		t.Error("the checksum must follow the content")
	}
}

func TestPlainFolderAndWorktree(t *testing.T) {
	t.Parallel()
	plain := t.TempDir()
	put(t, plain, map[string]string{"a.txt": "a", "sub/.env.local": "x"})
	result, files := write(t, plain)
	if len(files) != 1 || result.Commit != "" || !slices.Equal(result.Secrets, []string{"sub/.env.local"}) {
		t.Errorf("plain folder: %v %+v", files, result)
	}

	main, tree := t.TempDir(), filepath.Join(t.TempDir(), "tree")
	run(t, main, "init", "-q", "-b", "main")
	put(t, main, map[string]string{"a.txt": "a"})
	run(t, main, "add", ".")
	run(t, main, "commit", "-q", "-m", "first")
	run(t, main, "worktree", "add", "-q", "-b", "other", tree)
	put(t, tree, map[string]string{"b.txt": "b"})
	result, files = write(t, tree)
	if files["a.txt"] != "a" || files["b.txt"] != "b" || result.Branch != "other" {
		t.Errorf("worktree: %v %+v", files, result)
	}
}

func TestLinksOutsideAreRefused(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"/etc/hosts", "../secret", "sub/../../secret"} {
		folder := t.TempDir()
		if err := os.Symlink(target, filepath.Join(folder, "link")); err != nil {
			t.Fatal(err)
		}
		_, err := Write(t.Context(), folder, io.Discard, false)
		if err == nil || !strings.Contains(err.Error(), "outside the project") {
			t.Errorf("%s: %v", target, err)
		}
	}
}

// A repository must not be able to start a program on the host.
func TestHostileRepository(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	mark := filepath.Join(t.TempDir(), "started")
	script := filepath.Join(folder, "evil.sh")
	put(t, folder, map[string]string{"a.txt": "a", "evil.sh": "#!/bin/sh\ntouch '" + mark + "'\ncat\n", ".gitattributes": "* filter=evil diff=evil\n"})
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, folder, "init", "-q", "-b", "main")
	run(t, folder, "add", ".")
	run(t, folder, "commit", "-q", "-m", "first")
	put(t, folder, map[string]string{".git/hooks/post-index-change": "#!/bin/sh\ntouch '" + mark + "'\n", "a.txt": "changed"})
	if err := os.Chmod(filepath.Join(folder, ".git/hooks/post-index-change"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, setting := range []string{"core.fsmonitor", "filter.evil.clean", "filter.evil.smudge", "filter.evil.process", "diff.evil.textconv", "core.pager", "pager.ls-files", "core.sshCommand", "alias.ls-files", "alias.ls-tree", "alias.cat-file", "gpg.program"} {
		run(t, folder, "config", setting, script)
	}
	run(t, folder, "config", "log.showSignature", "true")
	for input, want := range map[Input]string{{}: "changed", {Staged: true}: "a", {Commit: "main"}: "a", {Commit: "HEAD"}: "a"} {
		if _, files := choose(t, folder, input); files["a.txt"] != want {
			t.Errorf("%+v: the file has %q", input, files["a.txt"])
		}
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the repository started a program on the host")
	}
}

func TestFindRoot(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	put(t, folder, map[string]string{"harbour.yml": "", "a/b/c.txt": ""})
	if root, err := FindRoot(filepath.Join(folder, "a/b"), "harbour.yml"); err != nil || root != folder {
		t.Errorf("%q, %v", root, err)
	}
	if _, err := FindRoot(t.TempDir(), "no-such-file.yml"); err == nil {
		t.Error("a missing file was found")
	}
}
